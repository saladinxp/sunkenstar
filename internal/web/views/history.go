package views

import (
	"context"

	"sunkenstar/internal/diff"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// HistoryData 是一层楼的编辑历史页。
type HistoryData struct {
	Thread   *ent.Thread
	Post     *ent.Post
	Versions []VersionView // 新的在前
	Lost     bool          // 标着"已编辑"却没有旧版本
	Restore  bool          // 看的人能把楼层改回旧版本
	editors  map[int]*ent.User
}

// VersionView 是历史页上的一个版本：和上一版比改了什么。
type VersionView struct {
	forum.Version
	Current bool
	First   bool
	Lines   []diff.Line // 和上一版逐行比较（离改动远的没变的行折叠起来）；第 1 版为空
	Add     int         // 加了几行
	Del     int         // 删了几行
	// 改了标题时：上一版的标题，和两边各自哪几个字变了（差得太多时为空，整行算改动）。
	TitleFrom          string
	TitleOld, TitleNew []diff.Part
}

// TitleChanged 表示这一版改了主题标题。
func (v VersionView) TitleChanged() bool { return !v.First && v.TitleFrom != v.Title }

// NewHistoryData 把编辑历史整理成页面要的样子：新的在前，每一版和上一版比较。
func NewHistoryData(h *forum.History, restore bool) HistoryData {
	d := HistoryData{Thread: h.Thread, Post: h.Post, Lost: h.Lost, Restore: restore, editors: h.Editors}
	n := len(h.Versions)
	d.Versions = make([]VersionView, 0, n)
	for i := n - 1; i >= 0; i-- {
		v := h.Versions[i]
		vv := VersionView{Version: v, Current: i == n-1, First: i == 0, TitleFrom: v.Title}
		if i > 0 {
			prev := h.Versions[i-1]
			lines := diff.Lines(prev.Body, v.Body)
			vv.Add, vv.Del = diff.Stat(lines)
			vv.Lines = diff.Fold(lines, 2)
			if prev.Title != v.Title {
				vv.TitleFrom = prev.Title
				vv.TitleOld, vv.TitleNew = diff.Words(prev.Title, v.Title)
			}
		}
		d.Versions = append(d.Versions, vv)
	}
	return d
}

// editor 是写出这一版的人。作者自己按主题的规矩显示（匿名主题里是代号）；
// 版主改的显示版主的名字——这是版务，不是在主题里说话。
func (d HistoryData) editor(ctx context.Context, v VersionView) Who {
	u := d.editors[v.EditorID]
	if u == nil {
		u = &ent.User{ID: v.EditorID}
	}
	if d.byMod(v) {
		return Who{Name: authorName(u), User: u}
	}
	return who(ctx, d.Thread, u)
}

// byMod 表示这一版是别人（版主）改的。
func (d HistoryData) byMod(v VersionView) bool { return v.EditorID != d.Post.AuthorID }

// histCount 是"几个版本"。
func histCount(ctx context.Context, n int) string {
	if n == 1 {
		return i18n.T(ctx, "hist.count_one")
	}
	return i18n.T(ctx, "hist.count", n)
}

func historyURL(postID int) string { return "/p/" + itoa(postID) + "/history" }

func restoreRevURL(postID, revID int) string {
	return "/p/" + itoa(postID) + "/history/" + itoa(revID) + "/restore"
}

func diffClass(op diff.Op) string {
	switch op {
	case diff.Del:
		return "dl-del"
	case diff.Add:
		return "dl-add"
	}
	return "dl-same"
}

func diffSign(op diff.Op) string {
	switch op {
	case diff.Del:
		return "−"
	case diff.Add:
		return "+"
	}
	return ""
}
