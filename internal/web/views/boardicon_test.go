package views

import (
	"testing"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// TestIconPaths：能选的每个图标都有画法和三种语言的名字，自动配出来的也都在里面。
func TestIconPaths(t *testing.T) {
	for _, name := range forum.BoardIcons {
		if iconPaths[name] == "" {
			t.Errorf("图标 %s 没有画法", name)
		}
		zh, en := i18n.T(i18n.WithLang(t.Context(), i18n.ZH), "icon."+name), i18n.T(i18n.WithLang(t.Context(), i18n.EN), "icon."+name)
		if zh == "icon."+name || en == zh {
			t.Errorf("图标 %s 没有名字：%q %q", name, zh, en)
		}
	}
	if len(iconPaths) != len(forum.BoardIcons) {
		t.Errorf("画了 %d 个图标，能选的有 %d 个", len(iconPaths), len(forum.BoardIcons))
	}
	if iconPath("以后的版本才有的") != iconPaths["star"] {
		t.Error("不认识的图标应该画星星")
	}
}
