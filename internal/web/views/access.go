package views

import (
	"cmp"
	"context"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 版块权限（谁能看、谁能发主题、谁能回帖，见 forum 包 access.go）在页面上的说明文字。

// needText 是门槛的说法："达到 Lv.3、注册满 7 天"。
func needText(ctx context.Context, level, days int) string {
	var ps []string
	if level > 1 {
		ps = append(ps, i18n.T(ctx, "access.need_level", level))
	}
	if days > 0 {
		ps = append(ps, i18n.T(ctx, "access.need_days", days))
	}
	return strings.Join(ps, i18n.T(ctx, "access.need_and"))
}

// DeniedText 说明为什么不能在这个版块发主题或回帖。登录了的人再说一声自己现在多少级、注册几天了。
//
// 用在版块、帖子自己的页面上；别的地方用 DeniedIn。
func DeniedText(ctx context.Context, d *forum.BoardDenied) string {
	if d.Resting {
		return restText(ctx, d)
	}
	what := "thread"
	if d.Reply {
		what = "reply"
	}
	if d.VIP {
		return i18n.T(ctx, "vip.no_"+what, VIPName(ctx))
	}
	if d.Staff {
		return i18n.T(ctx, "access.no_"+what+"_staff")
	}
	s := i18n.T(ctx, "access.no_"+what+"_need", needText(ctx, d.MinLevel, d.MinDays))
	if d.Level > 0 {
		s += i18n.T(ctx, "access.you_are", d.Level, d.Days)
	}
	return s
}

// DeniedIn 和 DeniedText 一样，前面写上是哪个版块：发帖页上选不了的版块不会选中，光说"这个版块"会以为是选中的那个。
func DeniedIn(ctx context.Context, b *ent.Board, d *forum.BoardDenied) string {
	return i18n.T(ctx, "access.in_board", b.Name, DeniedText(ctx, d))
}

// accessNotes 是版块页头上的权限说明，一条一句；没有限制时是空的。
func accessNotes(ctx context.Context, b *ent.Board) []string {
	var out []string
	switch b.ViewAccess {
	case board.ViewAccessMembers:
		out = append(out, i18n.T(ctx, "access.note_members"))
	case board.ViewAccessVip:
		out = append(out, i18n.T(ctx, "vip.board_note", VIPName(ctx)))
	case board.ViewAccessStaff:
		return append(out, i18n.T(ctx, "access.note_staff")) // 别人都进不来，发帖、回帖不用再说
	case board.ViewAccessGuests:
		out = append(out, i18n.T(ctx, "access.note_guests"))
	}
	// 发主题和回帖是同一个条件时合成一句。
	if string(b.ThreadAccess) == string(b.ReplyAccess) {
		return appendNote(ctx, out, b, "both", string(b.ThreadAccess))
	}
	out = appendNote(ctx, out, b, "thread", string(b.ThreadAccess))
	return appendNote(ctx, out, b, "reply", string(b.ReplyAccess))
}

// appendNote 加上一句"谁才能发主题（回帖）"，所有人都能时不加。
func appendNote(ctx context.Context, out []string, b *ent.Board, what, access string) []string {
	switch access {
	case string(board.ThreadAccessStaff):
		return append(out, i18n.T(ctx, "access.note_"+what+"_staff"))
	case string(board.ThreadAccessTrusted):
		return append(out, i18n.T(ctx, "access.note_"+what+"_need", needText(ctx, b.MinLevel, b.MinDays)))
	}
	return out
}

// lockTitle 是版块名字旁边小锁的说明；谁都能看的版块没有锁，是空的。
func lockTitle(ctx context.Context, b *ent.Board) string {
	switch b.ViewAccess {
	case board.ViewAccessMembers:
		return i18n.T(ctx, "access.members")
	case board.ViewAccessVip:
		return i18n.T(ctx, "vip.board", VIPName(ctx))
	case board.ViewAccessStaff:
		return i18n.T(ctx, "access.staff")
	case board.ViewAccessGuests:
		return i18n.T(ctx, "access.guests")
	}
	return ""
}

// postURL 是列表页上"发新帖"的地址：在版块里就选好这个版块，不能在这里发主题时不选。
func (d ListData) postURL() string {
	if d.Denied != nil && !d.Denied.Resting {
		return newThreadURL(nil)
	}
	if d.Tag != 0 {
		return newThreadURL(d.Board) + "&tag=" + strconv.Itoa(d.Tag)
	}
	return newThreadURL(d.Board)
}

// option 是发帖页版块下拉框里的一项：不能发的后面注明为什么。
func (d NewThreadData) option(ctx context.Context, b *ent.Board) string {
	no := d.Denied[b.ID]
	if no == nil {
		if at, ok := d.Rests[b.ID]; ok {
			return i18n.T(ctx, "hours.option_soon", boardOption(ctx, b), at.Format("15:04"))
		}
		return boardOption(ctx, b)
	}
	if no.Resting {
		return i18n.T(ctx, "hours.option_rest", b.Name, hoursWhen(ctx, no.Now, no.Opens))
	}
	if no.VIP {
		return b.Name + " · " + i18n.T(ctx, "vip.board", VIPName(ctx))
	}
	if no.Staff {
		return i18n.T(ctx, "access.option_staff", b.Name)
	}
	return i18n.T(ctx, "access.option_need", b.Name, needText(ctx, no.MinLevel, no.MinDays))
}

// noBoard 表示一个能选的版块都没有。
func (d NewThreadData) noBoard() bool { return d.chosen() == nil }

// canPick 表示版块能选：能发主题，或者只是现在在休息（先选着写，到点了直接发）。
func (d NewThreadData) canPick(b *ent.Board) bool {
	no := d.Denied[b.ID]
	return no == nil || no.Resting
}

// chosen 是版块下拉框里选中的：指定的那个；没指定、指定的不能选时是第一个能发的，都在休息就是第一个在休息的。
// 一个能选的都没有时为 nil。
func (d NewThreadData) chosen() *ent.Board {
	var open, rest *ent.Board
	for _, b := range d.Boards {
		switch {
		case !d.canPick(b):
		case b.ID == d.BoardID:
			return b
		case d.Denied[b.ID] != nil:
			rest = cmp.Or(rest, b)
		default:
			open = cmp.Or(open, b)
		}
	}
	return cmp.Or(open, rest)
}

// accessKey 是下拉框里一个选项的文案键。
func accessKey(v string) string { return "access.opt_" + v }

// ListURL 是版块页的地址，只看标签 tag（0 是全部）。
func ListURL(b *ent.Board, tag int, sort forum.Sort, page int) string {
	return listURLTag(boardURL(b.Slug), tag, sort, page)
}
