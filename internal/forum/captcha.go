package forum

import (
	"context"
	"encoding/json"
	"slices"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
)

// 人机验证：这里存在哪些地方用、用哪种。Cloudflare Turnstile 的 site key 和 secret 写在配置里，没写就都用自带的图形验证码。
// 默认是注册和找回密码要验证（这两处最常被机器刷：注册小号、拿别人的邮箱狂发重置邮件），
// 登录和发新主题由站长自己打开。回帖不做：每回一帖都点一下太打扰人，刷回帖靠限流、先审后发和敏感词。

const captchaKey = "captcha"

// 用人机验证的地方。这几个名字也是页面上给小组件设的动作名，核对时对方返回的动作名要对得上。
const (
	CaptchaRegister = "register" // 注册（第三方账号注册不用：对方网站已经验证过是人）
	CaptchaForgot   = "forgot"   // 找回密码时发重置邮件；发登录链接的邮件也跟着它（见 CaptchaLoginLink）
	CaptchaLogin    = "login"    // 用户名和密码登录（Passkey 和第三方账号登录不用）
	CaptchaThread   = "thread"   // 发新主题（管理员和版主不用）

	// CaptchaLoginLink 是申请邮件登录链接的表单。和找回密码一样是"往账号的邮箱发信"，
	// 被刷的样子也一样（拿别人的邮箱狂发），所以后台不单列，跟着"找回密码"那一项开关；
	// 动作名单独一个，找回密码页的令牌拿不到这里来用。
	CaptchaLoginLink = "login_link"

	// CaptchaPhone 是发短信验证码的表单。每条短信都要花钱，所以总是要验证，后台关不掉，也不列出来。
	CaptchaPhone = "phone"
)

// CaptchaPlaces 是所有能用人机验证的地方，后台按这个顺序列出来。
var CaptchaPlaces = []string{CaptchaRegister, CaptchaForgot, CaptchaLogin, CaptchaThread}

// 用哪种验证。配置里没有 Turnstile 的 key 时，不管选的是哪种，都用图形验证码。
const (
	CaptchaAuto      = ""          // Cloudflare Turnstile，加载不出来、核对不了时换图形验证码
	CaptchaImage     = "image"     // 只用自带的图形验证码
	CaptchaTurnstile = "turnstile" // 只用 Cloudflare Turnstile
)

// CaptchaKinds 是后台能选的几种，按这个顺序列出来。
var CaptchaKinds = []string{CaptchaAuto, CaptchaImage, CaptchaTurnstile}

// CaptchaSettings 是打开了人机验证的地方，和用哪种。
type CaptchaSettings struct {
	Kind     string `json:"kind,omitempty"`
	Register bool   `json:"register"`
	Forgot   bool   `json:"forgot"`
	Login    bool   `json:"login"`
	Thread   bool   `json:"thread"`
}

// captchaDefault 是没设置过时的样子：注册和找回密码要验证。
var captchaDefault = CaptchaSettings{Register: true, Forgot: true}

// On 说明 place 这个地方要不要验证。
func (c CaptchaSettings) On(place string) bool {
	switch place {
	case CaptchaRegister:
		return c.Register
	case CaptchaForgot, CaptchaLoginLink:
		return c.Forgot
	case CaptchaLogin:
		return c.Login
	case CaptchaThread:
		return c.Thread
	case CaptchaPhone:
		return true
	}
	return false
}

// Any 说明有没有哪个地方要验证。
func (c CaptchaSettings) Any() bool { return c.Register || c.Forgot || c.Login || c.Thread }

// CaptchaSettingsOf 按勾选了的地方（CaptchaPlaces 里的名字）拼出设置，不认识的名字不管。
func CaptchaSettingsOf(places []string) CaptchaSettings {
	var c CaptchaSettings
	for _, p := range places {
		switch p {
		case CaptchaRegister:
			c.Register = true
		case CaptchaForgot:
			c.Forgot = true
		case CaptchaLogin:
			c.Login = true
		case CaptchaThread:
			c.Thread = true
		}
	}
	return c
}

// CaptchaSettings 返回现在的设置，没设置过是注册和找回密码要验证。
func (s *Service) CaptchaSettings(ctx context.Context) (CaptchaSettings, error) {
	raw, err := s.setting(ctx, captchaKey)
	if err != nil || raw == "" {
		return captchaDefault, err
	}
	var c CaptchaSettings
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return captchaDefault, err
	}
	return c, nil
}

// SetCaptchaSettings 保存设置，只有管理员能改。全都不勾就是哪儿都不验证。
func (s *Service) SetCaptchaSettings(ctx context.Context, actor *ent.User, c CaptchaSettings) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	if !slices.Contains(CaptchaKinds, c.Kind) {
		c.Kind = CaptchaAuto
	}
	value := ""
	if c != captchaDefault {
		b, err := json.Marshal(c)
		if err != nil {
			return err
		}
		value = string(b)
	}
	if err := s.tx(ctx, func(tx *ent.Tx) error { return s.putSetting(ctx, tx, captchaKey, value) }); err != nil {
		return err
	}
	s.forgetSetting(captchaKey)
	return nil
}
