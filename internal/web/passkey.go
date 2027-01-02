package web

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// Passkey（WebAuthn）登录。两步走，每步都是页面脚本调用的 JSON 接口：
//
//  1. 先要一份"题目"（options）：服务器出一个随机挑战，记在内存里，用一个短期 Cookie 对应上这个浏览器；
//  2. 浏览器让用户按指纹、看面容或者输设备密码，用设备里的私钥签名，把结果发回来，服务器用存着的公钥验证。
//
// 添加 Passkey 要先登录，并且再输一次密码（会话被盗时，别人不能偷偷加一个 Passkey 长期登录）。
// 登录用"可发现凭据"：不用先填用户名，浏览器列出这个站存过的 Passkey，选一个就行。
//
// RP ID（Passkey 绑定的域名）取对外地址 SUNKENSTAR_BASE_URL 的域名，没填时取请求的 Host。
// 浏览器只在 HTTPS 页面（或者 localhost）上提供 Passkey，RP ID 也不能是 IP，这些情况下页面不显示 Passkey 的入口。

const (
	waCookie     = "sunkenstar_wa"
	waTTL        = 5 * time.Minute
	waMaxPending = 10000    // 内存里最多同时记多少个没完成的挑战
	waMaxBody    = 64 << 10 // 浏览器发回来的凭据最多多大
	waCacheHosts = 16       // 没填对外地址时，按 Host 缓存的 WebAuthn 配置最多几个
)

// ceremony 是一次没完成的操作：Passkey 的添加和登录，第三方登录（见 oauth.go），两步验证（见 twofactor.go）。
type ceremony struct {
	kind string // add、login（Passkey）；oauth（去第三方网站登录）、signup（第三方账号还没注册，等着填用户名）；
	// 2fa（过了第一步，等着填验证码）、2fa-setup（正在打开两步验证）；sms（发了短信，等着填验证码）
	userID int    // 添加 Passkey、绑定第三方账号的人
	name   string // 添加时起的名字；注册时推荐的用户名
	next   string // 登录以后去哪
	data   webauthn.SessionData
	exp    time.Time // 没填时 put 设成 5 分钟以后

	provider string          // 第三方网站
	verifier string          // PKCE 的 code_verifier
	nonce    string          // 统一登录：ID Token 里要带着它，证明是这一次登录的
	ident    *forum.Identity // 注册时：对方网站给的用户信息

	secret string // 两步验证：给他扫的密钥，还没存
	pwHash string // 过第一步时的密码哈希：中间改了密码的要从头登录
	note   string // 验证码页上先说的一句话
	tries  int    // 填错了几次（只在 strike 和 guess 里改）

	phone string // 短信验证码发到哪（11 位）。验证码放在 secret 里
	sends int    // 发了几条（只在 renew 里改）
}

type ceremonies struct {
	mu sync.Mutex
	m  map[string]*ceremony
}

func (c *ceremonies) put(cer *ceremony) (string, bool) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", false
	}
	key := base64.RawURLEncoding.EncodeToString(b)
	now := time.Now()
	if cer.exp.IsZero() {
		cer.exp = now.Add(waTTL)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]*ceremony{}
	}
	if len(c.m) >= waMaxPending {
		for k, v := range c.m {
			if now.After(v.exp) {
				delete(c.m, k)
			}
		}
		if len(c.m) >= waMaxPending {
			return "", false
		}
	}
	c.m[key] = cer
	return key, true
}

// take 取出并删掉一个挑战（只能用一次）。过期的当作没有。
func (c *ceremonies) take(key string) *ceremony {
	c.mu.Lock()
	defer c.mu.Unlock()
	cer := c.m[key]
	delete(c.m, key)
	if cer == nil || time.Now().After(cer.exp) {
		return nil
	}
	return cer
}

// peek 看一眼还没过期的挑战，不删。
func (c *ceremonies) peek(key string) *ceremony {
	c.mu.Lock()
	defer c.mu.Unlock()
	cer := c.m[key]
	if cer == nil || time.Now().After(cer.exp) {
		return nil
	}
	return cer
}

// guess 核对短信验证码。对了就取出来（只能用一次），不对记一次，满了 max 次就作废；again 说还能不能再填。
// 在锁里比也在锁里记：同时发来一堆，也只能猜这么多次。
func (c *ceremonies) guess(key, code string, max int) (cer *ceremony, again bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cer = c.m[key]
	if cer == nil || cer.secret == "" || time.Now().After(cer.exp) {
		return nil, false
	}
	if subtle.ConstantTimeCompare([]byte(cer.secret), []byte(code)) == 1 {
		delete(c.m, key)
		return cer, false
	}
	if cer.tries++; cer.tries >= max {
		delete(c.m, key)
		return nil, false
	}
	return nil, true
}

// renew 在又发了一条短信以后延长时间，记下多发了一条。别的请求手里可能正拿着原来那份，所以复制一份再改。
func (c *ceremonies) renew(key string, exp time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	cer := c.m[key]
	if cer == nil {
		return false
	}
	cp := *cer
	cp.exp = exp
	cp.sends++
	c.m[key] = &cp
	return true
}

// cleanup 删掉过期的挑战（每小时的后台任务调用）。
func (c *ceremonies) cleanup() {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, v := range c.m {
		if now.After(v.exp) {
			delete(c.m, k)
		}
	}
}

// waUser 让 go-webauthn 认识我们的用户。
type waUser struct {
	u      *ent.User
	handle []byte
	creds  []webauthn.Credential
}

func (w *waUser) WebAuthnID() []byte                         { return w.handle }
func (w *waUser) WebAuthnName() string                       { return w.u.Username }
func (w *waUser) WebAuthnDisplayName() string                { return w.u.Username }
func (w *waUser) WebAuthnCredentials() []webauthn.Credential { return w.creds }

func newWAUser(u *ent.User, handle []byte, pks []*ent.Passkey) (*waUser, error) {
	wu := &waUser{u: u, handle: handle}
	for _, pk := range pks {
		var c webauthn.Credential
		if err := json.Unmarshal([]byte(pk.Data), &c); err != nil {
			return nil, err
		}
		wu.creds = append(wu.creds, c)
	}
	return wu, nil
}

// webAuthn 返回这个请求用的 WebAuthn 配置；这个地址上用不了 Passkey 时返回 nil。
func (s *Server) webAuthn(r *http.Request) *webauthn.WebAuthn {
	scheme, host := "http", r.Host
	if s.baseURL() != "" {
		u, err := url.Parse(s.baseURL())
		if err != nil {
			return nil
		}
		scheme, host = u.Scheme, u.Host
	} else if client(r.Context()).https {
		scheme = "https"
	}
	id := (&url.URL{Host: host}).Hostname()
	if protocol.ValidateRPID(id) != nil {
		return nil // 空的、IP 地址
	}
	if scheme != "https" && id != "localhost" && !strings.HasSuffix(id, ".localhost") {
		return nil // 浏览器只在安全的页面上提供 Passkey
	}
	origin := scheme + "://" + host
	if v, ok := s.waCache.Load(origin); ok {
		return v.(*webauthn.WebAuthn)
	}
	name := s.site().Name
	if name == "" {
		name = i18n.T(r.Context(), "site.name")
	}
	wa, err := webauthn.New(&webauthn.Config{
		RPID:          id,
		RPDisplayName: name,
		RPOrigins:     []string{origin},
		Timeouts: webauthn.TimeoutsConfig{
			Login:        webauthn.TimeoutConfig{Enforce: true, Timeout: waTTL, TimeoutUVD: waTTL},
			Registration: webauthn.TimeoutConfig{Enforce: true, Timeout: waTTL, TimeoutUVD: waTTL},
		},
	})
	if err != nil {
		s.log.Warn("Passkey 配置无效", "origin", origin, "err", err)
		return nil
	}
	// Host 是请求带来的，不能无限缓存。
	s.waMu.Lock()
	if s.waHosts < waCacheHosts {
		s.waHosts++
		s.waCache.Store(origin, wa)
	}
	s.waMu.Unlock()
	return wa
}

// passkeyErr 回一条给页面脚本显示的错误。
func (s *Server) passkeyErr(w http.ResponseWriter, r *http.Request, status int, key string) {
	writeJSON(w, status, map[string]string{"error": i18n.T(r.Context(), key)})
}

// formErrKey 取 FormError 里的第一条（按 form、password、name 的顺序），没有时返回空。
func formErrKey(err error) string {
	var fe forum.FormError
	if !errors.As(err, &fe) {
		return ""
	}
	for _, k := range []string{"form", "password", "name"} {
		if v := fe[k]; v != "" {
			return v
		}
	}
	for _, v := range fe {
		return v
	}
	return ""
}

func (s *Server) putCeremony(w http.ResponseWriter, r *http.Request, cer *ceremony) bool {
	key, ok := s.cer.put(cer)
	if !ok {
		s.passkeyErr(w, r, http.StatusServiceUnavailable, "err.rate_limited")
		return false
	}
	http.SetCookie(w, &http.Cookie{
		Name: waCookie, Value: key, Path: "/", MaxAge: int(waTTL.Seconds()),
		HttpOnly: true, Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
	return true
}

// takeCeremony 取出这个浏览器上一步记下的挑战（用过就删，Cookie 也清掉）。
func (s *Server) takeCeremony(w http.ResponseWriter, r *http.Request, kind string) *ceremony {
	c, err := r.Cookie(waCookie)
	if err != nil {
		return nil
	}
	http.SetCookie(w, &http.Cookie{
		Name: waCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
	cer := s.cer.take(c.Value)
	if cer == nil || cer.kind != kind {
		return nil
	}
	return cer
}

// ---- 账号设置 ----

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var d views.SettingsData
	// 刚做完的事（跳回来时带在地址里）。
	switch {
	case q.Get("added") == "1":
		d.At, d.Notice = "passkeys", "passkey.added"
	case q.Get("removed") == "1":
		d.At, d.Notice = "passkeys", "passkey.removed"
	case q.Get("password") == "1":
		d.At, d.Notice = "password", "password.changed"
	case q.Get("password") == "set":
		d.At, d.Notice = "password", "password.set_done"
	case q.Get("2fa") == "off":
		d.At, d.Notice = "twofactor", "2fa.off_done"
	case q.Get("2fa") == "recovery":
		d.At, d.Notice = "twofactor", "2fa.recovery_used"
	case q.Get("device") == "out":
		d.At, d.Notice = "devices", "device.out_done"
	case q.Get("app") == "out":
		d.At, d.Notice = "apps", "grant.dropped"
	case views.CardNotices[q.Get("app")] != "":
		d.At, d.Notice = "apps", views.CardNotices[q.Get("app")]
	case q.Get("device") == "others":
		d.At, d.Notice = "devices", "device.others_done"
	case q.Get("dm") == "1":
		d.At, d.Notice = "privacy", "settings.dm_saved"
	case q.Get("notice") == "1":
		d.At, d.Notice = "notice", "settings.dm_saved"
	case q.Get("unblocked") == "1":
		d.At, d.Notice = "blocked", "block.undone"
	case q.Get("linked") == forum.Phone:
		d.At, d.Notice, d.NoticeSite = "phone", "oauth.linked", forum.Phone
	case q.Get("unlinked") == forum.Phone:
		d.At, d.Notice, d.NoticeSite = "phone", "oauth.unlinked", forum.Phone
	case slices.Contains(forum.Providers, q.Get("linked")):
		d.At, d.Notice, d.NoticeSite = "oauth", "oauth.linked", q.Get("linked")
	case slices.Contains(forum.Providers, q.Get("unlinked")):
		d.At, d.Notice, d.NoticeSite = "oauth", "oauth.unlinked", q.Get("unlinked")
	case q.Get("confirmed") == "1":
		d.At, d.Notice = "oauth", "confirm.oauth_ready"
	case oauthErrs[q.Get("e")] != "":
		d.At = "oauth"
		if strings.HasPrefix(q.Get("e"), phoneErr) {
			d.At = "phone"
		}
		d.Errors = map[string]string{"form": oauthErrs[q.Get("e")]}
	}
	s.renderSettings(w, r, http.StatusOK, d)
}

// renderSettings 显示账号设置里的一页：地址里写了哪一页就是哪一页；表单没通过时是那一节（d.At）所在的那一页。
func (s *Server) renderSettings(w http.ResponseWriter, r *http.Request, status int, d views.SettingsData) {
	ctx := r.Context()
	d.Tab = views.SettingsTabOf(d.At)
	for _, t := range views.SettingsTabs {
		if r.URL.Path == "/settings/"+string(t) {
			d.Tab = t
		}
	}
	title := i18n.T(ctx, "settings.heading")
	if d.Tab != views.SetAccount {
		title = i18n.T(ctx, "settings.tab."+string(d.Tab))
	}
	u := currentUser(ctx)
	var err error
	if d.Blocked, err = s.svc.BlockList(ctx, u.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Rename, err = s.svc.RenameRule(ctx, u); err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Loc = s.svc.Zone()
	if d.Passkeys, err = s.svc.Passkeys(ctx, u.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.TwoFactor, err = s.svc.TwoFactor(ctx, u.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Devices, d.MoreDevices, err = s.svc.Devices(ctx, u.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if x := currentSession(ctx); x != nil {
		d.Device = x.ID
	}
	if d.Grants, err = s.svc.Grants(ctx, u.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.ProfileCards, err = s.svc.ProfileCards(ctx, u.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.HiddenApps, err = s.svc.HiddenApps(ctx, u.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if s.mailer() != nil {
		set, err := s.svc.MailNotes(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		days, err := s.svc.DigestDays(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.NoticeMail, d.DigestDays = set.On, days
	}
	if on, err := s.svc.PushOn(ctx); err != nil {
		s.serverError(w, r, err)
		return
	} else if on {
		keys, err := s.svc.PushKeys(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if d.PushCount, err = s.svc.CountPush(ctx, u.ID); err != nil {
			s.serverError(w, r, err)
			return
		}
		d.PushKey = keys.Public()
	}
	d.PasskeyOK = s.webAuthn(r) != nil
	d.HasPassword = u.PasswordHash != ""
	d.MaxPasskeys = forum.MaxPasskeys
	ids, err := s.svc.Identities(ctx, u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Phone.Enabled = s.ext().sms != nil
	for _, id := range ids {
		if id.Provider == forum.Phone {
			d.Phone.Linked = id
		}
	}
	// 配好了的网站都列出来；配置里去掉了的网站，绑过的人还能看到、能解绑。
	for _, name := range forum.Providers {
		row := views.OAuthRow{Provider: name, Enabled: s.ext().oauth[name] != nil}
		for _, id := range ids {
			if id.Provider == name {
				row.Linked = id
				if x, err := s.ext().cfg.OIDC(); name == forum.OIDC && err == nil && x != nil {
					row.Moved = forum.OIDCMoved(id.Subject, x.Issuer)
				}
			}
		}
		if row.Enabled || row.Linked != nil {
			d.OAuth = append(d.OAuth, row)
		}
	}
	s.render(w, r, status, views.SettingsPage(s.page(r, title), d))
}

// passkeyOptions 是 POST /settings/passkeys/options：确认密码和名字，出一道添加 Passkey 的题。
// 没开 JS 时（表单直接提交过来）重新显示设置页，说明要开 JS。
func (s *Server) passkeyOptions(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	if !strings.Contains(r.Header.Get("Accept"), "application/json") {
		s.renderSettings(w, r, http.StatusBadRequest, views.SettingsData{At: "passkeys", Errors: map[string]string{"form": "err.passkey_js"}, Name: r.PostFormValue("name")})
		return
	}
	wa := s.webAuthn(r)
	if wa == nil {
		s.passkeyErr(w, r, http.StatusBadRequest, "passkey.unavailable")
		return
	}
	if !s.allowMe(s.authLimit, r) {
		s.passkeyErr(w, r, http.StatusTooManyRequests, "err.rate_limited")
		return
	}
	if err := s.svc.CheckPassword(u, r.PostFormValue("password")); err != nil {
		if key := formErrKey(err); key != "" {
			s.passkeyErr(w, r, http.StatusUnprocessableEntity, key)
		} else {
			s.serverError(w, r, err)
		}
		return
	}
	name, err := s.svc.CanAddPasskey(ctx, u, r.PostFormValue("name"))
	if key := formErrKey(err); key != "" {
		s.passkeyErr(w, r, http.StatusUnprocessableEntity, key)
		return
	} else if err != nil {
		s.serverError(w, r, err)
		return
	}
	// 打开了两步验证的人还要输验证码：Passkey 登录不用验证码，不能让人用它绕过去。
	// 放在别的检查后面，免得名字填错了还白白用掉一个验证码。
	if !s.passkeyCode(w, r, u) {
		return
	}
	wu, err := s.waUserOf(r, u)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	creation, sd, err := wa.BeginRegistration(wu,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		}),
		webauthn.WithExclusions(webauthn.Credentials(wu.creds).CredentialDescriptors()),
		webauthn.WithExtensions(webauthn.WithExtensionCredProps()),
	)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !s.putCeremony(w, r, &ceremony{kind: "add", userID: u.ID, name: name, data: *sd}) {
		return
	}
	writeJSON(w, http.StatusOK, creation)
}

// passkeyCode 在添加 Passkey 前核对验证码（没打开两步验证的不用）。没通过时已经回了错误，返回 false。
func (s *Server) passkeyCode(w http.ResponseWriter, r *http.Request, u *ent.User) bool {
	tf, err := s.svc.TwoFactor(r.Context(), u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return false
	}
	if tf == nil {
		return true
	}
	if !s.codeLimit.allow(strconv.Itoa(u.ID)) {
		s.passkeyErr(w, r, http.StatusTooManyRequests, "err.rate_limited")
		return false
	}
	_, _, err = s.svc.CheckTwoFactor(r.Context(), u.ID, r.PostFormValue("code"))
	if key := formErrKey(err); key != "" && key != "err.2fa_off" {
		s.passkeyErr(w, r, http.StatusUnprocessableEntity, key)
		return false
	} else if err != nil && key == "" {
		s.serverError(w, r, err)
		return false
	}
	return true
}

func (s *Server) waUserOf(r *http.Request, u *ent.User) (*waUser, error) {
	handle, err := s.svc.PasskeyHandle(r.Context(), u)
	if err != nil {
		return nil, err
	}
	pks, err := s.svc.Passkeys(r.Context(), u.ID)
	if err != nil {
		return nil, err
	}
	return newWAUser(u, handle, pks)
}

// passkeyAdd 是 POST /settings/passkeys：验证浏览器新生成的凭据，存下公钥。
func (s *Server) passkeyAdd(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	cer := s.takeCeremony(w, r, "add")
	if cer == nil || cer.userID != u.ID {
		s.passkeyErr(w, r, http.StatusBadRequest, "err.passkey_expired")
		return
	}
	wa := s.webAuthn(r)
	if wa == nil {
		s.passkeyErr(w, r, http.StatusBadRequest, "passkey.unavailable")
		return
	}
	wu, err := s.waUserOf(r, u)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, waMaxBody)
	cred, err := wa.FinishRegistration(wu, cer.data, r)
	if err != nil {
		s.log.Info("添加 Passkey 没通过验证", "user", u.Username, "err", err)
		s.passkeyErr(w, r, http.StatusBadRequest, "err.passkey_failed")
		return
	}
	data, err := json.Marshal(cred)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if _, err := s.svc.AddPasskey(ctx, u, base64.RawURLEncoding.EncodeToString(cred.ID), cer.name, data); err != nil {
		if key := formErrKey(err); key != "" {
			s.passkeyErr(w, r, http.StatusUnprocessableEntity, key)
		} else {
			s.serverError(w, r, err)
		}
		return
	}
	s.log.Info("添加了 Passkey", "user", u.Username, "name", cer.name)
	writeJSON(w, http.StatusOK, map[string]string{"redirect": "/settings/login?added=1#passkeys"})
}

// passkeyDelete 是 POST /settings/passkeys/{id}/delete。
func (s *Server) passkeyDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	err := s.svc.DeletePasskey(ctx, currentUser(ctx), id)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderSettings(w, r, http.StatusUnprocessableEntity, views.SettingsData{At: "passkeys", Errors: fe})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/login?removed=1#passkeys", http.StatusSeeOther)
}

// ---- 用 Passkey 登录 ----

// loginPasskeyOptions 是 POST /login/passkey/options：出一道登录的题。不限定是谁，浏览器列出这个站的 Passkey 让用户选。
func (s *Server) loginPasskeyOptions(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	wa := s.webAuthn(r)
	if wa == nil {
		s.passkeyErr(w, r, http.StatusBadRequest, "passkey.unavailable")
		return
	}
	if !s.allow(s.passkeyLimit, r) {
		s.passkeyErr(w, r, http.StatusTooManyRequests, "err.rate_limited")
		return
	}
	assertion, sd, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !s.putCeremony(w, r, &ceremony{kind: "login", next: safeNext(r.PostFormValue("next")), data: *sd}) {
		return
	}
	writeJSON(w, http.StatusOK, assertion)
}

// loginPasskey 是 POST /login/passkey：验证签名，找到 Passkey 的主人，登录。
func (s *Server) loginPasskey(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cer := s.takeCeremony(w, r, "login")
	if cer == nil {
		s.passkeyErr(w, r, http.StatusBadRequest, "err.passkey_expired")
		return
	}
	wa := s.webAuthn(r)
	if wa == nil {
		s.passkeyErr(w, r, http.StatusBadRequest, "passkey.unavailable")
		return
	}
	if !s.allow(s.authLimit, r) {
		s.passkeyErr(w, r, http.StatusTooManyRequests, "err.rate_limited")
		return
	}
	var pk *ent.Passkey
	find := func(rawID, handle []byte) (webauthn.User, error) {
		p, err := s.svc.PasskeyLogin(ctx, base64.RawURLEncoding.EncodeToString(rawID), handle)
		if err != nil {
			return nil, err
		}
		pk = p
		return newWAUser(p.Edges.User, handle, []*ent.Passkey{p})
	}
	r.Body = http.MaxBytesReader(w, r.Body, waMaxBody)
	_, cred, err := wa.FinishPasskeyLogin(find, cer.data, r)
	if err != nil {
		key := "err.passkey_failed"
		if errors.Is(err, forum.ErrNotFound) {
			key = "err.passkey_unknown"
		}
		s.log.Info("Passkey 登录没通过验证", "err", err)
		s.passkeyErr(w, r, http.StatusUnauthorized, key)
		return
	}
	u := pk.Edges.User
	if cred.Authenticator.CloneWarning {
		// 签名计数倒退了：同一个凭据可能被复制到了别的设备上。
		s.log.Warn("Passkey 的签名计数倒退，拒绝登录", "user", u.Username, "passkey", pk.ID)
		s.passkeyErr(w, r, http.StatusUnauthorized, "err.passkey_clone")
		return
	}
	if rs := s.svc.Restriction(u); rs.Ban() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": views.BannedText(ctx, &forum.BannedError{Until: rs.Until, Reason: rs.Reason})})
		return
	}
	if data, err := json.Marshal(cred); err == nil {
		if err := s.svc.TouchPasskey(ctx, pk.ID, data); err != nil {
			s.log.Warn("更新 Passkey 失败", "err", err)
		}
	}
	if err := s.startSession(w, r, u); errors.Is(err, forum.ErrLogin) {
		writeJSON(w, http.StatusOK, map[string]string{"redirect": "/login?e=2fa"}) // 和 startErr 一样
		return
	} else if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"redirect": cer.next})
}
