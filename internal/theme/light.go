package theme

import (
	"regexp"
	"strings"
)

// Light 是一套配色白天的几个颜色，都是 #rrggbb。给用不了 app.css 的地方用：邮件只能写内联样式，
// 浏览器标签上的小图标是单独一个文件。
type Light struct {
	Bg, Card, Ink, Ink2, Ink3, Accent, OnAccent string

	Line string // 卡片的边：app.css 里多半是半透明的，邮箱客户端不一定认，这里是叠在卡片上以后的样子
	Sea  string // 站标里的那片海，和 app.css 的 .mark-sea 一样
}

var lightVarRe = regexp.MustCompile(`--l-([a-z0-9-]+):\s*(#[0-9a-f]{6})\s*;`)

// ParseLight 从样式里读出一套配色：css 是 app.css（自带的几套）或者 CustomCSS 配出来的那一套。
// 颜色只写在样式里一份，不另抄一张表。哪个颜色没找到就返回 false。
func ParseLight(css, name string) (Light, bool) {
	_, css, ok := strings.Cut(css, `[data-theme="`+name+`"] {`)
	if !ok {
		return Light{}, false
	}
	css, _, _ = strings.Cut(css, "}")
	v := map[string]string{}
	for _, m := range lightVarRe.FindAllStringSubmatch(css, -1) {
		v[m[1]] = m[2]
	}
	l := Light{Bg: v["bg"], Card: v["card"], Ink: v["ink"], Ink2: v["ink-2"], Ink3: v["ink-3"], Accent: v["accent"], OnAccent: v["on-accent"]}
	for _, c := range []string{l.Bg, l.Card, l.Ink, l.Ink2, l.Ink3, l.Accent, l.OnAccent} {
		if c == "" {
			return Light{}, false
		}
	}
	l.Line = mix(l.Accent, l.Card, .2)
	l.Sea = mix(l.OnAccent, l.Accent, .26)
	return l, true
}

// mix 把 a 按 part（0–1）掺进 b 里。
func mix(a, b string, part float64) string {
	x, y := parseRGB(a), parseRGB(b)
	f := func(p, q float64) float64 { return p*part + q*(1-part) }
	return rgb{f(x.r, y.r), f(x.g, y.g), f(x.b, y.b)}.hex()
}
