package forum_test

import (
	"slices"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// TestAutoIcon：没选图标的版块按地址、名字配一个，地址优先，认不出来的是星星。
func TestAutoIcon(t *testing.T) {
	for _, tc := range []struct{ slug, name, want string }{
		{"announce", "公告", "megaphone"},
		{"meta", "站务", "pencil"},
		{"chat", "闲聊灌水", "chat"},
		{"melon", "吃瓜", "melon"},
		{"treehole", "树洞", "tree"},
		{"games", "游戏", "gamepad"},
		{"screen", "影视", "screen"},
		{"music", "音乐", "music"},
		{"tech", "科技数码", "monitor"},
		{"ask", "求助问答", "help"},
		{"share", "资源分享", "folder"},
		{"pc-games", "单机", "gamepad"},  // 地址中间有横线的一段一段认
		{"b1", "摄影作品", "camera"},       // 地址认不出来看名字
		{"games", "音乐", "gamepad"},     // 两边不一样时听地址的
		{"category", "随便", "star"},     // 只认整段：category 里有 cat，不是猫
		{"carpet", "Cartoons", "star"}, // 同上
		{"x", "", "star"},
	} {
		if got := forum.AutoIcon(tc.slug, tc.name); got != tc.want {
			t.Errorf("AutoIcon(%q, %q) = %q，应该是 %q", tc.slug, tc.name, got, tc.want)
		}
	}
	if got := forum.BoardIcon(&ent.Board{Slug: "games", Icon: "moon"}); got != "moon" {
		t.Errorf("站长选过的图标没用上：%q", got)
	}
	if n := len(slices.Compact(slices.Sorted(slices.Values(forum.BoardIcons)))); n != len(forum.BoardIcons) {
		t.Error("BoardIcons 里有重复的")
	}
}
