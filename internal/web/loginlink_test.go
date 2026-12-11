package web_test

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/mail/mailtest"
)

var loginLinkRe = regexp.MustCompile(`https://forum\.example\.com/login/email/([A-Za-z0-9_-]{43})(\?next=[^\s"]+)?`)

// loginLinkMailTo 等一封发给 to 的登录链接邮件，返回链接里的路径（带 next）和令牌。
func loginLinkMailTo(t *testing.T, fs *mailtest.Server, to string) (path, token string) {
	t.Helper()
	m := fs.Wait(t, 5*time.Second)
	p, err := m.Parse()
	if err != nil {
		t.Fatal(err)
	}
	mt := loginLinkRe.FindStringSubmatch(p.Text)
	if len(m.To) != 1 || m.To[0] != to || mt == nil || !strings.Contains(p.HTML, mt[1]) {
		t.Fatalf("应该收到发给 %s 的登录邮件，收到 %v %s\n%s", to, m.To, p.Subject, p.Text)
	}
	return strings.TrimPrefix(mt[0], "https://forum.example.com"), mt[1]
}

// loggedInAs 看 c 现在登录的是谁（打开账号设置页，没登录会跳去登录页）。
func loggedInAs(t *testing.T, e *env, c *http.Client, name string) bool {
	t.Helper()
	res, html := e.do(c, "GET", "/settings", nil, nil)
	return res.StatusCode == http.StatusOK && strings.Contains(html, name)
}

// TestLoginLinkFlow 测邮件登录：登录页有按钮、申请页、对外说法一样、邮件内容、打开链接只是确认页、
// 按了才登录并回到原来的页面、用过作废、算验证了邮箱、已经登录着同一个账号时直接过去、换账号、被封禁。
func TestLoginLinkFlow(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{})
	ctx := context.Background()
	admin := regUser(t, e, "阿猫")
	regUser(t, e, "alice")
	verifyMailTo(t, fs, "alice@example.com")
	guest := e.client(false)

	// 登录页有"用邮件登录"，登录失败以后带上填过的用户名。
	_, html := e.do(guest, "GET", "/login", nil, nil)
	contains(t, "登录页", html, `href="/login/email"`, "用邮件登录")
	_, html = e.do(guest, "GET", "/login?next=/settings", nil, nil)
	contains(t, "带 next 的登录页", html, `href="/login/email?next=%2Fsettings"`)
	_, html = e.do(guest, "POST", "/login", url.Values{"login": {"alice"}, "password": {"wrong-password"}}, from("203.0.113.30"))
	contains(t, "登录失败", html, `href="/login/email?login=alice"`)

	res, html := e.do(guest, "GET", "/login/email?login=alice&next=/settings", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "申请页", html, `action="/login/email"`, `name="login" type="text" value="alice"`, `name="next" value="/settings"`, "发送登录链接", `href="/login?next=%2Fsettings"`)

	// 账号不存在：和存在时一样的话，不发信。空的要填。
	sent := "如果这个账号存在，登录链接已经发到它的注册邮箱了"
	res, html = e.do(guest, "POST", "/login/email", url.Values{"login": {"nobody"}}, from("203.0.113.31"))
	expect(t, res, http.StatusOK)
	contains(t, "不存在的账号", html, sent, "去邮箱看看")
	if strings.Contains(html, `action="/login/email"`) {
		t.Error("发出去以后不该再有表单")
	}
	fs.None(t, 200*time.Millisecond)
	res, _ = e.do(guest, "POST", "/login/email", url.Values{"login": {" "}}, from("203.0.113.31"))
	expect(t, res, http.StatusUnprocessableEntity)

	// 发给 alice：信的内容，链接带着登录以后回到哪。
	res, html = e.do(guest, "POST", "/login/email", url.Values{"login": {"ALICE@example.com"}, "next": {"/settings"}}, from("203.0.113.32"))
	expect(t, res, http.StatusOK)
	contains(t, "发给 alice", html, sent)
	m := fs.Wait(t, 5*time.Second)
	p, err := m.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if len(m.To) != 1 || m.To[0] != "alice@example.com" || p.Subject != "沉星：你的登录链接" || !strings.Contains(p.Text, "alice，你好") || !strings.Contains(p.Text, "15 分钟内有效") {
		t.Fatalf("登录邮件不对：%v %s\n%s", m.To, p.Subject, p.Text)
	}
	mt := loginLinkRe.FindStringSubmatch(p.Text)
	if mt == nil || mt[2] != "?next=%2Fsettings" || !strings.Contains(p.HTML, mt[1]) {
		t.Fatalf("邮件里应该有带 next 的登录链接：\n%s", p.Text)
	}
	token := mt[1]
	link := "/login/email/" + token + "?next=%2Fsettings"

	// 打开链接：确认页，写着要登录的账号；不缓存、不带 Referer；还没登录，令牌也还在（再打开一次还行）。
	for range 2 {
		res, html = e.do(guest, "GET", link, nil, nil)
		expect(t, res, http.StatusOK)
		contains(t, "确认页", html, "要登录的账号是", "<b>alice</b>", `action="/login/email/`+token+`"`, `name="next" value="/settings"`)
		if res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Referrer-Policy") != "same-origin" {
			t.Fatalf("带令牌的页面不该缓存、不该带 Referer：%v", res.Header)
		}
	}
	if loggedInAs(t, e, guest, "alice") {
		t.Fatal("打开链接不该就登录了")
	}
	if !e.svc.NeedsVerify(mustUser(t, e, "alice")) {
		t.Fatal("alice 这时还没验证邮箱")
	}

	// 按按钮：登录，回到原来的页面；邮箱算验证过了；写日志。
	res, _ = e.do(guest, "POST", "/login/email/"+token, url.Values{"next": {"/settings"}}, from("203.0.113.33"))
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/settings" {
		t.Fatalf("登录以后跳到 %q", loc)
	}
	if !loggedInAs(t, e, guest, "alice") {
		t.Fatal("按了按钮应该登录了")
	}
	if e.svc.NeedsVerify(mustUser(t, e, "alice")) {
		t.Fatal("用邮件链接登录以后邮箱算验证过了")
	}
	if logs := e.logs.String(); !strings.Contains(logs, "用邮件里的链接登录了") {
		t.Error("要写日志")
	} else if strings.Contains(logs, token) || !strings.Contains(logs, "path=/login/email/…") {
		t.Error("日志里不能有登录链接的令牌，路径要写成 /login/email/…")
	}

	// 用过了：别人再打开、再按都是"无效"。
	other := e.client(false)
	for _, m := range []string{"GET", "POST"} {
		res, html = e.do(other, m, "/login/email/"+token, url.Values{}, from("203.0.113.34"))
		expect(t, res, http.StatusNotFound)
		contains(t, "用过的链接", html, "这个登录链接无效或者已经过期了", `href="/login/email"`)
	}
	res, _ = e.do(other, "GET", "/login/email/not-a-real-token", nil, nil)
	expect(t, res, http.StatusNotFound)

	// 已经登录着 alice：申请页直接跳走；打开 alice 的新链接直接过去，链接不用掉。
	res, _ = e.do(guest, "GET", "/login/email?next=/settings", nil, nil)
	expect(t, res, http.StatusSeeOther)
	e.do(other, "POST", "/login/email", url.Values{"login": {"alice"}}, from("203.0.113.35"))
	path, token2 := loginLinkMailTo(t, fs, "alice@example.com")
	if path != "/login/email/"+token2 {
		t.Errorf("没有 next 时链接不带参数：%s", path)
	}
	res, _ = e.do(guest, "GET", path, nil, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/" {
		t.Errorf("已经登录着时跳到 %q", loc)
	}

	// 登录着站长的浏览器打开 alice 的链接：说明会换账号；按了以后换成 alice，站长原来的登录退出了。
	adminCookies := admin.Jar.Cookies(mustURL(t, e.srv.URL))
	res, html = e.do(admin, "GET", path, nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "换账号", html, "这台设备上现在登录的是 阿猫", "<b>alice</b>")
	res, _ = e.do(admin, "POST", path, url.Values{}, from("203.0.113.36"))
	expect(t, res, http.StatusSeeOther)
	if !loggedInAs(t, e, admin, "alice") {
		t.Fatal("应该换成 alice 了")
	}
	stale := e.client(false)
	stale.Jar.SetCookies(mustURL(t, e.srv.URL), adminCookies)
	if loggedInAs(t, e, stale, "阿猫") {
		t.Fatal("换账号时站长原来的登录应该退出")
	}

	// 被封禁：封禁之前发的链接按了也登录不了，页面上写着封禁的原因。
	regUser(t, e, "bob")
	verifyMailTo(t, fs, "bob@example.com")
	e.do(other, "POST", "/login/email", url.Values{"login": {"bob"}}, from("203.0.113.37"))
	path, _ = loginLinkMailTo(t, fs, "bob@example.com")
	site := mustUser(t, e, "阿猫")
	if _, _, err := e.svc.Restrict(ctx, site, mustUser(t, e, "bob").ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "1d", Reason: "刷屏"}); err != nil {
		t.Fatal(err)
	}
	bobC := e.client(false)
	res, html = e.do(bobC, "POST", path, url.Values{}, from("203.0.113.38"))
	expect(t, res, http.StatusForbidden)
	contains(t, "被封禁", html, "刷屏")
	if loggedInAs(t, e, bobC, "bob") {
		t.Fatal("被封禁的人不能登录")
	}
	// 被封禁以后不再发。
	e.do(other, "POST", "/login/email", url.Values{"login": {"bob"}}, from("203.0.113.39"))
	fs.None(t, 200*time.Millisecond)
}

// TestLoginLinkOff 测没配邮件的站：登录页没有按钮，几个地址都是 404。
func TestLoginLinkOff(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "站长")
	c := e.client(false)
	_, html := e.do(c, "GET", "/login", nil, nil)
	if strings.Contains(html, "/login/email") || strings.Contains(html, "用邮件登录") {
		t.Error("没配邮件时登录页不该有邮件登录")
	}
	for _, tc := range []struct{ method, path string }{
		{"GET", "/login/email"}, {"POST", "/login/email"}, {"GET", "/login/email/abc"}, {"POST", "/login/email/abc"},
	} {
		res, _ := e.do(c, tc.method, tc.path, url.Values{"login": {"站长"}}, nil)
		expect(t, res, http.StatusNotFound)
	}
}

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
