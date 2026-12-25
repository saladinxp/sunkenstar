package views

import (
	"context"
	"fmt"

	"sunkenstar/internal/i18n"
)

// bookmarkURL 是收藏、取消收藏一个主题的地址（POST，on=1 收藏，on=0 取消）。
func bookmarkURL(threadID int) string { return fmt.Sprintf("/t/%d/bookmark", threadID) }

// bookmarkNext 是按钮按下去以后想要的状态：没收藏时是收藏，收藏了是取消。
func bookmarkNext(on bool) string {
	if on {
		return "0"
	}
	return "1"
}

func boolAttr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func bookmarkLabel(ctx context.Context, on bool) string {
	if on {
		return i18n.T(ctx, "bookmark.on")
	}
	return i18n.T(ctx, "bookmark.add")
}

func bookmarkTitle(ctx context.Context, m SavedMark) string {
	switch {
	case m.On && !m.Remind.IsZero():
		return i18n.T(ctx, "bookmark.remove_both")
	case m.On:
		return i18n.T(ctx, "bookmark.remove")
	}
	return i18n.T(ctx, "bookmark.add_title")
}

// bookmarksTab 表示个人主页正在看"收藏"标签（只有本人能看）。
func (d UserData) bookmarksTab() bool { return d.Tab == "bookmarks" }

// bookmarkInHero 表示收藏按钮放在标题下面那行：第一页的收藏按钮在 1 楼底部，
// 后面几页没有 1 楼（或者 1 楼被删了、没有底部那一栏），就放在这里。
func (d ThreadData) bookmarkInHero() bool {
	op := d.op()
	return op == nil || op.DeletedAt != nil
}
