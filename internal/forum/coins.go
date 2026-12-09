package forum

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/tip"
	"sunkenstar/internal/ent/user"
)

// 星砂：站内虚拟币。只能在站里挣（签到、升级、主题被捞成今日沉星、主题被加精、别人打赏），在站里花（打赏别人、买头像框），
// 不能充值也不能提现，所以不涉及钱。用户表上的 coins 是流水（coin_logs）的和；扣的时候用"余额够才扣"的
// 条件更新，两个请求同时扣也不会扣成负数。
//
// 被动得到的只有打赏：打赏是从别人的余额里转过来的，开小号刷也只是把小号签到攒的那点搬过来。

const (
	CoinCheckin     = 5  // 每天签到
	CoinStreakEvery = 7  // 连续签到满这么多天的倍数那天……
	CoinStreakBonus = 20 // ……另给这么多
	CoinLevelEach   = 10 // 升到第 N 级给 N×10
	CoinSalvage     = 30 // 主题被捞成今日沉星，给楼主

	TipDailyCap     = 200 // 每人每天最多打赏出去这么多
	CoinLogsPerPage = 30
	AdminCoinsMax   = 100000 // 管理员一次最多加减这么多
	coinNoteMax     = 100    // 管理员写的原因最多多少字
)

// TipAmounts 是打赏能选的数额。
var TipAmounts = []int{1, 5, 10, 50}

var (
	ErrCoins       = errors.New("forum: not enough coins")
	ErrTipSelf     = errors.New("forum: cannot tip yourself")
	ErrTipCap      = errors.New("forum: daily tip limit reached")
	ErrFrameOwned  = errors.New("forum: frame already owned")
	ErrFrameLocked = errors.New("forum: frame requirement not met")
	ErrNoFrame     = errors.New("forum: frame not owned")
)

// LevelCoins 是升到第 n 级给的星砂。
func LevelCoins(n int) int {
	if n <= 1 {
		return 0
	}
	return n * CoinLevelEach
}

// CheckinCoins 是连续签到第 streak 天得的星砂（含满 7 天的倍数那天另给的）。
func CheckinCoins(streak int) int {
	if streak > 0 && streak%CoinStreakEvery == 0 {
		return CoinCheckin + CoinStreakBonus
	}
	return CoinCheckin
}

// coinEntry 是一笔流水的附带信息。
type coinEntry struct {
	postID  int
	otherID int
	note    string
}

// changeCoins 在事务里改 userID 的余额，并记一条流水，返回这一笔之后的余额。
// amount 是负数时余额不够返回 ErrCoins（什么也不改）。
func (s *Service) changeCoins(ctx context.Context, tx *ent.Tx, userID, amount int, reason coinlog.Reason, e coinEntry, now time.Time) (int, error) {
	if amount == 0 {
		return 0, nil
	}
	upd := tx.User.Update().Where(user.ID(userID))
	if amount < 0 {
		upd.Where(user.CoinsGTE(-amount))
	}
	n, err := upd.AddCoins(amount).Save(ctx)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		if amount < 0 {
			return 0, ErrCoins
		}
		return 0, ErrNotFound
	}
	// 这一行在本事务里已经改过（PostgreSQL 上锁住了），读到的就是这一笔之后的余额。
	bal, err := tx.User.Query().Where(user.ID(userID)).Select(user.FieldCoins).Int(ctx)
	if err != nil {
		return 0, err
	}
	c := tx.CoinLog.Create().
		SetUserID(userID).SetAmount(amount).SetBalance(bal).SetReason(reason).
		SetNote(e.note).SetDay(s.day(now)).SetCreatedAt(now)
	if e.postID > 0 {
		c.SetPostID(e.postID)
	}
	if e.otherID > 0 {
		c.SetOtherID(e.otherID)
	}
	return bal, c.Exec(ctx)
}

// levelCoins 在经验涨了以后把还没发的升级奖励发上：每升一级一条流水。coin_level 只往上走，
// 删帖掉了级再升回来不重复发；两个请求同时升级时靠"coin_level 还是读到的那个值才改"的条件更新，只发一次。
// 返回这次一共发了多少。
func (s *Service) levelCoins(ctx context.Context, tx *ent.Tx, userID, exp int, now time.Time) (int, error) {
	target := LevelOf(exp).N
	got := 0
	for range 3 { // 条件更新没改到（别的请求先发了）时重新读一次
		cur, err := tx.User.Query().Where(user.ID(userID)).Select(user.FieldCoinLevel).Int(ctx)
		if err != nil {
			return got, err
		}
		if cur >= target {
			return got, nil
		}
		lost := false
		for l := cur + 1; l <= target; l++ {
			n, err := tx.User.Update().Where(user.ID(userID), user.CoinLevel(l-1)).SetCoinLevel(l).Save(ctx)
			if err != nil {
				return got, err
			}
			if n == 0 {
				lost = true
				break
			}
			if _, err := s.changeCoins(ctx, tx, userID, LevelCoins(l), coinlog.ReasonLevel, coinEntry{note: strconv.Itoa(l)}, now); err != nil {
				return got, err
			}
			got += LevelCoins(l)
		}
		if !lost {
			return got, nil
		}
	}
	return got, nil
}

// CoinLogs 返回 userID 的星砂流水（最新的在前），第 page 页，还有没有下一页。
func (s *Service) CoinLogs(ctx context.Context, userID, page int) ([]*ent.CoinLog, bool, error) {
	page = max(page, 1)
	logs, err := s.db.CoinLog.Query().
		Where(coinlog.UserID(userID)).
		Order(coinlog.ByID(entsql.OrderDesc())).
		Offset((page - 1) * CoinLogsPerPage).
		Limit(CoinLogsPerPage + 1).
		All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(logs) > CoinLogsPerPage
	if more {
		logs = logs[:CoinLogsPerPage]
	}
	return logs, more, nil
}

// CoinNames 是流水里提到的人（打赏的另一方、调整余额的管理员）：用户 ID → 用户名。
func (s *Service) CoinNames(ctx context.Context, logs []*ent.CoinLog) (map[int]string, error) {
	var ids []int
	for _, l := range logs {
		if l.OtherID != nil {
			ids = append(ids, *l.OtherID)
		}
	}
	names := map[int]string{}
	if len(ids) == 0 {
		return names, nil
	}
	us, err := s.db.User.Query().Where(user.IDIn(ids...)).Select(user.FieldID, user.FieldUsername).All(ctx)
	if err != nil {
		return nil, err
	}
	for _, u := range us {
		names[u.ID] = u.Username
	}
	return names, nil
}

// CoinPosts 是 viewer 看流水时里面提到的楼层（打赏、沉星）：楼层 ID → 楼层（带主题）。删掉的、他看不到的楼层不在里面。
func (s *Service) CoinPosts(ctx context.Context, viewer int, logs []*ent.CoinLog) (map[int]*ent.Post, error) {
	var ids []int
	for _, l := range logs {
		if l.PostID != nil {
			ids = append(ids, *l.PostID)
		}
	}
	out := map[int]*ent.Post{}
	if len(ids) == 0 {
		return out, nil
	}
	hidden, err := s.hiddenFrom(ctx, viewer)
	if err != nil {
		return nil, err
	}
	ps, err := s.db.Post.Query().
		Where(post.IDIn(ids...), post.DeletedAtIsNil(), post.HasThreadWith(append(outside(hidden), thread.DeletedAtIsNil())...)).
		WithThread().
		All(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		out[p.ID] = p
	}
	return out, nil
}

// TippedToday 是 userID 今天已经打赏出去多少。
func (s *Service) TippedToday(ctx context.Context, userID int) (int, error) {
	return tippedOn(ctx, s.db.Tip.Query(), userID, s.Today())
}

func tippedOn(ctx context.Context, q *ent.TipQuery, userID int, day string) (int, error) {
	var got []struct {
		Sum int `json:"sum"`
	}
	if err := q.Where(tip.FromID(userID), tip.Day(day)).Aggregate(ent.Sum(tip.FieldAmount)).Scan(ctx, &got); err != nil {
		return 0, err
	}
	if len(got) == 0 {
		return 0, nil
	}
	return got[0].Sum, nil
}

// validTip 表示 amount 是能选的打赏数额。
func validTip(amount int) bool {
	for _, a := range TipAmounts {
		if a == amount {
			return true
		}
	}
	return false
}

var errTipRace = errors.New("forum: tip race")

// Tip 给一层楼的作者打赏 amount 星砂，返回打赏以后的楼层。不能给自己打赏；楼层或主题删了返回 ErrNotFound；
// 余额不够返回 ErrCoins；今天打赏出去的超过 TipDailyCap 返回 ErrTipCap。被禁言、没验证邮箱的人不能打赏。
// 楼主收到一条通知，同一层楼的打赏合成一条（触发的人是最近打赏的那个）。
func (s *Service) Tip(ctx context.Context, u *ent.User, postID, amount int) (*ent.Post, error) {
	if u == nil {
		return nil, ErrForbidden
	}
	if err := s.CheckWrite(u); err != nil {
		return nil, err
	}
	if !validTip(amount) {
		return nil, FormError{"amount": "err.forbidden"}
	}
	now := s.Now()
	today := s.day(now)
	var p *ent.Post
	err := s.tx(ctx, func(tx *ent.Tx) error {
		cur, t, err := s.postAndThread(ctx, tx, postID, u)
		if err != nil {
			return err
		}
		if cur.DeletedAt != nil || t.DeletedAt != nil {
			return ErrNotFound
		}
		if cur.AuthorID == u.ID {
			return ErrTipSelf
		}
		// 两个人互相打赏时，先锁谁后锁谁要一样，不然会互相卡住。
		if err := s.lockUser(ctx, tx, u.ID, cur.AuthorID); err != nil {
			return err
		}
		// 作者注销了：星砂给不出去（他的余额已经清零，也再不会登录）。
		if gone, err := deletedUsers(ctx, tx, cur.AuthorID); err != nil {
			return err
		} else if gone[cur.AuthorID] {
			return ErrForbidden
		}
		// 打赏人锁住了：同一个人同时发两次打赏，后一个数今天的打赏记录时已经看得到前一个了。
		bal, err := s.changeCoins(ctx, tx, u.ID, -amount, coinlog.ReasonTipOut, coinEntry{postID: postID, otherID: cur.AuthorID}, now)
		if err != nil {
			return err
		}
		used, err := tippedOn(ctx, tx.Tip.Query(), u.ID, today)
		if err != nil {
			return err
		}
		if used+amount > TipDailyCap {
			return ErrTipCap
		}
		if err := tx.Tip.Create().
			SetPostID(postID).SetFromID(u.ID).SetToID(cur.AuthorID).SetAmount(amount).
			SetDay(today).SetCreatedAt(now).
			Exec(ctx); err != nil {
			return err
		}
		if _, err := s.changeCoins(ctx, tx, cur.AuthorID, amount, coinlog.ReasonTipIn, coinEntry{postID: postID, otherID: u.ID}, now); err != nil {
			return err
		}
		p, err = tx.Post.UpdateOneID(postID).AddTipTotal(amount).AddTipCount(1).Save(ctx)
		if err != nil {
			return err
		}
		if err := s.tipNotify(ctx, tx, cur.AuthorID, u.ID, postID, t.Anonymous, now); err != nil {
			return err
		}
		u.Coins = bal
		return nil
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

// tipNotify 告诉楼主有人打赏了。一层楼对一个人只有一条通知：已经有一条没看过的抽楼或沉星通知时留着它
// （那个更要紧，打赏在楼层上看得到）；其他情况换成打赏通知，重新算未读。楼主屏蔽了打赏的人时不发（匿名帖除外）。
func (s *Service) tipNotify(ctx context.Context, tx *ent.Tx, to, from, postID int, anon bool, now time.Time) error {
	if !anon {
		if blocked, err := hasBlocked(ctx, tx, to, from); err != nil || blocked {
			return err
		}
	}
	old, err := tx.Notification.Query().
		Where(notification.UserID(to), notification.PostID(postID)).
		Only(ctx)
	switch {
	case ent.IsNotFound(err):
		err = tx.Notification.Create().
			SetUserID(to).SetActorID(from).SetPostID(postID).SetKind(notification.KindTip).SetCreatedAt(now).
			OnConflictColumns(notification.FieldUserID, notification.FieldPostID).
			Update(func(u *ent.NotificationUpsert) {
				u.UpdateActorID().UpdateKind().UpdateCreatedAt().ClearCommentID().ClearReadAt()
			}).
			Exec(ctx)
	case err != nil:
		return err
	case old.ReadAt == nil && (old.Kind == notification.KindDraw || old.Kind == notification.KindSalvage || old.Kind == notification.KindFeatured):
		return nil
	default:
		err = tx.Notification.UpdateOne(old).
			SetActorID(from).SetKind(notification.KindTip).SetCreatedAt(now).
			ClearCommentID().ClearReadAt().
			Exec(ctx)
	}
	if err != nil {
		return err
	}
	s.emit(tx, Event{Kind: EventNotify, ActorID: from, Users: []int{to}})
	return nil
}

// Tipper 是给一层楼打赏过的一个人和他一共打赏了多少。
type Tipper struct {
	User   *ent.User
	Amount int
}

// PostTippers 是 postIDs 这些楼层各自的打赏人，打赏多的在前，每层最多 limit 个。
func (s *Service) PostTippers(ctx context.Context, postIDs []int, limit int) (map[int][]Tipper, error) {
	out := map[int][]Tipper{}
	if len(postIDs) == 0 {
		return out, nil
	}
	var rows []struct {
		PostID int `json:"post_id"`
		FromID int `json:"from_id"`
		Sum    int `json:"sum"`
	}
	err := s.db.Tip.Query().Where(tip.PostIDIn(postIDs...)).
		GroupBy(tip.FieldPostID, tip.FieldFromID).
		Aggregate(ent.Sum(tip.FieldAmount)).
		Scan(ctx, &rows)
	if err != nil || len(rows) == 0 {
		return out, err
	}
	ids := make([]int, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.FromID)
	}
	us, err := s.db.User.Query().Where(user.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int]*ent.User, len(us))
	for _, u := range us {
		byID[u.ID] = u
	}
	for _, r := range rows {
		if u := byID[r.FromID]; u != nil {
			out[r.PostID] = append(out[r.PostID], Tipper{User: u, Amount: r.Sum})
		}
	}
	for id, ts := range out {
		sortTippers(ts)
		if len(ts) > limit {
			out[id] = ts[:limit]
		}
	}
	return out, nil
}

// sortTippers 按打赏多少排，一样多的按用户 ID（先注册的在前），每次显示的顺序一样。
func sortTippers(ts []Tipper) {
	slices.SortFunc(ts, func(a, b Tipper) int {
		if a.Amount != b.Amount {
			return cmp.Compare(b.Amount, a.Amount)
		}
		return cmp.Compare(a.User.ID, b.User.ID)
	})
}

// AdjustCoins 管理员给 userID 加或减星砂（amount 可以是负数，扣到 0 为止），写一条流水和管理日志。
// note 是原因，会显示在本人的流水里。
func (s *Service) AdjustCoins(ctx context.Context, actor *ent.User, userID, amount int, note string) (*ent.User, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	note = strings.Join(strings.Fields(note), " ")
	switch {
	case amount == 0 || amount > AdminCoinsMax || amount < -AdminCoinsMax:
		return nil, FormError{"coins": "err.coins_amount"}
	case utf8.RuneCountInString(note) > coinNoteMax:
		return nil, FormError{"coins_note": "err.coins_note"}
	}
	now := s.Now()
	var out *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, userID); err != nil { // 扣到 0 为止，要按最新的余额算
			return err
		}
		cur, err := tx.User.Get(ctx, userID)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		delta := max(amount, -cur.Coins)
		if delta != 0 {
			if _, err := s.changeCoins(ctx, tx, userID, delta, coinlog.ReasonAdmin, coinEntry{otherID: actor.ID, note: note}, now); err != nil {
				return err
			}
		}
		out, err = tx.User.Get(ctx, userID)
		if err != nil {
			return err
		}
		detail := strconv.Itoa(cur.Coins) + " → " + strconv.Itoa(out.Coins)
		if note != "" {
			detail += "：" + note
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionUserCoins, targetUser: userID, subject: cur.Username, detail: detail})
	})
	return out, err
}

// settingCoinBackfill 记着给老用户补发升级奖励做过了（值是做的时间），见 BackfillCoins。
const settingCoinBackfill = "coin_backfill"

// BackfillCoins 在升级到有星砂的版本后第一次启动时，按现在的等级把升级奖励补发上（Lv2 起每级 N×10），
// 做完记一个设置项，以后不再做。已经发过的级不重复发。返回补了多少人。
func (s *Service) BackfillCoins(ctx context.Context) (int, error) {
	done, err := s.setting(ctx, settingCoinBackfill)
	if err != nil || done != "" {
		return 0, err
	}
	us, err := s.db.User.Query().
		Where(user.ExpGTE(LevelMin(2))).
		Select(user.FieldID, user.FieldExp, user.FieldCoinLevel).
		All(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	now := s.Now()
	err = s.tx(ctx, func(tx *ent.Tx) error {
		for _, u := range us {
			if u.CoinLevel >= LevelOf(u.Exp).N {
				continue
			}
			got, err := s.levelCoins(ctx, tx, u.ID, u.Exp, now)
			if err != nil {
				return err
			}
			if got > 0 {
				n++
			}
		}
		at, _ := json.Marshal(now.Format(time.RFC3339)) // 设置的值都是 JSON
		return s.putSetting(ctx, tx, settingCoinBackfill, string(at))
	})
	s.forgetSetting(settingCoinBackfill)
	return n, err
}
