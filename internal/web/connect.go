package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 用论坛账号登录外接应用（见 forum.CreateApp），OAuth 2.0 授权码流程，大多数语言都有现成的库：
//
//  1. 应用把人带到 GET /oauth/authorize?client_id=…&redirect_uri=…&state=…。没登录的先登录；
//     没同意过的看到一页"某某应用想知道你是谁"，点了同意，带着授权码跳回应用。同意过、应用又没多要东西的直接跳回去；
//  2. 应用用授权码加自己的密钥到 POST /oauth/token 换一个访问令牌；
//  3. 拿访问令牌到 GET /oauth/userinfo 看来的是谁。
//
// 跳回的地址只认站长登记过的，要一个字都不差；对不上时只显示错误，绝不跳过去。
// 授权码和访问令牌只记在内存里：授权码一分钟，访问令牌一小时，论坛重启了就再登录一次。
// 访问令牌只能看这个人是谁；加减星砂这些事用应用自己的密钥去调接口，用户同意过就行，不用一直留着他的令牌。

const (
	connectCodeTTL  = time.Minute
	connectTokenTTL = time.Hour
	connectMaxState = 2000
)

// passes 是一批有期限的随机凭证，只记在内存里。
type passes[T any] struct {
	mu sync.Mutex
	m  map[string]pass[T]
}

type pass[T any] struct {
	v   T
	exp time.Time
}

func (p *passes[T]) put(v T, ttl time.Duration) (string, bool) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", false
	}
	key := base64.RawURLEncoding.EncodeToString(b)
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.m) >= waMaxPending {
		p.sweep()
	}
	if len(p.m) >= waMaxPending {
		return "", false
	}
	if p.m == nil {
		p.m = map[string]pass[T]{}
	}
	p.m[key] = pass[T]{v, time.Now().Add(ttl)}
	return key, true
}

// get 看一个凭证，once 是看完就作废。
func (p *passes[T]) get(key string, once bool) (v T, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	x, ok := p.m[key]
	if once {
		delete(p.m, key)
	}
	if !ok || time.Now().After(x.exp) {
		return v, false
	}
	return x.v, true
}

// sweep 扔掉过期的，要在锁里调用。
func (p *passes[T]) sweep() {
	now := time.Now()
	for k, x := range p.m {
		if now.After(x.exp) {
			delete(p.m, k)
		}
	}
}

func (p *passes[T]) cleanup() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sweep()
}

// connectPass 说明 user 在登录 app。授权码还要对上 redirect 和 challenge。
type connectPass struct {
	app, user           int
	redirect, challenge string
}

// connectAsk 是应用带人来登录时的那几个参数。
type connectAsk struct {
	app              *ent.App
	redirect         string
	state, challenge string
}

// connectAsk 检查参数。应用不对、跳回的地址不对时显示错误页，返回 nil：这时候不能相信那个地址。
func (s *Server) connectAsk(w http.ResponseWriter, r *http.Request, q url.Values) *connectAsk {
	bad := func(key string) *connectAsk {
		s.errorPageWith(w, r, http.StatusBadRequest, "connect.bad", key)
		return nil
	}
	a, err := s.svc.AppByClient(r.Context(), q.Get("client_id"))
	if err != nil {
		s.serverError(w, r, err)
		return nil
	}
	if a == nil {
		return bad("connect.no_app")
	}
	back, list := q.Get("redirect_uri"), forum.AppCallbacks(a)
	if back == "" && len(list) == 1 {
		back = list[0]
	}
	if !slices.Contains(list, back) {
		return bad("connect.bad_redirect")
	}
	x := &connectAsk{app: a, redirect: back, state: q.Get("state"), challenge: q.Get("code_challenge")}
	if len(x.state) > connectMaxState || len(x.challenge) > 128 {
		return bad("connect.bad_request")
	}
	if t := q.Get("response_type"); t != "code" {
		s.connectBack(w, r, x, url.Values{"error": {"unsupported_response_type"}})
		return nil
	}
	if x.challenge != "" && q.Get("code_challenge_method") != "S256" {
		s.connectBack(w, r, x, url.Values{"error": {"invalid_request"}, "error_description": {"code_challenge_method must be S256"}})
		return nil
	}
	return x
}

// connectBack 带着结果跳回应用。用一页 <meta refresh> 跳，不用 303：人可能是刚提交了登录或者同意的表单过来的，
// 页面的 form-action 只准跳到本站，浏览器会把整条跳转链拦下。
func (s *Server) connectBack(w http.ResponseWriter, r *http.Request, x *connectAsk, out url.Values) {
	u, err := url.Parse(x.redirect)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	q := u.Query()
	for k, v := range out {
		q[k] = v
	}
	if x.state != "" {
		q.Set("state", x.state)
	}
	u.RawQuery = q.Encode()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	var buf bytes.Buffer
	if err := views.ConnectBack(s.page(r, x.app.Name), x.app.Name, u.String()).Render(r.Context(), &buf); err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = buf.WriteTo(w)
}

// connectAllow 记下同意，出一个授权码跳回去。
func (s *Server) connectAllow(w http.ResponseWriter, r *http.Request, x *connectAsk) {
	u := currentUser(r.Context())
	if err := s.svc.AllowApp(r.Context(), u, x.app); err != nil {
		s.handleErr(w, r, err)
		return
	}
	code, ok := s.connectCodes.put(connectPass{app: x.app.ID, user: u.ID, redirect: x.redirect, challenge: x.challenge}, connectCodeTTL)
	if !ok {
		s.connectBack(w, r, x, url.Values{"error": {"temporarily_unavailable"}})
		return
	}
	s.connectBack(w, r, x, url.Values{"code": {code}})
}

// connect 是 GET /oauth/authorize。
func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	x := s.connectAsk(w, r, r.URL.Query())
	if x == nil {
		return
	}
	ctx := r.Context()
	g, err := s.svc.Grant(ctx, currentUser(ctx).ID, x.app.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if forum.GrantCovers(g, x.app) {
		s.connectAllow(w, r, x)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, views.ConnectPage(s.page(r, i18n.T(ctx, "connect.title", x.app.Name)), views.ConnectData{
		App: x.app, Again: g != nil, Site: s.siteName(r),
		Fields: [][2]string{
			{"client_id", x.app.ClientID}, {"redirect_uri", x.redirect}, {"state", x.state}, {"response_type", "code"},
			{"code_challenge", x.challenge}, {"code_challenge_method", "S256"},
		},
	}))
}

// connectDo 是同意页上的两个按钮 POST /oauth/authorize。
func (s *Server) connectDo(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	x := s.connectAsk(w, r, r.PostForm)
	if x == nil {
		return
	}
	if r.PostForm.Get("do") != "allow" {
		s.connectBack(w, r, x, url.Values{"error": {"access_denied"}})
		return
	}
	s.log.Info("用户同意了用论坛账号登录应用", "user", currentUser(r.Context()).Username, "app", x.app.Name)
	s.connectAllow(w, r, x)
}

// connectErr 是 OAuth 的错误格式，库都认这个。
func connectErr(w http.ResponseWriter, status int, code, desc string) {
	apiJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

// connectToken 是 POST /oauth/token：应用用授权码换访问令牌。密钥放在 Basic 认证里或者表单里都行。
func (s *Server) connectToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		connectErr(w, http.StatusBadRequest, "invalid_request", "send application/x-www-form-urlencoded")
		return
	}
	f := r.PostForm
	id, secret, basic := r.BasicAuth()
	if basic {
		// 按规范 Basic 里的两样要先做一次地址编码，解不开的当作没编码。
		if v, err := url.QueryUnescape(id); err == nil {
			id = v
		}
		if v, err := url.QueryUnescape(secret); err == nil {
			secret = v
		}
	} else {
		id, secret = f.Get("client_id"), f.Get("client_secret")
	}
	a, err := s.svc.AppOfKey(r.Context(), secret)
	if err != nil {
		s.log.Error("查外接应用失败", "err", err)
		connectErr(w, http.StatusInternalServerError, "server_error", "try again")
		return
	}
	// 密钥对的按应用算（用户都是从它那一台服务器来的），不对的按 IP 算。
	good := a != nil && subtle.ConstantTimeCompare([]byte(a.ClientID), []byte(id)) == 1
	if good && !s.appLimit.allow("t"+strconv.Itoa(-a.ID)) || !good && !s.allow(s.oauthLimit, r) {
		w.Header().Set("Retry-After", "5")
		connectErr(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many requests")
		return
	}
	if !good {
		w.Header().Set("WWW-Authenticate", `Basic realm="sunkenstar"`)
		connectErr(w, http.StatusUnauthorized, "invalid_client", "unknown client_id or wrong client_secret")
		return
	}
	if f.Get("grant_type") != "authorization_code" {
		connectErr(w, http.StatusBadRequest, "unsupported_grant_type", "only authorization_code is supported")
		return
	}
	x, ok := s.connectCodes.get(f.Get("code"), true)
	sum := sha256.Sum256([]byte(f.Get("code_verifier")))
	switch {
	case !ok || x.app != a.ID:
		connectErr(w, http.StatusBadRequest, "invalid_grant", "the code is wrong, used or older than a minute")
		return
	case f.Get("redirect_uri") != "" && f.Get("redirect_uri") != x.redirect:
		connectErr(w, http.StatusBadRequest, "invalid_grant", "redirect_uri does not match")
		return
	case x.challenge != "" && base64.RawURLEncoding.EncodeToString(sum[:]) != strings.TrimRight(x.challenge, "="):
		connectErr(w, http.StatusBadRequest, "invalid_grant", "code_verifier does not match")
		return
	}
	tok, ok := s.connectTokens.put(connectPass{app: a.ID, user: x.user}, connectTokenTTL)
	if !ok {
		connectErr(w, http.StatusServiceUnavailable, "temporarily_unavailable", "try again")
		return
	}
	apiJSON(w, http.StatusOK, map[string]any{
		"access_token": tok, "token_type": "Bearer", "expires_in": int(connectTokenTTL.Seconds()),
		"scope": strings.Join(append([]string{"profile"}, forum.GrantNeeds(a)...), " "),
	})
}

// connectUser 是 GET /oauth/userinfo：来的是谁。用户取消了同意、应用停用了，访问令牌马上失效。
func (s *Server) connectUser(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	fail := func() {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sunkenstar", error="invalid_token"`)
		connectErr(w, http.StatusUnauthorized, "invalid_token", "the access token is wrong or expired")
	}
	x, ok := s.connectTokens.get(bearer(r), false)
	if !ok {
		if !s.allow(s.oauthLimit, r) {
			connectErr(w, http.StatusTooManyRequests, "temporarily_unavailable", "too many requests")
			return
		}
		fail()
		return
	}
	a, err := s.svc.App(ctx, x.app)
	if err != nil || a.Disabled || s.svc.AppKeyLost(a) {
		fail()
		return
	}
	g, err := s.svc.Grant(ctx, x.user, x.app)
	if err != nil || g == nil {
		fail()
		return
	}
	u, err := s.svc.Member(ctx, x.user)
	if err != nil {
		fail()
		return
	}
	// 站长勾着、他也同意过的才算：站长取消勾选以后，早先发出去的令牌也看不到了。
	allowed := []string{}
	for _, x := range forum.GrantNeeds(a) {
		if forum.GrantHas(g, x) {
			allowed = append(allowed, x)
		}
	}
	m := s.memberOf(ctx, r, u)
	out := map[string]any{
		"sub": strconv.Itoa(u.ID), "preferred_username": u.Username, "picture": m.Avatar, "profile": m.URL,
		"id": m.ID, "name": m.Name, "level": m.Level, "title": m.Title, "role": m.Role, "created_at": m.CreatedAt, "allowed": allowed,
	}
	if slices.Contains(allowed, forum.ScopeEmail) && !strings.HasSuffix(u.Email, ".invalid") {
		out["email"], out["email_verified"] = u.Email, u.EmailVerified != nil && *u.EmailVerified
	}
	if slices.Contains(allowed, forum.ScopeCoins) {
		out["coins"] = u.Coins
	}
	apiJSON(w, http.StatusOK, out)
}

// memberJSON 是用户的公开资料，和个人主页上谁都看得到的一样多。
type memberJSON struct {
	ID        int       `json:"id"`
	Name      string    `json:"name"`
	URL       string    `json:"url"`
	Avatar    string    `json:"avatar"` // 图片的地址，没传过头像（或者被图片审查盖住）时是空的
	Level     int       `json:"level"`
	Title     string    `json:"title"` // 头衔
	Role      string    `json:"role"`  // member、moderator、admin
	CreatedAt time.Time `json:"created_at"`
	VIP       bool      `json:"vip"`             // 现在是不是会员，名字旁边本来就有标志
	Muted     bool      `json:"muted,omitempty"` // 现在被禁言或者封禁着
	Allowed   []string  `json:"allowed"`         // 他同意过让这个应用做的事，没同意过是空的
	Coins     *int      `json:"coins,omitempty"` // 有多少星砂，同意过 coins 的才写

	VIPUntil *time.Time `json:"vip_until,omitempty"` // 会员到什么时候，应用能给会员天数的才写
}

// picURL 是 u 的头像图片的完整地址，没有时是空的。
func (s *Server) picURL(ctx context.Context, r *http.Request, u *ent.User) string {
	src := views.AvatarImage(ctx, u)
	if strings.HasPrefix(src, "/") {
		return s.absURL(r, src)
	}
	return src
}

func (s *Server) memberOf(ctx context.Context, r *http.Request, u *ent.User) memberJSON {
	return memberJSON{
		ID: u.ID, Name: u.Username, URL: s.absURL(r, views.UserURL(u.Username)), Avatar: s.picURL(ctx, r, u),
		Level: forum.LevelOf(u.Exp).N, Title: views.TitleOf(ctx, u), Role: string(u.Role),
		CreatedAt: u.CreatedAt, VIP: forum.IsVIP(u, s.svc.Now()), Muted: s.svc.Restriction(u) != nil, Allowed: []string{},
	}
}
