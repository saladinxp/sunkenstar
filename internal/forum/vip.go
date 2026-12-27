package forum

import (
	"context"
	"errors"
	"strconv"
	"time"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/appvip"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/user"
)

// 会员（官方插件，默认关闭）。叫什么由站长定，不填就是"会员"。
//
//   - 怎么当上：拿星砂在商城换（商品里多一种"会员"，见 shop.go），站长手动给，或者外接应用给（见 appvip.go）。没到期再开就往后加；
//   - 有什么用：进得去只给会员看的版块，名字旁边有个标志；
//   - 不是会员的人进会员版块，看得到标题，点进去是一页"会员才能看"（见 VIPError）；内容和图都不给；
//   - 到期前 3 天在铃铛里说一声，到期自动不算。自己在会员版块里开的主题到期以后还打得开，不能再回。
//
// 是不是会员只看用户表上的到期时间，不看插件开没开：关掉插件只是不能再开通、入口没了，
// 已经是会员的到期为止，会员版块也照样只有会员进得去，不会因为关了插件就对所有人敞开。

const (
	MaxVIPDays     = 36500 // 加起来最多这么多天（一百年，等于一直有效）
	MaxShopVIPDays = 3650  // 商城里一件最多开通几天
	MaxVIPName     = 10
	MaxVIPAbout    = 500
	VIPPage        = 30

	vipDay  = 24 * time.Hour
	vipWarn = 3 * vipDay // 到期前多久说一声
	vipLong = 50 * 365 * vipDay
)

// 提醒到哪一步了（用户表的 vip_stage）。
const (
	vipFresh = iota
	vipWarned
	vipEnded
)

// 没看过的提醒是哪一种（用户表的 vip_note）。
const (
	VIPGiven = "given"
	VIPSoon  = "soon"
	VIPOver  = "ended"
	VIPTaken = "taken"
	// 下面两种是外接应用做的，是哪个应用看 VIPNoteApp。
	VIPByApp   = "app"
	VIPAppBack = "back"
)

var (
	ErrVIPEnough = errors.New("forum: membership is already long enough")
	ErrVIPNone   = errors.New("forum: not a premium member")
)

// VIPError 表示这个版块（主题）只有会员能看。网页上显示一页"会员才能看"；
// 不认识它的地方就是 ErrNotFound，当作没有这个东西。
type VIPError struct {
	Board  *ent.Board
	Thread *ent.Thread // 打开的是主题、楼层时才有
}

func (e *VIPError) Error() string { return "forum: premium members only" }

// Is 让 errors.Is(err, ErrNotFound) 成立。
func (e *VIPError) Is(target error) bool { return target == ErrNotFound }

// IsVIP 表示 u 在 now 这个时候是不是会员。
func IsVIP(u *ent.User, now time.Time) bool {
	return u != nil && u.VipUntil != nil && now.Before(*u.VipUntil) && u.DeletedAt == nil
}

// VIPForever 表示到期时间远得不用说了，当作一直有效。
func VIPForever(until, now time.Time) bool { return until.Sub(now) > vipLong }

// IsVIPBoard 表示 b 是只给会员看的版块。
func IsVIPBoard(b *ent.Board) bool { return b != nil && b.ViewAccess == board.ViewAccessVip }

const (
	vipNameKey  = "vip.name"
	vipAboutKey = "vip.about"
)

// VIPSettings 是站长设的：叫什么（空的是"会员"），和会员页上写的说明。
type VIPSettings struct{ Name, About string }

func (s *Service) VIPSettings(ctx context.Context) (v VIPSettings, err error) {
	if v.Name, err = s.setting(ctx, vipNameKey); err != nil {
		return v, err
	}
	v.About, err = s.setting(ctx, vipAboutKey)
	return v, err
}

// SetVIPSettings 存会员叫什么和说明。
func (s *Service) SetVIPSettings(ctx context.Context, actor *ent.User, v VIPSettings) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	v.Name, v.About = oneLine(v.Name), shopText(v.About)
	fe := FormError{}
	if utf8.RuneCountInString(v.Name) > MaxVIPName {
		fe["name"] = withN("err.shop_long", MaxVIPName)
	}
	if utf8.RuneCountInString(v.About) > MaxVIPAbout {
		fe["about"] = withN("err.shop_long", MaxVIPAbout)
	}
	if len(fe) > 0 {
		return fe
	}
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.putSetting(ctx, tx, vipNameKey, v.Name); err != nil {
			return err
		}
		return s.putSetting(ctx, tx, vipAboutKey, v.About)
	})
	if err != nil {
		return err
	}
	s.forgetSetting(vipNameKey)
	s.forgetSetting(vipAboutKey)
	return nil
}

// extendVIP 给 cur（锁住以后读的）加 days 天：没到期从到期那天往后加，不是会员从现在算。note 是要不要告诉他。
// 加完超过 MaxVIPDays 时返回 ErrVIPEnough，什么也不改。
func (s *Service) extendVIP(ctx context.Context, tx *ent.Tx, cur *ent.User, days int, note string, now time.Time) (time.Time, error) {
	from := now
	if IsVIP(cur, now) {
		from = *cur.VipUntil
	}
	until := from.Add(time.Duration(days) * vipDay)
	if until.After(now.Add(MaxVIPDays * vipDay)) {
		return until, ErrVIPEnough
	}
	// 只开三天以内的刚开通就快到期了，不用马上又说一遍。
	stage := vipFresh
	if until.Sub(now) <= vipWarn {
		stage = vipWarned
	}
	return until, tx.User.UpdateOneID(cur.ID).SetVipUntil(until).SetVipStage(stage).SetVipNote(note).Exec(ctx)
}

// cutVIP 把 cur（锁住以后读的会员）的到期时间往前挪 by，最早到现在为止，返回挪到了什么时候。
func (s *Service) cutVIP(ctx context.Context, tx *ent.Tx, cur *ent.User, by time.Duration, note string, now time.Time) (time.Time, error) {
	until, stage := cur.VipUntil.Add(-by), cur.VipStage
	if !until.After(now) {
		until, stage = now, vipEnded
	}
	return until, tx.User.UpdateOneID(cur.ID).SetVipUntil(until).SetVipStage(stage).SetVipNote(note).Exec(ctx)
}

// shortenVIP 退掉 since 那时候在商城换的一单，减掉那几天。处理结果由订单那边告诉他，这里不另外提醒。
func (s *Service) shortenVIP(ctx context.Context, tx *ent.Tx, userID, days int, since, now time.Time) error {
	cur, err := tx.User.Get(ctx, userID)
	if err != nil {
		return err
	}
	if !IsVIP(cur, now) {
		return nil
	}
	until, err := s.cutVIP(ctx, tx, cur, time.Duration(days)*vipDay, "", now)
	if err != nil {
		return err
	}
	return moveAppVIPs(ctx, tx, userID, cur.VipUntil.Sub(until), now, appvip.CreatedAtGTE(since))
}

// GiveVIP 是站长给 target 开通（或者加）days 天，记进管理日志，铃铛里告诉他。返回到什么时候。
// 加起来超过一百年的到一百年为止。
func (s *Service) GiveVIP(ctx context.Context, actor, target *ent.User, days int) (time.Time, error) {
	if actor == nil || actor.Role != user.RoleAdmin || target == nil {
		return time.Time{}, ErrForbidden
	}
	if days < 1 || days > MaxVIPDays {
		return time.Time{}, FormError{"days": withN("err.vip_days", MaxVIPDays)}
	}
	var until time.Time
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, target.ID); err != nil {
			return err
		}
		cur, err := tx.User.Get(ctx, target.ID)
		if err != nil {
			return err
		}
		if IsDeleted(cur) {
			return ErrUserGone
		}
		now := s.Now()
		if IsVIP(cur, now) {
			left := int(now.Add(MaxVIPDays*vipDay).Sub(*cur.VipUntil) / vipDay)
			if days = min(days, left); days < 1 {
				until = *cur.VipUntil // 已经到头了，没什么可加的
				return nil
			}
		}
		if until, err = s.extendVIP(ctx, tx, cur, days, VIPGiven, now); err != nil {
			return err
		}
		s.emit(tx, Event{Kind: EventBadge, Users: []int{cur.ID}})
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionVipGive, targetUser: cur.ID, subject: cur.Username, detail: strconv.Itoa(days)})
	})
	return until, err
}

// TakeVIP 是站长收回 target 的会员，马上不算。他现在不是会员时返回 ErrVIPNone。
func (s *Service) TakeVIP(ctx context.Context, actor, target *ent.User) error {
	if actor == nil || actor.Role != user.RoleAdmin || target == nil {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, target.ID); err != nil {
			return err
		}
		cur, err := tx.User.Get(ctx, target.ID)
		if err != nil {
			return err
		}
		if !IsVIP(cur, s.Now()) {
			return ErrVIPNone
		}
		if err := tx.User.UpdateOneID(cur.ID).ClearVipUntil().SetVipStage(vipFresh).SetVipNote(VIPTaken).Exec(ctx); err != nil {
			return err
		}
		if err := endAppVIPs(ctx, tx, cur.ID, s.Now()); err != nil {
			return err
		}
		s.emit(tx, Event{Kind: EventBadge, Users: []int{cur.ID}})
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionVipTake, targetUser: cur.ID, subject: cur.Username})
	})
}

// VIPUsers 是现在的会员，先到期的在前；还有下一页时 more 为真。total 是一共多少人。
func (s *Service) VIPUsers(ctx context.Context, page int) (us []*ent.User, more bool, total int, err error) {
	q := s.db.User.Query().Where(user.VipUntilGT(s.Now()), user.DeletedAtIsNil())
	if total, err = q.Clone().Count(ctx); err != nil || total == 0 {
		return nil, false, 0, err
	}
	us, err = q.Order(ent.Asc(user.FieldVipUntil, user.FieldID)).Offset((max(page, 1) - 1) * VIPPage).Limit(VIPPage + 1).All(ctx)
	if len(us) > VIPPage {
		us, more = us[:VIPPage], true
	}
	return us, more, total, err
}

// VIPEnding 是现在的会员里，再过 d 就到期了的有几个。
func (s *Service) VIPEnding(ctx context.Context, d time.Duration) (int, error) {
	now := s.Now()
	return s.db.User.Query().Where(user.VipUntilGT(now), user.VipUntilLTE(now.Add(d)), user.DeletedAtIsNil()).Count(ctx)
}

// VIPBoards 是只给会员看的版块。
func (s *Service) VIPBoards(ctx context.Context) ([]*ent.Board, error) {
	return s.db.Board.Query().Where(board.ViewAccessEQ(board.ViewAccessVip)).Order(ent.Asc(board.FieldPosition, board.FieldID)).All(ctx)
}

// vipSweepSize 是提醒时一次改几个人。
const vipSweepSize = 500

// SweepVIP 提醒快到期的和到期了的会员（铃铛上加一条），每一期各说一次。定时任务每小时跑一次，返回各提醒了几个人。
func (s *Service) SweepVIP(ctx context.Context) (soon, over int, err error) {
	now := s.Now()
	// 先说到期了的：停机好几天再开，中间两步都过了的人只收到"到期了"。
	over, err = s.remindVIP(ctx, vipEnded, VIPOver, user.VipUntilLTE(now))
	if err != nil {
		return 0, over, err
	}
	soon, err = s.remindVIP(ctx, vipWarned, VIPSoon, user.VipUntilGT(now), user.VipUntilLTE(now.Add(vipWarn)))
	return soon, over, err
}

func (s *Service) remindVIP(ctx context.Context, stage int, note string, when ...predicate.User) (int, error) {
	total := 0
	for {
		n := 0
		err := s.tx(ctx, func(tx *ent.Tx) error {
			due := append([]predicate.User{user.VipUntilNotNil(), user.VipStageLT(stage), user.DeletedAtIsNil()}, when...)
			ids, err := tx.User.Query().Where(due...).Order(ent.Asc(user.FieldID)).Limit(vipSweepSize).IDs(ctx)
			if err != nil || len(ids) == 0 {
				return err
			}
			if err := s.lockUser(ctx, tx, ids...); err != nil {
				return err
			}
			// 条件再带一遍：等锁的时候刚续上的人不用说。
			n = len(ids)
			if err := tx.User.Update().Where(append(due, user.IDIn(ids...))...).SetVipStage(stage).SetVipNote(note).Exec(ctx); err != nil {
				return err
			}
			s.emit(tx, Event{Kind: EventBadge, Users: ids})
			return nil
		})
		total += n
		if err != nil || n < vipSweepSize {
			return total, err
		}
	}
}

// MarkVIPSeen 把会员的提醒标成看过了。
func (s *Service) MarkVIPSeen(ctx context.Context, u *ent.User) error {
	if u == nil || u.VipNote == "" {
		return nil
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		// 只清看到的这一条：刚好又来一条新的不能一起清掉。
		return tx.User.Update().Where(user.ID(u.ID), user.VipNote(u.VipNote)).SetVipNote("").Exec(ctx)
	})
}

// checkVIPBoard 检查能不能把版块设成只给会员看：插件没开时不行，本来就是的除外。
func (s *Service) checkVIPBoard(ctx context.Context, view, was board.ViewAccess) error {
	if view != board.ViewAccessVip || was == board.ViewAccessVip {
		return nil
	}
	on, err := s.PluginOn(ctx, PluginVIP)
	if err == nil && !on {
		err = FormError{"view_access": "err.vip_off"}
	}
	return err
}

// vipDays 是商品里填的天数对不对。
func vipDays(n int) string {
	if n < 1 || n > MaxShopVIPDays {
		return withN("err.vip_days", MaxShopVIPDays)
	}
	return ""
}
