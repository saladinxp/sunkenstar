package views

import (
	"context"
	"fmt"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// CaptchaAdminData 是后台"人机验证"页。
type CaptchaAdminData struct {
	Configured bool   // 配置里有 site key 和 secret
	SiteKey    string // site key 是公开的（页面上本来就有），照样显示；secret 不显示
	Settings   forum.CaptchaSettings
	Saved      bool
	SMS        bool // 能用手机号登录：说明发短信总是要验证
	Turnstile  ConfForm
	Done       string // turnstile：刚存好 key；off：刚去掉
}

// captchaKind 是每种验证在文案里的名字。
func captchaKind(kind string) string {
	if kind == forum.CaptchaAuto {
		return "auto"
	}
	return kind
}

// kinds 是配好 Turnstile 以后能选的几种验证方式。
func (d CaptchaAdminData) kinds(ctx context.Context) []figMode {
	var out []figMode
	for _, k := range forum.CaptchaKinds {
		key := "captcha.kind." + captchaKind(k)
		out = append(out, figMode{k, i18n.T(ctx, key), i18n.T(ctx, key+"_hint")})
	}
	return out
}

// wobble 是第 i 个扭曲的数字放在哪、歪多少（见 wobbly）。
func wobble(x, y, size, i int) string {
	dy, turn := [5]int{0, -2, 2, -1, 2}[i], [5]int{-14, 9, -6, 15, -10}[i]
	return fmt.Sprintf("translate(%d %d) rotate(%d)", x+i*size*3/4, y-size/3+dy*size/18, turn)
}

// captchaLang 是验证框用的语言：跟着页面走。
func captchaLang(ctx context.Context) string {
	return strings.ToLower(i18n.Lang(ctx))
}
