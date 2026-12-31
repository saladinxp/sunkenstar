package web_test

import (
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/mail/mailtest"
)

// tfClock 让论坛的钟能往前拨：一个验证码只能用一次，测试里不能真等 30 秒。要在发第一个请求前调用。
type tfClock struct{ off atomic.Int64 }

func newTFClock(e *env) *tfClock {
	c := &tfClock{}
	e.svc.Now = func() time.Time { return time.Now().Add(time.Duration(c.off.Load())) }
	return c
}

func (c *tfClock) now() time.Time { return time.Now().Add(time.Duration(c.off.Load())) }

// code 拨到下一个没用过的验证码，返回它。
func (c *tfClock) code(t *testing.T, secret string) string {
	t.Helper()
	c.off.Add(int64(time.Minute))
	v, err := auth.TOTPCode(secret, auth.TOTPStep(c.now()))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func lacksText(t *testing.T, what, body string, bad ...string) {
	t.Helper()
	for _, w := range bad {
		if strings.Contains(body, w) {
			t.Errorf("%s里不该有 %q", what, w)
		}
	}
}

func goesTo(t *testing.T, what string, res *http.Response, want string) {
	t.Helper()
	if loc := res.Header.Get("Location"); res.StatusCode != http.StatusSeeOther || loc != want {
		t.Fatalf("%s：%d 跳到 %q，应该去 %q", what, res.StatusCode, loc, want)
	}
}

var (
	tfKeyRe    = regexp.MustCompile(`name="key" value="([^"]+)"`)
	tfSecretRe = regexp.MustCompile(`secret=([A-Z2-7]{32})&`)
	tfCodeRe   = regexp.MustCompile(`<li><code>([2-9a-z]{5}-[2-9a-z]{5})</code></li>`)
)

func recoveryIn(t *testing.T, page string) []string {
	t.Helper()
	var out []string
	for _, m := range tfCodeRe.FindAllStringSubmatch(page, -1) {
		out = append(out, m[1])
	}
	if len(out) != forum.RecoveryCodes {
		t.Fatalf("页面上有 %d 个恢复码：%.3000s", len(out), page)
	}
	return out
}

// turnOn2FA 照着页面走一遍打开两步验证，返回密钥和恢复码。
func turnOn2FA(t *testing.T, e *env, c *http.Client, clk *tfClock, password, ip string) (string, []string) {
	t.Helper()
	res, page := e.do(c, "POST", "/settings/2fa/setup", url.Values{"password": {password}}, from(ip))
	expect(t, res, http.StatusOK)
	key, secret := tfKeyRe.FindStringSubmatch(page), tfSecretRe.FindStringSubmatch(html.UnescapeString(page))
	if key == nil || secret == nil {
		t.Fatalf("扫码页不对：%.3000s", page)
	}
	res, page = e.do(c, "POST", "/settings/2fa/enable", url.Values{"key": {key[1]}, "code": {clk.code(t, secret[1])}}, from(ip))
	expect(t, res, http.StatusOK)
	return secret[1], recoveryIn(t, page)
}

func passLogin(e *env, c *http.Client, name, next, ip string) *http.Response {
	res, _ := e.do(c, "POST", "/login", url.Values{"login": {name}, "password": {"password-" + name}, "next": {next}}, from(ip))
	return res
}

func TestTwoFactorFlow(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{}, "--verify-email=false")
	clk := newTFClock(e)
	subject := func(want string) string {
		t.Helper()
		p, err := fs.Wait(t, 5*time.Second).Parse()
		if err != nil || !strings.Contains(p.Subject, want) {
			t.Fatalf("应该收到 %q，收到 %q %v", want, p.Subject, err)
		}
		return p.Text
	}
	admin := regUser(t, e, "阿猫")
	alice := regUser(t, e, "alice")

	// 设置页：没打开。
	_, page := e.do(alice, "GET", "/settings/security", nil, nil)
	contains(t, "设置页", page, `id="twofactor"`, "开启两步验证", `action="/settings/2fa/setup"`, `id="tf-password"`)
	lacksText(t, "没打开的设置页", page, "/settings/2fa/off", `id="pk-code"`)

	// 密码不对不给二维码。
	res, page := e.do(alice, "POST", "/settings/2fa/setup", url.Values{"password": {"wrong"}}, from("203.0.113.1"))
	expect(t, res, http.StatusUnprocessableEntity)
	lacksText(t, "密码不对", page, "otpauth:", "tf-qr")
	contains(t, "密码不对", page, "field-err")

	// 二维码页：不缓存，有二维码、密钥、给手机点的链接。
	res, page = e.do(alice, "POST", "/settings/2fa/setup", url.Values{"password": {"password-alice"}}, from("203.0.113.1"))
	expect(t, res, http.StatusOK)
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Error("写着密钥的页面不能缓存")
	}
	contains(t, "扫码页", page, `class="tf-qr"`, `<path d="M0 0h7v1h-7z`, `href="otpauth://totp/`, `autocomplete="one-time-code"`)
	key, secret := tfKeyRe.FindStringSubmatch(page)[1], tfSecretRe.FindStringSubmatch(html.UnescapeString(page))[1]

	// 填错了：还是同一个二维码。别人拿这个 key 不行。
	res, page = e.do(alice, "POST", "/settings/2fa/enable", url.Values{"key": {key}, "code": {"12"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "填错了", page, secret, key, "验证码是 6 位数字")
	res, page = e.do(admin, "POST", "/settings/2fa/enable", url.Values{"key": {key}, "code": {clk.code(t, secret)}}, nil)
	expect(t, res, http.StatusBadRequest)
	contains(t, "别人的 key", page, "请重新扫描二维码")
	if u := mustUser(t, e, "alice"); has2FA(t, e, u) || has2FA(t, e, mustUser(t, e, "阿猫")) {
		t.Fatal("还不该打开")
	}

	// 填对了：打开，显示恢复码，发提醒。
	form := url.Values{"key": {key}, "code": {clk.code(t, secret)}}
	res, page = e.do(alice, "POST", "/settings/2fa/enable", form, nil)
	expect(t, res, http.StatusOK)
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Error("写着恢复码的页面不能缓存")
	}
	codes := recoveryIn(t, page)
	contains(t, "恢复码页", page, "还需完成最后一步", `download="recovery-codes.txt"`, `href="data:text/plain;charset=utf-8,`, "data-copy-text=")
	subject(" 开启了两步验证")
	// 在恢复码那页按刷新：说已经打开了，不说"等太久"。
	res, page = e.do(alice, "POST", "/settings/2fa/enable", form, nil)
	expect(t, res, http.StatusBadRequest)
	contains(t, "刷新恢复码页", page, "两步验证已开启", "剩余 10 个恢复码")
	lacksText(t, "设置页", page, codes[0], secret)
	res, _ = e.do(alice, "POST", "/settings/2fa/setup", url.Values{"password": {"password-alice"}}, from("203.0.113.1"))
	expect(t, res, http.StatusConflict)

	// ---- 用密码登录 ----
	phone := e.client(false)
	goesTo(t, "密码登录", passLogin(e, phone, "alice", "/b/talk", "203.0.113.2"), "/login/2fa")
	if loggedInAs(t, e, phone, "alice") {
		t.Fatal("还没填验证码不该登录了")
	}
	res, page = e.do(phone, "GET", "/login/2fa", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "填验证码的页面", page, "<b>alice</b>", `name="code"`, `name="recovery"`, `inputmode="numeric"`, "noindex")
	res, page = e.do(phone, "POST", "/login/2fa", url.Values{"code": {"abc"}}, from("203.0.113.2"))
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "填错了", page, "field-err")
	good := clk.code(t, secret)
	res, _ = e.do(phone, "POST", "/login/2fa", url.Values{"code": {good}}, from("203.0.113.2"))
	goesTo(t, "填对了", res, "/b/talk")
	if !loggedInAs(t, e, phone, "alice") {
		t.Fatal("填对了应该登录了")
	}
	// 登录好了再后退、再提交：回首页，不报错。
	for _, m := range []string{"GET", "POST"} {
		res, _ = e.do(phone, m, "/login/2fa", url.Values{"code": {good}}, from("203.0.113.2"))
		goesTo(t, "登录以后再来", res, "/")
	}
	// 没过第一步的人直接来：回登录页。
	for _, m := range []string{"GET", "POST"} {
		res, _ = e.do(e.client(false), m, "/login/2fa", url.Values{"code": {good}}, from("203.0.113.3"))
		goesTo(t, "没过第一步", res, "/login?e=2fa&next=%2F")
	}
	// 同一个验证码在另一台设备上不能再用。
	thief := e.client(false)
	passLogin(e, thief, "alice", "/", "203.0.113.4")
	res, page = e.do(thief, "POST", "/login/2fa", url.Values{"code": {good}}, from("203.0.113.4"))
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "用过的验证码", page, "此验证码已使用")
	// 错满 5 次要从头登录，那以后填对的也不认。
	for i := range 4 {
		res, _ = e.do(thief, "POST", "/login/2fa", url.Values{"code": {"zz"}}, from("203.0.113.5"))
		if i < 3 {
			expect(t, res, http.StatusUnprocessableEntity)
		}
	}
	goesTo(t, "错太多次", res, "/login?e=2fa_tries&next=%2F")
	_, page = e.do(thief, "GET", "/login?e=2fa_tries&next=%2F", nil, nil)
	contains(t, "登录页", page, "验证码错误次数过多")
	res, _ = e.do(thief, "POST", "/login/2fa", url.Values{"code": {clk.code(t, secret)}}, from("203.0.113.6"))
	goesTo(t, "作废以后", res, "/login?e=2fa&next=%2F")
	if loggedInAs(t, e, thief, "alice") {
		t.Fatal("不该登录了")
	}

	// 过了第一步以后改了密码：要从头登录。
	late := e.client(false)
	passLogin(e, late, "alice", "/", "203.0.113.7")
	res, _ = e.do(alice, "POST", "/settings/password", url.Values{"password": {"password-alice"}, "new_password": {"password-alice2"}}, from("203.0.113.8"))
	expect(t, res, http.StatusSeeOther)
	subject(" 的密码已修改")
	if !loggedInAs(t, e, alice, "alice") {
		t.Fatal("改密码的这台不用再填验证码")
	}
	res, _ = e.do(late, "POST", "/login/2fa", url.Values{"code": {clk.code(t, secret)}}, from("203.0.113.7"))
	goesTo(t, "改了密码以后", res, "/login?e=2fa&next=%2F")

	// 日志里没有密钥、验证码、恢复码。
	lacksText(t, "日志", e.logs.String(), secret, codes[0], good)
}

// 恢复码，用邮件登录，找回密码，换账号，关掉。
func TestTwoFactorRecovery(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{}, "--verify-email=false")
	clk := newTFClock(e)
	subject := func(want string) string {
		t.Helper()
		p, err := fs.Wait(t, 5*time.Second).Parse()
		if err != nil || !strings.Contains(p.Subject, want) {
			t.Fatalf("应该收到 %q，收到 %q %v", want, p.Subject, err)
		}
		return p.Text
	}
	regUser(t, e, "阿猫")
	secret, codes := turnOn2FA(t, e, regUser(t, e, "alice"), clk, "password-alice", "203.0.113.1")
	subject(" 开启了两步验证")

	// ---- 恢复码 ----
	login2 := func(ip string) *http.Client {
		t.Helper()
		c := e.client(false)
		res, _ := e.do(c, "POST", "/login", url.Values{"login": {"alice"}, "password": {"password-alice"}}, from(ip))
		goesTo(t, "密码登录", res, "/login/2fa")
		return c
	}
	lost := login2("203.0.113.9")
	res, page := e.do(lost, "POST", "/login/2fa", url.Values{"recovery": {"aaaaa-aaaaa"}}, from("203.0.113.9"))
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "恢复码不对", page, `<details class="tf-more" open>`)
	res, _ = e.do(lost, "POST", "/login/2fa", url.Values{"recovery": {strings.ToUpper(codes[0])}}, from("203.0.113.9"))
	goesTo(t, "用恢复码", res, "/settings/security?2fa=recovery#twofactor")
	if txt := subject("用恢复码登录了"); !strings.Contains(txt, "203.0.113.9") || !strings.Contains(txt, "https://forum.example.com/forgot") {
		t.Fatalf("提醒邮件：%s", txt)
	}
	_, page = e.do(lost, "GET", "/settings/security?2fa=recovery", nil, nil)
	contains(t, "用完恢复码", page, "刚才使用了一个恢复码", "剩余 9 个恢复码")

	// 换一组：验证码不对时那个小表单展开着，对了显示新的。
	res, page = e.do(lost, "POST", "/settings/2fa/recovery", url.Values{"code": {codes[0]}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if n := strings.Count(page, `<details class="tf-more" open>`); n != 1 {
		t.Errorf("应该只展开一个，有 %d 个", n)
	}
	res, page = e.do(lost, "POST", "/settings/2fa/recovery", url.Values{"code": {clk.code(t, secret)}}, nil)
	expect(t, res, http.StatusOK)
	if fresh := recoveryIn(t, page); fresh[1] == codes[1] {
		t.Fatal("要换成新的")
	}
	contains(t, "换一组", page, "原有恢复码均已失效")

	// ---- 用邮件登录、找回密码 ----
	byMail := e.client(false)
	e.do(byMail, "POST", "/login/email", url.Values{"login": {"alice"}, "next": {"/b/talk"}}, from("203.0.113.10"))
	path, token := loginLinkMailTo(t, fs, "alice@example.com")
	e.do(byMail, "GET", path, nil, nil)
	res, _ = e.do(byMail, "POST", "/login/email/"+token, url.Values{"next": {"/b/talk"}}, from("203.0.113.10"))
	goesTo(t, "邮件登录", res, "/login/2fa")
	res, _ = e.do(byMail, "POST", "/login/2fa", url.Values{"code": {clk.code(t, secret)}}, from("203.0.113.10"))
	goesTo(t, "邮件登录填完", res, "/b/talk")

	forgot := e.client(false)
	e.do(forgot, "POST", "/forgot", url.Values{"login": {"alice"}}, from("203.0.113.11"))
	p, err := fs.Wait(t, 5*time.Second).Parse()
	if err != nil {
		t.Fatal(err)
	}
	reset := resetLinkRe.FindStringSubmatch(p.Text)[1]
	res, _ = e.do(forgot, "POST", "/reset/"+reset, url.Values{"password": {"password-alice-2"}}, from("203.0.113.11"))
	goesTo(t, "找回密码以后", res, "/login/2fa")
	subject(" 的密码已修改")
	_, page = e.do(forgot, "GET", "/login/2fa", nil, nil)
	contains(t, "找回密码以后填验证码", page, "新密码已设置")
	res, _ = e.do(forgot, "POST", "/login/2fa", url.Values{"code": {clk.code(t, secret)}}, from("203.0.113.12"))
	goesTo(t, "找回密码填完", res, "/reset/done")
	if !loggedInAs(t, e, forgot, "alice") {
		t.Fatal("应该登录了")
	}

	// ---- 换账号：浏览器上登录着 bob，用密码登录 alice，没填验证码前 bob 还在 ----
	bob := regUser(t, e, "bob")
	alice2 := url.Values{"login": {"alice"}, "password": {"password-alice-2"}}
	res, _ = e.do(bob, "POST", "/login", alice2, from("203.0.113.13"))
	goesTo(t, "换账号", res, "/login/2fa")
	if !loggedInAs(t, e, bob, "bob") {
		t.Fatal("还没填验证码，bob 不该退出")
	}
	res, _ = e.do(bob, "GET", "/login/2fa", nil, nil)
	expect(t, res, http.StatusOK)
	res, _ = e.do(bob, "POST", "/login/2fa", url.Values{"code": {clk.code(t, secret)}}, from("203.0.113.13"))
	goesTo(t, "换账号填完", res, "/")
	if n := deviceCount(t, e, "bob"); n != 0 {
		t.Fatalf("换了账号以后 bob 还登录着 %d 个", n)
	}

	// ---- 关掉 ----
	res, page = e.do(forgot, "POST", "/settings/2fa/off", url.Values{"code": {"000"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "关的时候填错", page, `<details class="tf-more" open>`)
	res, _ = e.do(forgot, "POST", "/settings/2fa/off", url.Values{"code": {clk.code(t, secret)}}, nil)
	goesTo(t, "关掉", res, "/settings/security?2fa=off#twofactor")
	subject("两步验证已关闭")
	_, page = e.do(forgot, "GET", "/settings/security?2fa=off", nil, nil)
	contains(t, "关掉以后", page, "两步验证已关闭。", `action="/settings/2fa/setup"`)
	res, _ = e.do(e.client(false), "POST", "/login", alice2, from("203.0.113.14"))
	goesTo(t, "关掉以后登录", res, "/")
}

func has2FA(t *testing.T, e *env, u *ent.User) bool {
	t.Helper()
	tf, err := e.svc.TwoFactor(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return tf != nil
}

func deviceCount(t *testing.T, e *env, name string) int {
	t.Helper()
	list, more, err := e.svc.Devices(context.Background(), mustUser(t, e, name).ID)
	if err != nil {
		t.Fatal(err)
	}
	return len(list) + more
}

// 管理员在别人主页上关：只有管理员看得到、点得动，本人收到提醒，记进管理日志。
func TestTwoFactorAdminOff(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{}, "--verify-email=false")
	clk := newTFClock(e)
	admin, alice, bob := regUser(t, e, "阿猫"), regUser(t, e, "alice"), regUser(t, e, "bob")
	turnOn2FA(t, e, alice, clk, "password-alice", "203.0.113.1")
	fs.Wait(t, 5*time.Second)

	_, page := e.do(admin, "GET", "/u/alice", nil, nil)
	contains(t, "alice 的主页", page, `action="/u/alice/2fa-off"`)
	_, page = e.do(admin, "GET", "/u/bob", nil, nil)
	lacksText(t, "没打开的人的主页", page, "2fa-off")
	_, page = e.do(bob, "GET", "/u/alice", nil, nil)
	lacksText(t, "别人看 alice 的主页", page, "2fa-off", "两步验证")

	res, _ := e.do(bob, "POST", "/u/alice/2fa-off", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)
	if !has2FA(t, e, mustUser(t, e, "alice")) {
		t.Fatal("bob 关不掉")
	}
	for range 2 { // 连点两下也不报错
		res, _ = e.do(admin, "POST", "/u/alice/2fa-off", url.Values{}, nil)
		goesTo(t, "管理员关", res, "/u/alice#ban")
	}
	if has2FA(t, e, mustUser(t, e, "alice")) {
		t.Fatal("应该关掉了")
	}
	m := fs.Wait(t, 5*time.Second)
	p, err := m.Parse()
	if err != nil || m.To[0] != "alice@example.com" || !strings.Contains(p.Subject, "管理员关闭了你在 ") {
		t.Fatalf("提醒邮件：%v %s %v", m.To, p.Subject, err)
	}
	fs.None(t, 100*time.Millisecond)
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	if n := strings.Count(page, "关闭两步验证"); n < 1 {
		t.Fatalf("管理日志里没有：%.1500s", page)
	}

	// 管理员不能这样关自己的。
	turnOn2FA(t, e, admin, clk, "password-阿猫", "203.0.113.2")
	_, page = e.do(admin, "GET", "/u/"+url.PathEscape("阿猫"), nil, nil)
	lacksText(t, "自己的主页", page, "2fa-off")
	res, _ = e.do(admin, "POST", "/u/"+url.PathEscape("阿猫")+"/2fa-off", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)
}

// 第三方登录也要填验证码。
func TestTwoFactorOAuth(t *testing.T) {
	t.Setenv("SUNKENSTAR_OAUTH_GITHUB_SECRET", "github-secret")
	e := newEnvArgs(t, "--base-url", "http://forum.test", "--oauth-github-id", "github-id")
	clk := newTFClock(e)
	fake := newFakeOAuth(t)
	e.web.SetOAuthBase(fake.srv.URL)
	who := map[string]any{"id": 1001, "login": "octocat"}
	mails := []map[string]any{{"email": "octo@example.com", "primary": true, "verified": true}}
	regUser(t, e, "阿猫")
	oauth := func(c *http.Client, ip string) *http.Response {
		t.Helper()
		res, _ := e.do(c, "GET", "/oauth/github?next=%2Fb%2Ftalk", nil, from(ip))
		res, _ = e.do(c, "GET", fake.authorize(res.Header.Get("Location"), who, mails), nil, from(ip))
		return res
	}
	octo := e.client(false)
	goesTo(t, "第一次用 GitHub", oauth(octo, "203.0.113.1"), "/oauth/signup")
	e.do(octo, "POST", "/oauth/signup", url.Values{"username": {"octocat"}}, from("203.0.113.1"))

	// 没有密码的账号：设置页不问密码，也能打开。
	_, page := e.do(octo, "GET", "/settings/security", nil, nil)
	lacksText(t, "没有密码的设置页", page, `id="tf-password"`)
	secret, _ := turnOn2FA(t, e, octo, clk, "", "203.0.113.1")
	c := e.client(false)
	goesTo(t, "GitHub 登录", oauth(c, "203.0.113.2"), "/login/2fa")
	if loggedInAs(t, e, c, "octocat") {
		t.Fatal("还没填验证码")
	}
	res, _ := e.do(c, "POST", "/login/2fa", url.Values{"code": {clk.code(t, secret)}}, from("203.0.113.2"))
	goesTo(t, "GitHub 登录填完", res, "/b/talk")

}

// Passkey 登录不用再填验证码，所以加的时候要填。
func TestTwoFactorPasskey(t *testing.T) {
	e := newEnv(t)
	clk := newTFClock(e)
	const form, origin = "application/x-www-form-urlencoded", "http://localhost"
	regUser(t, e, "阿猫")
	c := regUser(t, e, "alice")
	secret, _ := turnOn2FA(t, e, c, clk, "password-alice", "203.0.113.1")
	// 换到 localhost 上来（Passkey 只能用域名）。测试的客户端按 Host 存 Cookie，要在这边再登录一次。
	local := map[string]string{"Host": "localhost", "X-Forwarded-For": "203.0.113.2"}
	res, _ := e.do(c, "POST", "/login", url.Values{"login": {"alice"}, "password": {"password-alice"}, "next": {"/settings"}}, local)
	goesTo(t, "密码登录", res, "/login/2fa")
	res, _ = e.do(c, "POST", "/login/2fa", url.Values{"code": {clk.code(t, secret)}}, local)
	goesTo(t, "填完", res, "/settings")
	_, page := e.do(c, "GET", "/settings/login", nil, local)
	contains(t, "设置页", page, `id="pk-code"`)
	for i, bad := range []string{"", "&code=12", "&code=aaaaa-aaaaa"} {
		res, b := e.post(c, "/settings/passkeys/options", "203.0.113."+strconv.Itoa(20+i), form, "password=password-alice&name=x"+bad)
		if res.StatusCode != http.StatusUnprocessableEntity || jsonField(t, b, "error") == "" {
			t.Fatalf("没填对验证码（%q）：%d %s", bad, res.StatusCode, b)
		}
	}
	// 别的地方没填对时不白白用掉一个验证码。
	code := clk.code(t, secret)
	if res, b := e.post(c, "/settings/passkeys/options", "203.0.113.30", form, "password=password-alice&code="+code+"&name="+url.QueryEscape(strings.Repeat("长", 40))); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("名字太长：%d %s", res.StatusCode, b)
	}
	res, b := e.post(c, "/settings/passkeys/options", "203.0.113.31", form, "password=password-alice&name=key&code="+code)
	if res.StatusCode != http.StatusOK || !json.Valid(b) {
		t.Fatalf("填对了：%d %s", res.StatusCode, b)
	}
	key := newSoftKey(t)
	if res, b = e.post(c, "/settings/passkeys", "203.0.113.31", "application/json", key.create(t, b, origin)); res.StatusCode != http.StatusOK {
		t.Fatalf("添加 Passkey：%d %s", res.StatusCode, b)
	}
	// 用它登录：不用再填验证码。
	pk := e.client(false)
	_, b = e.post(pk, "/login/passkey/options", "203.0.113.32", form, "")
	if res, b = e.post(pk, "/login/passkey", "203.0.113.32", "application/json", key.get(t, b, origin)); res.StatusCode != http.StatusOK || strings.Contains(jsonField(t, b, "redirect"), "2fa") {
		t.Fatalf("Passkey 登录：%d %s", res.StatusCode, b)
	}
	if _, page = e.do(pk, "GET", "/settings/security", nil, local); !strings.Contains(page, `id="devices"`) {
		t.Fatal("Passkey 登录以后直接进来")
	}
}

// 验证码按人限流：知道密码的人换着 IP、一遍遍从头登录也不能一直猜。
func TestTwoFactorGuessLimit(t *testing.T) {
	e := newEnv(t)
	clk := newTFClock(e)
	alice := regUser(t, e, "alice")
	turnOn2FA(t, e, alice, clk, "password-alice", "203.0.113.1")
	blocked := 0
	for i := range 4 {
		c, ip := e.client(false), "203.0.114."+strconv.Itoa(i+1)
		goesTo(t, "密码登录", passLogin(e, c, "alice", "/", ip), "/login/2fa")
		for range 4 {
			res, page := e.do(c, "POST", "/login/2fa", url.Values{"code": {"zz"}}, from(ip))
			if res.StatusCode == http.StatusTooManyRequests {
				blocked++
				contains(t, "太快了", page, `name="code"`)
			}
		}
	}
	if blocked != 6 {
		t.Fatalf("16 次里应该拦下 6 次，拦了 %d 次", blocked)
	}
}

func TestDevicesPage(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	const (
		chrome = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Safari/537.36"
		iphone = "Mozilla/5.0 (iPhone; CPU iPhone OS 19_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.1 Mobile/15E148 Safari/604.1"
	)
	regUser(t, e, "alice")
	login := func(ua, ip string) *http.Client {
		t.Helper()
		c := e.client(false)
		res, _ := e.do(c, "POST", "/login", url.Values{"login": {"alice"}, "password": {"password-alice"}}, map[string]string{"User-Agent": ua, "X-Forwarded-For": ip})
		goesTo(t, "登录", res, "/")
		return c
	}
	pc, phone := login(chrome, "203.0.113.1"), login(iphone, "203.0.113.2")
	ua := func(v string) map[string]string { return map[string]string{"User-Agent": v} }

	_, page := e.do(pc, "GET", "/settings/security", nil, ua(chrome))
	contains(t, "登录设备", page, `id="devices"`, "Chrome · Windows", "Safari · iPhone", "203.0.113.1", "203.0.113.2", "退出其他所有设备")
	if n := strings.Count(page, `<span class="tag tag-on">当前设备</span>`); n != 1 {
		t.Fatalf("标了 %d 台「这台」", n)
	}
	// 在电脑上退出手机。
	ids := map[string]int{}
	list, _, err := e.svc.Devices(t.Context(), mustUser(t, e, "alice").ID)
	if err != nil || len(list) != 3 { // 注册时的那个也还登录着
		t.Fatalf("%d 台：%v", len(list), err)
	}
	for _, x := range list {
		ids[x.UserAgent] = x.ID
	}
	// 别人退不了。
	bob := regUser(t, e, "bob")
	e.do(bob, "POST", "/settings/devices/"+strconv.Itoa(ids[iphone])+"/delete", url.Values{}, nil)
	if !loggedInAs(t, e, phone, "alice") {
		t.Fatal("bob 不能退出 alice 的设备")
	}
	for range 2 { // 已经退了的再点一次也不报错
		res, _ := e.do(pc, "POST", "/settings/devices/"+strconv.Itoa(ids[iphone])+"/delete", url.Values{}, nil)
		goesTo(t, "退出手机", res, "/settings/security?device=out#devices")
	}
	if loggedInAs(t, e, phone, "alice") || !loggedInAs(t, e, pc, "alice") {
		t.Fatal("应该只有手机退出了")
	}
	_, page = e.do(pc, "GET", "/settings/security?device=out", nil, ua(chrome))
	contains(t, "退出以后", page, "该设备已退出")
	lacksText(t, "退出以后", page, "Safari · iPhone")

	// 退出其他全部：只剩这台，按钮也不见了。
	login(iphone, "203.0.113.3")
	res, _ := e.do(pc, "POST", "/settings/devices/others", url.Values{}, nil)
	goesTo(t, "退出其他", res, "/settings/security?device=others#devices")
	if n := deviceCount(t, e, "alice"); n != 1 {
		t.Fatalf("还剩 %d 台", n)
	}
	_, page = e.do(pc, "GET", "/settings/security", nil, ua(chrome))
	lacksText(t, "只剩这台", page, "退出其他所有设备")

	// 退出这台等于退出登录。
	res, _ = e.do(pc, "POST", "/settings/devices/"+strconv.Itoa(ids[chrome])+"/delete", url.Values{}, nil)
	expect(t, res, http.StatusSeeOther)
	if loggedInAs(t, e, pc, "alice") || deviceCount(t, e, "alice") != 0 {
		t.Fatal("应该退出登录了")
	}
	// 没登录的人。
	for _, path := range []string{"/settings/devices/others", "/settings/devices/1/delete", "/settings/2fa/off", "/settings/2fa/setup"} {
		res, _ = e.do(e.client(false), "POST", path, url.Values{}, nil)
		if res.StatusCode == http.StatusOK || strings.HasPrefix(res.Header.Get("Location"), "/settings") {
			t.Errorf("%s：没登录时 %d %s", path, res.StatusCode, res.Header.Get("Location"))
		}
	}

	// 同一个浏览器又登录一次：原来那条换掉，不会越攒越多。
	c := login(chrome, "203.0.113.5")
	for range 2 {
		e.do(c, "POST", "/login", url.Values{"login": {"alice"}, "password": {"password-alice"}}, from("203.0.113.6"))
	}
	if n := deviceCount(t, e, "alice"); n != 1 {
		t.Fatalf("同一个浏览器登录三次，列了 %d 台", n)
	}
}
