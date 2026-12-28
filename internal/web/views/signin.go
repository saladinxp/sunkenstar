package views

import (
	"context"
	"net/url"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// SigninData 是后台的"登录方式"：密码以外还能用什么登录。
type SigninData struct {
	SMS   SMSData
	OAuth []OAuthStatus
	Done  string // 刚存好的是哪个网站，sms 是短信，off 是刚关掉一个

	Stats     map[string]forum.SigninStat // 每种几个人在用，没人用的不在里面
	All, Only int                         // 绑过的人；其中没设密码也没有 Passkey、只靠它们登录的
}

// signinWay 是一种登录方式：第三方网站、站长自己的统一登录，或者手机号。
type signinWay struct {
	Key  string // 见 forum.Providers，手机号是 forum.Phone
	On   bool
	Form ConfForm
	Site OAuthStatus // 手机号没有这个
	Stat forum.SigninStat
}

// NoBase 是没设对外网址：第三方网站登录完不知道跳回哪里，只有手机号能开。
func (d SigninData) NoBase() bool { return len(d.OAuth) > 0 && d.OAuth[0].Callback == "" }

// ways 是能开的几种：统一登录在最前，然后是各个网站，手机号在最后。
func (d SigninData) ways() []signinWay {
	var out []signinWay
	if !d.NoBase() {
		for _, first := range []bool{true, false} {
			for _, o := range d.OAuth {
				if (o.Provider == forum.OIDC) == first {
					out = append(out, signinWay{Key: o.Provider, On: o.On, Form: o.Form, Site: o, Stat: d.Stats[o.Provider]})
				}
			}
		}
	}
	return append(out, signinWay{Key: forum.Phone, On: d.SMS.On, Form: d.SMS.Conf, Stat: d.Stats[forum.Phone]})
}

func (d SigninData) pick(on bool) (out []signinWay) {
	for _, w := range d.ways() {
		if w.On == on {
			out = append(out, w)
		}
	}
	return out
}

func (d SigninData) nums() []bigNum {
	return []bigNum{{Key: "signin.n_on", N: len(d.pick(true))}, {Key: "signin.n_users", N: d.All}, {Key: "signin.n_only", N: d.Only}}
}

// open 是这种开着的要不要点开来显示：没存成的、刚发了一条试试的、刚开了短信要试一下的。
func (d SigninData) open(w signinWay) bool {
	if w.Key == forum.Phone && (d.Done == "sms" || d.SMS.Saved || d.SMS.Tested || len(d.SMS.Errors) > 0) {
		return true
	}
	return w.Form.broken()
}

// buttons 是 key 开了以后登录页上有哪几个按钮，先后和真的登录页一样（见 web 的 oauthButtons）。
func (d SigninData) buttons(key string) (out []string) {
	on := map[string]bool{key: true, forum.Phone: d.SMS.On || key == forum.Phone}
	for _, o := range d.OAuth {
		on[o.Provider] = on[o.Provider] || o.On
	}
	for _, k := range append([]string{forum.OIDC, forum.Phone}, forum.Providers...) {
		if on[k] {
			out = append(out, k)
			on[k] = false
		}
	}
	return out
}

// dom 是这一种在页面上的 id，保存、关掉以后跳回来也用它。
func (w signinWay) dom() string {
	if w.Key == forum.Phone {
		return "sms"
	}
	return "oauth-" + w.Key
}

// from 是名字下面那行小字：在哪里开的。
func (w signinWay) from(ctx context.Context, d SigninData) string {
	switch w.Key {
	case forum.Phone:
		return i18n.T(ctx, "sms."+d.SMS.Provider)
	case forum.OIDC:
		if u, err := url.Parse(w.Form.V["url"]); err == nil && u.Host != "" {
			return u.Host
		}
	}
	return i18n.T(ctx, "signin.from."+w.Key)
}

// last 是上次什么时候有人用它登录。
func (w signinWay) last(ctx context.Context) string {
	if w.Stat.Last == nil {
		return i18n.T(ctx, "signin.last_none")
	}
	return i18n.T(ctx, "signin.last", i18n.RelTime(ctx, *w.Stat.Last))
}

// post 是保存、关掉的地址。
func (w signinWay) post() string {
	if w.Key == forum.Phone {
		return "/admin/signin/sms"
	}
	return "/admin/signin/oauth/" + w.Key
}

// noMail 是对方不给邮箱的几种，第一次来要自己填。
func (w signinWay) noMail() bool {
	return w.Key == forum.QQ || w.Key == forum.WeChat || w.Key == forum.Phone
}

// oidcMakers 是常见的几家统一登录和它们的地址长什么样。选哪家只是换一句提示，不影响存什么。
var oidcMakers = []struct{ Key, Name, Mark, URL string }{
	{"keycloak", "Keycloak", "K", "https://sso.example.com/realms/<realm>"},
	{"authentik", "Authentik", "A", "https://sso.example.com/application/o/<slug>/"},
	{"casdoor", "Casdoor", "C", "https://sso.example.com"},
	{"zitadel", "Zitadel", "Z", "https://sso.example.com"},
	{"entra", "Microsoft Entra", "M", "https://login.microsoftonline.com/<tenant-id>/v2.0"},
	{"other", "", "…", ""},
}

// oidcMaker 是哪一家：没存成时照他刚才选的，平时按填的地址猜，猜不出来是"别的"；还没填就按最常见的 Keycloak 提示。
func oidcMaker(f ConfForm) string {
	for _, m := range oidcMakers { // 出错时刚才选的那家
		if m.Key == f.V["maker"] {
			return m.Key
		}
	}
	u := strings.ToLower(f.V["url"])
	for _, x := range [][2]string{{"/realms/", "keycloak"}, {"/application/o/", "authentik"}, {"login.microsoftonline.", "entra"}, {"zitadel", "zitadel"}, {"casdoor", "casdoor"}} {
		if strings.Contains(u, x[0]) {
			return x[1]
		}
	}
	if u == "" {
		return "keycloak"
	}
	return "other"
}

// oidcName 是按钮上的名字，没起就叫"统一登录"。
func oidcName(ctx context.Context, f ConfForm) string {
	if n := f.V["name"]; n != "" {
		return n
	}
	return i18n.T(ctx, "oauth.oidc")
}

// around 是一句文案里那个名字前面和后面的字：预览里名字要跟着输入框变，单独放在一个元素里。
func around(ctx context.Context, key string) (before, after string) {
	before, after, _ = strings.Cut(i18n.T(ctx, key, "\x00"), "\x00")
	return before, after
}

// oidcAround 是统一登录按钮上名字两边的字。登录页上只有这一个按钮时写全，几个排在一起时只写名字。
func oidcAround(ctx context.Context, alone bool) (before, after string) {
	if !alone {
		return "", ""
	}
	return around(ctx, "oauth.login_oidc")
}
