package web_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"sunkenstar/internal/ent/identity"
	"sunkenstar/internal/forum"
)

// fakeCN 是假的 QQ 和微信，按它们自己的写法：换令牌用 GET、出错时状态码也是 200。
type fakeCN struct {
	srv    *httptest.Server
	mu     sync.RWMutex // 管下面几个：断开连接的那次请求，这边改设置时处理它的协程可能还没退
	openID string
	nick   string
	form   bool   // QQ 换令牌返回老格式
	broken string // 哪一步出错：token、me、user；hangup 是换令牌时断开连接
}

// set 改假网站的设置。
func (f *fakeCN) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func (f *fakeCN) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	q := r.URL.Query()
	is := func(kv ...string) bool {
		for i := 0; i < len(kv); i += 2 {
			if q.Get(kv[i]) != kv[i+1] {
				return false
			}
		}
		return r.Method == http.MethodGet
	}
	out := func(v map[string]any) { _ = json.NewEncoder(w).Encode(v) }
	step := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	if f.broken == "hangup" {
		panic(http.ErrAbortHandler)
	}
	bad := f.broken == step
	const back = "http://forum.test/oauth/qq/callback"
	switch r.URL.Path {
	case "/qq/token":
		if bad || !is("grant_type", "authorization_code", "client_id", "qq-id", "client_secret", "qq-secret", "code", "good", "redirect_uri", back, "fmt", "json") {
			// 出错时包成 callback( … ); 的样子。
			fmt.Fprint(w, `callback( {"error":100020,"error_description":"code is reused error"} );`)
			return
		}
		if f.form {
			fmt.Fprint(w, "access_token=qq-tok&expires_in=7776000&refresh_token=r")
			return
		}
		out(map[string]any{"access_token": "qq-tok", "expires_in": "7776000", "refresh_token": "r"})
	case "/qq/me":
		if bad || !is("access_token", "qq-tok", "fmt", "json") {
			out(map[string]any{"error": 100016, "error_description": "access token check failed"})
			return
		}
		out(map[string]any{"client_id": "qq-id", "openid": f.openID})
	case "/qq/user":
		if bad || !is("access_token", "qq-tok", "oauth_consumer_key", "qq-id", "openid", f.openID) {
			out(map[string]any{"ret": -23, "msg": "token is invalid"})
			return
		}
		out(map[string]any{"ret": 0, "msg": "", "nickname": f.nick})
	case "/wechat/token":
		if bad || !is("grant_type", "authorization_code", "appid", "wechat-id", "secret", "wechat-secret", "code", "good") {
			out(map[string]any{"errcode": 40029, "errmsg": "invalid code"})
			return
		}
		out(map[string]any{"access_token": "wx-tok", "expires_in": 7200, "openid": f.openID, "scope": "snsapi_login", "unionid": "union-1"})
	case "/wechat/user":
		if bad || !is("access_token", "wx-tok", "openid", f.openID) {
			out(map[string]any{"errcode": 40003, "errmsg": "invalid openid"})
			return
		}
		out(map[string]any{"openid": f.openID, "nickname": f.nick, "sex": 1, "privilege": []any{}, "unionid": "union-1"})
	default:
		http.NotFound(w, r)
	}
}

// cnEnv 是配好了 QQ 和微信登录的论坛，加上假的 QQ 和微信。
func cnEnv(t *testing.T) (*env, *fakeCN) {
	t.Setenv("SUNKENSTAR_OAUTH_QQ_SECRET", "qq-secret")
	t.Setenv("SUNKENSTAR_OAUTH_WECHAT_SECRET", "wechat-secret")
	e := newEnvArgs(t, "--base-url", "http://forum.test", "--oauth-qq-id", "qq-id", "--oauth-wechat-id", "wechat-id")
	f := &fakeCN{openID: "OPENID-1", nick: "小猫"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	e.web.SetOAuthBase(f.srv.URL)
	return e, f
}

func location(res *http.Response) string { return res.Header.Get("Location") }

const phoneUA = "Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36"

func TestOAuthQQ(t *testing.T) {
	e, f := cnEnv(t)
	regUser(t, e, "站长")
	c := e.client(false)

	_, page := e.do(c, "GET", "/login", nil, nil)
	contains(t, "登录页", page, `aria-label="用 QQ 登录"`, `aria-label="用微信登录"`)
	_, page = e.do(c, "GET", "/login", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文登录页", page, `aria-label="Sign in with QQ"`, `aria-label="Sign in with WeChat"`)

	// go 点 QQ 按钮，返回跳过去的地址里的参数。
	ip := 0
	leave := func(c *http.Client, ua string) url.Values {
		t.Helper()
		ip++
		h := map[string]string{"X-Forwarded-For": fmt.Sprintf("198.51.120.%d", ip)}
		if ua != "" {
			h["User-Agent"] = ua
		}
		res, _ := e.do(c, "GET", "/oauth/qq?next=%2Fshop", nil, h)
		expect(t, res, http.StatusSeeOther)
		if res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Referrer-Policy") != "strict-origin-when-cross-origin" {
			t.Errorf("响应头：%v", res.Header)
		}
		u, _ := url.Parse(location(res))
		if !strings.HasPrefix(location(res), f.srv.URL+"/qq/authorize?") {
			t.Fatalf("没有跳到 QQ：%s", location(res))
		}
		return u.Query()
	}
	q := leave(c, "")
	if q.Get("client_id") != "qq-id" || q.Get("response_type") != "code" || q.Get("redirect_uri") != "http://forum.test/oauth/qq/callback" ||
		q.Get("scope") != "get_user_info" || q.Get("state") == "" || q.Has("code_challenge") || q.Has("display") {
		t.Fatalf("授权地址：%v", q)
	}

	// 第一次：起名字、填邮箱，注册好了。
	res, _ := e.do(c, "GET", "/oauth/qq/callback?code=good&state="+url.QueryEscape(q.Get("state")), nil, nil)
	if location(res) != "/oauth/signup" {
		t.Fatalf("第一次用：%s\n%s", location(res), e.logs.String())
	}
	_, page = e.do(c, "GET", "/oauth/signup", nil, nil)
	contains(t, "注册页", page, "你用 QQ 账号 小猫 登录", `value="小猫"`, `name="email"`, "QQ 没有提供验证过的邮箱")
	res, _ = e.do(c, "POST", "/oauth/signup", url.Values{"username": {"小猫"}, "email": {"kitty@example.com"}}, nil)
	if location(res) != "/shop" {
		t.Fatalf("注册：%d %s", res.StatusCode, location(res))
	}
	id := e.db.Identity.Query().Where(identity.Provider(forum.QQ)).OnlyX(t.Context())
	if id.Subject != "OPENID-1" || id.Login != "小猫" {
		t.Fatalf("记下的账号：%+v", id)
	}
	if u := mustUser(t, e, "小猫"); u.ID != id.UserID || u.PasswordHash != "" {
		t.Fatalf("注册的人：%+v", u)
	}

	// 第二次：换个浏览器、改了昵称，还是同一个人。
	f.set(func() { f.nick, f.form = "大\x00猫\n🐱", true })
	c2 := e.client(false)
	q = leave(c2, "")
	res, _ = e.do(c2, "GET", "/oauth/qq/callback?code=good&state="+url.QueryEscape(q.Get("state")), nil, nil)
	if location(res) != "/shop" {
		t.Fatalf("第二次：%s", location(res))
	}
	if id = e.db.Identity.GetX(t.Context(), id.ID); id.Login != "大猫🐱" {
		t.Errorf("昵称跟着改，去掉控制字符：%q", id.Login)
	}

	f.set(func() { f.form = false })

	// 手机上点了取消。
	c3 := e.client(false)
	q = leave(c3, phoneUA)
	res, _ = e.do(c3, "GET", "/oauth/qq/callback?usercancel=1&state="+url.QueryEscape(q.Get("state")), nil, nil)
	if !strings.Contains(location(res), "e=cancelled") {
		t.Errorf("取消：%s", location(res))
	}

	// 每一步出错都回登录页，日志里有原因，没有密钥和令牌。
	for step, why := range map[string]string{"token": "code is reused error", "me": "access token check failed", "user": "token is invalid", "hangup": "EOF"} {
		f.set(func() { f.broken = step })
		c := e.client(false)
		q := leave(c, "")
		res, _ := e.do(c, "GET", "/oauth/qq/callback?code=good&state="+url.QueryEscape(q.Get("state")), nil, nil)
		if !strings.Contains(location(res), "e=failed") {
			t.Errorf("%s 出错：%s", step, location(res))
		}
		if !strings.Contains(e.logs.String(), why) {
			t.Errorf("%s 出错，日志里没有原因 %q", step, why)
		}
	}
	if l := e.logs.String(); strings.Contains(l, "qq-secret") || strings.Contains(l, "qq-tok") {
		t.Errorf("日志里有密钥或令牌：%s", l)
	}
	f.set(func() { f.broken = "" })

	// state 对不上：别人的授权码塞不进来。
	c4 := e.client(false)
	leave(c4, "")
	res, _ = e.do(c4, "GET", "/oauth/qq/callback?code=good&state=other", nil, nil)
	if !strings.Contains(location(res), "e=expired") {
		t.Errorf("state 对不上：%s", location(res))
	}
}

func TestOAuthWeChat(t *testing.T) {
	e, f := cnEnv(t)
	admin := regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	leave := func(c *http.Client) string {
		t.Helper()
		res, _ := e.do(c, "GET", "/oauth/wechat", nil, nil)
		expect(t, res, http.StatusSeeOther)
		to := location(res)
		u, _ := url.Parse(to)
		q := u.Query()
		if !strings.HasPrefix(to, f.srv.URL+"/wechat/authorize?") || u.Fragment != "wechat_redirect" || q.Get("appid") != "wechat-id" ||
			q.Get("redirect_uri") != "http://forum.test/oauth/wechat/callback" || q.Get("response_type") != "code" || q.Get("scope") != "snsapi_login" || q.Has("code_challenge") {
			t.Fatalf("授权地址：%s", to)
		}
		return url.QueryEscape(q.Get("state"))
	}

	// 登录了的人绑定，设置页和提示里都叫"微信"，两边没有多余的空格。
	_, page := e.do(alice, "GET", "/settings/login", nil, nil)
	contains(t, "设置页", page, "<b>微信</b>", `aria-label="绑定微信账号"`)
	res, _ := e.do(alice, "GET", "/oauth/wechat/callback?code=good&state="+leave(alice), nil, nil)
	goesTo(t, "绑定", res, "/settings/login?linked=wechat#oauth")
	_, page = e.do(alice, "GET", "/settings/login?linked=wechat", nil, nil)
	contains(t, "绑定好了", page, "绑定好了，以后可以用微信登录。", "已绑定 小猫", `aria-label="解绑微信账号"`)
	_, page = e.do(alice, "GET", "/settings/login?linked=wechat", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文", page, "You can now sign in with WeChat.")

	// 用绑定的微信登录；认的是 openid。
	c := e.client(false)
	res, _ = e.do(c, "GET", "/oauth/wechat/callback?code=good&state="+leave(c), nil, nil)
	goesTo(t, "登录", res, "/")
	if id := e.db.Identity.Query().OnlyX(t.Context()); id.Provider != forum.WeChat || id.Subject != "OPENID-1" {
		t.Errorf("记下的账号：%+v", id)
	}

	// 没绑定过的人第一次来。
	f.set(func() { f.openID, f.nick = "OPENID-2", "🐶" })
	c = e.client(false)
	res, _ = e.do(c, "GET", "/oauth/wechat/callback?code=good&state="+leave(c), nil, nil)
	goesTo(t, "第一次", res, "/oauth/signup")
	_, page = e.do(c, "GET", "/oauth/signup", nil, nil)
	contains(t, "注册页", page, "你用微信账号 🐶 登录", `name="email"`, "微信没有提供验证过的邮箱", "绑定微信，就不会多出一个账号")

	// 不同意时回来没有授权码。
	c = e.client(false)
	res, _ = e.do(c, "GET", "/oauth/wechat/callback?state="+leave(c), nil, nil)
	goesTo(t, "取消", res, "/login?e=cancelled&next=%2F")

	// 出错：日志里有原因，没有密钥和令牌。
	for step, why := range map[string]string{"token": "invalid code", "user": "invalid openid", "hangup": "EOF"} {
		f.set(func() { f.broken = step })
		c := e.client(false)
		res, _ = e.do(c, "GET", "/oauth/wechat/callback?code=good&state="+leave(c), nil, nil)
		goesTo(t, step+" 出错", res, "/login?e=failed&next=%2F")
		contains(t, "日志", e.logs.String(), why)
	}
	if l := e.logs.String(); strings.Contains(l, "wechat-secret") || strings.Contains(l, "wx-tok") {
		t.Errorf("日志里有密钥或令牌：%s", l)
	}

	// 手机上扫不了自己屏幕上的码：不跳过去，说清楚怎么办。平板可以。
	phone := map[string]string{"User-Agent": phoneUA}
	c = e.client(false)
	res, _ = e.do(c, "GET", "/oauth/wechat", nil, phone)
	goesTo(t, "手机登录", res, "/login?e=scan&next=%2F")
	_, page = e.do(c, "GET", location(res), nil, phone)
	contains(t, "手机上的说明", page, "微信登录要在电脑上打开本站")
	res, _ = e.do(alice, "GET", "/oauth/wechat", nil, phone)
	goesTo(t, "手机绑定", res, "/settings/login?e=scan_link#oauth")
	ipad := map[string]string{"User-Agent": "Mozilla/5.0 (iPad; CPU OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1"}
	if res, _ = e.do(c, "GET", "/oauth/wechat", nil, ipad); !strings.HasPrefix(location(res), f.srv.URL) {
		t.Errorf("平板：%s", location(res))
	}

	// 后台：QQ 填整个回调地址，微信只填域名。
	_, page = e.do(admin, "GET", "/admin/signin", nil, nil)
	contains(t, "后台", page, `<code class="conf-copy">http://forum.test/oauth/qq/callback</code>`, "授权回调域填这个： <code class=\"conf-copy\">forum.test</code>")
}
