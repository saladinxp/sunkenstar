package views

import (
	"context"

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

// captchaLang 是验证框用的语言：跟着页面走。
func captchaLang(ctx context.Context) string {
	if i18n.Lang(ctx) == "en" {
		return "en"
	}
	return "zh-cn"
}
