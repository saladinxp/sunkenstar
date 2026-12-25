package forum

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/wager"
	"sunkenstar/internal/ent/wagerbet"
	"sunkenstar/internal/ent/wageroption"
	"sunkenstar/internal/say"
)

// 竞猜帖：发帖时可以附带一个竞猜（和投票二选一）：问题、几个选项、封盘时间。
// 大家用星砂押一个选项（一个人只押一个选项，可以加注，每个竞猜最多押 WagerMaxBet），楼主不能押。
// 封盘以后楼主或版主开奖，押中的人按押的多少分掉整个彩池（彩池分成：押中的人押得越少，赔率越高）；
// 没人押中时全部退回。楼主或版主也可以作废，押的星砂全退回。押过的人不能开奖、不能作废，免得自己给自己判。
// 封盘以后 WagerVoidAfter 还没开奖的，每小时的后台任务自动作废退回。
//
// 星砂能买的站（开了"星砂充值"插件，见 topup.go）停用：不能发新的，开着的不能再押，押过的照常开奖、作废。

const (
	MinWagerOptions = 2
	MaxWagerOptions = 10
	maxWagerOption  = 60  // 每个选项最多几个字
	maxWagerQ       = 120 // 问题最多几个字
	WagerMaxBet     = 500 // 一个人在一个竞猜里最多押这么多

	WagerMinLead   = 10 * time.Minute    // 封盘时间至少在发帖以后这么久
	WagerMaxLead   = 90 * 24 * time.Hour // 最多这么久
	WagerVoidAfter = 14 * 24 * time.Hour // 封盘以后这么久还没开奖就自动作废
	wagerTimeForm  = "2006-01-02T15:04"  // 发帖页 datetime-local 的格式（站点时区）
)

var (
	ErrWagerClosed = errors.New("forum: wager closed")        // 封盘了（或者主题锁了），不能再押
	ErrWagerOpen   = errors.New("forum: wager still open")    // 还没封盘，不能开奖
	ErrWagerDone   = errors.New("forum: wager already ended") // 已经开过奖或者作废了
	ErrWagerOwner  = errors.New("forum: cannot bet on own wager")
	ErrWagerSide   = errors.New("forum: already bet on another option")
	ErrWagerBettor = errors.New("forum: bettors cannot settle")
	ErrWagerOff    = errors.New("forum: wagers are off while stardust is for sale")
)

// WagerInput 是发帖时填的竞猜。
type WagerInput struct {
	Question string
	Options  []string // 发帖页的文本框一行一个，用 PollLines 拆开
	Closes   string   // 封盘时间，发帖页 datetime-local 的值（站点时区）
	closesAt time.Time
}

// WagerCloseDefault 是发帖页封盘时间的默认值：明天这个时候（整点）。
func (s *Service) WagerCloseDefault() string {
	return s.WagerTimeValue(s.Now().Add(24 * time.Hour).Truncate(time.Hour))
}

// WagerTimeValue 是时间 t 写进发帖页封盘时间输入框的样子（站点时区，精确到分钟）。
func (s *Service) WagerTimeValue(t time.Time) string { return t.In(s.loc()).Format(wagerTimeForm) }

// check 整理并检查竞猜，错误写进 fe（字段名以 wager_ 开头）。
func (in *WagerInput) check(fe FormError, now time.Time, loc *time.Location) {
	in.Question = strings.Join(strings.Fields(in.Question), " ")
	if utf8.RuneCountInString(in.Question) > maxWagerQ {
		fe["wager_question"] = "err.poll_question_length"
	}
	opts := make([]string, 0, len(in.Options))
	for _, o := range in.Options {
		if o = strings.Join(strings.Fields(o), " "); o != "" {
			opts = append(opts, o)
		}
	}
	in.Options = opts
	switch {
	case len(opts) < MinWagerOptions || len(opts) > MaxWagerOptions:
		fe["wager_options"] = "err.wager_options"
	case slices.ContainsFunc(opts, func(o string) bool { return utf8.RuneCountInString(o) > maxWagerOption }):
		fe["wager_options"] = "err.wager_option_length"
	default:
		seen := make(map[string]bool, len(opts))
		for _, o := range opts {
			k := strings.ToLower(o)
			if seen[k] {
				fe["wager_options"] = "err.poll_duplicate"
				break
			}
			seen[k] = true
		}
	}
	t, err := time.ParseInLocation(wagerTimeForm, strings.TrimSpace(in.Closes), loc)
	switch {
	case err != nil:
		fe["wager_closes"] = "err.wager_closes"
	case t.Before(now.Add(WagerMinLead)) || t.After(now.Add(WagerMaxLead)):
		fe["wager_closes"] = "err.wager_closes_range"
	default:
		in.closesAt = t
	}
}

// createWager 在发帖的事务里写竞猜和选项。
func (s *Service) createWager(ctx context.Context, tx *ent.Tx, threadID int, in *WagerInput, now time.Time) error {
	w, err := tx.Wager.Create().
		SetThreadID(threadID).SetQuestion(in.Question).SetClosesAt(in.closesAt).SetCreatedAt(now).
		Save(ctx)
	if err != nil {
		return err
	}
	bulk := make([]*ent.WagerOptionCreate, len(in.Options))
	for i, o := range in.Options {
		bulk[i] = tx.WagerOption.Create().SetWagerID(w.ID).SetPosition(i).SetText(o)
	}
	return tx.WagerOption.CreateBulk(bulk...).Exec(ctx)
}

// WagerView 是帖子页显示一个竞猜要用的东西。
type WagerView struct {
	Wager   *ent.Wager
	Options []*ent.WagerOption // 按发帖时的顺序
	Winner  *ent.WagerOption   // 开过奖时押中的选项
	Mine    *ent.WagerBet      // 看的人押的注，没押时为空
	Stopped bool               // 本来还在收注，因为星砂能买停了（见 WagersOff）
	Taking  bool               // 还在收注：没开奖、没作废、没到封盘时间、主题没锁也没删
	Owner   bool               // 看的人是楼主或版主
	CanBet  bool               // 看的人现在能押（登录了、能发言、不是楼主、还在收注、还能再押）
	MaxBet  int                // 看的人这次最多还能押多少（每个竞猜的上限减去押过的，再看余额）
	// 楼主或版主能做的：提前封盘（还在封盘时间以前）、开奖（过了封盘时间）、作废（还没开奖）。押过的人不能开奖和作废。
	CanClose, CanSettle, CanVoid bool
	// 封盘时间和自动作废的时间，换成了站点时区（页面上直接显示"12月25日 20:00"）。
	Closes, VoidAt time.Time
}

// Settled 表示开过奖；Void 表示作废了。
func (v *WagerView) Settled() bool { return v.Wager.Status == wager.StatusSettled }
func (v *WagerView) Void() bool    { return v.Wager.Status == wager.StatusVoid }

// Odds 是押这个选项现在的赔率（押 1 拿回多少）：彩池除以押在这个选项上的。没人押时返回 0。
func (v *WagerView) Odds(o *ent.WagerOption) float64 {
	if o.Pool == 0 {
		return 0
	}
	return float64(v.Wager.Pool) / float64(o.Pool)
}

// wagerTaking 表示还在收注。
func (s *Service) wagerTaking(w *ent.Wager, t *ent.Thread) bool {
	return w.Status == wager.StatusOpen && s.Now().Before(w.ClosesAt) && !t.Locked && t.DeletedAt == nil
}

// Wager 取主题 t 的竞猜给 viewer 看（viewer 可以是 nil，没登录）。不是竞猜帖时返回 nil, nil。
func (s *Service) Wager(ctx context.Context, t *ent.Thread, viewer *ent.User) (*WagerView, error) {
	if t == nil || !t.IsWager {
		return nil, nil
	}
	w, err := s.db.Wager.Query().Where(wager.ThreadID(t.ID)).
		WithOptions(func(q *ent.WagerOptionQuery) { q.Order(ent.Asc(wageroption.FieldPosition)) }).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := &WagerView{
		Wager: w, Options: w.Edges.Options, Taking: s.wagerTaking(w, t),
		Closes: w.ClosesAt.In(s.loc()), VoidAt: w.ClosesAt.Add(WagerVoidAfter).In(s.loc()),
	}
	if v.Taking {
		if v.Stopped, err = s.WagersOff(ctx); err != nil {
			return nil, err
		}
		v.Taking = !v.Stopped
	}
	if w.WinnerID != nil {
		for _, o := range v.Options {
			if o.ID == *w.WinnerID {
				v.Winner = o
			}
		}
	}
	if viewer == nil {
		return v, nil
	}
	v.Mine, err = s.db.WagerBet.Query().Where(wagerbet.WagerID(w.ID), wagerbet.UserID(viewer.ID)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, err
	}
	mine := 0
	if v.Mine != nil {
		mine = v.Mine.Amount
	}
	v.MaxBet = max(min(WagerMaxBet-mine, viewer.Coins), 0)
	v.CanBet = v.Taking && viewer.ID != t.AuthorID && s.CheckWrite(viewer) == nil && v.MaxBet > 0
	v.Owner = viewer.ID == t.AuthorID || CanModerateThread(viewer, t)
	open := w.Status == wager.StatusOpen && v.Owner
	before := s.Now().Before(w.ClosesAt)
	v.CanClose = open && before && t.DeletedAt == nil && v.Mine == nil
	v.CanSettle = open && !before && v.Mine == nil
	v.CanVoid = open && v.Mine == nil
	return v, nil
}

// lockWager 在事务里锁住主题 threadID 的竞猜，再连着主题和选项读出来。同一个竞猜的下注、开奖、作废不会交错。
func (s *Service) lockWager(ctx context.Context, tx *ent.Tx, threadID int) (*ent.Wager, error) {
	id, err := tx.Wager.Query().Where(wager.ThreadID(threadID)).OnlyID(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := s.lockRows(ctx, tx, wager.Table, forNoKeyUpdate, id); err != nil {
		return nil, err
	}
	return tx.Wager.Query().Where(wager.ThreadID(threadID)).WithThread().
		WithOptions(func(q *ent.WagerOptionQuery) { q.Order(ent.Asc(wageroption.FieldPosition)) }).
		Only(ctx)
}

// lockWagerFor 和 lockWager 一样，viewer 看不到这个版块时当作没有这个主题（见 access.go）。
func (s *Service) lockWagerFor(ctx context.Context, tx *ent.Tx, threadID int, viewer *ent.User) (*ent.Wager, error) {
	w, err := s.lockWager(ctx, tx, threadID)
	if err != nil {
		return nil, err
	}
	if err := s.seeThread(ctx, tx.Client(), viewer, w.Edges.Thread); err != nil {
		return nil, err
	}
	return w, nil
}

// opPost 是主题的 1 楼（竞猜的流水和通知挂在它上面）。
func opPost(ctx context.Context, tx *ent.Tx, threadID int) (int, error) {
	return tx.Post.Query().Where(post.ThreadID(threadID), post.Floor(1)).OnlyID(ctx)
}

func wagerOption(w *ent.Wager, id int) *ent.WagerOption {
	for _, o := range w.Edges.Options {
		if o.ID == id {
			return o
		}
	}
	return nil
}

// Bet 让 u 在主题 threadID 的竞猜里押 optionID 选项 amount 星砂；押过的话只能加注同一个选项。
// 返回押完以后的这一注（amount 是一共押了多少）。
func (s *Service) Bet(ctx context.Context, u *ent.User, threadID, optionID, amount int) (*ent.WagerBet, error) {
	if u == nil {
		return nil, ErrForbidden
	}
	if err := s.CheckWrite(u); err != nil {
		return nil, err
	}
	if amount < 1 || amount > WagerMaxBet {
		return nil, FormError{"wager": "err.wager_amount"}
	}
	if off, err := s.WagersOff(ctx); err != nil {
		return nil, err
	} else if off {
		return nil, ErrWagerOff
	}
	var out *ent.WagerBet
	err := s.txTurn(ctx, wager.Table, threadID, func(tx *ent.Tx) error {
		w, err := s.lockWagerFor(ctx, tx, threadID, u)
		if err != nil {
			return err
		}
		t := w.Edges.Thread
		if t.DeletedAt != nil {
			return ErrNotFound
		}
		if t.AuthorID == u.ID {
			return ErrWagerOwner
		}
		if !s.wagerTaking(w, t) {
			return ErrWagerClosed
		}
		o := wagerOption(w, optionID)
		if o == nil {
			return FormError{"wager": "err.wager_pick"}
		}
		old, err := tx.WagerBet.Query().Where(wagerbet.WagerID(w.ID), wagerbet.UserID(u.ID)).Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		if old != nil && old.OptionID != o.ID {
			return ErrWagerSide
		}
		if old != nil && old.Amount+amount > WagerMaxBet {
			return FormError{"wager": "err.wager_amount"}
		}
		op, err := opPost(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		now := s.Now()
		bal, err := s.changeCoins(ctx, tx, u.ID, -amount, coinlog.ReasonBet, coinEntry{postID: op, note: o.Text}, now)
		if err != nil {
			return err
		}
		newcomer := 0
		if old == nil {
			newcomer = 1
			out, err = tx.WagerBet.Create().
				SetWagerID(w.ID).SetOptionID(o.ID).SetUserID(u.ID).SetAmount(amount).
				SetCreatedAt(now).SetUpdatedAt(now).
				Save(ctx)
		} else {
			out, err = tx.WagerBet.UpdateOne(old).AddAmount(amount).SetUpdatedAt(now).Save(ctx)
		}
		if err != nil {
			return err
		}
		if err := tx.WagerOption.UpdateOne(o).AddPool(amount).AddBettors(newcomer).Exec(ctx); err != nil {
			return err
		}
		if err := tx.Wager.UpdateOne(w).AddPool(amount).AddBettors(newcomer).Exec(ctx); err != nil {
			return err
		}
		u.Coins = bal
		return nil
	})
	return out, err
}

// wagerJudge 检查 actor 能不能封盘、开奖或作废：能管这个竞猜（见 wagerOwner），而且自己没押过。
func wagerJudge(ctx context.Context, tx *ent.Tx, actor *ent.User, w *ent.Wager) (asMod bool, err error) {
	if asMod, err = wagerOwner(actor, w.Edges.Thread); err != nil {
		return false, err
	}
	bet, err := tx.WagerBet.Query().Where(wagerbet.WagerID(w.ID), wagerbet.UserID(actor.ID)).Exist(ctx)
	if err != nil {
		return false, err
	}
	if bet {
		return false, ErrWagerBettor
	}
	return asMod, nil
}

// wagerOwner 检查 actor 能不能管这个竞猜（楼主或管得了这个版块的版主；主题删了只有版主），返回是不是以版主身份管别人的。
func wagerOwner(actor *ent.User, t *ent.Thread) (asMod bool, err error) {
	mod := CanModerateThread(actor, t)
	if t.DeletedAt != nil && !mod {
		return false, ErrNotFound
	}
	if actor.ID != t.AuthorID && !mod {
		return false, ErrForbidden
	}
	return actor.ID != t.AuthorID, nil
}

// CloseWager 提前封盘：楼主或版主（押过的不行），在封盘时间以前。封盘时间改成现在，之后就能开奖了。
func (s *Service) CloseWager(ctx context.Context, actor *ent.User, threadID int) error {
	if actor == nil {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		w, err := s.lockWagerFor(ctx, tx, threadID, actor)
		if err != nil {
			return err
		}
		t := w.Edges.Thread
		asMod, err := wagerJudge(ctx, tx, actor, w)
		if err != nil {
			return err
		}
		now := s.Now()
		if w.Status != wager.StatusOpen || !now.Before(w.ClosesAt) {
			return nil // 已经封盘了
		}
		if err := tx.Wager.UpdateOne(w).SetClosesAt(now).Exec(ctx); err != nil {
			return err
		}
		if asMod {
			return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionWagerClose, thread: t, targetUser: t.AuthorID})
		}
		return nil
	})
}

// SettleWager 开奖：楼主或版主在封盘以后选出押中的选项。押中的人按押的多少分掉整个彩池（除不尽的零头不发），
// 没人押中时全部退回。每个押过的人收到一条通知。押过的人不能开奖。
func (s *Service) SettleWager(ctx context.Context, actor *ent.User, threadID, optionID int) error {
	if actor == nil {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		w, err := s.lockWagerFor(ctx, tx, threadID, actor)
		if err != nil {
			return err
		}
		t := w.Edges.Thread
		asMod, err := wagerJudge(ctx, tx, actor, w)
		if err != nil {
			return err
		}
		if w.Status != wager.StatusOpen {
			return ErrWagerDone
		}
		if s.Now().Before(w.ClosesAt) {
			return ErrWagerOpen
		}
		win := wagerOption(w, optionID)
		if win == nil {
			return FormError{"wager_win": "err.wager_pick"}
		}
		if err := s.endWager(ctx, tx, w, actor.ID, win); err != nil {
			return err
		}
		if asMod {
			return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionWagerSettle, thread: t, targetUser: t.AuthorID, detail: win.Text})
		}
		return nil
	})
}

// VoidWager 作废：楼主或版主，还没开奖时。押的星砂全部退回，每个押过的人收到一条通知。押过的人不能作废。
func (s *Service) VoidWager(ctx context.Context, actor *ent.User, threadID int) error {
	if actor == nil {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		w, err := s.lockWagerFor(ctx, tx, threadID, actor)
		if err != nil {
			return err
		}
		t := w.Edges.Thread
		asMod, err := wagerJudge(ctx, tx, actor, w)
		if err != nil {
			return err
		}
		if w.Status != wager.StatusOpen {
			return ErrWagerDone
		}
		if err := s.endWager(ctx, tx, w, actor.ID, nil); err != nil {
			return err
		}
		if asMod {
			return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionWagerVoid, thread: t, targetUser: t.AuthorID})
		}
		return nil
	})
}

// VoidStaleWagers 把封盘以后 WagerVoidAfter 还没开奖的竞猜作废退回（每小时的后台任务调用），返回作废了几个。
// 主题删了的也算：没人管的竞猜，押的星砂总要还给大家。
func (s *Service) VoidStaleWagers(ctx context.Context) (int, error) {
	ids, err := s.db.Wager.Query().
		Where(wager.StatusEQ(wager.StatusOpen), wager.ClosesAtLT(s.Now().Add(-WagerVoidAfter))).
		Select(wager.FieldThreadID).Ints(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error // 一场出错不耽误别的
	for _, id := range ids {
		voided := false
		err := s.tx(ctx, func(tx *ent.Tx) error {
			w, err := s.lockWager(ctx, tx, id)
			if err != nil {
				return err
			}
			if w.Status != wager.StatusOpen { // 刚好有人开了奖
				return nil
			}
			voided = true
			return s.endWager(ctx, tx, w, 0, nil)
		})
		switch {
		case ctx.Err() != nil:
			return n, ctx.Err()
		case err != nil:
			errs = append(errs, say.Errorf("主题 %d：%w", id, err))
		case voided:
			n++
		}
	}
	return n, errors.Join(errs...)
}

// openBets 是主题 t 里还没开奖的竞猜有谁押了，没有竞猜、结束了的返回空。t 要先锁住。
func openBets(ctx context.Context, tx *ent.Tx, t *ent.Thread) ([]int, error) {
	if !t.IsWager {
		return nil, nil
	}
	return tx.WagerBet.Query().
		Where(wagerbet.HasWagerWith(wager.ThreadID(t.ID), wager.StatusEQ(wager.StatusOpen))).
		Select(wagerbet.FieldUserID).Ints(ctx)
}

// voidDeleted 在删掉主题 t 的事务里把它没开奖的竞猜作废，押的退回去。以后恢复了主题，竞猜还是作废的（和悬赏一样）。
func (s *Service) voidDeleted(ctx context.Context, tx *ent.Tx, actor *ent.User, t *ent.Thread) error {
	if !t.IsWager {
		return nil
	}
	w, err := s.lockWager(ctx, tx, t.ID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil || w.Status != wager.StatusOpen {
		return err
	}
	// 后面还要扣楼主的经验，和押过的人一起按先后锁住（见 locks.go）。
	ids, err := openBets(ctx, tx, t)
	if err != nil {
		return err
	}
	if err := s.lockUser(ctx, tx, append(ids, t.AuthorID)...); err != nil {
		return err
	}
	return s.endWager(ctx, tx, w, actor.ID, nil)
}

// endWager 在事务里结束竞猜：win 不为空是开奖，为空是作废。by 是开奖或作废的人，0 是自动作废。
// 给每个押过的人发星砂（押中的分彩池；作废或者没人押中时退回押的），记在每一注的 payout 上，发通知。
// 押过的人后来注销了：不发也不通知（他的余额已经清零，也再不会登录），他那份留在彩池里。
func (s *Service) endWager(ctx context.Context, tx *ent.Tx, w *ent.Wager, by int, win *ent.WagerOption) error {
	t := w.Edges.Thread
	op, err := opPost(ctx, tx, t.ID)
	if err != nil {
		return err
	}
	// 按用户 ID 的先后发：两个竞猜同时开奖、押的人又一样时，锁住他们的先后要一样（见 locks.go）。
	bets, err := tx.WagerBet.Query().Where(wagerbet.WagerID(w.ID)).
		Order(ent.Asc(wagerbet.FieldUserID)).All(ctx)
	if err != nil {
		return err
	}
	ids := make([]int, len(bets))
	for i, b := range bets {
		ids[i] = b.UserID
	}
	if err := s.lockUser(ctx, tx, ids...); err != nil {
		return err
	}
	gone, err := deletedUsers(ctx, tx, ids...)
	if err != nil {
		return err
	}
	now := s.Now()
	refund := win == nil || win.Pool == 0
	users := make([]int, 0, len(bets))
	actor := by
	if actor == 0 {
		actor = t.AuthorID // 自动作废：通知上显示成楼主
	}
	for _, b := range bets {
		if gone[b.UserID] {
			continue
		}
		var pay int
		var reason coinlog.Reason
		var kind notification.Kind
		switch {
		case refund:
			pay, reason, kind = b.Amount, coinlog.ReasonBetRefund, notification.KindWagerRefund
		case b.OptionID == win.ID:
			// 先乘后除，用 int64 免得溢出（彩池最多是人数 × 500）。
			pay, reason, kind = int(int64(b.Amount)*int64(w.Pool)/int64(win.Pool)), coinlog.ReasonBetWin, notification.KindWagerWin
		default:
			kind = notification.KindWagerLose
		}
		if pay > 0 {
			note := ""
			if win != nil {
				note = win.Text
			}
			if _, err := s.changeCoins(ctx, tx, b.UserID, pay, reason, coinEntry{postID: op, note: note}, now); err != nil {
				return err
			}
			if err := tx.WagerBet.UpdateOne(b).SetPayout(pay).Exec(ctx); err != nil {
				return err
			}
		}
		err := tx.Notification.Create().
			SetUserID(b.UserID).SetActorID(actor).SetPostID(op).SetKind(kind).SetCreatedAt(now).
			OnConflictColumns(notification.FieldUserID, notification.FieldPostID).
			Update(func(u *ent.NotificationUpsert) {
				u.UpdateActorID().UpdateKind().UpdateCreatedAt().ClearCommentID().ClearReadAt()
			}).
			Exec(ctx)
		if err != nil {
			return err
		}
		users = append(users, b.UserID)
	}
	upd := tx.Wager.UpdateOne(w).SetSettledAt(now)
	if by > 0 {
		upd.SetSettledBy(by)
	}
	if win != nil {
		upd.SetStatus(wager.StatusSettled).SetWinnerID(win.ID)
	} else {
		upd.SetStatus(wager.StatusVoid)
	}
	if err := upd.Exec(ctx); err != nil {
		return err
	}
	if len(users) > 0 {
		s.emit(tx, Event{Kind: EventNotify, ActorID: actor, Users: users})
	}
	return nil
}
