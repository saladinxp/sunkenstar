package forum

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/poll"
	"sunkenstar/internal/ent/polloption"
	"sunkenstar/internal/ent/pollvote"
)

// 投票帖：发帖时可以附带一个投票（问题可以不写，用主题标题）。
// 单选或者最多选几项；可以限时（到点自动结束），楼主和版主也能提前结束。
// 投了以后能改投（换掉原来的选择）。默认投了才能看结果，免得前面的票带偏后面的人；楼主、版主和结束以后谁都能看。
// 主题锁定或删除以后不能再投。投票不加经验。

const (
	MinPollOptions  = 2
	MaxPollOptions  = 20
	maxPollOption   = 80  // 每个选项最多几个字
	maxPollQuestion = 120 // 问题最多几个字
)

// PollDays 是发帖页"多久结束"的选项（天），0 表示不限时。
var PollDays = []int{0, 1, 3, 7, 14, 30}

// ErrPollClosed 表示投票已经结束（到点了、被提前结束，或者主题锁了）。
var ErrPollClosed = errors.New("forum: poll closed")

// PollInput 是发帖时填的投票。
type PollInput struct {
	Question    string
	Options     []string // 发帖页的文本框一行一个，用 PollLines 拆开
	MaxChoices  int      // 1 是单选
	Days        int      // PollDays 里的一个
	ShowResults bool     // 不投也能看结果
}

// PollLines 把"一行一个选项"的文本拆成选项：去掉首尾空白、合并中间的空白，空行不算。
func PollLines(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// check 整理并检查投票，错误写进 fe（字段名以 poll_ 开头）。
func (in *PollInput) check(fe FormError) {
	in.Question = strings.Join(strings.Fields(in.Question), " ")
	if utf8.RuneCountInString(in.Question) > maxPollQuestion {
		fe["poll_question"] = "err.poll_question_length"
	}
	opts := make([]string, 0, len(in.Options))
	for _, o := range in.Options {
		if o = strings.Join(strings.Fields(o), " "); o != "" {
			opts = append(opts, o)
		}
	}
	in.Options = opts
	switch {
	case len(opts) < MinPollOptions || len(opts) > MaxPollOptions:
		fe["poll_options"] = "err.poll_options"
	case slices.ContainsFunc(opts, func(o string) bool { return utf8.RuneCountInString(o) > maxPollOption }):
		fe["poll_options"] = "err.poll_option_length"
	default:
		seen := make(map[string]bool, len(opts))
		for _, o := range opts {
			k := strings.ToLower(o)
			if seen[k] {
				fe["poll_options"] = "err.poll_duplicate"
				break
			}
			seen[k] = true
		}
	}
	if in.MaxChoices < 1 || (len(opts) >= MinPollOptions && in.MaxChoices > len(opts)) {
		fe["poll_max"] = "err.poll_max"
	}
	if !slices.Contains(PollDays, in.Days) {
		fe["poll_days"] = "err.poll_days"
	}
}

// createPoll 在发帖的事务里写投票和选项。
func (s *Service) createPoll(ctx context.Context, tx *ent.Tx, threadID int, in *PollInput, now time.Time) error {
	c := tx.Poll.Create().
		SetThreadID(threadID).SetQuestion(in.Question).
		SetMaxChoices(in.MaxChoices).SetHideResults(!in.ShowResults).
		SetCreatedAt(now)
	if in.Days > 0 {
		c.SetClosesAt(now.Add(time.Duration(in.Days) * 24 * time.Hour))
	}
	p, err := c.Save(ctx)
	if err != nil {
		return err
	}
	bulk := make([]*ent.PollOptionCreate, len(in.Options))
	for i, o := range in.Options {
		bulk[i] = tx.PollOption.Create().SetPollID(p.ID).SetPosition(i).SetText(o)
	}
	return tx.PollOption.CreateBulk(bulk...).Exec(ctx)
}

// PollView 是帖子页显示一个投票要用的东西。
type PollView struct {
	Poll     *ent.Poll
	Options  []*ent.PollOption // 按发帖时的顺序
	Mine     map[int]bool      // 看的人选了哪些（选项编号）
	Votes    int               // 总票数（多选时比参与人数多）
	Top      int               // 最高的票数，结果里标出领先的选项
	Open     bool              // 还能投
	Voted    bool              // 看的人投过
	Results  bool              // 给看的人显示结果
	CanVote  bool              // 看的人现在能投（登录了、没被禁言、投票没结束）
	CanClose bool              // 看的人能提前结束（楼主或版主，投票还没结束）
}

// Single 表示单选。
func (v *PollView) Single() bool { return v.Poll.MaxChoices <= 1 }

// pollOpen 表示投票还能投：没被提前结束、没到点、主题没锁也没删。
func (s *Service) pollOpen(p *ent.Poll, t *ent.Thread) bool {
	if p.ClosedAt != nil || t.Locked || t.DeletedAt != nil {
		return false
	}
	return p.ClosesAt == nil || s.Now().Before(*p.ClosesAt)
}

// Poll 取主题 t 的投票给 viewer 看（viewer 可以是 nil，没登录）。不是投票帖时返回 nil, nil。
func (s *Service) Poll(ctx context.Context, t *ent.Thread, viewer *ent.User) (*PollView, error) {
	if t == nil || !t.IsPoll {
		return nil, nil
	}
	p, err := s.db.Poll.Query().Where(poll.ThreadID(t.ID)).
		WithOptions(func(q *ent.PollOptionQuery) { q.Order(ent.Asc(polloption.FieldPosition)) }).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := &PollView{Poll: p, Options: p.Edges.Options, Mine: map[int]bool{}, Open: s.pollOpen(p, t)}
	for _, o := range v.Options {
		v.Votes += o.Votes
		v.Top = max(v.Top, o.Votes)
	}
	if viewer != nil {
		ids, err := s.db.PollVote.Query().Where(pollvote.PollID(p.ID), pollvote.UserID(viewer.ID)).
			Select(pollvote.FieldOptionID).Ints(ctx)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			v.Mine[id] = true
		}
		v.Voted = len(ids) > 0
		owner := viewer.ID == t.AuthorID || CanModerateThread(viewer, t)
		v.CanVote = v.Open && s.CheckWrite(viewer) == nil
		v.CanClose = v.Open && owner
		v.Results = owner
	}
	v.Results = v.Results || !p.HideResults || v.Voted || !v.Open
	return v, nil
}

// Vote 让 u 在主题 threadID 的投票里选 optionIDs；投过的话换掉原来的选择（改投）。
func (s *Service) Vote(ctx context.Context, u *ent.User, threadID int, optionIDs []int) error {
	if err := s.CheckWrite(u); err != nil {
		return err
	}
	slices.Sort(optionIDs)
	optionIDs = slices.Compact(optionIDs)
	if len(optionIDs) == 0 {
		return FormError{"poll": "err.poll_pick"}
	}
	return s.txTurn(ctx, poll.Table, threadID, func(tx *ent.Tx) error {
		// 先锁住这个投票：同一个人同时投两次也不会多算。
		id, err := tx.Poll.Query().Where(poll.ThreadID(threadID)).OnlyID(ctx)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := s.lockRows(ctx, tx, poll.Table, forNoKeyUpdate, id); err != nil {
			return err
		}
		p, err := tx.Poll.Query().Where(poll.ThreadID(threadID)).WithThread().WithOptions().Only(ctx)
		if err != nil {
			return err
		}
		if err := s.seeThread(ctx, tx.Client(), u, p.Edges.Thread); err != nil {
			return err
		}
		if p.Edges.Thread.DeletedAt != nil {
			return ErrNotFound
		}
		if !s.pollOpen(p, p.Edges.Thread) {
			return ErrPollClosed
		}
		if len(optionIDs) > p.MaxChoices {
			return FormError{"poll": "err.poll_pick"}
		}
		valid := make(map[int]bool, len(p.Edges.Options))
		for _, o := range p.Edges.Options {
			valid[o.ID] = true
		}
		for _, id := range optionIDs {
			if !valid[id] {
				return FormError{"poll": "err.poll_pick"}
			}
		}

		old, err := tx.PollVote.Query().Where(pollvote.PollID(p.ID), pollvote.UserID(u.ID)).
			Select(pollvote.FieldOptionID).Ints(ctx)
		if err != nil {
			return err
		}
		slices.Sort(old)
		if slices.Equal(old, optionIDs) {
			return nil // 和原来一样
		}
		if len(old) > 0 {
			if _, err := tx.PollVote.Delete().Where(pollvote.PollID(p.ID), pollvote.UserID(u.ID)).Exec(ctx); err != nil {
				return err
			}
			if err := tx.PollOption.Update().Where(polloption.IDIn(old...)).AddVotes(-1).Exec(ctx); err != nil {
				return err
			}
		}
		now := s.Now()
		bulk := make([]*ent.PollVoteCreate, len(optionIDs))
		for i, id := range optionIDs {
			bulk[i] = tx.PollVote.Create().SetPollID(p.ID).SetOptionID(id).SetUserID(u.ID).SetCreatedAt(now)
		}
		if err := tx.PollVote.CreateBulk(bulk...).Exec(ctx); err != nil {
			return err
		}
		if err := tx.PollOption.Update().Where(polloption.IDIn(optionIDs...)).AddVotes(1).Exec(ctx); err != nil {
			return err
		}
		if len(old) == 0 {
			return tx.Poll.UpdateOneID(p.ID).AddVoters(1).Exec(ctx)
		}
		return nil
	})
}

// ClosePoll 提前结束主题 threadID 的投票：楼主或版主。版主结束别人的投票时记一条管理日志。
func (s *Service) ClosePoll(ctx context.Context, actor *ent.User, threadID int) error {
	if actor == nil {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		t, err := s.threadTx(ctx, tx, threadID, actor)
		if err != nil {
			return err
		}
		p, err := tx.Poll.Query().Where(poll.ThreadID(threadID)).Only(ctx)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		mod := CanModerateThread(actor, t)
		if t.DeletedAt != nil && !mod {
			return ErrNotFound
		}
		if actor.ID != t.AuthorID && !mod {
			return ErrForbidden
		}
		if !s.pollOpen(p, t) {
			return nil // 已经结束了
		}
		if err := tx.Poll.UpdateOneID(p.ID).SetClosedAt(s.Now()).Exec(ctx); err != nil {
			return err
		}
		if actor.ID != t.AuthorID {
			return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionPollClose, thread: t, targetUser: t.AuthorID})
		}
		return nil
	})
}
