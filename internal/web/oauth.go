package web

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/endpoints"

	"sunkenstar/internal/config"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/oidc"
	"sunkenstar/internal/say"
	"sunkenstar/internal/web/views"
)

// 用第三方账号（QQ、微信、GitHub、Google、Discord，和站长自己的统一登录）登录，OAuth 2.0 授权码流程加 PKCE
// （QQ 和微信没有 PKCE，见 oauth_cn.go；统一登录走 OpenID Connect，见 internal/oidc）：
//
//  1. GET /oauth/{provider}：出一个随机的 state 和 PKCE 的 code_verifier，记在内存里，
//     用 Cookie 对上这个浏览器，然后跳到对方网站；
//  2. 用户在对方网站上同意以后，跳回 GET /oauth/{provider}/callback?code=…&state=…：
//     state 要和 Cookie 对得上（防止别人把他自己的授权码塞给你，让你登录成他的账号），
//     再用授权码加 code_verifier 换访问令牌，读出对方网站上的用户 ID、名字和邮箱；
//  3. 这个第三方账号绑定过谁就登录谁；没绑定过就到 /oauth/signup 填个用户名注册。
//     登录了的人走这一趟是来绑定的，回到账号设置页。
//
// 对方确认过的邮箱已经注册过时，不自动绑定到那个账号，请对方先用原来的方式登录再绑定：
// 自动绑定等于把账号的安全交给了对方网站对邮箱的验证。

const (
	oauthCookie    = "sunkenstar_oauth"
	oauthTTL       = 10 * time.Minute // 在对方网站上登录、同意最多等多久
	oauthSignupTTL = 30 * time.Minute // 注册页最多等多久
	oauthMaxBody   = 1 << 20          // 对方接口返回的 JSON 最多多大
)

// oauthProvider 是一个配好了的第三方网站。
type oauthProvider struct {
	name      string // 见 forum.Providers
	conf      *oauth2.Config
	userURL   string // 读用户信息的接口
	openIDURL string // QQ：读 openid 的接口
	emailsURL string // GitHub：读邮箱列表的接口（用户信息里的邮箱可能不公开）
	extra     []oauth2.AuthCodeOption
	oidc      *oidc.Client // 统一登录只有这一样，上面的几项都从对方那里读
}

// newOAuthProviders 按配置建第三方登录。
func newOAuthProviders(cfg *config.Config) map[string]*oauthProvider {
	out := map[string]*oauthProvider{}
	if x, err := cfg.OIDC(); err == nil && x != nil { // 配置读进来的时候检查过，不会出错
		out[forum.OIDC] = &oauthProvider{name: forum.OIDC, oidc: oidc.New(*x, userAgent)}
	}
	for _, a := range cfg.OAuthApps() {
		p := &oauthProvider{name: a.Provider, conf: &oauth2.Config{
			ClientID:     a.ID,
			ClientSecret: a.Secret,
			RedirectURL:  cfg.OAuthCallback(a.Provider),
		}}
		switch a.Provider {
		case forum.QQ:
			p.conf.Endpoint = oauth2.Endpoint{AuthURL: "https://graph.qq.com/oauth2.0/authorize", TokenURL: "https://graph.qq.com/oauth2.0/token"}
			p.conf.Scopes = []string{"get_user_info"}
			p.openIDURL = "https://graph.qq.com/oauth2.0/me"
			p.userURL = "https://graph.qq.com/user/get_user_info"
		case forum.WeChat:
			p.conf.Endpoint = oauth2.Endpoint{AuthURL: "https://open.weixin.qq.com/connect/qrconnect", TokenURL: "https://api.weixin.qq.com/sns/oauth2/access_token"}
			p.conf.Scopes = []string{"snsapi_login"}
			p.userURL = "https://api.weixin.qq.com/sns/userinfo"
		case forum.GitHub:
			p.conf.Endpoint = endpoints.GitHub
			p.conf.Scopes = []string{"read:user", "user:email"}
			p.userURL = "https://api.github.com/user"
			p.emailsURL = "https://api.github.com/user/emails"
		case forum.Google:
			p.conf.Endpoint = endpoints.Google
			p.conf.Scopes = []string{"openid", "email", "profile"}
			p.userURL = "https://openidconnect.googleapis.com/v1/userinfo"
			// 登录了好几个 Google 账号时让用户选，不要默默用上一个。
			p.extra = []oauth2.AuthCodeOption{oauth2.SetAuthURLParam("prompt", "select_account")}
		case forum.Discord:
			p.conf.Endpoint = endpoints.Discord
			p.conf.Scopes = []string{"identify", "email"}
			p.userURL = "https://discord.com/api/users/@me"
		default:
			continue
		}
		// GitHub、Google、Discord 都支持把 client_secret 放在表单里，不用先试一次 Basic 认证。
		p.conf.Endpoint.AuthStyle = oauth2.AuthStyleInParams
		out[a.Provider] = p
	}
	return out
}

// oauthButtons 是登录页、注册页上的第三方登录按钮：最前面是站长自己的统一登录，再是手机号，再是别的网站。
func (s *Server) oauthButtons(next string) []views.OAuthButton {
	x := s.ext()
	out := oidcButton(x, next)
	if x.sms != nil {
		out = append(out, views.OAuthButton{Provider: forum.Phone, URL: views.PhonePath(false) + "?next=" + url.QueryEscape(next)})
	}
	for _, name := range forum.Providers {
		if name != forum.OIDC && x.oauth[name] != nil {
			out = append(out, oauthButton(name, next))
		}
	}
	return out
}

func oauthButton(name, next string) views.OAuthButton {
	return views.OAuthButton{Provider: name, URL: "/oauth/" + name + "?next=" + url.QueryEscape(next)}
}

// oidcButton 是统一登录的按钮，没接的时候是空的。
func oidcButton(x *external, next string) []views.OAuthButton {
	if x.oauth[forum.OIDC] == nil {
		return nil
	}
	return []views.OAuthButton{oauthButton(forum.OIDC, next)}
}

// registerButtons 是注册页上的按钮。关闭了注册时一般没有，站长让统一登录的人照样能进的话只有它。
func (s *Server) registerButtons(mode string, first bool, next string) []views.OAuthButton {
	switch {
	case first || mode != forum.RegisterClosed:
		return s.oauthButtons(next)
	case s.openSignup(forum.OIDC):
		return oidcButton(s.ext(), next)
	}
	return nil
}

// openSignup 说明用这一家第一次来的人，不开放注册也能进。只有统一登录能打开：那边的账号是站长自己发的。
func (s *Server) openSignup(provider string) bool {
	return provider == forum.OIDC && s.ext().cfg.OIDCSignup
}

// oauthStatus 是管理页上第三方登录的状态。
func (s *Server) oauthStatus() []views.OAuthStatus {
	var out []views.OAuthStatus
	for _, name := range forum.Providers {
		o := views.OAuthStatus{Provider: name, On: s.ext().oauth[name] != nil}
		if name == forum.OIDC {
			o.Form = s.oidcForm()
		} else {
			o.Form = s.oauthForm(name)
		}
		if s.baseURL() != "" {
			o.Callback = s.ext().cfg.OAuthCallback(name)
			if u, err := url.Parse(s.baseURL()); err == nil && name == forum.WeChat {
				o.Callback = u.Host // 微信那边填的是域名，不是完整的地址
			}
		}
		out = append(out, o)
	}
	return out
}

// 跳回登录页或设置页时带的错误代码，第三方登录、手机号登录和两步验证共用（只认这几个，免得别人拼地址显示任意的话）。
var oauthErrs = map[string]string{
	"cancelled": "err.oauth_cancelled",
	"failed":    "err.oauth_failed",
	"expired":   "err.oauth_expired",
	"taken":     "err.oauth_taken",
	"has":       "err.oauth_has",
	"email":     "err.oauth_email_taken",
	"rate":      "err.rate_limited",
	"closed":    "err.oauth_closed",
	"scan":      "err.oauth_scan",
	"scan_link": "err.oauth_scan_link",

	phoneErr + "taken":  "err.phone_taken",
	phoneErr + "closed": "err.phone_closed",

	"2fa":       "err.2fa_expired",
	"2fa_tries": "err.2fa_tries",
}

// identityAnchor 是这种账号在设置页的哪一节。
func identityAnchor(provider string) string {
	if provider == forum.Phone {
		return "#phone"
	}
	return "#oauth"
}

// oauthErrCode 是 FormError 对应的错误代码。
func oauthErrCode(key string) string {
	for code, k := range oauthErrs {
		if k == key {
			return code
		}
	}
	return "failed"
}

// oauthBack 回到出发的地方：绑定回账号设置页，登录回登录页。code 为空时不显示错误。
func oauthBack(w http.ResponseWriter, r *http.Request, link bool, next, code string) {
	q := url.Values{}
	if code != "" {
		q.Set("e", code)
	}
	if link {
		to := "/settings/login"
		if len(q) > 0 {
			to += "?" + q.Encode()
		}
		if strings.HasPrefix(code, phoneErr) {
			to += "#phone"
		} else {
			to += "#oauth"
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
		return
	}
	q.Set("next", next)
	http.Redirect(w, r, "/login?"+q.Encode(), http.StatusSeeOther)
}

func (s *Server) setOAuthCookie(w http.ResponseWriter, r *http.Request, value string, ttl time.Duration) {
	maxAge := int(ttl.Seconds())
	if value == "" {
		maxAge = -1
	}
	// SameSite=Lax：从对方网站跳回来是顶层的 GET 跳转，Lax 的 Cookie 会带上。
	http.SetCookie(w, &http.Cookie{
		Name: oauthCookie, Value: value, Path: "/oauth", MaxAge: maxAge,
		HttpOnly: true, Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
}

// oauthStart 是 GET /oauth/{provider}：跳到对方网站。登录了的人是来绑定的。
func (s *Server) oauthStart(w http.ResponseWriter, r *http.Request) {
	p := s.ext().oauth[r.PathValue("provider")]
	if p == nil {
		s.notFound(w, r)
		return
	}
	u := currentUser(r.Context())
	next := safeNext(r.URL.Query().Get("next"))
	// 是 GET 请求（表单提交后跳到别的网站会被 CSP 的 form-action 拦下），所以自己看一下从哪来：
	// 只接受本站页面上点的或者直接打开的，别的网站不能替用户发起绑定。
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		oauthBack(w, r, u != nil, next, "")
		return
	}
	if p.name == forum.WeChat && onPhone(r) {
		// 微信那边是一个二维码，要用另一台手机扫，长按识别不了：别把人带到一个用不了的页面。
		code := "scan"
		if u != nil {
			code = "scan_link"
		}
		oauthBack(w, r, u != nil, next, code)
		return
	}
	if !s.allow(s.oauthLimit, r) {
		oauthBack(w, r, u != nil, next, "rate")
		return
	}
	cer := &ceremony{kind: "oauth", provider: p.name, verifier: oauth2.GenerateVerifier(), next: next, exp: time.Now().Add(oauthTTL)}
	if p.oidc != nil {
		cer.nonce = oauth2.GenerateVerifier() // 也是一串随机的字符
	}
	if u != nil {
		cer.userID = u.ID
	}
	state, ok := s.cer.put(cer)
	if !ok {
		oauthBack(w, r, u != nil, next, "rate")
		return
	}
	s.setOAuthCookie(w, r, state, oauthTTL)
	// 这个地址里没有令牌，来源照平常的规矩带（只带域名），免得对方检查来源时不认。
	w.Header().Set("Cache-Control", "no-store")
	var to string
	switch p.name {
	case forum.OIDC:
		var err error
		if to, err = p.oidc.AuthURL(r.Context(), state, cer.nonce, cer.verifier); err != nil {
			s.log.Warn("第三方登录失败", "provider", p.name, "err", err)
			s.cer.take(state)
			s.setOAuthCookie(w, r, "", 0)
			oauthBack(w, r, u != nil, next, "failed")
			return
		}
	case forum.QQ:
		to = p.conf.AuthCodeURL(state) // 是不是手机 QQ 自己认得出来，不用带 display
	case forum.WeChat:
		to = wechatAuthURL(p, state)
	default:
		to = p.conf.AuthCodeURL(state, append([]oauth2.AuthCodeOption{oauth2.S256ChallengeOption(cer.verifier)}, p.extra...)...)
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// oauthCallback 是 GET /oauth/{provider}/callback：对方网站登录完跳回来。
func (s *Server) oauthCallback(w http.ResponseWriter, r *http.Request) {
	p := s.ext().oauth[r.PathValue("provider")]
	if p == nil {
		s.notFound(w, r)
		return
	}
	noTrace(w)
	ctx := r.Context()
	u := currentUser(ctx)
	q := r.URL.Query()
	state := q.Get("state")
	var cer *ceremony
	if c, err := r.Cookie(oauthCookie); err == nil && state != "" && subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) == 1 {
		cer = s.cer.take(state)
		s.setOAuthCookie(w, r, "", 0)
	}
	// 对不上时不动 Cookie：比如从注册页后退到这个地址，正在进行的注册还在。
	if cer == nil || cer.kind != "oauth" || cer.provider != p.name {
		oauthBack(w, r, u != nil, "/", "expired")
		return
	}
	link := cer.userID != 0
	if link && (u == nil || u.ID != cer.userID) {
		// 出发时登录的人退出了，或者换了账号。
		oauthBack(w, r, u != nil, cer.next, "expired")
		return
	}
	if e := q.Get("error"); e != "" {
		code := "failed"
		if e == "access_denied" {
			code = "cancelled"
		} else {
			s.log.Warn("第三方登录被对方拒绝", "provider", p.name, "error", e, "desc", q.Get("error_description"))
		}
		oauthBack(w, r, link, cer.next, code)
		return
	}
	// 取消了：QQ 在手机上回来时带 usercancel=1（电脑上直接关掉），微信回来时没有授权码。
	if c := q.Get("usercancel"); (p.name == forum.QQ && c != "" && c != "0") || (p.name == forum.WeChat && q.Get("code") == "") {
		oauthBack(w, r, link, cer.next, "cancelled")
		return
	}
	in, suggest, err := s.oauthIdentity(ctx, p, q.Get("code"), cer)
	if err != nil {
		s.log.Warn("第三方登录失败", "provider", p.name, "err", err)
		oauthBack(w, r, link, cer.next, "failed")
		return
	}
	s.finishIdentity(w, r, cer, in, suggest)
}

// finishIdentity 在确认了这个第三方账号（或者手机号）是他的以后调用：绑定、登录，或者去起个名字注册。
// cer.userID 是来绑定的人，登录的是 0。
func (s *Server) finishIdentity(w http.ResponseWriter, r *http.Request, cer *ceremony, in forum.Identity, suggest string) {
	ctx := r.Context()
	u := currentUser(ctx)
	fail := func(link bool, next, code string) {
		if in.Provider == forum.Phone && oauthErrs[phoneErr+code] != "" {
			code = phoneErr + code // 手机号有自己的说法
		}
		oauthBack(w, r, link, next, code)
	}
	if cer.userID != 0 {
		err := s.svc.LinkIdentity(ctx, u, in)
		var fe forum.FormError
		if errors.As(err, &fe) {
			fail(true, "", oauthErrCode(fe["form"]))
			return
		}
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		http.Redirect(w, r, "/settings/login?linked="+in.Provider+identityAnchor(in.Provider), http.StatusSeeOther)
		return
	}
	if u != nil {
		// 在别的标签页里已经登录了。
		http.Redirect(w, r, cer.next, http.StatusSeeOther)
		return
	}
	lu, err := s.svc.IdentityLogin(ctx, in)
	var banned *forum.BannedError
	switch {
	case err == nil:
		to, err := s.signIn(w, r, lu, cer.next, "")
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
	case errors.As(err, &banned):
		d := views.AuthData{Next: cer.next, Banned: banned, Passkey: s.webAuthn(r) != nil, OAuth: s.oauthButtons(cer.next)}
		s.render(w, r, http.StatusForbidden, views.LoginPage(s.authPage(r, i18n.T(ctx, "auth.login_heading")), d))
	case errors.Is(err, forum.ErrNoIdentity):
		// 关闭了注册：没绑定过的第三方账号进不来（站长给统一登录开了口子的除外），已经绑定的照常登录（上面那条）。
		if mode, err := s.svc.RegisterMode(ctx); err != nil {
			s.serverError(w, r, err)
			return
		} else if mode == forum.RegisterClosed && !s.openSignup(in.Provider) {
			fail(false, cer.next, "closed")
			return
		}
		if in.EmailOK {
			if taken, err := s.svc.EmailTaken(ctx, in.Email); err != nil {
				s.serverError(w, r, err)
				return
			} else if taken {
				fail(false, cer.next, "email")
				return
			}
		}
		name, err := s.svc.SuggestUsername(ctx, suggest)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		key, ok := s.cer.put(&ceremony{kind: "signup", provider: in.Provider, ident: &in, name: name, next: cer.next, exp: time.Now().Add(oauthSignupTTL)})
		if !ok {
			fail(false, cer.next, "rate")
			return
		}
		s.setOAuthCookie(w, r, key, oauthSignupTTL)
		http.Redirect(w, r, "/oauth/signup", http.StatusSeeOther)
	default:
		s.serverError(w, r, err)
	}
}

// oauthIdentity 用授权码换访问令牌，再读出对方网站上的用户。suggest 是推荐用户名用的名字。
func (s *Server) oauthIdentity(ctx context.Context, p *oauthProvider, code string, cer *ceremony) (in forum.Identity, suggest string, err error) {
	if code == "" {
		return in, "", say.New("没有授权码")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	switch p.name {
	case forum.OIDC:
		in, suggest, err = s.oidcIdentity(ctx, p, code, cer)
	case forum.QQ:
		in, suggest, err = s.qqIdentity(ctx, p, code)
	case forum.WeChat:
		in, suggest, err = s.wechatIdentity(ctx, p, code)
	default:
		in, suggest, err = s.oauth2Identity(ctx, p, code, cer.verifier)
	}
	if err != nil {
		return in, "", err
	}
	if in.Subject == "" {
		return in, "", say.New("对方没有返回用户 ID")
	}
	in.Normalize()
	return in, suggest, nil
}

// oidcIdentity 是站长自己的统一登录。
func (s *Server) oidcIdentity(ctx context.Context, p *oauthProvider, code string, cer *ceremony) (in forum.Identity, suggest string, err error) {
	u, err := p.oidc.Finish(ctx, code, cer.nonce, cer.verifier)
	if err != nil {
		return in, "", err
	}
	if u.InfoErr != nil {
		s.log.Warn("读统一登录的用户信息失败", "err", u.InfoErr)
	}
	in = forum.Identity{Provider: p.name, Subject: forum.OIDCSubject(p.oidc.Issuer, u.Subject), Email: u.Email, EmailOK: u.EmailOK}
	for _, v := range []string{u.Username, u.Email, u.Name, u.Subject} { // 有的只给一个 ID，也得有个能认出来的
		if in.Login == "" {
			in.Login = v
		}
	}
	// 登录名有的是邮箱的样子（Microsoft Entra），推荐用户名时只要前半截。
	for _, v := range []string{u.Username, u.Name, u.Email} {
		if suggest == "" {
			suggest, _, _ = strings.Cut(v, "@")
		}
	}
	return in, suggest, nil
}

// oauth2Identity 是按标准来的网站（GitHub、Google、Discord）。
func (s *Server) oauth2Identity(ctx context.Context, p *oauthProvider, code, verifier string) (in forum.Identity, suggest string, err error) {
	ctx = context.WithValue(ctx, oauth2.HTTPClient, s.oauthHTTP)
	tok, err := p.conf.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return in, "", say.Errorf("换访问令牌：%w", err)
	}
	get := func(u string, out any) error { return s.oauthGet(ctx, u, tok, out) }
	in.Provider = p.name
	switch p.name {
	case forum.GitHub:
		var gu struct {
			ID    json.Number `json:"id"`
			Login string      `json:"login"`
			Email string      `json:"email"`
		}
		if err := get(p.userURL, &gu); err != nil {
			return in, "", err
		}
		in.Subject, in.Login, suggest = gu.ID.String(), gu.Login, gu.Login
		// 用户信息里的邮箱是公开邮箱，可能没有、也不说验证过没有；邮箱列表里有主邮箱和是否验证过。
		var emails []struct {
			Email    string `json:"email"`
			Primary  bool   `json:"primary"`
			Verified bool   `json:"verified"`
		}
		if err := get(p.emailsURL, &emails); err == nil {
			for _, e := range emails {
				if e.Primary {
					in.Email, in.EmailOK = e.Email, e.Verified
				}
			}
		} else {
			s.log.Warn("读 GitHub 邮箱列表失败", "err", err)
			in.Email = gu.Email
		}
	case forum.Google:
		var gu struct {
			Sub           string `json:"sub"`
			Email         string `json:"email"`
			EmailVerified any    `json:"email_verified"` // 一般是 true/false，也见过字符串
			Name          string `json:"name"`
		}
		if err := get(p.userURL, &gu); err != nil {
			return in, "", err
		}
		in.Subject, in.Email = gu.Sub, gu.Email
		in.EmailOK = gu.EmailVerified == true || gu.EmailVerified == "true"
		in.Login = gu.Email
		if in.Login == "" {
			in.Login = gu.Name
		}
		suggest = gu.Name
		if suggest == "" {
			suggest, _, _ = strings.Cut(gu.Email, "@")
		}
	case forum.Discord:
		var du struct {
			ID       string `json:"id"`
			Username string `json:"username"`
			Email    string `json:"email"`
			Verified bool   `json:"verified"`
		}
		if err := get(p.userURL, &du); err != nil {
			return in, "", err
		}
		in.Subject, in.Login, suggest = du.ID, du.Username, du.Username
		in.Email, in.EmailOK = du.Email, du.Verified
	}
	return in, suggest, nil
}

// oauthGet 带着访问令牌 GET 一个 JSON 接口。
func (s *Server) oauthGet(ctx context.Context, u string, tok *oauth2.Token, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "SunkenStar")
	tok.SetAuthHeader(req)
	res, err := s.oauthHTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, oauthMaxBody))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return say.Errorf("%s 返回 %s", u, res.Status)
	}
	return json.Unmarshal(body, out)
}

// ---- 用第三方账号注册 ----

// signupCeremony 是这个浏览器正在注册的第三方账号，没有或者过期了返回 nil。
func (s *Server) signupCeremony(r *http.Request) (string, *ceremony) {
	c, err := r.Cookie(oauthCookie)
	if err != nil {
		return "", nil
	}
	cer := s.cer.peek(c.Value)
	if cer == nil || cer.kind != "signup" {
		return "", nil
	}
	return c.Value, cer
}

func (s *Server) renderSignup(w http.ResponseWriter, r *http.Request, status int, cer *ceremony, username, email, invite string, errs map[string]string) {
	in := cer.ident
	d := views.OAuthSignupData{
		Provider: cer.provider, Login: in.Login, Username: username, Next: cer.next, Errors: errs, Invite: invite,
	}
	mode, err := s.svc.RegisterMode(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.NeedInvite = mode == forum.RegisterInvite && !s.openSignup(cer.provider)
	if in.EmailOK {
		d.Email = in.Email
	} else {
		d.NeedEmail, d.EmailValue = true, email
	}
	s.render(w, r, status, views.OAuthSignupPage(s.page(r, i18n.T(r.Context(), "oauth.signup_heading")), d))
}

// oauthSignupForm 是 GET /oauth/signup：第三方账号还没注册，填个用户名（对方没给验证过的邮箱时还要填邮箱）。
func (s *Server) oauthSignupForm(w http.ResponseWriter, r *http.Request) {
	noTrace(w)
	if currentUser(r.Context()) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	_, cer := s.signupCeremony(r)
	if cer == nil {
		oauthBack(w, r, false, "/", "expired")
		return
	}
	s.renderSignup(w, r, http.StatusOK, cer, cer.name, cer.ident.Email, pendingInvite(w, r), nil)
}

// oauthSignup 是 POST /oauth/signup：建账号、绑定、登录。
func (s *Server) oauthSignup(w http.ResponseWriter, r *http.Request) {
	noTrace(w)
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	if currentUser(ctx) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	key, cer := s.signupCeremony(r)
	if cer == nil {
		oauthBack(w, r, false, "/", "expired")
		return
	}
	username, email, invite := r.PostFormValue("username"), r.PostFormValue("email"), postedInvite(r)
	if !s.allow(s.authLimit, r) {
		s.renderSignup(w, r, http.StatusTooManyRequests, cer, username, email, invite, map[string]string{"form": "err.rate_limited"})
		return
	}
	// 同一个公司、学校的人往往是同一个 IP，站长开了口子的就不按 IP 数。
	open := s.openSignup(cer.provider)
	if !open && s.regsFull(r) {
		s.renderSignup(w, r, http.StatusTooManyRequests, cer, username, email, invite, map[string]string{"form": "err.reg_ip"})
		return
	}
	in := *cer.ident
	in.Open = open // 按现在的设置算：填表的时候站长可能关了
	u, err := s.svc.RegisterIdentity(ctx, in, username, email, invite)
	var fe forum.FormError
	if errors.As(err, &fe) {
		if fe["form"] == "err.register_closed" {
			// 填表的时候站长关了注册。
			s.cer.take(key)
			s.setOAuthCookie(w, r, "", 0)
			code := "closed"
			if cer.provider == forum.Phone {
				code = phoneErr + code
			}
			oauthBack(w, r, false, cer.next, code)
			return
		}
		s.renderSignup(w, r, http.StatusUnprocessableEntity, cer, username, email, invite, fe)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.cer.take(key)
	s.setOAuthCookie(w, r, "", 0)
	s.regDone(r)
	forgetInvite(w, r)
	s.log.Info("用第三方账号注册", "user", u.Username, "provider", cer.provider)
	if err := s.startSession(w, r, u); err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := s.sendVerifyMail(r, u); err != nil {
		s.log.Error("生成验证邮件失败", "user", u.Username, "err", err)
	}
	s.greet(r, u.ID)
	http.Redirect(w, r, cer.next, http.StatusSeeOther)
}

// ---- 账号设置：解绑、密码 ----

// oauthUnlink 是 POST /settings/oauth/{provider}/unlink。
func (s *Server) oauthUnlink(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	provider := r.PathValue("provider")
	err := s.svc.UnlinkIdentity(ctx, currentUser(ctx), provider)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderSettings(w, r, http.StatusUnprocessableEntity, views.SettingsData{At: identityAnchor(provider)[1:], Errors: fe})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/login?unlinked="+url.QueryEscape(provider)+identityAnchor(provider), http.StatusSeeOther)
}

// setPassword 是 POST /settings/password：改密码，没有密码的人设一个。改完以后别的设备都退出，这里重新登录。
func (s *Server) setPassword(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	if !s.allowMe(s.authLimit, r) {
		s.renderSettings(w, r, http.StatusTooManyRequests, views.SettingsData{At: "password", Errors: map[string]string{"form": "err.rate_limited"}})
		return
	}
	had := u.PasswordHash != ""
	nu, err := s.svc.SetPassword(ctx, u, r.PostFormValue("password"), r.PostFormValue("new_password"))
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderSettings(w, r, http.StatusUnprocessableEntity, views.SettingsData{At: "password", Errors: fe})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.log.Info("在账号设置里改了密码", "user", u.Username, "ip", client(ctx).ip)
	if s.mailer() != nil && had {
		if m, err := s.passwordChangedMail(ctx, nu.Username, nu.Email, client(ctx).ip, s.svc.Now()); err == nil {
			s.sendMail("password_changed", nu.Username, m)
		} else {
			s.log.Error("生成密码已修改的提醒邮件失败", "err", err)
		}
	}
	if err := s.startSession(w, r, nu); err != nil {
		s.serverError(w, r, err)
		return
	}
	done := "set"
	if had {
		done = "1"
	}
	http.Redirect(w, r, "/settings/login?password="+done+"#password", http.StatusSeeOther)
}
