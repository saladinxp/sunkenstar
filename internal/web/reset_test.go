package web_test

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/mail/mailtest"
)

// mailEnv 是配好了假邮件服务器的论坛。
// extra 是另外加的参数（比如 --verify-email=false）。
func mailEnv(t *testing.T, opt mailtest.Options, extra ...string) (*env, *mailtest.Server) {
	t.Helper()
	fs := mailtest.Start(t, opt)
	e := newEnvArgs(t, append([]string{
		"--base-url", "https://forum.example.com",
		"--smtp-host", fs.Host, "--smtp-port", strconv.Itoa(fs.Port), "--smtp-security", "none",
		"--mail-from", "noreply@example.com"}, extra...)...)
	return e, fs
}

// from 让请求看起来来自不同的 IP（本机是信任的代理），免得登录注册的限流挡住测试。
func from(ip string) map[string]string { return map[string]string{"X-Forwarded-For": ip} }

var resetLinkRe = regexp.MustCompile(`https://forum\.example\.com/reset/([A-Za-z0-9_-]{43})`)

func TestResetFlow(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{})
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
	phone := e.client(true) // alice 已经登录的另一台设备
	e.do(phone, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, from("203.0.113.2"))
	verifyMailTo(t, fs, "alice@example.com") // 注册以后的验证邮件，见 verify_test.go
	guest := e.client(true)

	// 登录页有"忘记密码？"，登录失败以后链接带上填过的用户名。
	_, html := e.do(guest, "GET", "/login", nil, nil)
	if !strings.Contains(html, `href="/forgot"`) || !strings.Contains(html, "忘记密码？") {
		t.Fatal("登录页应该有忘记密码的链接")
	}
	_, html = e.do(guest, "POST", "/login", url.Values{"login": {"alice"}, "password": {"wrong-password"}}, from("203.0.113.3"))
	if !strings.Contains(html, `href="/forgot?login=alice"`) {
		t.Fatal("登录失败以后，忘记密码的链接应该带上用户名")
	}
	_, html = e.do(guest, "GET", "/forgot?login=alice", nil, nil)
	if !strings.Contains(html, `name="login" type="text" value="alice"`) || !strings.Contains(html, "发送重置链接") {
		t.Fatal("找回密码页应该填好用户名")
	}

	// 账号不存在：显示和存在时一样的话，不发信。
	res, html := e.do(guest, "POST", "/forgot", url.Values{"login": {"nobody"}}, from("203.0.113.4"))
	expect(t, res, http.StatusOK)
	sent := "如果这个账号存在，重置链接已发送到其注册邮箱"
	if !strings.Contains(html, sent) || strings.Contains(html, `action="/forgot"`) {
		t.Fatal("提交以后应该显示已发送")
	}
	fs.None(t, 200*time.Millisecond)
	res, _ = e.do(guest, "POST", "/forgot", url.Values{"login": {"  "}}, from("203.0.113.4"))
	expect(t, res, http.StatusUnprocessableEntity)

	// 伪造 Host 也没用：链接只用配置的站点地址。
	req, _ := http.NewRequest("POST", e.srv.URL+"/forgot", strings.NewReader(url.Values{"login": {"ALICE"}}.Encode()))
	req.Host = "evil.example"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Forwarded-For", "203.0.113.5")
	res, err := guest.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	expect(t, res, http.StatusOK)
	if !strings.Contains(string(b), sent) {
		t.Fatal("账号存在时显示的话应该和不存在时一样")
	}
	m := fs.Wait(t, 5*time.Second)
	if len(m.To) != 1 || m.To[0] != "alice@example.com" || m.From != "noreply@example.com" {
		t.Fatalf("信封不对：%s → %v", m.From, m.To)
	}
	p, err := m.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if p.Subject != "重置你在 沉星 的密码" || !strings.Contains(p.Text, "alice，你好") || strings.Contains(p.Text, "evil.example") {
		t.Fatalf("找回密码的邮件不对：%s\n%s", p.Subject, p.Text)
	}
	if !strings.Contains(p.HTML, "background:#3473a2;color:#ffffff;") || strings.Contains(p.HTML, "ZgotmplZ") {
		t.Fatalf("按钮应该是站点配色（默认冰蓝）的颜色：\n%s", p.HTML)
	}
	if from, _ := p.Header.AddressList("From"); len(from) != 1 || from[0].Name != "沉星" {
		t.Fatalf("发件人没写名字时应该用站名：%v", from)
	}
	mt := resetLinkRe.FindStringSubmatch(p.Text)
	if mt == nil || !strings.Contains(p.HTML, mt[0]) {
		t.Fatalf("邮件里应该有重置链接：\n%s", p.Text)
	}
	token := mt[1]
	path := "/reset/" + token

	// 打开链接：不缓存、不带 Referer。
	res, html = e.do(guest, "GET", path, nil, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, "为 alice 设置新密码") || !strings.Contains(html, `autocomplete="new-password"`) {
		t.Fatal("设置新密码页不对")
	}
	if res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Referrer-Policy") != "same-origin" {
		t.Fatalf("带令牌的页面不该缓存、不该带 Referer：%v", res.Header)
	}
	res, html = e.do(guest, "GET", "/reset/not-a-real-token", nil, nil)
	expect(t, res, http.StatusNotFound)
	if !strings.Contains(html, "这个链接无效或已过期") {
		t.Fatal("无效链接应该说明")
	}

	// 新密码太短。
	res, html = e.do(guest, "POST", path, url.Values{"password": {"short"}}, from("203.0.113.6"))
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "密码至少 8 位") {
		t.Fatal("密码太短应该提示")
	}

	// 设好新密码：这台设备登录，别的设备退出，收到提醒邮件。
	res, html = e.do(guest, "POST", path, url.Values{"password": {"brand-new-pw"}}, from("203.0.113.7"))
	expect(t, res, http.StatusOK)
	if res.Request.URL.Path != "/reset/done" || !strings.Contains(html, "这台设备已自动登录") {
		t.Fatalf("改好密码应该跳到完成页：%s", res.Request.URL.Path)
	}
	if res, _ = e.do(guest, "GET", "/notifications", nil, nil); res.Request.URL.Path != "/notifications" {
		t.Fatal("改好密码以后这台设备应该是登录状态")
	}
	nf := e.client(false)
	nf.Jar = phone.Jar
	if res, _ = e.do(nf, "GET", "/notifications", nil, nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("别的设备应该退出登录，实际 %d", res.StatusCode)
	}
	m = fs.Wait(t, 5*time.Second)
	p, _ = m.Parse()
	if m.To[0] != "alice@example.com" || p.Subject != "你在 沉星 的密码已修改" || !strings.Contains(p.Text, "IP 203.0.113.7") ||
		!strings.Contains(p.Text, "https://forum.example.com/forgot") {
		t.Fatalf("提醒邮件不对：%s\n%s", p.Subject, p.Text)
	}
	if _, err := e.svc.Authenticate(ctx, "alice", "brand-new-pw"); err != nil {
		t.Fatalf("新密码应该能登录：%v", err)
	}

	// 链接用过就作废。
	res, _ = e.do(e.client(true), "POST", path, url.Values{"password": {"another-pw-1"}}, from("203.0.113.8"))
	expect(t, res, http.StatusNotFound)

	// 令牌不进日志。
	logs := e.logs.String()
	if strings.Contains(logs, token) || !strings.Contains(logs, "/reset/…") || !strings.Contains(logs, "kind=reset") {
		t.Fatalf("日志里不该有令牌：\n%s", logs)
	}

	// 一小时内最多发 ResetPerHour 封（改好密码时旧链接都删了，重新算），多的不发，页面照样说发了。
	for range forum.ResetPerHour {
		e.do(guest, "POST", "/forgot", url.Values{"login": {"alice@example.com"}}, from("203.0.113.9"))
		fs.Wait(t, 5*time.Second)
	}
	_, html = e.do(guest, "POST", "/forgot", url.Values{"login": {"alice"}}, from("203.0.113.10"))
	if !strings.Contains(html, sent) {
		t.Fatal("发得太多时页面也应该说发了")
	}
	fs.None(t, 300*time.Millisecond)
}

func TestResetMailFails(t *testing.T) {
	// 邮件服务器出错：页面照常，错误记在日志里。
	e, _ := mailEnv(t, mailtest.Options{Reject: "550 5.7.1 sender not verified"})
	c := e.client(true)
	e.do(c, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, nil)
	res, html := e.do(e.client(true), "POST", "/forgot", url.Values{"login": {"阿猫"}}, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, "重置链接已发送到其注册邮箱") {
		t.Fatal("页面应该照常")
	}
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(e.logs.String(), "sender not verified") {
		if time.Now().After(deadline) {
			t.Fatalf("日志里应该记下邮件服务器的原话：\n%s", e.logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 后台的测试邮件当场显示错误。
	hx := map[string]string{"HX-Request": "true"}
	res, frag := e.do(c, "POST", "/admin/mail/test", nil, hx)
	expect(t, res, http.StatusOK)
	if !strings.Contains(frag, "发送失败") || !strings.Contains(frag, "sender not verified") {
		t.Fatalf("测试邮件的错误：%s", frag)
	}
}

func TestMailAdmin(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{})
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	verifyMailTo(t, fs, "alice@example.com")

	_, html := e.do(admin, "GET", "/admin/mail", nil, nil)
	if !strings.Contains(html, fs.Addr()+" · 发件人 沉星 &lt;noreply@example.com&gt;") || !strings.Contains(html, `hx-post="/admin/mail/test"`) ||
		!strings.Contains(html, "发送到你的邮箱 cat@example.com") || !strings.Contains(html, `name="verify" value="1" checked`) {
		t.Fatal("后台应该显示邮件服务器、测试按钮和要求验证邮箱")
	}
	hx := map[string]string{"HX-Request": "true"}
	res, frag := e.do(admin, "POST", "/admin/mail/test", nil, hx)
	expect(t, res, http.StatusOK)
	if !strings.Contains(frag, "已发送") || strings.Contains(frag, "<html") {
		t.Fatalf("测试邮件结果：%s", frag)
	}
	m := fs.Wait(t, 5*time.Second)
	p, _ := m.Parse()
	if m.To[0] != "cat@example.com" || p.Subject != "沉星 的测试邮件" || !strings.Contains(p.Text, fs.Addr()) {
		t.Fatalf("测试邮件：%v %s\n%s", m.To, p.Subject, p.Text)
	}
	res, frag = e.do(e.client(false), "POST", "/admin/mail/test", nil, hx)
	if strings.Contains(frag, "已发送") || !strings.HasPrefix(res.Header.Get("HX-Redirect"), "/login") {
		t.Fatal("没登录不能发测试邮件，应该跳到登录页")
	}
	res, _ = e.do(alice, "POST", "/admin/mail/test", nil, hx)
	expect(t, res, http.StatusForbidden)
	fs.None(t, 100*time.Millisecond)

	// 英文界面发英文邮件（没设站名时站名也跟着语言走）。
	e.do(e.client(true), "POST", "/forgot", url.Values{"login": {"alice"}}, map[string]string{"Accept-Language": "en"})
	p, _ = fs.Wait(t, 5*time.Second).Parse()
	if p.Subject != "Reset your SunkenStar password" || !strings.Contains(p.Text, "Hi alice,") {
		t.Fatalf("英文邮件：%s\n%s", p.Subject, p.Text)
	}
}

func TestResetWithoutMail(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)

	// 没配邮件：找回密码页说明情况，让人找管理员。
	for _, method := range []string{"GET", "POST"} {
		res, html := e.do(e.client(true), method, "/forgot", url.Values{"login": {"alice"}}, nil)
		expect(t, res, http.StatusOK)
		if !strings.Contains(html, "本站尚未配置邮件") || strings.Contains(html, `action="/forgot"`) {
			t.Fatalf("%s /forgot：没配邮件时应该说明", method)
		}
	}
	if n, _ := e.svc.DB().UserToken.Query().Count(ctx); n != 0 {
		t.Fatal("没配邮件时不应该生成令牌")
	}
	_, html := e.do(admin, "GET", "/admin/mail", nil, nil)
	if !strings.Contains(html, "有用户忘记密码时，可以在其个人主页生成重置链接") || strings.Contains(html, "/admin/mail/test") {
		t.Fatal("后台应该说明怎么配置邮件")
	}

	// 管理员在个人主页上生成链接；别人不行。
	_, html = e.do(admin, "GET", "/u/alice", nil, nil)
	if !strings.Contains(html, `hx-post="/u/alice/reset-link"`) {
		t.Fatal("管理员看别人的主页应该有生成链接的按钮")
	}
	_, html = e.do(alice, "GET", "/u/%E9%98%BF%E7%8C%AB", nil, nil)
	if strings.Contains(html, "reset-link") {
		t.Fatal("普通成员不应该看到生成链接的按钮")
	}
	res, _ := e.do(alice, "POST", "/u/%E9%98%BF%E7%8C%AB/reset-link", nil, nil)
	expect(t, res, http.StatusForbidden)
	hx := map[string]string{"HX-Request": "true"}
	res, _ = e.do(admin, "POST", "/u/nobody/reset-link", nil, hx)
	expect(t, res, http.StatusNotFound)

	res, frag := e.do(admin, "POST", "/u/alice/reset-link", nil, hx)
	expect(t, res, http.StatusOK)
	link := regexp.MustCompile(`value="(http://127\.0\.0\.1:\d+/reset/[A-Za-z0-9_-]{43})"`).FindStringSubmatch(frag)
	if link == nil || strings.Contains(frag, "<html") || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("应该返回链接片段：%s", frag)
	}
	// 没有 HTMX 时显示一个页面。
	res, html = e.do(admin, "POST", "/u/alice/reset-link", nil, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, "<html") || !strings.Contains(html, "/reset/") {
		t.Fatal("没有 HTMX 时应该显示带链接的页面")
	}
	l, _, _ := e.svc.ModLogs(ctx, 1, 10)
	if len(l) != 2 || l[0].Action != modlog.ActionUserResetLink || l[0].Subject != "alice" {
		t.Fatalf("应该记进管理日志：%+v", l)
	}
	if _, html = e.do(admin, "GET", "/admin/log", nil, nil); !strings.Contains(html, "生成重置密码链接") {
		t.Fatal("管理日志页应该显示这个操作")
	}

	// 用链接设置新密码。没配邮件就不发提醒。
	path := strings.TrimPrefix(link[1], e.srv.URL)
	res, html = e.do(e.client(true), "POST", path, url.Values{"password": {"from-admin-link"}}, nil)
	expect(t, res, http.StatusOK)
	if res.Request.URL.Path != "/reset/done" {
		t.Fatalf("应该跳到完成页：%s\n%.300s", res.Request.URL.Path, html)
	}
	if _, err := e.svc.Authenticate(ctx, "alice", "from-admin-link"); err != nil {
		t.Fatal(err)
	}
}
