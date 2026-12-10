package views

import (
	"context"
	"strconv"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

func helpURL(threadID int) string { return "/t/" + strconv.Itoa(threadID) + "/help" }

// HelpURL 是帖子页上求助卡的位置（给 web 包重定向用）。
func HelpURL(threadID int) string { return threadURL(threadID) + "#help" }

func helpClass(h *forum.HelpView) string {
	switch h.State {
	case forum.HelpSolved:
		return "help-solved"
	case forum.HelpClosed:
		return "help-closed"
	}
	return "help-open"
}

func helpTitle(ctx context.Context, h *forum.HelpView) string {
	switch h.State {
	case forum.HelpSolved:
		return i18n.T(ctx, "help.solved")
	case forum.HelpClosed:
		return i18n.T(ctx, "help.closed")
	}
	return i18n.T(ctx, "help.open")
}

// helpNote 是标题下面的一句话：等着解决时告诉看的人能做什么，解决了、结束了时说是谁定的。
func helpNote(ctx context.Context, t *ent.Thread, h *forum.HelpView, v Viewer) string {
	key := ""
	switch {
	case h.IsSolved() && h.Answer == nil:
		key = "help.note_answer_gone"
	case h.IsSolved() && h.ByMod:
		key = "help.note_solved_mod"
	case h.IsSolved() && h.Answer.AuthorID == t.AuthorID:
		key = "help.note_solved_self"
	case h.IsSolved():
		key = "help.note_solved"
	case h.State == forum.HelpClosed && h.ByMod:
		key = "help.note_closed_mod"
	case h.State == forum.HelpClosed:
		key = "help.note_closed"
	case h.Mine:
		key = "help.note_mine"
	case h.CanAccept:
		key = "help.note_mod"
	case h.Bounty > 0:
		key = "help.note_bounty"
	default:
		key = "help.note_open"
	}
	return i18n.T(ctx, key)
}

// helpFoot 是卡片最下面左边的说明：悬赏什么时候退回，楼主为什么不能自己收回。
func helpFoot(ctx context.Context, h *forum.HelpView) string {
	if !h.IsOpen() || h.Bounty == 0 {
		return ""
	}
	day := helpDay(ctx, h.Until)
	if h.Stuck {
		return i18n.T(ctx, "help.stuck", day)
	}
	return i18n.T(ctx, "help.until", day)
}

func helpUntilTitle(h *forum.HelpView) string {
	if h.Until.IsZero() {
		return ""
	}
	return fullTime(h.Until)
}

// helpDay 是悬赏到期的日子，用站点的时区。
func helpDay(ctx context.Context, t time.Time) string {
	if isEN(ctx) {
		return t.Format("Jan 2")
	}
	return t.Format("1月2日")
}

// helpActs 表示卡片下面有按钮。
func helpActs(h *forum.HelpView) bool {
	return h.RaiseMax > 0 || h.CanDrop || h.CanClose || h.CanReopen
}

func helpRaiseKey(h *forum.HelpView) string {
	if h.Bounty > 0 {
		return "help.raise"
	}
	return "help.raise_first"
}

func helpCloseNote(ctx context.Context, h *forum.HelpView) string {
	switch {
	case h.Bounty == 0:
		return i18n.T(ctx, "help.close_confirm")
	case h.Mine:
		return i18n.T(ctx, "help.close_confirm_mine", h.Bounty)
	}
	return i18n.T(ctx, "help.close_confirm_mod", h.Bounty)
}

func helpReopenNote(ctx context.Context, h *forum.HelpView) string {
	switch {
	case h.IsSolved() && h.Bounty > 0:
		return i18n.T(ctx, "help.reopen_paid", h.Bounty)
	case h.IsSolved():
		return i18n.T(ctx, "help.reopen_solved")
	}
	return i18n.T(ctx, "help.reopen_closed")
}

// helpAnswerText 是采纳的那层楼的开头。屏蔽的人写的不显示，和楼层一样要点过去才看得到。
func helpAnswerText(ctx context.Context, t *ent.Thread, a *ent.Post, v Viewer) string {
	if v.hides(t, a.AuthorID) {
		return i18n.T(ctx, "block.post_hidden")
	}
	if s := Excerpt(a.BodyHTML, 140); s != "" {
		return s
	}
	return i18n.T(ctx, "help.answer_media") // 只有图片、视频的楼层
}

// isAnswer 表示这层楼是采纳的答案。
func isAnswer(t *ent.Thread, p *ent.Post) bool {
	return t.Help == forum.HelpSolved && t.AnswerID != nil && *t.AnswerID == p.ID && p.DeletedAt == nil
}

// canAccept 表示这层楼上放"采纳"。采纳楼主自己的、版主采纳自己的，悬赏要退给楼主，所以要看能不能退；
// 答的人注销了而且挂着悬赏时采纳不了，不放（见 forum.AcceptAnswer）。
func (v Viewer) canAccept(t *ent.Thread, p *ent.Post) bool {
	h := v.Help
	if h == nil || !h.CanAccept || p.Floor == 1 || p.DeletedAt != nil || t.DeletedAt != nil {
		return false
	}
	if p.AuthorID == t.AuthorID || p.AuthorID == v.User.ID {
		return h.CanSelf
	}
	return h.Bounty == 0 || !forum.IsDeleted(p.Edges.Author)
}

// acceptNote 是采纳之前的确认：悬赏给谁。
func acceptNote(ctx context.Context, t *ent.Thread, p *ent.Post, v Viewer) string {
	n := v.Help.Bounty
	switch {
	case n == 0:
		return i18n.T(ctx, "help.accept_confirm")
	case p.AuthorID == t.AuthorID && v.Help.Mine:
		return i18n.T(ctx, "help.accept_confirm_mine", n)
	case p.AuthorID == t.AuthorID || p.AuthorID == v.User.ID:
		return i18n.T(ctx, "help.accept_confirm_mod", n)
	}
	return i18n.T(ctx, "help.accept_confirm_pay", n, who(ctx, t, p.Edges.Author).Name)
}

func replySolveKey(h *forum.HelpView) string {
	if h.Mine {
		return "help.reply_solve_mine"
	}
	return "help.reply_solve"
}

func replyRefundKey(h *forum.HelpView) string {
	if h.Mine {
		return "help.reply_refund_mine"
	}
	return "help.reply_refund"
}

// helpForced 表示发帖页现在选的是求助版：不用勾也是求助帖。
func (d NewThreadData) helpForced() bool {
	b := d.chosen()
	return b != nil && b.Help
}

// heldHelpText 是待审核的帖子附带的求助给版主看的一行字：新主题是求助帖（悬赏多少），或者回帖勾了"同时标为已解决"。
func heldHelpText(ctx context.Context, h *ent.HeldPost) string {
	if in := forum.HeldHelp(h); in != nil {
		if in.Bounty > 0 {
			return i18n.T(ctx, "review.help_bounty", in.Bounty)
		}
		return i18n.T(ctx, "review.help")
	}
	if forum.HeldSolve(h) {
		return i18n.T(ctx, "review.solve")
	}
	return ""
}

// BountyShort 是审核通过时星砂不够、悬赏少挂了的说明：scope 是 "notif" 时给作者看，"review" 时给版主看。够的时候是空的。
func BountyShort(ctx context.Context, scope string, want, got int) string {
	switch {
	case want == 0:
		return ""
	case got == 0:
		return i18n.T(ctx, scope+".bounty_none", want)
	}
	return i18n.T(ctx, scope+".bounty_less", got, want)
}
