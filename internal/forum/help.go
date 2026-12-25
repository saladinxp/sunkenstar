package forum

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/say"
)

// 求助帖：发帖时勾上"求助"（或者在求助版里发），帖子标成"求助"；楼主或版主采纳一层回复，就标成"已解决"。
// "求助"标签页平时只列还没解决的，版主照着它一个个处理；切到"已解决"看答案。
//
// 楼主可以挂悬赏（1 到 BountyMax 星砂）。挂的时候就从余额里扣下，托管在主题上，所以答的人不用担心到时候给不出来：
//
//   - 采纳别人的回复：悬赏发给他；
//   - 楼主自己解决了、版主自己来答的：退给楼主；
//   - 结束求助、主题被删、挂了 BountyDays 天还没采纳：退给楼主；
//   - 楼主已经注销：没有人可以退，这笔星砂就没了。
//
// 有别人回过帖以后，楼主不能自己把悬赏拿回去（免得看完答案就撤），只能采纳、找版主，或者等到期。
// 解决了的可以重新打开（采纳错了、后来又不行了），已经发出去的悬赏不收回，想再挂一次就再加。
//
// 每一步都先锁住主题（见 locks.go）：两个人同时点采纳，只有先到的算数，悬赏只发一次。

// 主题的 help 有这几种，0 不是求助帖。
const (
	HelpOpen   = 1 // 等着解决
	HelpSolved = 2 // 采纳了一层回复
	HelpClosed = 3 // 没有采纳就结束了
)

// helpName 是导出的文件里用的名字。
func helpName(help int) string {
	switch help {
	case HelpOpen:
		return "open"
	case HelpSolved:
		return "solved"
	case HelpClosed:
		return "closed"
	}
	return ""
}

const (
	BountyMax  = 500 // 一个主题最多挂多少
	BountyDays = 30  // 最后一次加悬赏以后多少天还没采纳就退回
	bountyLife = BountyDays * 24 * time.Hour
)

var (
	ErrHelpDone   = errors.New("forum: not an open help thread")                      // 不是等着解决的求助帖（已经解决、结束了）
	ErrBountyHeld = errors.New("forum: cannot take the bounty back after replies")    // 有别人回过帖，楼主不能自己把悬赏拿回去
	ErrAnswerGone = errors.New("forum: the author of the answer deleted the account") // 答的人注销了，悬赏给不出去
	ErrAnswerKept = errors.New("forum: an accepted answer cannot be deleted")         // 被采纳的回复，作者自己不能删
	ErrHelpBoard  = errors.New("forum: every thread in this board is a help thread")  // 求助版里的主题只有版主能改成普通帖子
)

// HelpInput 是发帖时填的求助。Bounty 是挂多少星砂，0 是不挂。
type HelpInput struct {
	Bounty int `json:"bounty,omitempty"`
}

// check 检查悬赏。coins 是发帖人的余额，审核通过时传 -1，不看余额（到时候有多少挂多少，见 putBounty）。
func (in *HelpInput) check(fe FormError, coins int) {
	switch {
	case in.Bounty < 0 || in.Bounty > BountyMax:
		fe["bounty"] = "err.bounty"
	case coins >= 0 && in.Bounty > coins:
		fe["bounty"] = "err.bounty_poor"
	}
}

// helpIs 是还没解决（HelpOpen）或者解决了（HelpSolved）的求助帖。写成固定的条件而不是参数，
// 数据库才知道能用只收这些主题的那个索引。
func helpIs(state int) predicate.Thread {
	return func(s *entsql.Selector) {
		s.Where(entsql.P(func(b *entsql.Builder) { b.Ident(s.C(thread.FieldHelp)).WriteString(" = " + strconv.Itoa(state)) }))
	}
}

// HelpBoards 是有求助帖的版块（等着解决的或者解决了的）。一个版块问一次有没有，各用各的部分索引，
// 不会把所有求助帖翻一遍。网页那边还存一份用（见 web.helpTab），不用每打开一次列表页都来问。
func (s *Service) HelpBoards(ctx context.Context) ([]int, error) {
	return s.db.Board.Query().Where(func(b *entsql.Selector) {
		has := func(state int) *entsql.Predicate {
			t := entsql.Table(thread.Table).As("t")
			return entsql.Exists(entsql.Select(t.C(thread.FieldID)).From(t).Where(entsql.And(
				entsql.ColumnsEQ(t.C(thread.FieldBoardID), b.C(board.FieldID)),
				entsql.P(func(p *entsql.Builder) { p.Ident(t.C(thread.FieldHelp)).WriteString(" = " + strconv.Itoa(state)) }),
				entsql.IsNull(t.C(thread.FieldDeletedAt)),
			)))
		}
		b.Where(entsql.Or(has(HelpOpen), has(HelpSolved)))
	}).IDs(ctx)
}

// SeesHelp 表示 viewer 看得到的版块里有没有求助帖，boardID 不是 0 时只看这个版块。with 来自 HelpBoards。
func (s *Service) SeesHelp(ctx context.Context, with []int, boardID, viewer int) (bool, error) {
	if len(with) == 0 || boardID != 0 && !slices.Contains(with, boardID) {
		return false, nil
	}
	hidden, err := s.hiddenFrom(ctx, viewer)
	if err != nil {
		return false, err
	}
	if boardID != 0 {
		return !slices.Contains(hidden, boardID), nil
	}
	return slices.ContainsFunc(with, func(id int) bool { return !slices.Contains(hidden, id) }), nil
}

// HelpView 是帖子页显示一个求助帖要用的东西。
type HelpView struct {
	State  int       // HelpOpen、HelpSolved、HelpClosed
	Bounty int       // 挂着的，或者已经发出去的
	Until  time.Time // 悬赏什么时候到期退回（站点时区），没挂时是零值

	Answer *ent.Post // 采纳的那层楼（带作者）；没有采纳、被删了时是 nil
	ByMod  bool      // 是版主替楼主采纳、结束的

	// 看的人能做什么。
	CanAccept bool // 采纳别人的回复
	CanSelf   bool // 自己回一层，同时标为已解决
	CanClose  bool // 结束求助
	CanReopen bool // 重新打开
	CanDrop   bool // 改回普通帖子
	Stuck     bool // 楼主想结束，但是有人回过帖，悬赏拿不回来了
	RaiseMax  int  // 还能再加多少悬赏，0 是不能加
	Mine      bool // 看的人是楼主
}

// IsOpen、IsSolved 给模板用。
func (v *HelpView) IsOpen() bool   { return v != nil && v.State == HelpOpen }
func (v *HelpView) IsSolved() bool { return v != nil && v.State == HelpSolved }

// Help 取主题 t 的求助情况给 viewer 看（没登录是 nil）。不是求助帖时返回 nil, nil。
func (s *Service) Help(ctx context.Context, t *ent.Thread, viewer *ent.User) (*HelpView, error) {
	if t == nil || t.Help == 0 {
		return nil, nil
	}
	v := &HelpView{State: t.Help, Bounty: t.Bounty, ByMod: t.HelpBy != nil && *t.HelpBy != t.AuthorID}
	if t.BountyUntil != nil {
		v.Until = t.BountyUntil.In(s.loc())
	}
	if t.AnswerID != nil {
		p, err := s.db.Post.Query().Where(post.ID(*t.AnswerID), post.DeletedAtIsNil()).WithAuthor().Only(ctx)
		if err != nil && !ent.IsNotFound(err) {
			return nil, err
		}
		v.Answer = p
	}
	if viewer == nil || t.DeletedAt != nil {
		return v, nil
	}
	v.Mine = viewer.ID == t.AuthorID
	mod := CanModerateThread(viewer, t)
	if !v.Mine && !mod {
		return v, nil
	}
	v.CanDrop = t.Help != HelpSolved && t.Bounty == 0 && (mod || !t.Locked && (t.Edges.Board == nil || !t.Edges.Board.Help))
	if t.Help != HelpOpen {
		v.CanReopen = mod || !t.Locked
		return v, nil
	}
	v.CanAccept = true
	free, err := canRefund(ctx, s.db, t, viewer)
	if err != nil {
		return nil, err
	}
	v.CanClose, v.CanSelf, v.Stuck = free, free, !free
	if v.Mine && s.CheckWrite(viewer) == nil && !t.Locked {
		v.RaiseMax = max(min(BountyMax-t.Bounty, viewer.Coins), 0)
	}
	return v, nil
}

// canRefund 表示 actor（楼主或版主）现在能不能把悬赏退给楼主：没挂的随便；挂了的，版主可以；
// 楼主自己（他是版主也一样）要没有别人回过帖才行。
func canRefund(ctx context.Context, c *ent.Client, t *ent.Thread, actor *ent.User) (bool, error) {
	if t.Bounty == 0 || actor.ID != t.AuthorID {
		return true, nil
	}
	others, err := othersReplied(ctx, c, t)
	return !others, err
}

// othersReplied 表示主题里有楼主以外的人回过帖，而且还没删。
func othersReplied(ctx context.Context, c *ent.Client, t *ent.Thread) (bool, error) {
	return c.Post.Query().
		Where(post.ThreadID(t.ID), post.FloorGT(1), post.DeletedAtIsNil(), post.AuthorIDNEQ(t.AuthorID)).
		Exist(ctx)
}

// helpTx 锁住主题再读出来，actor 要是楼主或者管得了这个版块的版主。asMod 表示他是以版主的身份在管别人的主题。
func (s *Service) helpTx(ctx context.Context, tx *ent.Tx, actor *ent.User, threadID int) (t *ent.Thread, asMod bool, err error) {
	if t, err = s.threadTx(ctx, tx, threadID, actor); err != nil {
		return nil, false, err
	}
	asMod, err = helpOwner(actor, t)
	return t, asMod, err
}

func helpOwner(actor *ent.User, t *ent.Thread) (asMod bool, err error) {
	if t.DeletedAt != nil {
		return false, ErrNotFound
	}
	if actor.ID == t.AuthorID {
		return false, nil
	}
	if !CanModerateThread(actor, t) {
		return false, ErrForbidden
	}
	return true, nil
}

// AcceptAnswer 采纳楼层 postID，求助标为已解决，挂着的悬赏发出去。楼主和版主能做。返回这层楼和主题。
func (s *Service) AcceptAnswer(ctx context.Context, actor *ent.User, postID int) (*ent.Post, *ent.Thread, error) {
	if actor == nil {
		return nil, nil, ErrForbidden
	}
	var p *ent.Post
	var t *ent.Thread
	err := s.tx(ctx, func(tx *ent.Tx) error {
		var err error
		if p, t, err = s.postAndThread(ctx, tx, postID, actor); err != nil {
			return err
		}
		t, err = s.accept(ctx, tx, actor, t, p, s.Now())
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return p, t, nil
}

// canSolve 表示 u 现在能不能回一层并且就采纳它（见 ReplySolve）。t 要先锁住。
func canSolve(ctx context.Context, tx *ent.Tx, u *ent.User, t *ent.Thread) (bool, error) {
	if t.Help != HelpOpen {
		return false, nil
	}
	if _, err := helpOwner(u, t); err != nil {
		return false, nil
	}
	return canRefund(ctx, tx.Client(), t, u)
}

// accept 在事务里采纳楼层 p。t 要先锁住。
func (s *Service) accept(ctx context.Context, tx *ent.Tx, actor *ent.User, t *ent.Thread, p *ent.Post, now time.Time) (*ent.Thread, error) {
	asMod, err := helpOwner(actor, t)
	if err != nil {
		return nil, err
	}
	if p.DeletedAt != nil {
		return nil, ErrNotFound
	}
	if p.Floor == 1 {
		return nil, ErrForbidden
	}
	if t.Help != HelpOpen {
		return nil, ErrHelpDone
	}
	bounty := t.Bounty
	if bounty > 0 {
		// 楼主自己解决的、版主自己来答的，悬赏退给楼主；别人答的发给他。
		if p.AuthorID == t.AuthorID || p.AuthorID == actor.ID {
			if ok, err := canRefund(ctx, tx.Client(), t, actor); err != nil {
				return nil, err
			} else if !ok {
				return nil, ErrBountyHeld
			}
			if err := s.refundBounty(ctx, tx, t, now); err != nil {
				return nil, err
			}
			bounty = 0
		} else {
			if err := s.lockUser(ctx, tx, p.AuthorID); err != nil {
				return nil, err
			}
			if gone, err := deletedUsers(ctx, tx, p.AuthorID); err != nil {
				return nil, err
			} else if gone[p.AuthorID] {
				return nil, ErrAnswerGone
			}
			if _, err := s.changeCoins(ctx, tx, p.AuthorID, bounty, coinlog.ReasonBountyIn, coinEntry{postID: p.ID, otherID: t.AuthorID}, now); err != nil {
				return nil, err
			}
		}
	}
	at := t.UpdatedAt // 采纳不算内容更新
	t, err = tx.Thread.UpdateOneID(t.ID).
		SetHelp(HelpSolved).SetAnswerID(p.ID).SetHelpBy(actor.ID).SetHelpAt(now).
		SetBounty(bounty).ClearBountyUntil().
		SetUpdatedAt(at).
		Save(ctx)
	if err != nil {
		return nil, err
	}
	s.tell(tx, HookAccept, Event{ThreadID: t.ID, Floor: p.Floor, ActorID: actor.ID})
	if p.AuthorID != actor.ID && p.AuthorID != t.AuthorID {
		if err := s.helpNotify(ctx, tx, p.AuthorID, actor.ID, p.ID, notification.KindAccepted, now); err != nil {
			return nil, err
		}
	}
	if !asMod {
		return t, nil
	}
	if err := s.helpNotify(ctx, tx, t.AuthorID, actor.ID, p.ID, notification.KindSolved, now); err != nil {
		return nil, err
	}
	return t, s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionHelpAccept, thread: t, floor: p.Floor, targetUser: t.AuthorID})
}

// CloseHelp 不采纳就结束求助：楼主不需要了，或者版主觉得没法解决。悬赏退给楼主。
func (s *Service) CloseHelp(ctx context.Context, actor *ent.User, threadID int) error {
	if actor == nil {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		t, asMod, err := s.helpTx(ctx, tx, actor, threadID)
		if err != nil {
			return err
		}
		if t.Help != HelpOpen {
			return ErrHelpDone
		}
		if ok, err := canRefund(ctx, tx.Client(), t, actor); err != nil {
			return err
		} else if !ok {
			return ErrBountyHeld
		}
		now := s.Now()
		if err := s.refundBounty(ctx, tx, t, now); err != nil {
			return err
		}
		err = tx.Thread.UpdateOneID(t.ID).
			SetHelp(HelpClosed).SetHelpBy(actor.ID).SetHelpAt(now).
			SetBounty(0).ClearBountyUntil().
			SetUpdatedAt(t.UpdatedAt).
			Exec(ctx)
		if err != nil || !asMod {
			return err
		}
		op, err := firstPostID(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		if err := s.helpNotify(ctx, tx, t.AuthorID, actor.ID, op, notification.KindHelpClosed, now); err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionHelpClose, thread: t, targetUser: t.AuthorID})
	})
}

// OpenHelp 把主题标成等着解决的求助帖：普通帖子标成求助，解决了、结束了的重新打开。
// 重新打开时采纳的记录去掉，已经发出去的悬赏不收回。主题锁定后只有版主能做。
func (s *Service) OpenHelp(ctx context.Context, actor *ent.User, threadID int) error {
	if actor == nil {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		t, asMod, err := s.helpTx(ctx, tx, actor, threadID)
		if err != nil {
			return err
		}
		if t.Help == HelpOpen {
			return nil
		}
		if t.Locked && !CanModerateThread(actor, t) {
			return ErrLocked
		}
		err = tx.Thread.UpdateOneID(t.ID).
			SetHelp(HelpOpen).ClearAnswerID().ClearHelpBy().ClearHelpAt().
			SetBounty(0).ClearBountyUntil().
			SetUpdatedAt(t.UpdatedAt).
			Exec(ctx)
		if err != nil || !asMod {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionHelpOpen, thread: t, targetUser: t.AuthorID})
	})
}

// DropHelp 把求助帖改回普通帖子（发错了的）。挂着悬赏的要先结束，已经解决的要先重新打开。
// 求助版里的主题只有版主能改（比如发在里面的公告）。
func (s *Service) DropHelp(ctx context.Context, actor *ent.User, threadID int) error {
	if actor == nil {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		t, asMod, err := s.helpTx(ctx, tx, actor, threadID)
		if err != nil {
			return err
		}
		if t.Help == 0 {
			return nil
		}
		mod := CanModerateThread(actor, t)
		if t.Edges.Board != nil && t.Edges.Board.Help && !mod {
			return ErrHelpBoard
		}
		if t.Locked && !mod {
			return ErrLocked
		}
		if t.Help == HelpSolved || t.Bounty > 0 {
			return ErrHelpDone
		}
		err = tx.Thread.UpdateOneID(t.ID).
			SetHelp(0).ClearHelpBy().ClearHelpAt().
			SetUpdatedAt(t.UpdatedAt).
			Exec(ctx)
		if err != nil || !asMod {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionHelpDrop, thread: t, targetUser: t.AuthorID})
	})
}

// AddBounty 楼主给还没解决的求助帖加悬赏（没挂过的就是挂上），到期的时间从现在重新算。
func (s *Service) AddBounty(ctx context.Context, actor *ent.User, threadID, amount int) error {
	if actor == nil {
		return ErrForbidden
	}
	if err := s.CheckWrite(actor); err != nil {
		return err
	}
	if amount < 1 || amount > BountyMax {
		return FormError{"bounty": "err.bounty"}
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		t, err := s.threadTx(ctx, tx, threadID, actor)
		if err != nil {
			return err
		}
		switch {
		case t.DeletedAt != nil:
			return ErrNotFound
		case t.AuthorID != actor.ID:
			return ErrForbidden
		case t.Help != HelpOpen:
			return ErrHelpDone
		case t.Locked:
			return ErrLocked
		case t.Bounty+amount > BountyMax:
			return FormError{"bounty": "err.bounty"}
		}
		op, err := firstPostID(ctx, tx, t.ID)
		if err != nil {
			return err
		}
		return s.putBounty(ctx, tx, t, op, amount, s.Now())
	})
}

// putBounty 从楼主的余额里扣下 amount，挂到主题上。postID 是 1 楼，流水记着它。t 要先锁住。
func (s *Service) putBounty(ctx context.Context, tx *ent.Tx, t *ent.Thread, postID, amount int, now time.Time) error {
	if _, err := s.changeCoins(ctx, tx, t.AuthorID, -amount, coinlog.ReasonBounty, coinEntry{postID: postID}, now); err != nil {
		return err
	}
	return tx.Thread.UpdateOneID(t.ID).AddBounty(amount).SetBountyUntil(now.Add(bountyLife)).SetUpdatedAt(t.UpdatedAt).Exec(ctx)
}

// newBounty 在发帖的事务里挂上悬赏。审核通过的帖子（late）是过了一阵才发出去的，这时星砂可能已经不够了：有多少挂多少，
// 不因为这个让版主通过不了。返回实际挂上了多少。
func (s *Service) newBounty(ctx context.Context, tx *ent.Tx, t *ent.Thread, postID, amount int, late bool, now time.Time) (int, error) {
	if amount == 0 {
		return 0, nil
	}
	if late {
		if err := s.lockUser(ctx, tx, t.AuthorID); err != nil {
			return 0, err
		}
		coins, err := tx.User.Query().Where(user.ID(t.AuthorID)).Select(user.FieldCoins).Int(ctx)
		if err != nil {
			return 0, err
		}
		if amount = min(amount, coins); amount <= 0 {
			return 0, nil
		}
	}
	err := s.putBounty(ctx, tx, t, postID, amount, now)
	if errors.Is(err, ErrCoins) { // 检查完余额到现在，刚好在别处花掉了
		return 0, FormError{"bounty": "err.bounty_poor"}
	}
	return amount, err
}

// refundBounty 把挂着的悬赏退给楼主。主题上的数由调用的地方清掉。t 要先锁住。
func (s *Service) refundBounty(ctx context.Context, tx *ent.Tx, t *ent.Thread, now time.Time) error {
	if t.Bounty == 0 {
		return nil
	}
	if err := s.lockUser(ctx, tx, t.AuthorID); err != nil {
		return err
	}
	if gone, err := deletedUsers(ctx, tx, t.AuthorID); err != nil || gone[t.AuthorID] {
		return err
	}
	op, err := firstPostID(ctx, tx, t.ID)
	if err != nil {
		return err
	}
	_, err = s.changeCoins(ctx, tx, t.AuthorID, t.Bounty, coinlog.ReasonBountyRefund, coinEntry{postID: op}, now)
	return err
}

// ExpireBounties 把到期还没采纳的悬赏退给楼主（每小时的后台任务调用），返回退了几个。帖子还是等着解决，只是没有悬赏了。
// 每个主题一个事务，一个出错不耽误别的，出的错最后一起返回。
func (s *Service) ExpireBounties(ctx context.Context) (int, error) {
	ids, err := s.db.Thread.Query().
		Where(helpIs(HelpOpen), thread.BountyGT(0), thread.BountyUntilLT(s.Now())).
		IDs(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, id := range ids {
		done := false
		err := s.tx(ctx, func(tx *ent.Tx) error {
			if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, id); err != nil {
				return err
			}
			t, err := tx.Thread.Get(ctx, id)
			if err != nil {
				return err
			}
			now := s.Now()
			if t.Help != HelpOpen || t.Bounty == 0 || t.BountyUntil == nil || !t.BountyUntil.Before(now) {
				return nil // 刚好有人采纳了，或者楼主又加了
			}
			if err := s.refundBounty(ctx, tx, t, now); err != nil {
				return err
			}
			if err := tx.Thread.UpdateOneID(t.ID).SetBounty(0).ClearBountyUntil().SetUpdatedAt(t.UpdatedAt).Exec(ctx); err != nil {
				return err
			}
			done = true
			op, err := firstPostID(ctx, tx, t.ID)
			if err != nil {
				return err
			}
			return s.helpNotify(ctx, tx, t.AuthorID, t.AuthorID, op, notification.KindBountyBack, now)
		})
		switch {
		case ctx.Err() != nil:
			return n, ctx.Err()
		case err != nil:
			errs = append(errs, say.Errorf("主题 %d：%w", id, err))
		case done:
			n++
		}
	}
	return n, errors.Join(errs...)
}

// helpNotify 给 to 发一条求助帖的通知，挂在楼层 postID 上；这层楼原来有通知（比如"回复了你的主题"）时换成这条，重新算未读。
// 注销了的人不发。
func (s *Service) helpNotify(ctx context.Context, tx *ent.Tx, to, actor, postID int, kind notification.Kind, now time.Time) error {
	if postID == 0 { // 主题没有 1 楼（正常不会有），没处挂
		return nil
	}
	if gone, err := deletedUsers(ctx, tx, to); err != nil || gone[to] {
		return err
	}
	s.emit(tx, Event{Kind: EventNotify, ActorID: actor, Users: []int{to}})
	return tx.Notification.Create().
		SetUserID(to).SetActorID(actor).SetPostID(postID).SetKind(kind).SetCreatedAt(now).
		OnConflictColumns(notification.FieldUserID, notification.FieldPostID).
		Update(func(u *ent.NotificationUpsert) {
			u.UpdateActorID().UpdateKind().UpdateCreatedAt().ClearCommentID().ClearReadAt()
		}).
		Exec(ctx)
}
