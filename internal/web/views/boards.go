package views

import (
	"context"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// BoardGone 是刚删掉了一个版块：挪了多少个主题，挪到了哪里（空的直接删时是 nil）。
type BoardGone struct {
	On    bool
	To    *ent.Board
	Moved int
}

// BoardDeleteData 是删一个版块以前的确认页。
type BoardDeleteData struct {
	Board  *ent.Board
	Boards []*ent.Board    // 能挪去的版块；一个都没有时，这是最后一个版块
	Move   forum.BoardMove // 挪到 Move.To 会怎么样。空的版块 To 是 nil
	Err    string
}

// threads 是所有版块一共多少个主题。
func (d BoardsData) threads() (n int) {
	for _, b := range d.Boards {
		n += b.ThreadCount
	}
	return n
}

// boardTag 是版块名字后面的一个小标签：匿名、谁能看……
type boardTag struct{ Text, Class, Title string }

func boardTagsOf(ctx context.Context, b *ent.Board) (out []boardTag) {
	add := func(text, class string) { out = append(out, boardTag{Text: text, Class: class}) }
	switch b.ViewAccess {
	case board.ViewAccessStaff, board.ViewAccessGuests:
		add(lockTitle(ctx, b), "um-admin")
	case board.ViewAccessVip:
		add(lockTitle(ctx, b), "um-warn")
	case board.ViewAccessMembers:
		add(lockTitle(ctx, b), "")
	}
	if b.Anonymous {
		add(i18n.T(ctx, "anon.tag"), "")
	}
	if b.Help {
		add(i18n.T(ctx, "help.board"), "")
	}
	if b.ReplyToView {
		add(i18n.T(ctx, "hide.label"), "")
	}
	if b.Trade {
		add(i18n.T(ctx, "trade.tag"), "")
	}
	if b.ViewAccess != board.ViewAccessStaff {
		if b.ThreadAccess != board.ThreadAccessAll {
			add(i18n.T(ctx, "access.tag_thread"), "")
		}
		if b.ReplyAccess != board.ReplyAccessAll {
			add(i18n.T(ctx, "access.tag_reply"), "")
		}
	}
	if mode, w := forum.BoardHours(b); mode == forum.HoursOwn {
		out = append(out, boardTag{Text: i18n.T(ctx, "hours.tag_own"), Title: hoursText(ctx, w)})
	}
	return out
}

func boardDeleteURL(id int) string { return boardEditURL(id) + "/delete" }

// pickNote 是挑版块时名字下面的一行：有特别的地方就说特别的地方，没有就写有多少个主题。
func pickNote(ctx context.Context, b *ent.Board) string {
	if ts := boardTagsOf(ctx, b); len(ts) > 0 {
		return ts[0].Text
	}
	return i18n.T(ctx, "bdel.threads", b.ThreadCount)
}

// intro 是确认页标题下面那句。
func (d BoardDeleteData) intro(ctx context.Context) string {
	s := d.Move.Stock
	switch {
	case len(d.Boards) == 0:
		return i18n.T(ctx, "err.board_last")
	case s.Empty():
		return i18n.T(ctx, "bdel.empty")
	case s.Threads == 0:
		return i18n.T(ctx, "bdel.intro_rest")
	}
	return i18n.T(ctx, "bdel.intro", s.Threads, s.Replies)
}

func (d BoardDeleteData) button(ctx context.Context) string {
	if s := d.Move.Stock; s.Empty() {
		return i18n.T(ctx, "remove.btn")
	} else if s.Threads == 0 {
		return i18n.T(ctx, "bdel.go_rest")
	}
	return i18n.T(ctx, "bdel.go", d.Move.Stock.Threads)
}

// who 是谁看得到版块 b 里的帖子。
func whoSees(ctx context.Context, b *ent.Board) string {
	if b.ViewAccess == board.ViewAccessVip {
		return i18n.T(ctx, "bdel.see_vip", VIPName(ctx))
	}
	return i18n.T(ctx, "bdel.see_"+string(b.ViewAccess))
}

// modNames 是几个版主的名字，最多写三个。
func modNames(ctx context.Context, us []*ent.User) string {
	s := ""
	for i, u := range us[:min(len(us), 3)] {
		if i > 0 {
			s += i18n.T(ctx, "bdel.and")
		}
		s += u.Username
	}
	if len(us) > 3 {
		s = i18n.T(ctx, "bdel.mods_more", s, len(us))
	}
	return s
}
