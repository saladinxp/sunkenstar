package web_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/mail/mailtest"
	"sunkenstar/internal/turnstile"
)

// fakeTurnstile 是假的核对接口：令牌 ok-<动作> 通过并返回那个动作，down 是对方出错，别的都不通过。
// 记下收到的令牌，看空令牌有没有被送出去。
type fakeTurnstile struct {
	mu   sync.Mutex
	seen []string
}

func (f *fakeTurnstile) tokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

func (f *fakeTurnstile) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.ParseForm()
	tok := r.PostForm.Get("response")
	f.mu.Lock()
	f.seen = append(f.seen, tok)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.PostForm.Get("secret") != "test-secret":
		w.Write([]byte(`{"success":false,"error-codes":["invalid-input-secret"]}`))
	case strings.HasPrefix(tok, "ok-"):
		w.Write([]byte(`{"success":true,"action":"` + strings.TrimPrefix(tok, "ok-") + `","error-codes":[]}`))
	case tok == "down":
		http.Error(w, "bad gateway", http.StatusBadGateway)
	default:
		w.Write([]byte(`{"success":false,"error-codes":["timeout-or-duplicate"]}`))
	}
}

// captchaEnv 是配好了人机验证（和邮件，找回密码要用）的站，核对接口换成假的。
func captchaEnv(t *testing.T) (*env, *fakeTurnstile) {
	t.Helper()
	t.Setenv("SUNKENSTAR_TURNSTILE_SECRET", "test-secret")
	e, _ := mailEnv(t, mailtest.Options{}, "--turnstile-site-key", "test-site-key", "--verify-email=false")
	f := &fakeTurnstile{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	e.web.SetTurnstileURL(srv.URL)
	return e, f
}

// registerWith 用一个令牌注册（token 为空就是没做验证），每次从不同的 IP 来，免得限流挡住测试。
func registerWith(t *testing.T, e *env, name, token string) (*http.Response, string, *http.Client) {
	t.Helper()
	ipN++
	c := e.client(false)
	form := url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-" + name}}
	if token != "" {
		form.Set(turnstile.Field, token)
	}
	res, html := e.do(c, "POST", "/register", form, from("203.0.113."+strconv.Itoa(ipN%200+1)))
	return res, html, c
}

var ipN int

const turnstileScript = "challenges.cloudflare.com/turnstile/v0/api.js?render=explicit"

// TestCaptchaOff 测没配 key 的站：页面上没有验证框、不加载 Cloudflare 的脚本、CSP 不放行，注册不用令牌；后台写着怎么配。
func TestCaptchaOff(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "站长")
	for _, path := range []string{"/register", "/login"} {
		res, html := e.do(e.client(false), "GET", path, nil, nil)
		expect(t, res, http.StatusOK)
		if strings.Contains(html, "data-captcha") || strings.Contains(html, turnstileScript) {
			t.Errorf("%s 不该有验证框", path)
		}
		if strings.Contains(res.Header.Get("Content-Security-Policy"), "challenges.cloudflare.com") {
			t.Errorf("%s 的 CSP 不该放行 Cloudflare", path)
		}
	}
	res, html := e.do(e.client(false), "GET", "/privacy", nil, nil)
	expect(t, res, http.StatusOK)
	if strings.Contains(html, "Turnstile") {
		t.Error("没用人机验证时，默认隐私政策不提 Cloudflare")
	}
	res, html = e.do(admin, "GET", "/admin/captcha", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "没配好的后台", html, "人机验证", "还没配好", "SUNKENSTAR_TURNSTILE_SITE_KEY", "SUNKENSTAR_TURNSTILE_SECRET", "配好以后才生效", `href="/admin/captcha"`)
	// 没配 key 也能先勾好，配好以后生效。
	res, _ = e.do(admin, "POST", "/admin/captcha", url.Values{"place": {"login"}}, nil)
	expect(t, res, http.StatusSeeOther)
	res, html = e.do(e.client(false), "GET", "/login", nil, nil)
	expect(t, res, http.StatusOK)
	if strings.Contains(html, "data-captcha") {
		t.Error("没配 key 时勾了登录也不该有验证框")
	}
}

// TestCaptchaFlow 测配好了的站：默认注册和找回密码要验证，后台改了以后登录、发新主题也要；
// 没令牌、别的表单的令牌、核对接口出错都不放行；管理员和版主发主题不用；空令牌不送去核对。
func TestCaptchaFlow(t *testing.T) {
	e, fake := captchaEnv(t)
	ctx := context.Background()

	// 注册页：有验证框，加载 Cloudflare 的脚本，CSP 只在这一页放行它。
	res, html := e.do(e.client(false), "GET", "/register", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "注册页", html, `data-captcha="test-site-key"`, `data-action="register"`, `data-lang="zh-cn"`, turnstileScript, "正在加载人机验证")
	csp := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self' https://challenges.cloudflare.com;") || !strings.Contains(csp, " https://challenges.cloudflare.com; style-src") {
		t.Errorf("注册页的 CSP 要放行 Cloudflare 的脚本和 iframe：%s", csp)
	}
	if strings.Contains(csp, "unsafe-inline") {
		t.Errorf("CSP 不能放开内联脚本：%s", csp)
	}
	res, _ = e.do(e.client(false), "GET", "/", nil, nil)
	if strings.Contains(res.Header.Get("Content-Security-Policy"), "challenges.cloudflare.com") {
		t.Error("首页的 CSP 不该放行 Cloudflare")
	}
	// 登录页默认不验证。
	res, html = e.do(e.client(false), "GET", "/login", nil, nil)
	expect(t, res, http.StatusOK)
	if strings.Contains(html, "data-captcha") || strings.Contains(html, turnstileScript) {
		t.Error("登录页默认不验证")
	}

	// 第一个人（站长）注册也要验证。
	for _, tc := range []struct {
		token  string
		status int
		msg    string
	}{
		{"", http.StatusUnprocessableEntity, "请先完成人机验证"},
		{"ok-login", http.StatusUnprocessableEntity, "人机验证没通过或者过期了"}, // 登录表单的令牌
		{"spent", http.StatusUnprocessableEntity, "人机验证没通过或者过期了"},
		{"down", http.StatusServiceUnavailable, "人机验证暂时核对不了"},
	} {
		res, html, _ := registerWith(t, e, "站长", tc.token)
		expect(t, res, tc.status)
		contains(t, "注册失败（令牌 "+tc.token+"）", html, tc.msg, `value="站长"`, `data-captcha="test-site-key"`)
		if n, _ := e.db.User.Query().Count(ctx); n != 0 {
			t.Fatalf("没过验证不能注册上：%d 个用户", n)
		}
	}
	if !strings.Contains(e.logs.String(), "人机验证核对不了") {
		t.Error("核对接口出错要写日志")
	}
	res, _, admin := registerWith(t, e, "站长", "ok-register")
	expect(t, res, http.StatusSeeOther)
	if got := fake.tokens(); len(got) != 4 || got[0] != "ok-login" || got[3] != "ok-register" {
		t.Errorf("送去核对的令牌 %q（空令牌不该送出去）", got)
	}

	// 后台：只有管理员能进；写着配好了、site key；默认勾着注册和找回密码。
	res, _, alice := registerWith(t, e, "alice", "ok-register")
	expect(t, res, http.StatusSeeOther)
	for _, m := range []string{"GET", "POST"} {
		res, _ = e.do(alice, m, "/admin/captcha", url.Values{"place": {"login"}}, nil)
		expect(t, res, http.StatusForbidden)
	}
	res, html = e.do(admin, "GET", "/admin/captcha", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "后台", html, "已配好", "<code>test-site-key</code>", `value="register" checked`, `value="forgot" checked`, `value="login">`, `value="thread">`)
	if strings.Contains(html, "test-secret") {
		t.Error("后台不能显示 secret")
	}
	res, _ = e.do(admin, "POST", "/admin/captcha", url.Values{"place": {"login", "thread"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/admin/captcha?saved=1" {
		t.Errorf("保存以后跳到 %q", loc)
	}
	if c, _ := e.svc.CaptchaSettings(ctx); c != (forum.CaptchaSettings{Login: true, Thread: true}) {
		t.Errorf("存进去的 %+v", c)
	}

	// 注册不验证了。
	res, html, _ = registerWith(t, e, "bob", "")
	expect(t, res, http.StatusSeeOther)

	// 登录要验证：先看令牌再看密码。
	res, html = e.do(e.client(false), "GET", "/login", nil, nil)
	contains(t, "登录页", html, `data-action="login"`, turnstileScript)
	login := url.Values{"login": {"alice"}, "password": {"password-alice"}}
	res, html = e.do(e.client(false), "POST", "/login", login, from("203.0.113.201"))
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没验证的登录", html, "请先完成人机验证", `value="alice"`)
	login.Set("password", "wrong-password")
	login.Set(turnstile.Field, "ok-register")
	res, html = e.do(e.client(false), "POST", "/login", login, from("203.0.113.202"))
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "人机验证没通过") {
		t.Error("别的表单的令牌登录不了，也不该说出密码对不对")
	}
	login.Set("password", "password-alice")
	login.Set(turnstile.Field, "ok-login")
	res, _ = e.do(e.client(false), "POST", "/login", login, from("203.0.113.203"))
	expect(t, res, http.StatusSeeOther)

	// 发新主题：普通成员要验证，没过的话填的内容留着；管理员不用。
	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	board := strconv.Itoa(boards[0].ID)
	res, html = e.do(alice, "GET", "/new", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "发帖页", html, `data-action="thread"`, turnstileScript)
	post := url.Values{"board": {board}, "title": {"人机验证以后的第一帖"}, "body": {"正文写了好几行，不想白写。"}}
	res, html = e.do(alice, "POST", "/new", post, from("203.0.113.210"))
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没验证的发帖", html, "请先完成人机验证", "人机验证以后的第一帖", "正文写了好几行，不想白写。", `data-action="thread"`)
	post.Set(turnstile.Field, "ok-thread")
	res, _ = e.do(alice, "POST", "/new", post, from("203.0.113.211"))
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); !strings.HasPrefix(loc, "/t/") {
		t.Errorf("发出去以后跳到 %q", loc)
	}
	res, html = e.do(admin, "GET", "/new", nil, nil)
	expect(t, res, http.StatusOK)
	if strings.Contains(html, "data-captcha") || strings.Contains(html, turnstileScript) {
		t.Error("管理员发帖不用验证")
	}
	res, _ = e.do(admin, "POST", "/new", url.Values{"board": {board}, "title": {"站长发帖不用验证"}, "body": {"站长的正文"}}, from("203.0.113.212"))
	expect(t, res, http.StatusSeeOther)

	// 找回密码：勾上以后要验证；没勾时没有验证框。
	res, html = e.do(e.client(false), "GET", "/forgot", nil, nil)
	if strings.Contains(html, "data-captcha") {
		t.Error("没勾找回密码时不该有验证框")
	}
	res, _ = e.do(admin, "POST", "/admin/captcha", url.Values{"place": {"forgot"}}, nil)
	expect(t, res, http.StatusSeeOther)
	res, html = e.do(e.client(false), "POST", "/forgot", url.Values{"login": {"alice"}}, from("203.0.113.220"))
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没验证的找回密码", html, "请先完成人机验证", `data-action="forgot"`, `value="alice"`)
	res, html = e.do(e.client(false), "POST", "/forgot", url.Values{"login": {"alice"}, turnstile.Field: {"ok-forgot"}}, from("203.0.113.221"))
	expect(t, res, http.StatusOK)
	contains(t, "找回密码", html, "重置链接已经发到")
	if strings.Contains(html, "data-captcha") {
		t.Error("发完了不该再有验证框")
	}
	// 用邮件登录跟着"找回密码"一起验证，但令牌是自己这张表单的。
	res, html = e.do(e.client(false), "GET", "/login/email", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "邮件登录页", html, `data-captcha="test-site-key"`, `data-action="login_link"`, turnstileScript)
	if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "https://challenges.cloudflare.com") {
		t.Errorf("邮件登录页的 CSP 要放行 Cloudflare：%s", csp)
	}
	for _, tc := range []struct{ token, msg string }{
		{"", "请先完成人机验证"},
		{"ok-forgot", "人机验证没通过或者过期了"}, // 找回密码表单的令牌
	} {
		res, html = e.do(e.client(false), "POST", "/login/email", url.Values{"login": {"alice"}, turnstile.Field: {tc.token}}, from("203.0.113.222"))
		expect(t, res, http.StatusUnprocessableEntity)
		contains(t, "邮件登录（令牌 "+tc.token+"）", html, tc.msg, `data-action="login_link"`, `value="alice"`)
	}
	res, html = e.do(e.client(false), "POST", "/login/email", url.Values{"login": {"alice"}, turnstile.Field: {"ok-login_link"}}, from("203.0.113.223"))
	expect(t, res, http.StatusOK)
	contains(t, "邮件登录", html, "登录链接已经发到")
	if strings.Contains(html, "data-captcha") {
		t.Error("邮件登录发完了不该再有验证框")
	}

	// 默认隐私政策：用着人机验证时在"变更"一节前面说明 Cloudflare Turnstile；哪儿都不验证了就不提。
	res, html = e.do(e.client(false), "GET", "/privacy", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "隐私政策", html, "Cloudflare Turnstile", "不发你的账号资料和 IP 地址")
	if i, j := strings.Index(html, "Cloudflare Turnstile"), strings.Index(html, "这份说明更新时"); j < 0 || i > j {
		t.Error("人机验证一节要在“变更”前面")
	}
	res, html = e.do(admin, "GET", "/admin/policies", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "后台的默认文本", html, "Cloudflare Turnstile")
	res, html = e.do(admin, "GET", "/admin/captcha", nil, nil)
	contains(t, "后台的提醒", html, "自己写过隐私政策")
	res, _ = e.do(admin, "POST", "/admin/captcha", url.Values{}, nil)
	expect(t, res, http.StatusSeeOther)
	if c, _ := e.svc.CaptchaSettings(ctx); c.Any() {
		t.Errorf("全都不勾存进去的 %+v", c)
	}
	res, html = e.do(e.client(false), "GET", "/privacy", nil, nil)
	if strings.Contains(html, "Turnstile") {
		t.Error("哪儿都不验证时，默认隐私政策不提 Cloudflare")
	}
	res, html = e.do(e.client(false), "GET", "/register", nil, nil)
	if strings.Contains(html, "data-captcha") || strings.Contains(res.Header.Get("Content-Security-Policy"), "challenges.cloudflare.com") {
		t.Error("哪儿都不验证时注册页不该有验证框")
	}
}
