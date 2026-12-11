package web_test

import (
	"context"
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

var verifyLinkRe = regexp.MustCompile(`https://forum\.example\.com/verify/([A-Za-z0-9_-]{43})`)

// verifyMailTo 等一封发到 to 的验证邮件，返回里面的令牌。
func verifyMailTo(t *testing.T, fs *mailtest.Server, to string) string {
	t.Helper()
	m := fs.Wait(t, 5*time.Second)
	p, err := m.Parse()
	if err != nil {
		t.Fatal(err)
	}
	mt := verifyLinkRe.FindStringSubmatch(p.Text)
	if len(m.To) != 1 || m.To[0] != to || mt == nil || !strings.Contains(p.HTML, mt[0]) {
		t.Fatalf("应该收到发给 %s 的验证邮件，收到 %v %s\n%s", to, m.To, p.Subject, p.Text)
	}
	return mt[1]
}

func TestVerifyEmailFlow(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{})
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
	fs.None(t, 200*time.Millisecond) // 第一个用户（站长）不用验证
	_, html := e.do(admin, "GET", "/", nil, nil)
	if strings.Contains(html, "verify-bar") || !strings.Contains(html, `class="fab"`) {
		t.Fatal("站长不用验证邮箱")
	}
	_, html = e.do(admin, "POST", "/new", url.Values{"board": {"1"}, "title": {"欢迎新朋友"}, "body": {"来打个招呼吧。"}}, nil)
	th, err := e.svc.DB().Thread.Query().First(ctx)
	if err != nil {
		t.Fatalf("站长发帖失败：%v\n%s", err, html)
	}
	threadPath := "/t/" + strconv.Itoa(th.ID)

	// 注册以后收到验证邮件，照样是登录状态。
	alice := e.client(true)
	res, html := e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, from("203.0.113.2"))
	expect(t, res, http.StatusOK)
	m := fs.Wait(t, 5*time.Second)
	p, _ := m.Parse()
	if m.To[0] != "alice@example.com" || p.Subject != "沉星：验证你的邮箱" || !strings.Contains(p.Text, "欢迎加入沉星") ||
		!strings.Contains(p.Text, "48 小时内有效") {
		t.Fatalf("验证邮件不对：%s\n%s", p.Subject, p.Text)
	}
	firstToken := verifyLinkRe.FindStringSubmatch(p.Text)[1]

	// 页头提示、不显示发帖入口；发帖页跳到验证页；帖子页的回复框换成提示；硬提交回复被拒。
	if !strings.Contains(html, "verify-bar") || !strings.Contains(html, "邮箱还没验证，点一下验证邮件里的链接") ||
		!strings.Contains(html, `href="/verify"`) || strings.Contains(html, `class="fab"`) {
		t.Fatal("没验证的人应该看到页头提示，看不到发帖按钮")
	}
	res, _ = e.do(alice, "GET", "/new", nil, nil)
	if res.Request.URL.Path != "/verify" {
		t.Fatalf("没验证的人打开发帖页应该跳到验证页，实际 %s", res.Request.URL.Path)
	}
	_, html = e.do(alice, "GET", threadPath, nil, nil)
	if !strings.Contains(html, "验证邮箱以后就能回复了") || strings.Contains(html, `name="reply_to"`) || strings.Contains(html, "rx-add") {
		t.Fatal("帖子页应该提示先验证，不显示回复框和回应按钮")
	}
	res, _ = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"偷偷回复一下"}}, nil)
	expect(t, res, http.StatusForbidden)
	res, html = e.do(alice, "POST", "/new", url.Values{"board": {"1"}, "title": {"偷偷发个帖"}, "body": {"偷偷发个帖子"}}, nil)
	expect(t, res, http.StatusForbidden)
	if !strings.Contains(html, "先验证邮箱才能发言") {
		t.Fatal("硬提交发帖应该说明要先验证邮箱")
	}

	// 验证页：信发到哪了、重发。重发以后跳回来说"又发了一封"。
	res, html = e.do(alice, "GET", "/verify", nil, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, "收件邮箱：<b>alice@example.com</b>") || !strings.Contains(html, `action="/verify/resend"`) ||
		strings.Contains(html, "verify-bar") {
		t.Fatal("验证页不对")
	}
	res, html = e.do(alice, "POST", "/verify/resend", url.Values{}, from("203.0.113.3"))
	if res.Request.URL.String() != e.srv.URL+"/verify?sent=1" || !strings.Contains(html, "又发了一封") {
		t.Fatalf("重发以后应该回到验证页：%s", res.Request.URL)
	}
	secondToken := verifyMailTo(t, fs, "alice@example.com")
	// 一小时内最多 forum.VerifyPerHour（3）封，注册时那封也算。
	if forum.VerifyPerHour != 3 {
		t.Fatal("下面按一小时 3 封写的")
	}
	e.do(alice, "POST", "/verify/resend", url.Values{}, from("203.0.113.4"))
	verifyMailTo(t, fs, "alice@example.com")
	res, html = e.do(alice, "POST", "/verify/resend", url.Values{}, from("203.0.113.5"))
	expect(t, res, http.StatusTooManyRequests)
	if !strings.Contains(html, "一小时内最多发 3 封") {
		t.Fatal("发得太多应该说明")
	}
	fs.None(t, 200*time.Millisecond)

	// 打开链接：不缓存、不带 Referer，要再点一下按钮。没登录也能验证。
	guest := e.client(true)
	path := "/verify/" + firstToken
	res, html = e.do(guest, "GET", path, nil, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, "要验证的账号：alice") || !strings.Contains(html, `action="`+path+`"`) {
		t.Fatal("验证确认页不对")
	}
	if res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Referrer-Policy") != "same-origin" {
		t.Fatalf("带令牌的页面不该缓存、不该带 Referer：%v", res.Header)
	}
	if u, _ := e.svc.UserByName(ctx, "alice"); !e.svc.NeedsVerify(u) {
		t.Fatal("光打开链接不能算验证")
	}
	res, html = e.do(guest, "GET", "/verify/not-a-real-token", nil, nil)
	expect(t, res, http.StatusNotFound)
	if !strings.Contains(html, "这个链接无效或者已经过期了") || !strings.Contains(html, "登录后重新发一封") {
		t.Fatal("无效链接应该说明")
	}
	res, html = e.do(guest, "POST", path, url.Values{}, from("203.0.113.6"))
	expect(t, res, http.StatusOK)
	if res.Request.URL.Path != "/verify/done" || !strings.Contains(html, "邮箱验证好了") || !strings.Contains(html, "登录吧") {
		t.Fatalf("验证好应该跳到完成页：%s", res.Request.URL.Path)
	}
	// 其他验证链接一起作废。
	res, _ = e.do(guest, "POST", "/verify/"+secondToken, url.Values{}, from("203.0.113.7"))
	expect(t, res, http.StatusNotFound)

	// alice 那边刷新一下就能回帖了，页头提示也没了；验证页跳回首页。
	_, html = e.do(alice, "GET", threadPath, nil, nil)
	if strings.Contains(html, "verify-bar") || !strings.Contains(html, `name="reply_to"`) {
		t.Fatal("验证以后应该能回复")
	}
	res, _ = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"验证好了，来报个到"}}, nil)
	expect(t, res, http.StatusOK)
	if res, _ = e.do(alice, "GET", "/verify", nil, nil); res.Request.URL.Path != "/" {
		t.Fatal("验证过的人打开验证页应该回首页")
	}

	// 令牌不进日志。
	logs := e.logs.String()
	if strings.Contains(logs, firstToken) || strings.Contains(logs, secondToken) || !strings.Contains(logs, "/verify/…") ||
		!strings.Contains(logs, "kind=verify") || strings.Contains(logs, "alice@example.com") {
		t.Fatalf("日志里不该有令牌和邮箱：\n%s", logs)
	}
}

func TestVerifyChangeEmail(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{})
	ctx := context.Background()
	e.do(e.client(true), "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@exmaple.com"}, "password": {"password-2"}}, from("203.0.113.2"))
	oldToken := verifyMailTo(t, fs, "bob@exmaple.com")

	// 密码不对、邮箱被占用：表单展开，显示错误。
	res, html := e.do(bob, "POST", "/verify/email", url.Values{"email": {"bob@example.com"}, "password": {"wrong-password"}}, from("203.0.113.3"))
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "密码不对") || !strings.Contains(html, `<details class="verify-change" open`) ||
		!strings.Contains(html, `value="bob@example.com"`) {
		t.Fatal("密码不对应该提示，填过的邮箱留着")
	}
	res, html = e.do(bob, "POST", "/verify/email", url.Values{"email": {"cat@example.com"}, "password": {"password-2"}}, from("203.0.113.4"))
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "这个邮箱已经注册过了") {
		t.Fatal("邮箱被占用应该提示")
	}
	fs.None(t, 100*time.Millisecond)

	// 改好：往新邮箱发信，旧链接作废。
	res, html = e.do(bob, "POST", "/verify/email", url.Values{"email": {"bob@example.com"}, "password": {"password-2"}}, from("203.0.113.5"))
	if res.Request.URL.String() != e.srv.URL+"/verify?sent=1" || !strings.Contains(html, "收件邮箱：<b>bob@example.com</b>") {
		t.Fatalf("改好邮箱应该回到验证页：%s", res.Request.URL)
	}
	newToken := verifyMailTo(t, fs, "bob@example.com")
	res, _ = e.do(e.client(true), "GET", "/verify/"+oldToken, nil, nil)
	expect(t, res, http.StatusNotFound)
	e.do(e.client(true), "POST", "/verify/"+newToken, url.Values{}, from("203.0.113.6"))
	if u, _ := e.svc.UserByName(ctx, "bob"); u.Email != "bob@example.com" || e.svc.NeedsVerify(u) {
		t.Fatalf("应该改好邮箱并验证：%s", u.Email)
	}
	// 验证以后不能再从这里改邮箱。
	res, _ = e.do(bob, "POST", "/verify/email", url.Values{"email": {"bob3@example.com"}, "password": {"password-2"}}, from("203.0.113.7"))
	if res.Request.URL.Path != "/" {
		t.Fatal("验证过的人不能从验证页改邮箱")
	}
}

func TestVerifyAdmin(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{})
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
	carol := e.client(true)
	e.do(carol, "POST", "/register", url.Values{"username": {"carol"}, "email": {"carol@example.com"}, "password": {"password-2"}}, from("203.0.113.2"))
	verifyMailTo(t, fs, "carol@example.com")

	_, html := e.do(admin, "GET", "/u/carol", nil, nil)
	if !strings.Contains(html, "邮箱未验证") || !strings.Contains(html, `action="/u/carol/verify"`) {
		t.Fatal("管理员应该看到邮箱未验证和标记按钮")
	}
	res, _ := e.do(carol, "POST", "/u/carol/verify", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(admin, "POST", "/u/carol/verify", url.Values{}, nil)
	expect(t, res, http.StatusOK)
	if u, _ := e.svc.UserByName(ctx, "carol"); e.svc.NeedsVerify(u) {
		t.Fatal("管理员标记以后应该是已验证")
	}
	_, html = e.do(admin, "GET", "/u/carol", nil, nil)
	if strings.Contains(html, `action="/u/carol/verify"`) {
		t.Fatal("验证过以后不该再显示标记按钮")
	}
	l, _, _ := e.svc.ModLogs(ctx, 1, 10)
	if len(l) != 1 || l[0].Action != modlog.ActionUserVerify || l[0].Subject != "carol" {
		t.Fatalf("管理日志：%v", l)
	}
}

// 没配邮件或者关掉了验证：注册完就能发帖，不发验证邮件。
func TestVerifyOff(t *testing.T) {
	check := func(t *testing.T, e *env) (admin *http.Client) {
		t.Helper()
		admin = e.client(true)
		e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
		dave := e.client(true)
		_, html := e.do(dave, "POST", "/register", url.Values{"username": {"dave"}, "email": {"dave@example.com"}, "password": {"password-2"}}, from("203.0.113.2"))
		if strings.Contains(html, "verify-bar") || !strings.Contains(html, `class="fab"`) {
			t.Fatal("不要求验证时注册完就能发帖")
		}
		u, _ := e.svc.UserByName(context.Background(), "dave")
		if u.EmailVerified != nil || e.svc.NeedsVerify(u) {
			t.Fatal("不要求验证时不记成未验证，以后打开验证也不会被限制")
		}
		if n, _ := e.svc.DB().UserToken.Query().Count(context.Background()); n != 0 {
			t.Fatal("不要求验证时不生成令牌")
		}
		return admin
	}
	t.Run("没配邮件", func(t *testing.T) { check(t, newEnv(t)) })
	t.Run("关掉验证", func(t *testing.T) {
		e, fs := mailEnv(t, mailtest.Options{}, "--verify-email=false")
		admin := check(t, e)
		fs.None(t, 200*time.Millisecond)
		if _, html := e.do(admin, "GET", "/admin/mail", nil, nil); !strings.Contains(html, `name="verify" value="1" disabled`) || !strings.Contains(html, "--verify-email") {
			t.Fatal("后台应该说明没要求验证邮箱")
		}
	})
}
