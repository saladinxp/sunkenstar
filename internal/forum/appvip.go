package forum

import (
	"context"
	"errors"
	"strconv"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/app"
	"sunkenstar/internal/ent/appvip"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/predicate"
)

// 外接应用给会员天数，和退掉给过的。
//
// 会员只有一个到期时间，谁给的都往后加，分不出哪几天是谁的。退的时候照着天数减，会减到商城换的、站长给的头上：
// 应用给了 30 天，过了 20 天他在商城又换了 30 天，再过 20 天应用来退，应用那 30 天早用完了，减下去吃掉的是商城的。
// 所以每一笔都记着排在什么时候（starts_at 到 ends_at），退的时候只收还没用完的。前面的退掉了，后面的往前挪。

// MaxAppVIPCap 是后台"每天最多给几天会员"最大能填多少。
const MaxAppVIPCap = 100000

var (
	ErrAppVIPCap    = errors.New("forum: app daily membership cap reached")
	ErrAppVIPOff    = errors.New("forum: membership plugin is off")
	ErrAppVIPRefund = errors.New("forum: no membership to refund for this key")
)

// AppGiveVIP 是应用给 userID 开通或者续 days 天会员。同一个 key 再来一次，人和天数都一样就原样返回上次那一笔，
// 第二个返回值是 true；不一样返回 ErrAppKey。
func (s *Service) AppGiveVIP(ctx context.Context, a *ent.App, userID, days int, key string) (*ent.AppVIP, bool, error) {
	fe := FormError{}
	if msg := vipDays(days); msg != "" {
		fe["days"] = msg
	}
	if !checkAppKey(key) {
		fe["key"] = "err.app_key"
	}
	if len(fe) > 0 {
		return nil, false, fe
	}
	on, err := s.PluginOn(ctx, PluginVIP)
	if err != nil {
		return nil, false, err
	}
	return s.appVIP(ctx, a, userID, key, func(x *ent.AppVIP) bool { return x.Days == days }, func(tx *ent.Tx, cur *ent.User, now time.Time) (*ent.AppVIPCreate, error) {
		if !on {
			return nil, ErrAppVIPOff
		}
		// 应用那一行锁着，几笔一起来也不会超。退掉的不还给今天的额度。
		given, err := sumVIPDays(ctx, tx.AppVIP.Query().Where(appvip.AppID(a.ID), appvip.Day(s.day(now)), appvip.DaysGT(0)))
		if err != nil {
			return nil, err
		}
		if given+days > a.VipCap {
			return nil, ErrAppVIPCap
		}
		until, err := s.extendVIP(ctx, tx, cur, days, VIPByApp, now)
		if err != nil {
			return nil, err
		}
		err = s.writeLog(ctx, tx, a.Edges.User, modLog{action: modlog.ActionVipGive, targetUser: cur.ID, subject: cur.Username, detail: strconv.Itoa(days) + " · " + a.Name})
		return tx.AppVIP.Create().SetDays(days).SetUntil(until).SetStartsAt(until.Add(-time.Duration(days) * vipDay)).SetEndsAt(until), err
	})
}

// AppTakeVIP 退掉 key 那一笔，收回里面还没用完的天数，别处来的不动。插件关了也能退。
// 退过了再来一次，原样返回上次退的那一笔。
func (s *Service) AppTakeVIP(ctx context.Context, a *ent.App, userID int, key string) (*ent.AppVIP, bool, error) {
	return s.appVIP(ctx, a, userID, refundPrefix+key, func(*ent.AppVIP) bool { return true }, func(tx *ent.Tx, cur *ent.User, now time.Time) (*ent.AppVIPCreate, error) {
		old, err := tx.AppVIP.Query().Where(appvip.AppID(a.ID), appvip.Key(key), appvip.UserID(userID), appvip.EndsAtNotNil()).Only(ctx)
		if ent.IsNotFound(err) {
			return nil, ErrAppVIPRefund
		}
		if err != nil {
			return nil, err
		}
		cut := time.Duration(0)
		if IsVIP(cur, now) {
			from := now
			if old.StartsAt.After(now) {
				from = *old.StartsAt
			}
			cut = max(min(old.EndsAt.Sub(from), cur.VipUntil.Sub(now)), 0)
		}
		until := now
		if cur.VipUntil != nil {
			until = *cur.VipUntil
		}
		// 收回了几天，不满一天的算一天。
		days := int((cut + vipDay - 1) / vipDay)
		if cut > 0 {
			if until, err = s.cutVIP(ctx, tx, cur, cut, VIPAppBack, now); err != nil {
				return nil, err
			}
			if err := tx.AppVIP.UpdateOne(old).SetEndsAt(old.EndsAt.Add(-cut)).Exec(ctx); err != nil {
				return nil, err
			}
			if err := moveAppVIPs(ctx, tx, userID, cut, now, appvip.IDGT(old.ID)); err != nil {
				return nil, err
			}
			if err := s.writeLog(ctx, tx, a.Edges.User, modLog{action: modlog.ActionVipTake, targetUser: cur.ID, subject: cur.Username, detail: strconv.Itoa(days) + " · " + a.Name}); err != nil {
				return nil, err
			}
		}
		return tx.AppVIP.Create().SetDays(-days).SetUntil(until), nil
	})
}

// appVIP 是给和退共用的部分：锁住应用（同一个应用的一笔一笔来），看 key 用过没有，没有就锁住用户，问 plan 怎么改。
func (s *Service) appVIP(ctx context.Context, a *ent.App, userID int, key string, same func(*ent.AppVIP) bool, plan func(tx *ent.Tx, cur *ent.User, now time.Time) (*ent.AppVIPCreate, error)) (*ent.AppVIP, bool, error) {
	var out *ent.AppVIP
	again := false
	err := s.tx(ctx, func(tx *ent.Tx) error {
		out, again = nil, false
		if err := s.lockRows(ctx, tx, app.Table, forNoKeyUpdate, a.ID); err != nil {
			return err
		}
		old, err := tx.AppVIP.Query().Where(appvip.AppID(a.ID), appvip.Key(key)).Only(ctx)
		if err == nil {
			if old.UserID != userID || !same(old) {
				return ErrAppKey
			}
			out, again = old, true
			return nil
		}
		if !ent.IsNotFound(err) {
			return err
		}
		if err := s.lockUser(ctx, tx, userID); err != nil {
			return err
		}
		cur, err := tx.User.Get(ctx, userID)
		if err != nil {
			return err
		}
		if IsDeleted(cur) || cur.Bot {
			return ErrNotFound
		}
		now := s.Now()
		c, err := plan(tx, cur, now)
		if err != nil {
			return err
		}
		if out, err = c.SetAppID(a.ID).SetUserID(userID).SetKey(key).SetDay(s.day(now)).SetCreatedAt(now).Save(ctx); err != nil {
			return err
		}
		if out.Days != 0 {
			s.emit(tx, Event{Kind: EventBadge, Users: []int{userID}})
		}
		return nil
	})
	return out, again, err
}

// moveAppVIPs 把 userID 名下还没用完、排在后面的几笔往前挪 by：前面有一笔退掉了。哪些排在后面由 after 说。
func moveAppVIPs(ctx context.Context, tx *ent.Tx, userID int, by time.Duration, now time.Time, after predicate.AppVIP) error {
	xs, err := tx.AppVIP.Query().Where(appvip.UserID(userID), appvip.EndsAtGT(now), after).All(ctx)
	if err != nil {
		return err
	}
	for _, x := range xs {
		if err := tx.AppVIP.UpdateOne(x).SetStartsAt(x.StartsAt.Add(-by)).SetEndsAt(x.EndsAt.Add(-by)).Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// endAppVIPs 把 userID 名下没用完的几笔都算用完了：站长收回了他的会员。
func endAppVIPs(ctx context.Context, tx *ent.Tx, userID int, now time.Time) error {
	return tx.AppVIP.Update().Where(appvip.UserID(userID), appvip.EndsAtGT(now)).SetEndsAt(now).Exec(ctx)
}

func sumVIPDays(ctx context.Context, q *ent.AppVIPQuery) (int, error) {
	var got []struct{ Sum *int }
	if err := q.Aggregate(ent.Sum(appvip.FieldDays)).Scan(ctx, &got); err != nil || len(got) == 0 || got[0].Sum == nil {
		return 0, err
	}
	return *got[0].Sum, nil
}

// VIPNoteApp 是会员的提醒说的是哪个应用，不是应用做的、应用已经删了的是空的。
func (s *Service) VIPNoteApp(ctx context.Context, u *ent.User) (string, error) {
	if u == nil || u.VipNote != VIPByApp && u.VipNote != VIPAppBack {
		return "", nil
	}
	x, err := s.db.AppVIP.Query().Where(appvip.UserID(u.ID), appvip.DaysNEQ(0)).Order(appvip.ByID(entsql.OrderDesc())).WithApp().First(ctx)
	if ent.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return x.Edges.App.Name, nil
}
