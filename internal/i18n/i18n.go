// Package i18n 是一个很小的多语言实现：按键查文案，语言放在 context 里。
// 现在只有中文和英文；加语言时在 messages.go 里加一份表即可。
package i18n

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	ZH = "zh-CN"
	EN = "en"
)

// Supported 是支持的语言，顺序就是页脚语言切换的顺序。
var Supported = []struct{ Code, Name string }{{ZH, "中文"}, {EN, "English"}}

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
func Valid(code string) bool { return code == ZH || code == EN }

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
		case strings.HasPrefix(tag, "zh"):
			return ZH
		case strings.HasPrefix(tag, "en"):
			return EN
		}
	}
	return def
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
