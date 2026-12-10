package views

import (
	"context"
	"html"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/markdown"
)

func postBodyID(p *ent.Post) string { return "pb" + itoa(p.ID) }

// seesHidden 表示看的人看得到这层楼里回复可见的内容。没有填 SeesHidden 时当作看不到。
func (v Viewer) seesHidden(t *ent.Thread, p *ent.Post) bool {
	return v.SeesHidden || !forum.ReplyOnlyOn(t) || (v.User != nil && v.User.ID == p.AuthorID)
}

// lockKey 是锁着的卡片上那句话的文案键：怎么才能看到，或者为什么看不到了。
func (v Viewer) lockKey(t *ent.Thread) string {
	switch {
	case v.Waiting:
		return "hide.wait"
	case v.canReply(t):
		return "hide.lock"
	case t.Locked:
		return "hide.lock_closed"
	case v.loginToReply(t):
		return "hide.lock_guest"
	}
	return "hide.lock_no"
}

// loginToReply 表示游客登录以后就能回这个主题。只有版主能回的版块，叫他登录也没用。
func (v Viewer) loginToReply(t *ent.Thread) bool {
	return v.User == nil && !t.Locked && (v.Denied == nil || !v.Denied.Staff)
}

// replyOnlyHTML 给看得到的人用：每段回复可见的内容圈起来，标上"回复可见"，写的人好知道别人不一定看得到。
// 版块没开这个功能时原样返回，就是普通的一段。
func replyOnlyHTML(ctx context.Context, t *ent.Thread, h string) string {
	if !forum.ReplyOnlyOn(t) {
		return h
	}
	return markReplyOnly(ctx, h)
}

// markReplyOnly 是还没发出去的正文（预览、待审核）里回复可见的样子。
func markReplyOnly(ctx context.Context, h string) string {
	return strings.ReplaceAll(h, markdown.ReplyOnlyOpen,
		`<section class="reply-only ro-open"><header><span class="ro-tag">`+html.EscapeString(i18n.T(ctx, "hide.label"))+`</span>`)
}

// anyHide 表示有能用"回复可见"的版块。
func (d NewThreadData) anyHide() bool {
	for _, b := range d.Boards {
		if b.ReplyToView {
			return true
		}
	}
	return false
}

func (d NewThreadData) hideSelected() bool {
	b := d.chosen()
	return b != nil && b.ReplyToView
}

// canHide 表示回复框、编辑框旁边放"回复可见"按钮：楼主在能用的版块里。
func canHide(t *ent.Thread, userID int) bool { return forum.CanWriteReplyOnly(t, userID) }
