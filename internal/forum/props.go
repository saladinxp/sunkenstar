package forum

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/shopitem"
	"sunkenstar/internal/ent/shoporder"
	"sunkenstar/internal/ent/thread"
)

// 道具：星砂商城里用在自己帖子上的两种商品，站长在商城后台上架了才有。在帖子页上点了当场扣星砂、当场生效，不用先买了存着。
//
//   - 顶上去：排到"热门"和"最新回复"的最前面（置顶的下面），以后和别的帖子一样慢慢往下走。
//     "求助""关注"和关注着的主题照真正有人回的时间排，顶了也不动。
//     同一个帖子一天一次，一个人一天最多 BumpPerDay 次，免得列表被几个人占住。
//   - 标题上颜色：标题亮几天，到期自己变回来，没有后台任务：过了 tint_until 就当没有。
//
// 列表还是顺着原来的索引读，顶和上色只改那一个主题的几列，看列表的人不会多查一次。

// 用在帖子上的两种商品，和表里的 kind 一样。
const (
	ShopBump = "bump"
	ShopTint = "tint"
)

const (
	BumpPerDay  = 2  // 一个人一天最多顶几次
	MaxTintDays = 30 // 一件最多亮几天
	MaxTintLeft = 90 // 没到期接着上的，最多亮到多少天以后

	bumpHold = 6                  // 顶上去的热度按 (小时数 + 6) 往下掉，刚顶的那几个小时掉得慢
	bumpFor  = 24 * time.Hour     // 顶过的主题在列表里标多久
	bumpKeep = 7 * 24 * time.Hour // 顶了以后一直没人回的，还排在那里是因为顶过，多标几天
	tintDay  = 24 * time.Hour
)

// Tints 是标题的七种颜色，tint 里存的是第几种（从 1 起），只能往后加。
var Tints = []string{"red", "orange", "gold", "green", "teal", "blue", "plum"}

var (
	ErrBumped     = errors.New("forum: thread already bumped today")
	ErrBumpLimit  = errors.New("forum: daily bump limit reached")
	ErrBumpPinned = errors.New("forum: thread is pinned")
	ErrTintEnough = errors.New("forum: title color lasts long enough")
)

// IsProp 表示这种商品是用在帖子上的，不能在商城里直接换。
func IsProp(kind string) bool { return kind == ShopBump || kind == ShopTint }

// LastReplyAt 是真正最后一次有人发言的时间，没人回过就是发帖的时间。列表按 last_post_at 排，那里面还算上了顶上去的时间。
func LastReplyAt(t *ent.Thread) time.Time {
	if t.RepliedAt != nil {
		return *t.RepliedAt
	}
	return t.LastPostAt
}

// byLastReply 按真正最后一次有人发言的时间排，新的在前，和 LastReplyAt 一样。求助列表有给它的索引（db.Migrate 里建）。
func byLastReply(s *entsql.Selector) {
	s.OrderExpr(entsql.Expr("COALESCE(" + s.C(thread.FieldRepliedAt) + ", " + s.C(thread.FieldLastPostAt) + ") DESC"))
}

// TintOf 是标题现在的颜色（Tints 里的一种），没有或者到期了是空的。
func TintOf(t *ent.Thread, now time.Time) string {
	if t.Tint < 1 || t.Tint > len(Tints) || t.TintUntil == nil || !t.TintUntil.After(now) {
		return ""
	}
	return Tints[t.Tint-1]
}

// Bumped 表示这个主题排在前面是因为刚顶过，列表里要标出来。
func Bumped(t *ent.Thread, now time.Time) bool {
	if t.BumpedAt == nil {
		return false
	}
	age := now.Sub(*t.BumpedAt)
	return age < bumpFor || t.RepliedAt != nil && age < bumpKeep
}

// hotOf 是主题现在的热度：自己攒的和顶上去给的，哪个高算哪个。
func hotOf(t *ent.Thread, replies, reactions int, now time.Time) float64 {
	hot := HotScore(replies, reactions, t.CreatedAt, now)
	if t.BumpedAt == nil || t.BumpPoints <= 0 {
		return hot
	}
	hours := max(now.Sub(*t.BumpedAt).Hours(), 0)
	return max(hot, t.BumpPoints*math.Pow(bumpHold/(hours+bumpHold), HotGravity))
}

// Props 是楼主在自己的一个主题上现在能用的道具。
type Props struct {
	Bump, Tint  *ent.ShopItem // 没上架的是空的
	BumpedToday bool          // 这个主题今天顶过了
	BumpsLeft   int           // 他今天还能顶几次
}

// Any 表示至少上架了一样。
func (p Props) Any() bool { return p.Bump != nil || p.Tint != nil }

// PropsOn 返回 u 在主题 t 上能用的道具。商城没开、一样都没上架、不是他的主题、锁了、删了时是空的。
func (s *Service) PropsOn(ctx context.Context, u *ent.User, t *ent.Thread) (Props, error) {
	var p Props
	if u == nil || t.AuthorID != u.ID || t.Locked || t.DeletedAt != nil {
		return p, nil
	}
	if on, err := s.PluginOn(ctx, PluginShop); err != nil || !on {
		return p, err
	}
	items, err := s.db.ShopItem.Query().Where(shopitem.KindIn(shopitem.KindBump, shopitem.KindTint), shopitem.Off(false)).
		Order(ent.Desc(shopitem.FieldID)).All(ctx)
	if err != nil {
		return p, err
	}
	for _, it := range items {
		if it.Kind == shopitem.KindBump {
			p.Bump = it
		} else {
			p.Tint = it
		}
	}
	if p.Bump != nil {
		p.BumpedToday = s.bumpedToday(t)
		n, err := s.bumpsToday(ctx, s.db, u.ID)
		if err != nil {
			return p, err
		}
		p.BumpsLeft = max(BumpPerDay-n, 0)
	}
	return p, nil
}

func (s *Service) bumpedToday(t *ent.Thread) bool {
	return t.BumpedAt != nil && s.day(*t.BumpedAt) == s.Today()
}

// bumpsToday 是 userID 今天（站点时区）顶过几次，退掉的不算。
func (s *Service) bumpsToday(ctx context.Context, c *ent.Client, userID int) (int, error) {
	now := s.LocalNow()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return c.ShopOrder.Query().Where(shoporder.UserID(userID), shoporder.KindEQ(shoporder.KindBump),
		shoporder.CreatedAtGTE(day), shoporder.StatusNEQ(shoporder.StatusRefunded)).Count(ctx)
}

// UseProp 是楼主在自己的主题上用一样道具：扣星砂、生效、记一单在一个事务里。tint 是第几种颜色，顶上去的不看它。
// key 和 BuyShopItem 的一样，连点两下只算一次。
// 错误：ErrBumped 这个主题今天顶过了、ErrBumpLimit 他今天顶够了、ErrBumpPinned 已经置顶了、ErrTintEnough 颜色还能亮很久、
// ErrLocked 锁了、ErrShopLevel 等级不够、ErrCoins 星砂不够。
func (s *Service) UseProp(ctx context.Context, u *ent.User, threadID int, kind string, tint int, key string) (*ent.ShopOrder, error) {
	if u == nil {
		return nil, ErrForbidden
	}
	if err := s.CheckWrite(u); err != nil {
		return nil, err
	}
	if on, err := s.PluginOn(ctx, PluginShop); err != nil {
		return nil, err
	} else if !on || !IsProp(kind) || key == "" || len(key) > maxShopKey {
		return nil, ErrNotFound
	}
	if kind == ShopTint && (tint < 1 || tint > len(Tints)) {
		return nil, FormError{"tint": "err.tint"}
	}
	site, err := s.HoursSettings(ctx)
	if err != nil {
		return nil, err
	}
	var o *ent.ShopOrder
	coins := u.Coins
	// 先锁主题，再锁那一件，再锁人（见 locks.go）。
	err = s.txTurn(ctx, thread.Table, threadID, func(tx *ent.Tx) error {
		t, err := s.threadTx(ctx, tx, threadID, u)
		if err != nil {
			return err
		}
		if t.AuthorID != u.ID {
			return ErrForbidden
		}
		if t.DeletedAt != nil {
			return ErrNotFound
		}
		if t.Locked {
			return ErrLocked
		}
		if err := s.replyAllowed(u, t, site); err != nil {
			return err // 在这个版块里现在不能说话的，也不能顶
		}
		id, err := tx.ShopItem.Query().Where(shopitem.KindEQ(shopitem.Kind(kind)), shopitem.Off(false)).Order(ent.Asc(shopitem.FieldID)).FirstID(ctx)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		it, err := s.lockShopItem(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := s.lockUser(ctx, tx, u.ID); err != nil {
			return err
		}
		o, err = tx.ShopOrder.Query().Where(shoporder.UserID(u.ID), shoporder.Key(key)).Only(ctx)
		if err == nil || !ent.IsNotFound(err) {
			return err // 连点了两下：上一下已经用好了
		}
		if it.Off {
			return ErrNotFound
		}
		cur, err := s.lockSelf(ctx, tx, u) // 上面锁住了，这里是看他还在不在
		if err != nil {
			return err
		}
		if UserLevel(cur).N < it.MinLevel {
			return ErrShopLevel
		}
		now := s.Now()
		if kind == ShopBump {
			err = s.bump(ctx, tx, t, now)
		} else {
			err = s.setTint(ctx, tx, t, tint, it.Days, now)
		}
		if err != nil {
			return err
		}
		coins = cur.Coins
		if it.Price > 0 {
			if coins, err = s.changeCoins(ctx, tx, u.ID, -it.Price, coinlog.ReasonShop, coinEntry{note: it.Name}, now); err != nil {
				return err
			}
		}
		if err := tx.ShopItem.UpdateOneID(id).AddSold(1).Exec(ctx); err != nil {
			return err
		}
		// 不用谁处理，也可能是匿名主题，不往群里发。
		o, err = tx.ShopOrder.Create().SetUserID(u.ID).SetItemID(id).SetKey(key).SetKind(shoporder.Kind(kind)).
			SetName(it.Name).SetPrice(it.Price).SetDays(it.Days).SetThreadID(t.ID).SetStatus(shoporder.StatusDone).
			SetCreatedAt(now).Save(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	u.Coins = coins
	return o, nil
}

// bump 把锁住的主题 t 顶到最前面。
func (s *Service) bump(ctx context.Context, tx *ent.Tx, t *ent.Thread, now time.Time) error {
	if t.Pinned {
		return ErrBumpPinned
	}
	if s.bumpedToday(t) {
		return ErrBumped
	}
	if n, err := s.bumpsToday(ctx, tx.Client(), t.AuthorID); err != nil {
		return err
	} else if n >= BumpPerDay {
		return ErrBumpLimit
	}
	// 比现在最热的高一点点，就排在它前面。顺着索引拿第一个，不用翻。
	top, err := tx.Thread.Query().Where(thread.Pinned(false), thread.DeletedAtIsNil()).
		Order(ent.Desc(thread.FieldHotScore, thread.FieldID)).Select(thread.FieldHotScore).First(ctx)
	if err != nil {
		return err
	}
	hot := max(top.HotScore, HotScore(t.ReplyCount, t.ReactionCount, t.CreatedAt, now)) * 1.01
	return tx.Thread.UpdateOneID(t.ID).SetBumpedAt(now).SetBumpPoints(hot).SetHotScore(hot).
		SetRepliedAt(LastReplyAt(t)).SetLastPostAt(now).SetUpdatedAt(t.UpdatedAt).Exec(ctx)
}

// unbump 是退掉 at 那时候顶的一单：后来没有再顶过的话，主题回到原来的位置。
func (s *Service) unbump(ctx context.Context, tx *ent.Tx, t *ent.Thread, at time.Time) error {
	if t.BumpedAt == nil || !t.BumpedAt.Equal(at) {
		return nil
	}
	return tx.Thread.UpdateOneID(t.ID).ClearBumpedAt().SetBumpPoints(0).SetLastPostAt(LastReplyAt(t)).ClearRepliedAt().
		SetHotScore(HotScore(t.ReplyCount, t.ReactionCount, t.CreatedAt, s.Now())).SetUpdatedAt(t.UpdatedAt).Exec(ctx)
}

// setTint 给锁住的主题 t 的标题上颜色，亮 days 天；还没到期就换成新的颜色，天数往后加。
func (s *Service) setTint(ctx context.Context, tx *ent.Tx, t *ent.Thread, tint, days int, now time.Time) error {
	from := now
	if TintOf(t, now) != "" {
		from = *t.TintUntil
	}
	until := from.Add(time.Duration(days) * tintDay)
	if until.After(now.Add(MaxTintLeft * tintDay)) {
		return ErrTintEnough
	}
	return tx.Thread.UpdateOneID(t.ID).SetTint(tint).SetTintUntil(until).SetUpdatedAt(t.UpdatedAt).Exec(ctx)
}

// untint 是退掉 o 这一单：减掉那几天，减完了颜色就没了。后面又买的那几单该亮多久还亮多久。
func (s *Service) untint(ctx context.Context, tx *ent.Tx, t *ent.Thread, o *ent.ShopOrder) error {
	now := s.Now()
	if TintOf(t, now) == "" {
		return nil
	}
	later, err := tx.ShopOrder.Query().Where(shoporder.ThreadID(t.ID), shoporder.UserID(o.UserID), shoporder.KindEQ(shoporder.KindTint),
		shoporder.StatusNEQ(shoporder.StatusRefunded), shoporder.IDGT(o.ID)).Order(ent.Asc(shoporder.FieldID)).All(ctx)
	if err != nil {
		return err
	}
	var keep time.Time
	for _, x := range later {
		if keep.Before(x.CreatedAt) {
			keep = x.CreatedAt
		}
		keep = keep.Add(time.Duration(x.Days) * tintDay)
	}
	until := t.TintUntil.Add(-time.Duration(o.Days) * tintDay)
	if until.Before(keep) {
		until = keep
	}
	if !until.Before(*t.TintUntil) {
		return nil
	}
	upd := tx.Thread.UpdateOneID(t.ID).SetUpdatedAt(t.UpdatedAt)
	if until.After(now) {
		upd.SetTintUntil(until)
	} else {
		upd.SetTint(0).ClearTintUntil()
	}
	return upd.Exec(ctx)
}

// refundProp 是退掉一单道具时把主题变回去。主题要先锁住（见 closeShopOrder）。
func (s *Service) refundProp(ctx context.Context, tx *ent.Tx, o *ent.ShopOrder) error {
	t, err := tx.Thread.Get(ctx, o.ThreadID)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if o.Kind == shoporder.KindBump {
		return s.unbump(ctx, tx, t, o.CreatedAt)
	}
	return s.untint(ctx, tx, t, o)
}

// ClearTint 是版主把主题标题的颜色去掉，记进管理日志。星砂不退，要退由站长在商城的订单里退。
func (s *Service) ClearTint(ctx context.Context, actor *ent.User, threadID int) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		t, err := s.threadTx(ctx, tx, threadID, actor)
		if err != nil {
			return err
		}
		if !CanModerateThread(actor, t) {
			return ErrForbidden
		}
		if TintOf(t, s.Now()) == "" {
			return nil
		}
		if err := tx.Thread.UpdateOneID(t.ID).SetTint(0).ClearTintUntil().SetUpdatedAt(t.UpdatedAt).Exec(ctx); err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionThreadTintOff, thread: t, targetUser: t.AuthorID})
	})
}

// TintNo 是颜色名字在 Tints 里是第几种，不认识的是 0。
func TintNo(name string) int { return slices.Index(Tints, name) + 1 }
