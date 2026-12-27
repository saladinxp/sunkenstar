package views

import (
	"context"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// NotifyData 是后台的"发通知"。
type NotifyData struct {
	In     forum.SiteNoteInput
	Errors map[string]string // 哪一项填得不对
	Notice string            // 发完、收回以后说一句
	Count  int               // 会发给几个人
	Stats  forum.NoteStats
	Face   *ent.User // 预览里垫在下面那条是谁的
	Notes  []*ent.SiteNote
	Actors map[int]*ent.User // 谁发的
	Page   int
	More   bool
	Now    time.Time
}

// nums 是页头下面的数字，一次没发过时没有"平均看过"。
func (d NotifyData) nums() []bigNum {
	out := []bigNum{{Key: "note.sent_n", N: d.Stats.Notes}}
	if d.Stats.Total > 0 {
		out = append(out, bigNum{Key: "note.seen_n", N: (d.Stats.Seen*100 + d.Stats.Total/2) / d.Stats.Total, Of: "%"})
	}
	return out
}

// who 是"所有人 · 阿猫发的"，指定几个人时写名字。
func (d NotifyData) who(ctx context.Context, n *ent.SiteNote) string {
	to := i18n.T(ctx, "note.to."+n.Audience)
	if n.Audience == "some" {
		names := strings.Split(n.Names, "\n")
		if len(names) > 6 {
			to += " · " + joinNames(ctx, names[:6]) + "…"
		} else {
			to = joinNames(ctx, names)
		}
	}
	if u := d.Actors[n.ActorID]; u != nil {
		to += " · " + i18n.T(ctx, "note.by", u.Username)
	}
	if n.DoneAt == nil && n.RecalledAt == nil {
		to += " · " + i18n.T(ctx, "note.sending")
	}
	return to
}

func (d NotifyData) pageURL(n int) string {
	if n < 1 || n > d.Page && !d.More {
		return ""
	}
	return "/admin/notify?page=" + itoa(n) + "#sent"
}
