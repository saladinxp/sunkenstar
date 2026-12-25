package views

import (
	"context"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// PushNote 是推送里显示的字，和点了去哪。
type PushNote struct{ Title, Body, URL, Tag string }

// notifWho 是通知里"谁"的那几个字。版主放行、移走楼层不说是哪个版主；捞沉、悬赏到期、收藏的提醒不是谁做的。
func notifWho(ctx context.Context, n *ent.Notification) string {
	switch n.Kind {
	case notification.KindApproved:
		return i18n.T(ctx, "review.notif_who")
	case notification.KindMoved:
		return i18n.T(ctx, "mod.bar")
	case notification.KindSalvage:
		return i18n.T(ctx, "sunk.today")
	case notification.KindBountyBack:
		return i18n.T(ctx, "help.bounty")
	case notification.KindRemind:
		return i18n.T(ctx, "remind.who")
	}
	return who(ctx, n.Edges.Post.Edges.Thread, n.Edges.Actor).Name
}

// PushText 写一条推送。只有一件事时：谁做了什么，下面是哪个帖子、说了什么（和通知页上的一样，剧透盖住）；
// 好几件时写几条，下面列最近的几件。私信只说是谁发来的，不带内容：手机锁着也会显示。
func PushText(ctx context.Context, n *forum.PushNews, site string) PushNote {
	if n.Total == 1 && len(n.Items) == 1 {
		x := n.Items[0]
		t := x.Edges.Post.Edges.Thread
		body := t.Title
		if e := strings.TrimSpace(notifExcerpt(ctx, x)); e != "" && x.Kind != notification.KindFollowThread {
			body += "\n" + e
		}
		return PushNote{Title: notifWho(ctx, x) + " " + i18n.T(ctx, notifKindKey(x)), Body: body, URL: notifURL(x), Tag: "t" + strconv.Itoa(t.ID)}
	}
	if n.Total == 1 && len(n.Chats) == 1 {
		u := n.Chats[0]
		return PushNote{Title: i18n.T(ctx, "mail.note.dm", who(ctx, nil, u).Name), Body: site, URL: dmURL(u.Username), Tag: "dm" + strconv.Itoa(u.ID)}
	}
	if n.Total == 1 && len(n.Apps) == 1 {
		x := n.Apps[0]
		return PushNote{Title: x.Edges.App.Name, Body: x.Text, URL: "/notifications", Tag: "app" + strconv.Itoa(x.AppID)}
	}
	var lines []string
	for _, u := range n.Chats {
		lines = append(lines, i18n.T(ctx, "mail.note.dm", who(ctx, nil, u).Name))
	}
	for _, x := range n.Items {
		lines = append(lines, i18n.T(ctx, "mail.note.line", notifWho(ctx, x), i18n.T(ctx, notifKindKey(x)), x.Edges.Post.Edges.Thread.Title))
	}
	for _, x := range n.Apps {
		lines = append(lines, i18n.T(ctx, "notif.app_line", x.Edges.App.Name, x.Text))
	}
	to := "/notifications"
	if len(n.Items)+len(n.Apps) == 0 {
		to = "/messages"
	}
	return PushNote{Title: i18n.T(ctx, "push.many", site, n.Total), Body: strings.Join(lines[:min(len(lines), 3)], "\n"), URL: to, Tag: "all"}
}
