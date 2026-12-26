package web_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/mail/mailtest"
)

// fakeOAuth 是假的第三方网站：发授权码、换令牌（检查密钥、回调地址和 PKCE）、返回用户信息。
type fakeOAuth struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	n      int
	codes  map[string]*fakeGrant
	tokens map[string]*fakeGrant
}

type fakeGrant struct {
	provider, challenge, redirect string
	user                          any
	emails                        any
}

func newFakeOAuth(t *testing.T) *fakeOAuth {
	f := &fakeOAuth{t: t, codes: map[string]*fakeGrant{}, tokens: map[string]*fakeGrant{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOAuth) serve(w http.ResponseWriter, r *http.Request) {
	provider, op, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	f.mu.Lock()
	defer f.mu.Unlock()
	fail := func(msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, `{"error":"invalid_grant","error_description":%q}`, msg)
	}
	switch op {
	case "token":
		_ = r.ParseForm()
		g := f.codes[r.Form.Get("code")]
		delete(f.codes, r.Form.Get("code")) // 授权码只能用一次
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		switch {
		case g == nil || g.provider != provider:
			fail("bad code")
		case r.Form.Get("client_id") != provider+"-id" || r.Form.Get("client_secret") != provider+"-secret":
			fail("bad client")
		case r.Form.Get("redirect_uri") != g.redirect:
			fail("bad redirect_uri")
		case base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge:
			fail("PKCE 对不上")
		default:
			f.n++
			tok := fmt.Sprintf("tok-%d", f.n)
			f.tokens[tok] = g
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"access_token":%q,"token_type":"bearer"}`, tok)
		}
	case "user", "emails":
		g := f.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if g == nil || g.provider != provider {
			http.Error(w, "bad token", http.StatusUnauthorized)
			return
		}
		v := g.user
		if op == "emails" {
			v = g.emails
		}
		_ = json.NewEncoder(w).Encode(v)
	default:
		http.NotFound(w, r)
	}
}

// authorize 模拟用户在对方网站上点了"同意"：检查跳过去的地址，返回跳回来的地址（站内路径）。
func (f *fakeOAuth) authorize(location string, who, emails any) string {
	f.t.Helper()
	u, err := url.Parse(location)
	if err != nil || !strings.HasPrefix(location, f.srv.URL+"/") {
		f.t.Fatalf("没有跳到第三方网站：%q", location)
	}
	provider, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	q := u.Query()
	if q.Get("client_id") != provider+"-id" || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") == "" || q.Get("state") == "" {
		f.t.Fatalf("授权地址缺参数：%s", location)
	}
	redirect := q.Get("redirect_uri")
	if redirect != "http://forum.test/oauth/"+provider+"/callback" {
		f.t.Fatalf("回调地址 %q", redirect)
	}
	f.mu.Lock()
	f.n++
	code := fmt.Sprintf("code-%d", f.n)
	f.codes[code] = &fakeGrant{provider: provider, challenge: q.Get("code_challenge"), redirect: redirect, user: who, emails: emails}
	f.mu.Unlock()
	return "/oauth/" + provider + "/callback?" + url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
}

// TestOAuth 测用第三方账号注册、登录、绑定、解绑，没有密码的账号设密码，以及各种不该通过的情况。
func TestOAuth(t *testing.T) {
	// 没配置时登录页没有第三方登录。
	plain := newEnv(t)
	if _, page := plain.do(plain.client(false), "GET", "/login", nil, nil); strings.Contains(page, "oauth-btn") {
		t.Fatal("没配置时不显示第三方登录")
	}
	if res, _ := plain.do(plain.client(false), "GET", "/oauth/github", nil, nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("没配置的网站：%d", res.StatusCode)
	}

	sites := slices.DeleteFunc(slices.Clone(forum.Providers), func(p string) bool { return p == forum.OIDC }) // 统一登录另有测试
	for _, p := range sites {
		t.Setenv("SUNKENSTAR_OAUTH_"+strings.ToUpper(p)+"_SECRET", p+"-secret")
	}
	e := newEnvArgs(t, "--base-url", "http://forum.test",
		"--oauth-github-id", "github-id", "--oauth-google-id", "google-id", "--oauth-discord-id", "discord-id",
		"--oauth-qq-id", "qq-id", "--oauth-wechat-id", "wechat-id")
	fake := newFakeOAuth(t)
	e.web.SetOAuthBase(fake.srv.URL)
	at := func(ip string) map[string]string { return map[string]string{"X-Forwarded-For": ip} }
	// start 点登录页上的按钮，返回跳到对方网站的地址。
	start := func(c *http.Client, path, ip string) string {
		t.Helper()
		res, _ := e.do(c, "GET", path, nil, at(ip))
		if res.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s：%d", path, res.StatusCode)
		}
		return res.Header.Get("Location")
	}
	where := func(res *http.Response) string { return res.Header.Get("Location") }

	admin := e.client(false)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-cat"}}, at("198.51.101.1"))
	alice := e.client(false)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-alice"}}, at("198.51.101.2"))

	// 登录页、注册页有三个按钮，带着 next。
	_, page := e.do(e.client(false), "GET", "/login?next=%2Fb%2Ftalk", nil, nil)
	for _, p := range sites {
		if !strings.Contains(page, `href="/oauth/`+p+`?next=%2Fb%2Ftalk"`) {
			t.Fatalf("登录页缺 %s 按钮", p)
		}
	}
	if !strings.Contains(page, `aria-label="用 GitHub 登录"`) {
		t.Error("几个按钮排一行时，读屏软件读整句话")
	}
	if _, page = e.do(e.client(false), "GET", "/register", nil, nil); !strings.Contains(page, `aria-label="用 Discord 注册"`) {
		t.Error("注册页有第三方注册")
	}

	// 不认识的网站 404；别的网站上的链接点过来不出发（不能替人发起绑定）。
	if res, _ := e.do(e.client(false), "GET", "/oauth/twitter", nil, nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("不认识的网站：%d", res.StatusCode)
	}
	res, _ := e.do(e.client(false), "GET", "/oauth/github?next=/x", nil, map[string]string{"Sec-Fetch-Site": "cross-site"})
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(where(res), "/login?") {
		t.Fatalf("跨站点过来：%d %s", res.StatusCode, where(res))
	}

	// ---- 用 GitHub 注册 ----
	octo := e.client(false)
	loc := start(octo, "/oauth/github?next=%2Fb%2Ftalk", "198.51.101.3")
	cb := fake.authorize(loc,
		map[string]any{"id": 1001, "login": "octo.cat", "email": nil},
		[]map[string]any{{"email": "other@example.com", "primary": false, "verified": true}, {"email": "Octo@Example.com", "primary": true, "verified": true}})
	// 换个浏览器打开回调（没有 Cookie）不行。
	if res, _ := e.do(e.client(false), "GET", cb, nil, nil); !strings.Contains(where(res), "e=expired") {
		t.Fatalf("没有 Cookie：%s", where(res))
	}
	res, _ = e.do(octo, "GET", cb, nil, at("198.51.101.3"))
	if where(res) != "/oauth/signup" {
		t.Fatalf("没注册过的 GitHub 账号去注册页：%d %s", res.StatusCode, where(res))
	}
	// 同一个回调地址不能用两次。
	if res, _ := e.do(octo, "GET", cb, nil, nil); !strings.Contains(where(res), "e=expired") {
		t.Fatalf("回调用两次：%s", where(res))
	}
	_, page = e.do(octo, "GET", "/oauth/signup", nil, nil)
	if !strings.Contains(page, `value="octocat"`) || !strings.Contains(page, "octo@example.com") || !strings.Contains(page, "来自 GitHub，已验证") ||
		!strings.Contains(page, "你用 GitHub 账号 octo.cat 登录") || strings.Contains(page, `name="email"`) {
		t.Fatalf("注册页：推荐用户名、用验证过的主邮箱：%.1500s", page)
	}
	res, page = e.do(octo, "POST", "/oauth/signup", url.Values{"username": {"x"}}, at("198.51.101.3"))
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, `value="x"`) {
		t.Fatalf("用户名不对：%d", res.StatusCode)
	}
	res, _ = e.do(octo, "POST", "/oauth/signup", url.Values{"username": {"octocat"}}, at("198.51.101.3"))
	if where(res) != "/b/talk" {
		t.Fatalf("注册以后回到原来的页面：%d %s", res.StatusCode, where(res))
	}
	ou, err := e.svc.UserByName(t.Context(), "octocat")
	if err != nil || ou.PasswordHash != "" || ou.Email != "octo@example.com" || ou.EmailVerified == nil || !*ou.EmailVerified {
		t.Fatalf("新账号：%v %+v", err, ou)
	}
	if _, page = e.do(octo, "GET", "/", nil, nil); !strings.Contains(page, `data-live="/live"`) {
		t.Fatal("注册完已经登录")
	}
	if res, _ := e.do(e.client(false), "GET", "/oauth/signup", nil, nil); !strings.Contains(where(res), "e=expired") {
		t.Fatal("没有进行中的注册时回登录页")
	}

	// ---- 再用 GitHub 登录：直接进来 ----
	octo2 := e.client(false)
	cb = fake.authorize(start(octo2, "/oauth/github?next=%2Fsettings", "198.51.101.4"), map[string]any{"id": 1001, "login": "octo.cat"}, []any{})
	res, _ = e.do(octo2, "GET", cb, nil, at("198.51.101.4"))
	if where(res) != "/settings" {
		t.Fatalf("登录：%s", where(res))
	}
	// 没有密码：设置页是"设置密码"，不要当前密码；GitHub 显示已绑定。
	_, page = e.do(octo2, "GET", "/settings/login", nil, nil)
	if !strings.Contains(page, "设置密码") || strings.Contains(page, `id="pw-current"`) || !strings.Contains(page, "已绑定 octo.cat") {
		t.Fatalf("没有密码的设置页：%.2000s", page)
	}
	// 唯一的登录方式不能解绑。
	res, page = e.do(octo2, "POST", "/settings/oauth/github/unlink", url.Values{}, nil)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "这是你唯一的登录方式，解绑以后就登不进来了") {
		t.Fatalf("解绑唯一的登录方式：%d", res.StatusCode)
	}
	// 用密码登录不行。
	if _, page = e.do(e.client(false), "POST", "/login", url.Values{"login": {"octocat"}, "password": {""}}, at("198.51.101.5")); !strings.Contains(page, "用户名或密码不对") {
		t.Fatal("没设密码时不能用密码登录")
	}
	// 设一个密码：别的设备退出，这里重新登录；然后能用密码登录、能解绑 GitHub。
	res, page = e.do(octo2, "POST", "/settings/password", url.Values{"new_password": {"short"}}, at("198.51.101.4"))
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "至少") {
		t.Fatalf("密码太短：%d", res.StatusCode)
	}
	res, _ = e.do(octo2, "POST", "/settings/password", url.Values{"new_password": {"octo-password"}}, at("198.51.101.4"))
	if where(res) != "/settings/login?password=set#password" {
		t.Fatalf("设密码：%d %s", res.StatusCode, where(res))
	}
	if _, page = e.do(octo, "GET", "/", nil, nil); strings.Contains(page, `data-live="/live"`) {
		t.Fatal("改了密码，别的设备上退出")
	}
	_, page = e.do(octo2, "GET", "/settings/login?password=set", nil, nil)
	if !strings.Contains(page, "密码设好了") || !strings.Contains(page, `id="pw-current"`) || !strings.Contains(page, "修改密码") {
		t.Fatal("设好密码以后还登录着，改密码要填当前密码")
	}
	res, page = e.do(octo2, "POST", "/settings/password", url.Values{"password": {"wrong"}, "new_password": {"octo-password-2"}}, at("198.51.101.4"))
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "密码不对") {
		t.Fatalf("当前密码不对：%d", res.StatusCode)
	}
	if res, _ := e.do(e.client(false), "POST", "/login", url.Values{"login": {"octocat"}, "password": {"octo-password"}}, at("198.51.101.6")); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("设了密码能用密码登录：%d", res.StatusCode)
	}

	// ---- Discord 没确认邮箱：要自己填 ----
	clyde := e.client(false)
	cb = fake.authorize(start(clyde, "/oauth/discord", "198.51.101.7"), map[string]any{"id": "42", "username": "clyde", "email": "clyde@example.com", "verified": false}, nil)
	if res, _ := e.do(clyde, "GET", cb, nil, nil); where(res) != "/oauth/signup" {
		t.Fatalf("Discord：%s", where(res))
	}
	if _, page = e.do(clyde, "GET", "/oauth/signup", nil, nil); !strings.Contains(page, `name="email"`) || !strings.Contains(page, `value="clyde@example.com"`) {
		t.Fatal("没确认的邮箱要自己填（先填上对方给的）")
	}
	res, page = e.do(clyde, "POST", "/oauth/signup", url.Values{"username": {"clyde"}, "email": {"alice@example.com"}}, at("198.51.101.7"))
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "邮箱已经") {
		t.Fatalf("邮箱被占用：%d", res.StatusCode)
	}
	if res, _ = e.do(clyde, "POST", "/oauth/signup", url.Values{"username": {"clyde"}, "email": {"clyde@example.com"}}, at("198.51.101.7")); where(res) != "/" {
		t.Fatalf("Discord 注册：%s", where(res))
	}

	// ---- Google 的邮箱已经是 alice 的：不自动绑定，请她先登录 ----
	g := e.client(false)
	cb = fake.authorize(start(g, "/oauth/google", "198.51.101.8"), map[string]any{"sub": "g-1", "email": "alice@example.com", "email_verified": true, "name": "Alice"}, nil)
	res, _ = e.do(g, "GET", cb, nil, nil)
	if !strings.Contains(where(res), "e=email") {
		t.Fatalf("邮箱注册过：%s", where(res))
	}
	if _, page = e.do(g, "GET", where(res), nil, nil); !strings.Contains(page, "这个邮箱已经注册过本站的账号了") {
		t.Fatal("登录页说明邮箱注册过")
	}

	// 在对方网站上点了取消；授权码不对（换令牌失败）。
	cancel := e.client(false)
	loc = start(cancel, "/oauth/google?next=%2Fb%2Ftalk", "198.51.101.9")
	state := mustQuery(t, loc, "state")
	res, _ = e.do(cancel, "GET", "/oauth/google/callback?error=access_denied&state="+state, nil, nil)
	if _, page = e.do(cancel, "GET", where(res), nil, nil); !strings.Contains(where(res), "next=%2Fb%2Ftalk") || !strings.Contains(page, "已取消。") {
		t.Fatalf("取消：%s", where(res))
	}
	loc = start(cancel, "/oauth/google", "198.51.101.9")
	res, _ = e.do(cancel, "GET", "/oauth/google/callback?code=forged&state="+mustQuery(t, loc, "state"), nil, nil)
	if !strings.Contains(where(res), "e=failed") || !strings.Contains(e.logs.String(), "第三方登录失败") {
		t.Fatalf("授权码不对：%s", where(res))
	}

	// ---- alice 绑定 Google，之后能用它登录 ----
	_, page = e.do(alice, "GET", "/settings/login", nil, nil)
	if !strings.Contains(page, `href="/oauth/google"`) || !strings.Contains(page, "还没绑定") {
		t.Fatal("设置页能绑定")
	}
	cb = fake.authorize(start(alice, "/oauth/google", "198.51.101.2"), map[string]any{"sub": "g-1", "email": "alice@example.com", "email_verified": "true", "name": "Alice"}, nil)
	res, _ = e.do(alice, "GET", cb, nil, nil)
	if where(res) != "/settings/login?linked=google#oauth" {
		t.Fatalf("绑定：%s", where(res))
	}
	if _, page = e.do(alice, "GET", "/settings/login?linked=google", nil, nil); !strings.Contains(page, "绑定好了，以后可以用 Google 登录。") || !strings.Contains(page, "已绑定 alice@example.com") {
		t.Fatal("绑定好了")
	}
	a2 := e.client(false)
	cb = fake.authorize(start(a2, "/oauth/google", "198.51.101.10"), map[string]any{"sub": "g-1", "email": "alice@example.com", "email_verified": true}, nil)
	if res, _ := e.do(a2, "GET", cb, nil, nil); where(res) != "/" {
		t.Fatalf("用绑定的 Google 登录：%s", where(res))
	}
	// 别人的 GitHub 不能绑。
	cb = fake.authorize(start(alice, "/oauth/github", "198.51.101.2"), map[string]any{"id": 1001, "login": "octo.cat"}, []any{})
	res, _ = e.do(alice, "GET", cb, nil, nil)
	if where(res) != "/settings/login?e=taken#oauth" {
		t.Fatalf("绑别人的账号：%s", where(res))
	}
	if _, page = e.do(alice, "GET", "/settings/login?e=taken", nil, nil); !strings.Contains(page, "这个第三方账号已经绑定了本站的另一个用户。") {
		t.Fatal("说明已经被别人绑定")
	}
	// 出发时登录着，回来时已经退出：不能绑到别人身上。
	loc = start(alice, "/oauth/discord", "198.51.101.2")
	cb = fake.authorize(loc, map[string]any{"id": "43", "username": "alice-d"}, nil)
	e.do(alice, "POST", "/logout", url.Values{}, nil)
	if res, _ := e.do(alice, "GET", cb, nil, nil); !strings.Contains(where(res), "e=expired") {
		t.Fatalf("回来时退出了：%s", where(res))
	}
	// 解绑。
	res, _ = e.do(a2, "POST", "/settings/oauth/google/unlink", url.Values{}, nil)
	if where(res) != "/settings/login?unlinked=google#oauth" {
		t.Fatalf("解绑：%d %s", res.StatusCode, where(res))
	}
	if res, _ := e.do(a2, "POST", "/settings/oauth/google/unlink", url.Values{}, nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("没绑的解绑：%d", res.StatusCode)
	}

	// ---- 封禁的人用第三方账号登不进来 ----
	au, _ := e.svc.UserByName(t.Context(), "阿猫")
	if _, _, err := e.svc.Restrict(t.Context(), au, ou.ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "forever", Reason: "刷屏"}); err != nil {
		t.Fatal(err)
	}
	b := e.client(false)
	cb = fake.authorize(start(b, "/oauth/github", "198.51.101.11"), map[string]any{"id": 1001, "login": "octo.cat"}, []any{})
	res, page = e.do(b, "GET", cb, nil, nil)
	if res.StatusCode != http.StatusForbidden || !strings.Contains(page, "刷屏") {
		t.Fatalf("封禁：%d", res.StatusCode)
	}
}

func mustQuery(t *testing.T, location, key string) string {
	t.Helper()
	u, err := url.Parse(location)
	if err != nil || u.Query().Get(key) == "" {
		t.Fatalf("%q 里没有 %s", location, key)
	}
	return u.Query().Get(key)
}

// TestOAuthVerifyNoPassword：用第三方账号注册、自己填的邮箱填错了，没有密码也能在验证页改邮箱。
func TestOAuthVerifyNoPassword(t *testing.T) {
	t.Setenv("SUNKENSTAR_OAUTH_DISCORD_SECRET", "discord-secret")
	e, fs := mailEnv(t, mailtest.Options{}, "--base-url", "http://forum.test", "--oauth-discord-id", "discord-id")
	fake := newFakeOAuth(t)
	e.web.SetOAuthBase(fake.srv.URL)
	e.do(e.client(false), "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-cat"}}, from("198.51.102.1"))

	clyde := e.client(false)
	res, _ := e.do(clyde, "GET", "/oauth/discord", nil, from("198.51.102.2"))
	cb := fake.authorize(res.Header.Get("Location"), map[string]any{"id": "42", "username": "clyde", "email": "clyde@example.com", "verified": false}, nil)
	if res, _ = e.do(clyde, "GET", cb, nil, nil); res.Header.Get("Location") != "/oauth/signup" {
		t.Fatalf("回调：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, _ = e.do(clyde, "POST", "/oauth/signup", url.Values{"username": {"clyde"}, "email": {"clyde@exmaple.com"}}, from("198.51.102.2"))
	expect(t, res, http.StatusSeeOther)
	if m := fs.Wait(t, 5*time.Second); m.To[0] != "clyde@exmaple.com" {
		t.Fatalf("验证邮件发给了 %v", m.To)
	}
	_, page := e.do(clyde, "GET", "/verify", nil, nil)
	if !strings.Contains(page, `name="email"`) || strings.Contains(page, `name="password"`) {
		t.Fatal("没有密码的人改邮箱不该要密码")
	}
	res, page = e.do(clyde, "POST", "/verify/email", url.Values{"email": {"clyde@example.com"}}, from("198.51.102.2"))
	if res.Header.Get("Location") != "/verify?sent=1" {
		t.Fatalf("改邮箱：%d\n%s", res.StatusCode, page)
	}
	if m := fs.Wait(t, 5*time.Second); m.To[0] != "clyde@example.com" {
		t.Fatalf("新邮箱的验证邮件发给了 %v", m.To)
	}
}
