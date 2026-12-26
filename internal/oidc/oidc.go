// Package oidc 接站长自己的统一登录（OpenID Connect）：Keycloak、Authentik、Casdoor、Microsoft Entra 这些都是这一套。
//
// 站长只填对方的地址、ID 和密钥，其余的（去哪登录、去哪换令牌、用什么钥匙签名）从对方的说明文件里读：
// 地址后面加 /.well-known/openid-configuration。第一次有人点登录时才读，所以对方坏了不影响论坛启动。
//
// 走授权码流程加 PKCE。认人只看 ID Token：核对签名、是谁发的、是不是发给本站的、过没过期、是不是这一次登录的（nonce）。
// 核对签名用 go-oidc，不自己写。
package oidc

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"sunkenstar/internal/netguard"
	"sunkenstar/internal/say"
)

const (
	wellKnown = "/.well-known/openid-configuration"

	timeout = 10 * time.Second // 问对方一次最多等多久
	keep    = time.Hour        // 对方的说明隔多久重新读一遍
	retry   = 5 * time.Second  // 没读到的话，多久以后才再去读：对方坏了，不让每个人都等到超时
	maxBody = 1 << 20          // 对方的回答最多读多少
)

// CheckURL 检查对方的地址，返回整理过的样子：去掉末尾的斜杠，把整个说明文件的地址抄过来的也认。
// 密钥要发给它，所以要 https；连本机、内网、同一个 Docker 网络里的可以用 http。
func CheckURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !webURL(u) || strings.ContainsFunc(s, unicode.IsSpace) {
		return "", say.New("地址要写成 https://sso.example.com 这样")
	}
	if !safe(u) {
		return "", say.New("连外面的服务要用 https，不然密钥会明文传出去")
	}
	return strings.TrimRight(strings.TrimSuffix(strings.TrimRight(s, "/"), wellKnown), "/"), nil
}

func webURL(u *url.URL) bool {
	return u.Host != "" && (u.Scheme == "https" || u.Scheme == "http") && !netguard.BlockedHost(u.Hostname())
}

// safe 说明往这里发密钥不会在半路上被人看见。
func safe(u *url.URL) bool { return u.Scheme == "https" || netguard.Local(u.Hostname()) }

// 没接上的几种原因。
const (
	WhyNet    = "net"    // 连不上、等太久、证书不对
	WhyMoved  = "moved"  // 那个地址会跳到别处，Msg 是跳到哪
	WhyNone   = "none"   // 那个地址下面没有说明文件
	WhyIssuer = "issuer" // 对方说自己的地址不是这个，Msg 是它说的
	WhyURL    = "url"    // 说明文件里给的接口地址不能用，Msg 是那个地址
	WhyAlg    = "alg"    // 只会用共享的密钥签名，没有公钥可以核对
	WhyToken  = "token"  // 换令牌的接口不对
	WhyAuth   = "auth"   // 不认这个 ID 和密钥
)

// Error 是没接上的原因，Msg 是对方的原话（截断）。
type Error struct {
	Why    string
	Status int
	Msg    string
}

func (e *Error) Error() string {
	s := "oidc: " + e.Why
	if e.Status > 0 {
		s += " (HTTP " + strconv.Itoa(e.Status) + ")"
	}
	if e.Msg != "" {
		s += ": " + e.Msg
	}
	return s
}

// clip 整理对方的原话：去掉换行这些，太长的截断。
func clip(s string) string {
	s = strings.Join(strings.FieldsFunc(strings.ToValidUTF8(s, ""), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}

func netError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err // 不要地址，只留原因
	}
	return &Error{Why: WhyNet, Msg: clip(err.Error())}
}

// Config 是站长填的。
type Config struct {
	Issuer   string // 对方的地址，CheckURL 整理过的
	ID       string
	Secret   string
	Callback string // 登录完跳回来的地址
}

// Client 是接好的一家。
type Client struct {
	Config
	HTTP *http.Client

	mu     sync.Mutex // 同一时间只有一个人去读说明
	now    atomic.Pointer[site]
	failed error // 上次没读到的原因
	tried  time.Time
}

// New 建一个，不会去连对方。agent 是 User-Agent。
func New(c Config, agent string) *Client {
	return &Client{Config: c, HTTP: &http.Client{
		Transport: transport{agent},
		Timeout:   timeout,
		// 不跟着跳转走：请求里带着密钥。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// transport 给每个请求加上 User-Agent，回答太长的截断。地址有站长填的、也有对方给的，所以要过 netguard。
type transport struct{ agent string }

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", t.agent)
	res, err := netguard.Default.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	res.Body = struct {
		io.Reader
		io.Closer
	}{io.LimitReader(res.Body, maxBody), res.Body}
	return res, nil
}

// site 是从对方的说明里读出来的，建好以后只有 style 会变。
type site struct {
	conf     oauth2.Config
	styles   []oauth2.AuthStyle // 换令牌时密钥可以怎么带，前面的先试
	style    atomic.Int32       // 试出来的那一种，以后先用它；0 是还没试过
	provider *gooidc.Provider
	verifier *gooidc.IDTokenVerifier
	keys     string // 公钥在哪
	at       time.Time
}

// site 是对方的说明。读过的先用着，一小时读一遍；读不到就接着用旧的。
func (c *Client) site(ctx context.Context) (*site, error) {
	fresh := func() *site {
		if x := c.now.Load(); x != nil && time.Since(x.at) < keep {
			return x
		}
		return nil
	}
	if x := fresh(); x != nil {
		return x, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if x := fresh(); x != nil {
		return x, nil
	}
	if c.failed == nil || time.Since(c.tried) >= retry {
		// 别的人也在等这个结果，点登录的那个人关了页面也要读完。
		x, err := c.discover(context.WithoutCancel(ctx))
		c.failed, c.tried = err, time.Now()
		if err == nil {
			c.now.Store(x)
			return x, nil
		}
	}
	if x := c.now.Load(); x != nil {
		return x, nil
	}
	return nil, c.failed
}

// asymmetric 是能用公钥核对的签名。HS256 这些用的是共享的密钥，不收。
var asymmetric = []string{
	gooidc.RS256, gooidc.RS384, gooidc.RS512, gooidc.ES256, gooidc.ES384, gooidc.ES512,
	gooidc.PS256, gooidc.PS384, gooidc.PS512, gooidc.EdDSA,
}

func (c *Client) discover(ctx context.Context) (*site, error) {
	body, err := c.get(ctx, c.Issuer+wellKnown)
	if err != nil {
		return nil, err
	}
	var d struct {
		gooidc.ProviderConfig
		Auth   []string `json:"token_endpoint_auth_methods_supported"`
		Scopes []string `json:"scopes_supported"`
	}
	if err := json.Unmarshal(body, &d); err != nil || d.IssuerURL == "" {
		return nil, &Error{Why: WhyNone}
	}
	// 只差末尾一个斜杠的算一样（Authentik 的带斜杠）。核对 ID Token 时用对方自己写的。
	if strings.TrimRight(d.IssuerURL, "/") != c.Issuer {
		return nil, &Error{Why: WhyIssuer, Msg: clip(d.IssuerURL)}
	}
	for _, x := range []struct {
		url         string
		must, plain bool // 必须有；浏览器去的，http 也行
	}{{d.AuthURL, true, true}, {d.TokenURL, true, false}, {d.JWKSURL, true, false}, {d.UserInfoURL, false, false}} {
		if x.url == "" && !x.must {
			continue
		}
		if u, err := url.Parse(x.url); err != nil || !webURL(u) || !x.plain && !safe(u) {
			return nil, &Error{Why: WhyURL, Msg: clip(x.url)}
		}
	}
	if all := d.Algorithms; len(all) > 0 {
		d.Algorithms = slices.DeleteFunc(slices.Clone(all), func(a string) bool { return !slices.Contains(asymmetric, a) })
		if len(d.Algorithms) == 0 {
			return nil, &Error{Why: WhyAlg, Msg: clip(strings.Join(all, ", "))}
		}
	}
	x := &site{keys: d.JWKSURL, at: time.Now(), conf: oauth2.Config{
		ClientID: c.ID, ClientSecret: c.Secret, RedirectURL: c.Callback,
		Endpoint: oauth2.Endpoint{AuthURL: d.AuthURL, TokenURL: d.TokenURL},
		Scopes:   []string{gooidc.ScopeOpenID},
	}}
	for _, s := range []string{"email", "profile"} {
		// 有的不认的范围会直接报错，对方列了支持哪些就只要那几个。
		if len(d.Scopes) == 0 || slices.Contains(d.Scopes, s) {
			x.conf.Scopes = append(x.conf.Scopes, s)
		}
	}
	// 没写支持哪几种的，按规范是放在请求头里。有的只认其中一种，两种都列着也不一定都行，所以都留着试。
	if len(d.Auth) == 0 || slices.Contains(d.Auth, "client_secret_basic") {
		x.styles = append(x.styles, oauth2.AuthStyleInHeader)
	}
	if len(d.Auth) == 0 || slices.Contains(d.Auth, "client_secret_post") {
		x.styles = append(x.styles, oauth2.AuthStyleInParams)
	}
	if len(x.styles) == 0 {
		x.styles = []oauth2.AuthStyle{oauth2.AuthStyleInHeader, oauth2.AuthStyleInParams}
	}
	// 公钥是以后要用时才去拿的，不能用这次请求的 ctx：它很快就结束了。
	x.provider = d.NewProvider(gooidc.ClientContext(context.Background(), c.HTTP))
	x.verifier = x.provider.Verifier(&gooidc.Config{ClientID: c.ID})
	return x, nil
}

func (c *Client) get(ctx context.Context, addr string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, netError(err)
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, netError(err)
	}
	defer res.Body.Close()
	if to, err := res.Location(); err == nil && res.StatusCode/100 == 3 {
		return nil, &Error{Why: WhyMoved, Status: res.StatusCode, Msg: clip(strings.TrimSuffix(to.String(), wellKnown))}
	}
	if res.StatusCode != http.StatusOK {
		return nil, &Error{Why: WhyNone, Status: res.StatusCode}
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, netError(err)
	}
	return body, nil
}

// exchange 用授权码换令牌。密钥怎么带，对方不认就换另一种再试，试出来的记住。
func (x *site) exchange(ctx context.Context, code, verifier string) (tok *oauth2.Token, err error) {
	styles := x.styles
	if s := oauth2.AuthStyle(x.style.Load()); s != 0 && s != styles[0] {
		styles = []oauth2.AuthStyle{s, styles[0]}
	}
	for _, s := range styles {
		conf := oauth2.Config{ClientID: x.conf.ClientID, ClientSecret: x.conf.ClientSecret, RedirectURL: x.conf.RedirectURL, Endpoint: x.conf.Endpoint}
		conf.Endpoint.AuthStyle = s
		if tok, err = conf.Exchange(ctx, code, oauth2.VerifierOption(verifier)); !badClient(err) {
			var re *oauth2.RetrieveError
			if err == nil || errors.As(err, &re) && re.ErrorCode != "" {
				x.style.Store(int32(s))
			}
			return tok, err
		}
	}
	return nil, err
}

// badClient 说明对方不认 ID 和密钥（或者不认这种带法）。
func badClient(err error) bool {
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) {
		return false
	}
	return re.ErrorCode == "invalid_client" || re.ErrorCode == "unauthorized_client" ||
		re.ErrorCode == "" && re.Response != nil && re.Response.StatusCode == http.StatusUnauthorized
}

// AuthURL 是去对方那里登录的地址。state、nonce、verifier 每次登录都要新出。
func (c *Client) AuthURL(ctx context.Context, state, nonce, verifier string) (string, error) {
	x, err := c.site(ctx)
	if err != nil {
		return "", err
	}
	return x.conf.AuthCodeURL(state, gooidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), nil
}

// User 是对方告诉我们的这个人。
type User struct {
	Subject  string // 对方那里不会变的用户 ID，只在这一家里不重复
	Username string // 登录名，有的是邮箱的样子
	Name     string // 显示的名字
	Email    string
	EmailOK  bool // 对方说验证过这个邮箱

	InfoErr error // 想多读一点他的资料没读成，不影响登录
}

// claims 是 ID Token 和用户信息接口里我们看的几项。
type claims struct {
	Subject  string `json:"sub"`
	Email    string `json:"email"`
	Verified any    `json:"email_verified"` // 一般是 true/false，也有写成字符串的
	Username string `json:"preferred_username"`
	Nickname string `json:"nickname"`
	Name     string `json:"name"`
	Party    string `json:"azp"` // 发给谁的，aud 里有好几个时用来分清
}

func (u *User) take(c claims) {
	if c.Email != "" && !u.EmailOK {
		u.Email, u.EmailOK = c.Email, c.Verified == true || c.Verified == "true"
	}
	if u.Username == "" {
		u.Username = c.Username
	}
	if u.Name == "" {
		u.Name = c.Name
	}
	if u.Name == "" {
		u.Name = c.Nickname
	}
}

// Finish 用授权码换回这个人是谁。
func (c *Client) Finish(ctx context.Context, code, nonce, verifier string) (*User, error) {
	x, err := c.site(ctx)
	if err != nil {
		return nil, err
	}
	ctx = gooidc.ClientContext(ctx, c.HTTP)
	tok, err := x.exchange(ctx, code, verifier)
	if err != nil {
		return nil, say.Errorf("换访问令牌：%w", err)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return nil, say.New("对方没有给 ID Token，在那边建应用时协议要选 OpenID Connect")
	}
	id, err := x.verifier.Verify(ctx, raw)
	if err != nil {
		return nil, say.Errorf("核对 ID Token：%w", err)
	}
	var cl claims
	if err := id.Claims(&cl); err != nil {
		return nil, say.Errorf("核对 ID Token：%w", err)
	}
	switch {
	case nonce == "" || subtle.ConstantTimeCompare([]byte(id.Nonce), []byte(nonce)) != 1:
		return nil, say.New("ID Token 不是这一次登录的（nonce 对不上）")
	case len(id.Audience) > 1 && cl.Party != "" && cl.Party != c.ID:
		return nil, say.New("ID Token 是发给别的应用的")
	case id.Subject == "":
		return nil, say.New("对方没有返回用户 ID")
	}
	u := &User{Subject: id.Subject}
	u.take(cl)
	if (!u.EmailOK || u.Username == "") && x.provider.UserInfoEndpoint() != "" {
		// 有的不把邮箱和名字放在 ID Token 里，要另外问。
		var more claims
		info, err := x.provider.UserInfo(ctx, oauth2.StaticTokenSource(tok))
		if err == nil {
			err = info.Claims(&more)
		}
		if err == nil && more.Subject != id.Subject {
			err = say.New("用户信息接口说的是另一个人")
		}
		if err == nil {
			u.take(more)
		} else {
			u.InfoErr = err
		}
	}
	return u, nil
}

// Check 是存下来以前先试一次：读说明、看有没有公钥，再拿一个假的授权码去换令牌。
// 对方说"授权码不对"就是认了 ID 和密钥，说"不认识你"就是填错了。出错时返回 *Error。
func (c *Client) Check(ctx context.Context) error {
	x, err := c.discover(ctx)
	if err != nil {
		return err
	}
	body, err := c.get(ctx, x.keys)
	if err != nil {
		var e *Error
		if errors.As(err, &e) && e.Why != WhyNet {
			return &Error{Why: WhyURL, Status: e.Status, Msg: clip(x.keys)}
		}
		return err
	}
	var set struct {
		Keys []struct {
			Kind string `json:"kty"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &set); err != nil {
		return &Error{Why: WhyURL, Msg: clip(x.keys)}
	}
	usable := false
	for _, k := range set.Keys {
		usable = usable || k.Kind != "" && k.Kind != "oct"
	}
	if !usable {
		return &Error{Why: WhyAlg}
	}
	_, err = x.exchange(gooidc.ClientContext(ctx, c.HTTP), "sunkenstar-check", oauth2.GenerateVerifier())
	var re *oauth2.RetrieveError
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &re):
		return netError(err)
	case badClient(err):
		msg := re.ErrorDescription
		if msg == "" {
			msg = re.ErrorCode
		}
		return &Error{Why: WhyAuth, Status: status(re), Msg: clip(msg)}
	case re.ErrorCode == "" && (status(re) == http.StatusNotFound || status(re) >= 500 || status(re)/100 == 3):
		return &Error{Why: WhyToken, Status: status(re), Msg: clip(x.conf.Endpoint.TokenURL)}
	}
	return nil // 对方认了 ID 和密钥，只是授权码是假的
}

func status(re *oauth2.RetrieveError) int {
	if re.Response == nil {
		return 0
	}
	return re.Response.StatusCode
}
