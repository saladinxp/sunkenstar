package views

import (
	"strings"

	"sunkenstar/internal/theme"
)

// onHome 表示这一页是首页（第几页、怎么排序都算）。
func (p Page) onHome() bool {
	path, _, _ := strings.Cut(p.Path, "?")
	return path == "/"
}

// palettes 是外观菜单里能选的配色：站长自己选了颜色的话，排在最前面。
func (p Page) palettes() []string {
	if p.ColorCSS == "" {
		return theme.Names
	}
	return append([]string{theme.Custom}, theme.Names...)
}
