package theme

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Custom 是站长在后台自己选的颜色。没选过颜色的站没有这一套，所以不在 Names 里。
const Custom = "custom"

// Color 把 #rrggbb 或 #rgb 变成小写的 #rrggbb，不对时 ok 是 false。
func Color(s string) (hex string, ok bool) {
	h, ok := strings.CutPrefix(strings.ToLower(strings.TrimSpace(s)), "#")
	if !ok {
		return "", false
	}
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	if _, err := strconv.ParseUint(h, 16, 32); err != nil || len(h) != 6 {
		return "", false
	}
	return "#" + h, true
}

// CustomCSS 从一个颜色配出一整套（白天和黑夜），变量名和 app.css 里现成的几套一样。color 不对时返回空串。
//
// 站长选的颜色当强调色（按钮、链接），太浅或太深时调到看得清为止；背景、卡片、文字用同一个色相的很淡和很深的颜色。
// 计算在 OKLCH 里做：亮度和人眼看到的一致，换个色相还是一样亮。
func CustomCSS(color string) string {
	hex, ok := Color(color)
	if !ok {
		return ""
	}
	base := parseRGB(hex).oklch()
	tint := math.Min(base.c, .13) / .13 // 灰色系的底色也是灰的
	at := func(l, c float64) lch { return lch{l, c * tint, base.h} }

	lBg, lCard, lSoft := at(.958, .012).rgb(), at(.992, .004).rgb(), at(.968, .009).rgb()
	// 卡片的面比 l-card 深一点（app.css 的 --face），强调色还会写在带颜色的标签上，所以留点余量，不卡着 4.5。
	lAccent := readable(lch{math.Min(base.l, .62), base.c, base.h}, 5.2, false, lCard, lBg)
	lAccent2 := lch{math.Min(lAccent.oklch().l+.16, .8), base.c * .8, base.h + 22}.rgb()
	lInk3 := readable(at(.58, .035), 4.6, false, lCard, lBg)

	dBg, dCard, dSoft := at(.155, .018).rgb(), at(.215, .024).rgb(), at(.262, .028).rgb()
	dAccent := readable(lch{math.Max(base.l, .74), math.Min(base.c, .15), base.h}, 6, true, dCard, dSoft)
	dAccent2 := lch{.83, math.Min(base.c, .15) * .75, base.h + 22}.rgb()
	dInk3 := readable(at(.64, .032), 5.7, true, dCard)

	var b strings.Builder
	line := func(name string, v string) { fmt.Fprintf(&b, "  --%s: %s;\n", name, v) }
	b.WriteString(`[data-theme="` + Custom + "\"] {\n")
	line("l-bg", lBg.hex())
	line("l-glow-a", lAccent2.alpha(.2))
	line("l-glow-b", lAccent.alpha(.09))
	line("l-card", lCard.hex())
	line("l-soft", lSoft.hex())
	line("l-line", at(.42, .08).rgb().alpha(.18))
	line("l-ink", at(.24, .035).rgb().hex())
	line("l-ink-2", at(.45, .04).rgb().hex())
	line("l-ink-3", lInk3.hex())
	line("l-accent", lAccent.hex())
	line("l-accent-2", lAccent2.hex())
	line("l-on-accent", onColor(lAccent).hex())
	line("d-bg", dBg.hex())
	line("d-glow-a", dAccent.alpha(.11))
	line("d-glow-b", lAccent.alpha(.17))
	line("d-card", dCard.hex())
	line("d-soft", dSoft.hex())
	line("d-line", dAccent.alpha(.16))
	line("d-ink", at(.94, .012).rgb().hex())
	line("d-ink-2", at(.79, .025).rgb().hex())
	line("d-ink-3", dInk3.hex())
	line("d-accent", dAccent.hex())
	line("d-accent-2", dAccent2.hex())
	line("d-on-accent", onColor(dAccent).hex())
	b.WriteString("}\n")
	fmt.Fprintf(&b, ".sw-%s { background: linear-gradient(135deg, %s 0 50%%, %s 50%%); }\n", Custom, lAccent.hex(), dCard.hex())
	return b.String()
}

// readable 把 c 一点点调深（lighter 时调浅），直到在每个 on 上的对比度都到 want。
func readable(c lch, want float64, lighter bool, on ...rgb) rgb {
	step := -.01
	if lighter {
		step = .01
	}
	for ; c.l > .02 && c.l < .99; c.l += step {
		out, ok := c.rgb(), true
		for _, bg := range on {
			ok = ok && contrast(out, bg) >= want
		}
		if ok {
			return out
		}
	}
	return c.rgb()
}

// onColor 是写在这个颜色上的字用的：白的或者近黑的，哪个清楚用哪个。
func onColor(bg rgb) rgb {
	white, dark := rgb{1, 1, 1}, lch{.17, bg.oklch().c * .15, bg.oklch().h}.rgb()
	if contrast(white, bg) >= contrast(dark, bg) {
		return white
	}
	return dark
}

// rgb 是 sRGB 颜色，每个分量 0–1。
type rgb struct{ r, g, b float64 }

// lch 是 OKLCH：亮度 0–1、彩度、色相（度）。
type lch struct{ l, c, h float64 }

func parseRGB(hex string) rgb {
	n, _ := strconv.ParseUint(hex[1:], 16, 32)
	return rgb{float64(n>>16) / 255, float64(n>>8&255) / 255, float64(n&255) / 255}
}

func (c rgb) bytes() (r, g, b int) {
	f := func(v float64) int { return int(math.Round(min(max(v, 0), 1) * 255)) }
	return f(c.r), f(c.g), f(c.b)
}

func (c rgb) hex() string {
	r, g, b := c.bytes()
	return fmt.Sprintf("#%02x%02x%02x", r, g, b)
}

func (c rgb) alpha(a float64) string {
	r, g, b := c.bytes()
	return fmt.Sprintf("rgba(%d, %d, %d, %.2f)", r, g, b, a)
}

func linear(v float64) float64 {
	if v <= .04045 {
		return v / 12.92
	}
	return math.Pow((v+.055)/1.055, 2.4)
}

func gamma(v float64) float64 {
	if v <= .0031308 {
		return v * 12.92
	}
	return 1.055*math.Pow(v, 1/2.4) - .055
}

// oklch 和 rgb 用的是 Björn Ottosson 的 OKLab（https://bottosson.github.io/posts/oklab/）。
func (c rgb) oklch() lch {
	r, g, b := linear(c.r), linear(c.g), linear(c.b)
	l := math.Cbrt(.4122214708*r + .5363325363*g + .0514459929*b)
	m := math.Cbrt(.2119034982*r + .6806995451*g + .1073969566*b)
	s := math.Cbrt(.0883024619*r + .2817188376*g + .6299787005*b)
	a := 1.9779984951*l - 2.4285922050*m + .4505937099*s
	bb := .0259040371*l + .7827717662*m - .8086757660*s
	return lch{.2104542553*l + .7936177850*m - .0040720468*s, math.Hypot(a, bb), math.Atan2(bb, a) * 180 / math.Pi}
}

// rgb 换回 sRGB。屏幕显示不出来这么鲜艳的，降彩度到能显示为止，不改亮度和色相。
func (c lch) rgb() rgb {
	for ; c.c > 0; c.c -= .004 {
		if out, ok := c.raw(); ok {
			return out
		}
	}
	c.c = 0
	out, _ := c.raw()
	return out
}

func (c lch) raw() (rgb, bool) {
	h := c.h * math.Pi / 180
	a, b := c.c*math.Cos(h), c.c*math.Sin(h)
	cube := func(v float64) float64 { return v * v * v }
	l := cube(c.l + .3963377774*a + .2158037573*b)
	m := cube(c.l - .1055613458*a - .0638541728*b)
	s := cube(c.l - .0894841775*a - 1.2914855480*b)
	out := rgb{
		gamma(4.0767416621*l - 3.3077115913*m + .2309699292*s),
		gamma(-1.2684380046*l + 2.6097574011*m - .3413193965*s),
		gamma(-.0041960863*l - .7034186147*m + 1.7076147010*s),
	}
	in := func(v float64) bool { return v >= -.0005 && v <= 1.0005 }
	return out, in(out.r) && in(out.g) && in(out.b)
}

// contrast 是 WCAG 的对比度，1 到 21。
func contrast(a, b rgb) float64 {
	lum := func(c rgb) float64 { return .2126*linear(c.r) + .7152*linear(c.g) + .0722*linear(c.b) }
	x, y := lum(a), lum(b)
	if x < y {
		x, y = y, x
	}
	return (x + .05) / (y + .05)
}
