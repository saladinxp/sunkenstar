package views

import (
	"context"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 版务卡最上面的前科和内部备注，见 forum/modnotes.go。

// pastNum 是前科上面的一个数字。
type pastNum struct {
	N         int
	Key, Unit string
	Bad       bool // 有过就标红
}

func pastNums(p *forum.Past) []pastNum {
	return []pastNum{
		{p.Mutes, "past.mutes", "past.times", true},
		{p.Bans, "past.bans", "past.times", true},
		{p.Removed, "past.removed", "past.items", false},
		{p.Rejected, "past.rejected", "past.items", false},
	}
}

// class 是数字的颜色：有过处罚的红，没有的淡。
func (n pastNum) class() string {
	switch {
	case n.N == 0:
		return "nil"
	case n.Bad:
		return "bad"
	}
	return ""
}

// punishedText 是"以前禁言过 2 次、封禁过 1 次"，没有过的是空的。
func punishedText(ctx context.Context, mutes, bans int) string {
	switch {
	case mutes > 0 && bans > 0:
		return i18n.T(ctx, "past.both", mutes, bans)
	case mutes > 0:
		return i18n.T(ctx, "past.muted", mutes)
	case bans > 0:
		return i18n.T(ctx, "past.banned", bans)
	}
	return ""
}

// pastWhy 是一条记录后面跟着的理由：没过审核的、删楼中楼的写的是原文的开头。
func pastWhy(ctx context.Context, l *ent.ModLog) string {
	if l.Action == modlog.ActionReviewReject {
		return excerptRunes(l.Detail, 40)
	}
	return excerptRunes(logRow{l}.why(ctx), 60)
}

func excerptRunes(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

// pastColor 是图标的颜色：处罚红，删帖蓝，别的黄。
func pastColor(a modlog.Action) string {
	switch a {
	case modlog.ActionUserMute, modlog.ActionUserBan:
		return "red"
	case modlog.ActionReviewReject, modlog.ActionUserSame:
		return "gold"
	case modlog.ActionUserUnban:
		return "green"
	}
	return "blue"
}

// pastIcon 是图标的线条，用管理日志的那一套。
func pastIcon(a modlog.Action) string {
	switch a {
	case modlog.ActionThreadDelete, modlog.ActionPostDelete, modlog.ActionCommentDelete:
		return logIcons["bin"]
	case modlog.ActionReviewReject:
		return "M6 3.500h8l4 4V20.500H6zM9.500 11.500l5 5M14.500 11.500l-5 5"
	}
	_, icon := logLook(a)
	return logIcons[icon]
}

func logsOfURL(u *ent.User) string { return "/admin/log?of=" + strconv.Itoa(u.ID) }
