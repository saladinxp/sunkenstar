package views

import (
	"context"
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

// captchaIcons、captchaTiles 是后台那页上每种验证、每个地方的图标。
var (
	captchaIcons = map[string]string{forum.CaptchaAuto: "shield", forum.CaptchaImage: "pic", forum.CaptchaTurnstile: "cloud"}
	captchaTiles = map[string][2]string{"register": {"people", "blue"}, "forgot": {"mail", "plum"}, "login": {"key", "ok"}, "thread": {"post", "warn"}}
)

// now 是最上面那句：用的哪种，在哪些地方验证。
func (d CaptchaAdminData) now(ctx context.Context) deskNow {
	var on []string
	for _, place := range forum.CaptchaPlaces {
		if d.Settings.On(place) {
			on = append(on, i18n.T(ctx, "captcha.place."+place))
		}
	}
	if len(on) == 0 {
		return deskNow{"warn", "warn", i18n.T(ctx, "captcha.now_none"), i18n.T(ctx, "captcha.now_none_text")}
	}
	kind := "image"
	if d.Configured {
		kind = captchaKind(d.Settings.Kind)
	}
	return deskNow{"shield", "ok", i18n.T(ctx, "captcha.now_"+kind), i18n.T(ctx, "captcha.now_at", strings.Join(on, i18n.T(ctx, "captcha.now_sep")))}
}

// captchaLang 是验证框用的语言：跟着页面走。
func captchaLang(ctx context.Context) string {
	return strings.ToLower(i18n.Lang(ctx))
}
