// Package i18n 是一个很小的多语言实现：按键查文案，语言放在 context 里。
// 简体中文和英文写在 messages.go 里；繁体中文（messages_tw.go）照简体生成，不用手写，见 tools/zhtw。
package i18n

//go:generate go run sunkenstar/tools/zhtw ../..

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	ZH = "zh-CN"
	TW = "zh-TW" // 繁体，台湾用词；香港、澳门的浏览器也用这一份
	EN = "en"
)

// Supported 是支持的语言，顺序就是页脚语言切换的顺序。
var Supported = []struct{ Code, Name string }{{ZH, "简体中文"}, {TW, "繁體中文"}, {EN, "English"}}

type ctxKey struct{}

func WithLang(ctx context.Context, lang string) context.Context {
	return context.WithValue(ctx, ctxKey{}, lang)
}

// Lang 返回 context 里的语言，没有时返回中文。
func Lang(ctx context.Context) string {
	if l, ok := ctx.Value(ctxKey{}).(string); ok {
		return l
	}
	return ZH
}

// Valid 判断语言代码是否受支持。
func Valid(code string) bool { return code == ZH || code == TW || code == EN }

// Chinese 表示页面是中文的，简体繁体都算：数字的写法、全角标点这些两种一样。
func Chinese(ctx context.Context) bool { return Lang(ctx) != EN }

// Text 把直接写在代码里的简体中文换成页面的语言：繁体页面上是繁体，别的原样返回。
// 只认生成过的那些（tools/zhtw 的 texts），没有的也原样返回。
func Text(ctx context.Context, s string) string {
	if Lang(ctx) == TW {
		if t, ok := twTexts[s]; ok {
			return t
		}
	}
	return s
}

// T 按键取文案；有参数时用 fmt.Sprintf 格式化。找不到时依次回退到中文和键本身。
func T(ctx context.Context, key string, args ...any) string {
	// 业务层的表单错误只能带一个键；要带上具体内容（比如命中的敏感词）时写成"键␟内容"（With），
	// 内容当作第一个参数。
	if k, arg, ok := strings.Cut(key, ArgSep); ok {
		key, args = k, append([]any{arg}, args...)
	}
	msg, ok := catalogs[Lang(ctx)][key]
	if !ok {
		if msg, ok = catalogs[ZH][key]; !ok {
			msg = key
		}
	}
	if len(args) > 0 {
		return fmt.Sprintf(msg, args...)
	}
	return msg
}

// Keys 是以 prefix 开头的全部键，按字母排。
func Keys(prefix string) []string {
	var out []string
	for k := range zh {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// ArgSep 隔开键和它带的内容，见 With。
const ArgSep = "\x1f"

// With 把一段内容附在键后面，T 翻译时把它当作第一个参数（%s）。
func With(key, arg string) string { return key + ArgSep + arg }

// Detect 按 Cookie、Accept-Language 的顺序选择语言，都没有时用默认语言。
func Detect(r *http.Request, def string) string {
	if c, err := r.Cookie("lang"); err == nil && Valid(c.Value) {
		return c.Value
	}
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag := strings.ToLower(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]))
		switch {
		case traditional(tag):
			return TW
		case strings.HasPrefix(tag, "zh"):
			return ZH
		case strings.HasPrefix(tag, "en"):
			return EN
		}
	}
	return def
}

// traditional 表示浏览器要的是繁体：写明了 Hant，或者是台湾、香港、澳门。写明了 Hans 的（zh-Hans-HK）是简体。
func traditional(tag string) bool {
	parts := strings.Split(tag, "-")
	if parts[0] != "zh" || slices.Contains(parts, "hans") {
		return false
	}
	return slices.ContainsFunc(parts[1:], func(p string) bool { return p == "hant" || p == "tw" || p == "hk" || p == "mo" })
}

// RelTime 返回"3 分钟前"这样的相对时间，超过 30 天显示日期。
func RelTime(ctx context.Context, t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return T(ctx, "time.just_now")
	case d < time.Hour:
		return T(ctx, "time.minutes", int(d.Minutes()))
	case d < 24*time.Hour:
		return T(ctx, "time.hours", int(d.Hours()))
	case d < 30*24*time.Hour:
		return T(ctx, "time.days", int(d.Hours()/24))
	default:
		return t.Format("2006-01-02")
	}
}
