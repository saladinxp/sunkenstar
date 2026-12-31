package web_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent/identity"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// fakeSMS 是假的阿里云短信认证：记下发给谁、什么验证码。reply 不为空时照着回，hang 时断开连接。
type fakeSMS struct {
	mu    sync.Mutex
	sent  [][2]string // 手机号、验证码
	reply string
	hang  bool
}

func (f *fakeSMS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hang {
		panic(http.ErrAbortHandler)
	}
	if f.reply != "" {
		_, _ = io.WriteString(w, f.reply)
		return
	}
	q := r.URL.Query()
	var p struct{ Code, Min string }
	if err := json.Unmarshal([]byte(q.Get("TemplateParam")), &p); err != nil || len(p.Code) != 6 || p.Min != "5" || q.Get("SignName") != "沉星" || q.Get("TemplateCode") != "100001" {
		http.Error(w, "bad", http.StatusBadRequest)
		return
	}
	f.sent = append(f.sent, [2]string{q.Get("PhoneNumber"), p.Code})
	_, _ = io.WriteString(w, `{"Code":"OK","Message":"OK","Success":true}`)
}

func (f *fakeSMS) set(reply string, hang bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reply, f.hang = reply, hang
}

func (f *fakeSMS) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// code 是最后一条发给 phone 的验证码。
func (f *fakeSMS) code(t *testing.T, phone string) string {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) == 0 || f.sent[len(f.sent)-1][0] != phone {
		t.Fatalf("最后一条不是发给 %s 的：%v", phone, f.sent)
	}
	return f.sent[len(f.sent)-1][1]
}

func smsEnv(t *testing.T, args ...string) (*env, *fakeSMS) {
	t.Helper()
	t.Setenv("SUNKENSTAR_SMS_KEY_ID", "sms-key-id")
	t.Setenv("SUNKENSTAR_SMS_KEY_SECRET", "sms-key-secret")
	e := newEnvArgs(t, append([]string{"--sms-provider", "aliyun", "--sms-sign", "【沉星】"}, args...)...)
	f := &fakeSMS{}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	e.web.SetSMSURL(srv.URL)
	return e, f
}

var picTokenRe = regexp.MustCompile(`name="captcha_token" value="([^"]+)"`)

// askCode 打开填手机号的页面、填好图形验证码、提交。每次从不同的 IP 来，免得限流挡住测试。
func askCode(t *testing.T, e *env, c *http.Client, path, phone string) (*http.Response, string) {
	t.Helper()
	ipN++
	h := from(fmt.Sprintf("203.0.113.%d", ipN%200+1))
	res, page := e.do(c, "GET", path, nil, h)
	expect(t, res, http.StatusOK)
	m := picTokenRe.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("%s 没有图形验证码", path)
	}
	form := url.Values{"phone": {phone}, "captcha_token": {m[1]}, "captcha_answer": {e.web.SolveCaptcha(m[1])}}
	if u, _ := url.Parse(path); u.Query().Get("next") != "" {
		form.Set("next", u.Query().Get("next"))
	}
	return e.do(c, "POST", strings.SplitN(path, "?", 2)[0], form, h)
}

func wrong(code string) string {
	if code == "000000" {
		return "000001"
	}
	return "000000"
}

func TestPhoneLogin(t *testing.T) {
	e, f := smsEnv(t)
	regUser(t, e, "站长")
	c := e.client(false)

	_, page := e.do(c, "GET", "/login?next=%2Fshop", nil, nil)
	contains(t, "登录页", page, `href="/login/phone?next=%2Fshop"`, "用手机号登录")
	_, page = e.do(c, "GET", "/register", nil, nil)
	contains(t, "注册页", page, "用手机号注册")
	_, page = e.do(c, "GET", "/login", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文登录页", page, "Sign in by phone")

	// 号码不对、没填图形验证码：不发。后台把人机验证全关了，这里照样要（smsEnv 里就是全关的）。
	res, page := askCode(t, e, c, "/login/phone", "+852 9876 5432")
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "号码不对", page, "须填写 11 位的中国大陆手机号", `value="+852 9876 5432"`)
	res, page = e.do(c, "POST", "/login/phone", url.Values{"phone": {"13800000001"}}, from("203.0.113.250"))
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没填图", page, "captcha_token")
	if f.count() != 0 {
		t.Fatalf("不该发短信：%v", f.sent)
	}

	// 发了，去填验证码。
	res, _ = askCode(t, e, c, "/login/phone?next=%2Fshop", " +86 138-0000-0001 ")
	if location(res) != "/login/phone/code" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("发短信：%d %s", res.StatusCode, location(res))
	}
	code := f.code(t, "13800000001")
	res, page = e.do(c, "GET", "/login/phone/code", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "填验证码的页面", page, "138 0000 0001", `autocomplete="one-time-code"`, `name="next" value="/shop"`, `data-cooldown="60"`)
	if strings.Contains(page, code) {
		t.Error("页面上写着验证码")
	}
	// 少一位的不算猜错，猜错的说一声。
	res, page = e.do(c, "POST", "/login/phone/code", url.Values{"code": {code[:5]}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "少一位", page, "验证码不正确")
	res, _ = e.do(c, "POST", "/login/phone/code", url.Values{"code": {wrong(code)}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	// 别的浏览器拿着正确的验证码也没用。
	res, _ = e.do(e.client(false), "POST", "/login/phone/code", url.Values{"code": {code}, "next": {"/shop"}}, nil)
	if location(res) != "/login/phone?e=expired&next=%2Fshop" {
		t.Errorf("别的浏览器：%s", location(res))
	}

	// 第一次来：起名字、填邮箱。
	res, _ = e.do(c, "POST", "/login/phone/code", url.Values{"code": {code[:3] + " " + code[3:]}}, nil)
	if location(res) != "/oauth/signup" {
		t.Fatalf("填对了：%d %s\n%s", res.StatusCode, location(res), e.logs.String())
	}
	_, page = e.do(c, "GET", "/oauth/signup", nil, nil)
	contains(t, "注册页", page, "手机号 138****0001 首次登录", `name="email"`, "更换手机号后，也可以用它登录", "再到账号设置里绑定手机号")
	if strings.Contains(page, "_phone") || strings.Contains(page, "%!") {
		t.Error("有没翻译的文案")
	}
	res, _ = e.do(c, "POST", "/oauth/signup", url.Values{"username": {"小猫"}, "email": {"kitty@example.com"}}, nil)
	if location(res) != "/shop" {
		t.Fatalf("注册：%d %s", res.StatusCode, location(res))
	}
	kitty := mustUser(t, e, "小猫")
	id := e.db.Identity.Query().Where(identity.Provider(forum.Phone)).OnlyX(t.Context())
	if id.UserID != kitty.ID || id.Subject != "+8613800000001" || id.Login != "138****0001" || kitty.PasswordHash != "" {
		t.Fatalf("记下的手机号：%+v", id)
	}
	// 验证码只能用一次；已经登录了的打开登录页直接过去。
	res, _ = e.do(c, "GET", "/login/phone?next=%2Fshop", nil, nil)
	if location(res) != "/shop" {
		t.Errorf("登录了又打开：%s", location(res))
	}

	// 换个浏览器，用同一个手机号直接登录。
	e.web.AgeSMS(time.Minute)
	c2 := e.client(false)
	askCode(t, e, c2, "/login/phone", "13800000001")
	res, _ = e.do(c2, "POST", "/login/phone/code", url.Values{"code": {f.code(t, "13800000001")}}, nil)
	if location(res) != "/" {
		t.Fatalf("再登录：%d %s", res.StatusCode, location(res))
	}
	_, page = e.do(c2, "GET", "/settings/login", nil, nil)
	contains(t, "设置页", page, `id="phone"`, "138****0001", "小猫", "刚刚")
	if strings.Contains(page, "13800000001") {
		t.Error("设置页上写着完整的号码")
	}

	// 日志里没有完整的号码、验证码和密钥。
	logs := e.logs.String()
	contains(t, "日志", logs, "发了短信验证码", "138****0001")
	for _, leak := range []string{"13800000001", code, "sms-key-secret"} {
		if strings.Contains(logs, leak) {
			t.Errorf("日志里有 %s", leak)
		}
	}
}

// TestPhoneGuess 测猜验证码：错 5 次作废，同时发来一堆也只能猜这么多次。
func TestPhoneGuess(t *testing.T) {
	e, f := smsEnv(t)
	regUser(t, e, "站长")
	c := e.client(false)
	askCode(t, e, c, "/login/phone", "13800000002")
	code := f.code(t, "13800000002")
	for i := 1; i <= 5; i++ {
		res, _ := e.do(c, "POST", "/login/phone/code", url.Values{"code": {wrong(code)}}, nil)
		if i < 5 {
			expect(t, res, http.StatusUnprocessableEntity)
		} else if location(res) != "/login/phone?e=tries" {
			t.Fatalf("第 5 次：%d %s", res.StatusCode, location(res))
		}
	}
	res, _ := e.do(c, "POST", "/login/phone/code", url.Values{"code": {code}}, nil)
	if location(res) != "/login/phone?e=expired" {
		t.Errorf("作废了还能用：%s", location(res))
	}
	_, page := e.do(c, "GET", "/login/phone?e=tries", nil, nil)
	contains(t, "从头来", page, "验证码错误次数过多")

	e.web.AgeSMS(time.Minute)
	askCode(t, e, c, "/login/phone", "13800000002")
	code = f.code(t, "13800000002")
	var wg sync.WaitGroup
	var mu sync.Mutex
	tried := 0
	for range 40 {
		wg.Go(func() {
			res, _ := e.do(c, "POST", "/login/phone/code", url.Values{"code": {wrong(code)}}, nil)
			mu.Lock()
			defer mu.Unlock()
			if res.StatusCode == http.StatusUnprocessableEntity || location(res) == "/login/phone?e=tries" {
				tried++
			}
		})
	}
	wg.Wait()
	res, _ = e.do(c, "POST", "/login/phone/code", url.Values{"code": {code}}, nil)
	if location(res) == "/oauth/signup" {
		t.Error("错了 40 次还能用")
	}
}

// TestPhoneLimits 测发得太多：一分钟一条、再发一条是同样的验证码、一次最多三条、一小时五条、一天十条、
// 全站的上限；对方说没发的不算，连不上的照样算。
func TestPhoneLimits(t *testing.T) {
	e, f := smsEnv(t)
	regUser(t, e, "站长")
	const phone = "13800000003"
	used := func() int {
		t.Helper()
		n, _, err := e.svc.SMSQuota(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	c := e.client(false)
	askCode(t, e, c, "/login/phone", phone)
	first := f.code(t, phone)

	// 换个浏览器也一样要等。
	res, page := askCode(t, e, e.client(false), "/login/phone", phone)
	expect(t, res, http.StatusTooManyRequests)
	contains(t, "太快", page, "刚刚已向该号码发送过一条，60 秒后才能再次发送")
	res, page = e.do(c, "POST", "/login/phone/again", url.Values{}, nil)
	expect(t, res, http.StatusTooManyRequests)
	contains(t, "再发太快", page, " 秒后才能再次发送", "138 0000 0003")

	// 过了一分钟：再发的和刚才一样。发到第三条以后要从头来。
	for i := 2; i <= 3; i++ {
		e.web.AgeSMS(time.Minute)
		res, _ = e.do(c, "POST", "/login/phone/again", url.Values{}, nil)
		if location(res) != "/login/phone/code?sent=1" || f.code(t, phone) != first || f.count() != i {
			t.Fatalf("再发：%d %s", res.StatusCode, location(res))
		}
	}
	_, page = e.do(c, "GET", "/login/phone/code?sent=1", nil, nil)
	contains(t, "再发以后", page, "已重新发送")
	e.web.AgeSMS(time.Minute)
	res, _ = e.do(c, "POST", "/login/phone/again", url.Values{"next": {"/shop"}}, nil)
	if location(res) != "/login/phone?e=again&next=%2Fshop" || f.count() != 3 {
		t.Fatalf("第四条：%d %s", res.StatusCode, location(res))
	}

	// 一小时五条。
	for i := 4; i <= 6; i++ {
		res, page = askCode(t, e, e.client(false), "/login/phone", phone)
		if i <= 5 {
			expect(t, res, http.StatusSeeOther)
		} else {
			expect(t, res, http.StatusTooManyRequests)
			contains(t, "一小时太多", page, "向该号码发送的验证码过多")
		}
		e.web.AgeSMS(time.Minute)
	}
	// 一天十条。
	for i := 6; i <= 11; i++ {
		e.web.AgeSMS(time.Hour)
		res, _ = askCode(t, e, e.client(false), "/login/phone", phone)
		if want := map[bool]int{true: http.StatusSeeOther, false: http.StatusTooManyRequests}[i <= 10]; res.StatusCode != want {
			t.Fatalf("第 %d 条：%d", i, res.StatusCode)
		}
	}
	if f.count() != 10 || used() != 10 {
		t.Fatalf("发了 %d 条，记了 %d 条", f.count(), used())
	}

	// 对方说没发：不算，马上能再试；站长在日志里看得到原因。
	const other = "13900000001"
	f.set(`{"Code":"AMOUNT_NOT_ENOUGH","Message":"余额不足"}`, false)
	for range 2 {
		res, page = askCode(t, e, e.client(false), "/login/phone", other)
		expect(t, res, http.StatusServiceUnavailable)
		contains(t, "没发出去", page, "短信发送失败")
	}
	contains(t, "日志", e.logs.String(), "AMOUNT_NOT_ENOUGH: 余额不足", "139****0001")
	f.set(`{"Code":"BUSINESS_LIMIT_CONTROL","Message":"触发天级流控"}`, false)
	res, page = askCode(t, e, e.client(false), "/login/phone", other)
	expect(t, res, http.StatusTooManyRequests)
	contains(t, "对方嫌多", page, "向该号码发送的验证码过多")
	if used() != 10 {
		t.Errorf("没发的也算了：%d", used())
	}
	// 连不上：说不准发没发，算一条。
	f.set("", true)
	res, _ = askCode(t, e, e.client(false), "/login/phone", other)
	expect(t, res, http.StatusServiceUnavailable)
	if used() != 11 {
		t.Errorf("连不上的没算：%d", used())
	}
	f.set("", false)

	// 全站的上限。
	admin := mustUser(t, e, "站长")
	if err := e.svc.SetSMSLimit(t.Context(), admin, 12); err != nil {
		t.Fatal(err)
	}
	res, _ = askCode(t, e, e.client(false), "/login/phone", "13900000002")
	expect(t, res, http.StatusSeeOther)
	res, page = askCode(t, e, e.client(false), "/login/phone", "13900000003")
	expect(t, res, http.StatusServiceUnavailable)
	contains(t, "全站发完了", page, "本站今天的短信已发完")
	if f.count() != 11 {
		t.Errorf("过了上限还在发：%d", f.count())
	}

	if err := e.svc.SetSMSLimit(t.Context(), admin, 1000); err != nil {
		t.Fatal(err)
	}
	// 同一个 IP：连着发到第 10 条，再要就得等。再发一条的按钮也算。
	ip := from("192.0.2.77")
	var cs []*http.Client
	for i := range 5 {
		c := e.client(false)
		_, page := e.do(c, "GET", "/login/phone", nil, ip)
		tok := picTokenRe.FindStringSubmatch(page)[1]
		res, _ := e.do(c, "POST", "/login/phone", url.Values{"phone": {fmt.Sprintf("137000000%02d", i)}, "captcha_token": {tok}, "captcha_answer": {e.web.SolveCaptcha(tok)}}, ip)
		expect(t, res, http.StatusSeeOther)
		cs = append(cs, c)
	}
	for round, want := range []int{http.StatusSeeOther, http.StatusTooManyRequests} {
		e.web.AgeSMS(time.Minute)
		for _, c := range cs {
			if res, _ := e.do(c, "POST", "/login/phone/again", url.Values{}, ip); res.StatusCode != want {
				t.Errorf("同一个 IP 第 %d 轮再发：%d，应该是 %d", round+1, res.StatusCode, want)
			}
		}
	}
}

// TestPhoneLink 测账号设置里绑定、换号码、解绑。
func TestPhoneLink(t *testing.T) {
	e, f := smsEnv(t)
	boss := regUser(t, e, "站长")
	alice, bob := regUser(t, e, "alice"), regUser(t, e, "bobby")
	bind := func(c *http.Client, phone string) string {
		t.Helper()
		res, page := askCode(t, e, c, "/settings/phone", phone)
		if location(res) != "/settings/phone/code" {
			t.Fatalf("绑定时发短信：%d %s", res.StatusCode, page)
		}
		_, page = e.do(c, "GET", "/settings/phone/code", nil, nil)
		contains(t, "填验证码", page, `action="/settings/phone/code"`, `action="/settings/phone/again"`)
		res, _ = e.do(c, "POST", "/settings/phone/code", url.Values{"code": {f.code(t, phone)}}, nil)
		e.web.AgeSMS(time.Minute)
		return location(res)
	}
	mine := func(name string) []string {
		var out []string
		for _, id := range e.db.Identity.Query().Where(identity.HasUserWith(user.Username(name))).AllX(t.Context()) {
			out = append(out, id.Subject)
		}
		return out
	}

	res, _ := e.do(e.client(false), "GET", "/settings/phone", nil, nil)
	if !strings.HasPrefix(location(res), "/login?next=") {
		t.Errorf("没登录：%s", location(res))
	}
	_, page := e.do(alice, "GET", "/settings/login", nil, nil)
	contains(t, "没绑的设置页", page, `id="phone"`, `href="/settings/phone"`, "尚未绑定")

	if to := bind(alice, "13800000011"); to != "/settings/login?linked=phone#phone" {
		t.Fatalf("绑定：%s", to)
	}
	_, page = e.do(alice, "GET", "/settings/login?linked=phone", nil, nil)
	contains(t, "绑好了", page, "以后可以用手机号登录", "138****0011", "更换")

	// 别人不能再绑同一个；提示在"手机号"那一节。
	if to := bind(bob, "13800000011"); to != "/settings/login?e=phone_taken#phone" {
		t.Fatalf("被别人绑了：%s", to)
	}
	_, page = e.do(bob, "GET", "/settings/login?e=phone_taken", nil, nil)
	sec := page[strings.Index(page, `id="phone"`):]
	contains(t, "手机号那一节", sec[:strings.Index(sec, "</section>")], "该手机号已绑定本站的另一个用户")

	// 换号码：旧的没了，换成新的。
	_, page = e.do(alice, "GET", "/settings/phone", nil, nil)
	contains(t, "换号码", page, "当前绑定的是 138****0011")
	if to := bind(alice, "13800000012"); to != "/settings/login?linked=phone#phone" {
		t.Fatalf("换号码：%s", to)
	}
	if got := mine("alice"); len(got) != 1 || got[0] != "+8613800000012" {
		t.Fatalf("换号码以后：%v", got)
	}

	// 填验证码的时候换了账号：不能绑到别人身上。
	askCode(t, e, alice, "/settings/phone", "13800000013")
	code := f.code(t, "13800000013")
	e.do(alice, "POST", "/logout", url.Values{}, nil)
	e.do(alice, "POST", "/login", url.Values{"login": {"bobby"}, "password": {"password-bobby"}}, from("203.0.113.240"))
	res, _ = e.do(alice, "POST", "/settings/phone/code", url.Values{"code": {code}}, nil)
	if location(res) != "/settings/phone?e=expired" || len(mine("bobby")) != 0 {
		t.Errorf("换了账号：%s %v", location(res), mine("bobby"))
	}
	// 登录用的那一笔拿不去绑定。
	guest := e.client(false)
	askCode(t, e, guest, "/login/phone", "13800000014")
	code = f.code(t, "13800000014")
	e.do(guest, "POST", "/login", url.Values{"login": {"bobby"}, "password": {"password-bobby"}}, from("203.0.113.241"))
	res, _ = e.do(guest, "POST", "/settings/phone/code", url.Values{"code": {code}}, nil)
	if location(res) != "/settings/phone?e=expired" || len(mine("bobby")) != 0 {
		t.Errorf("拿登录的去绑定：%s", location(res))
	}

	// 解绑。
	c := e.client(false)
	askCode(t, e, c, "/login/phone", "13800000012")
	res, _ = e.do(c, "POST", "/login/phone/code", url.Values{"code": {f.code(t, "13800000012")}}, nil)
	if location(res) != "/" {
		t.Fatalf("用新号码登录：%s", location(res))
	}
	res, _ = e.do(c, "POST", "/settings/oauth/phone/unlink", url.Values{}, nil)
	if location(res) != "/settings/login?unlinked=phone#phone" || len(mine("alice")) != 0 {
		t.Fatalf("解绑：%s", location(res))
	}
	_, page = e.do(c, "GET", "/settings/login?unlinked=phone", nil, nil)
	contains(t, "解绑了", page, "已解绑手机号")

	// 只有手机号一种登录方式的不能解绑。
	e.web.AgeSMS(time.Minute)
	c = e.client(false)
	askCode(t, e, c, "/login/phone", "13800000015")
	e.do(c, "POST", "/login/phone/code", url.Values{"code": {f.code(t, "13800000015")}}, nil)
	res, _ = e.do(c, "POST", "/oauth/signup", url.Values{"username": {"只有手机"}, "email": {"only@example.com"}}, nil)
	expect(t, res, http.StatusSeeOther)
	res, page = e.do(c, "POST", "/settings/oauth/phone/unlink", url.Values{}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	sec = page[strings.Index(page, `id="phone"`):]
	contains(t, "唯一的登录方式", sec[:strings.Index(sec, "</section>")], "唯一的登录方式")

	// 管理员要先证明是本人；确认完回到填手机号的页面。
	e.web.ForgetProofs()
	res, page = e.do(boss, "GET", "/settings/phone", nil, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "先确认", page, "绑定手机号", `action="/settings/phone"`, `name="confirm_password"`)
	res, _ = e.do(boss, "POST", "/settings/phone", url.Values{"confirm_password": {"password-站长"}}, nil)
	if location(res) != "/settings/phone" {
		t.Fatalf("确认完：%d %s", res.StatusCode, location(res))
	}
	if to := bind(boss, "13800000016"); to != "/settings/login?linked=phone#phone" {
		t.Errorf("管理员绑定：%s", to)
	}
}

// TestPhoneBlocked 测登录时该拦的照样拦：两步验证、封禁、关了注册。
func TestPhoneBlocked(t *testing.T) {
	e, f := smsEnv(t)
	clk := newTFClock(e)
	regUser(t, e, "站长")
	admin := mustUser(t, e, "站长")
	link := func(name, phone string) {
		t.Helper()
		if err := e.svc.LinkIdentity(t.Context(), mustUser(t, e, name), forum.Identity{Provider: forum.Phone, Subject: "+86" + phone, Login: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	login := func(phone string) (*http.Response, string, *http.Client) {
		t.Helper()
		c := e.client(false)
		askCode(t, e, c, "/login/phone?next=%2Fshop", phone)
		res, page := e.do(c, "POST", "/login/phone/code", url.Values{"code": {f.code(t, phone)}}, nil)
		return res, page, c
	}

	alice := regUser(t, e, "alice")
	link("alice", "13800000021")
	turnOn2FA(t, e, alice, clk, "password-alice", "198.51.100.88")
	res, _, c := login("13800000021")
	if location(res) != "/login/2fa" {
		t.Errorf("两步验证：%s", location(res))
	}
	if res, _ := e.do(c, "GET", "/settings", nil, nil); res.StatusCode == http.StatusOK {
		t.Error("没填两步验证的验证码就登录了")
	}

	regUser(t, e, "bobby")
	link("bobby", "13800000022")
	if _, _, err := e.svc.Restrict(t.Context(), admin, mustUser(t, e, "bobby").ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "forever", Reason: "发广告"}); err != nil {
		t.Fatal(err)
	}
	res, page, _ := login("13800000022")
	expect(t, res, http.StatusForbidden)
	contains(t, "封禁", page, "发广告")

	if err := e.svc.SetRegisterMode(t.Context(), admin, forum.RegisterClosed); err != nil {
		t.Fatal(err)
	}
	res, _, c = login("13800000023")
	if location(res) != "/login?e=phone_closed&next=%2Fshop" {
		t.Errorf("关了注册：%s", location(res))
	}
	_, page = e.do(c, "GET", location(res), nil, nil)
	contains(t, "关了注册", page, "该手机号尚未在本站注册过")
}

func TestPhoneAdmin(t *testing.T) {
	// 没配：没有按钮，地址是 404，后台说怎么开。
	e := newEnv(t)
	boss := regUser(t, e, "站长")
	for _, p := range []string{"/login/phone", "/login/phone/code"} {
		if res, _ := e.do(e.client(false), "GET", p, nil, nil); res.StatusCode != http.StatusNotFound {
			t.Errorf("没配时 %s：%d", p, res.StatusCode)
		}
	}
	if res, _ := e.do(boss, "GET", "/settings/phone", nil, nil); res.StatusCode != http.StatusNotFound {
		t.Errorf("没配时绑定：%d", res.StatusCode)
	}
	_, page := e.do(e.client(false), "GET", "/login", nil, nil)
	if strings.Contains(page, "/login/phone") {
		t.Error("没配时有按钮")
	}
	_, page = e.do(boss, "GET", "/settings/login", nil, nil)
	if strings.Contains(page, `id="phone"`) {
		t.Error("没配时设置页有手机号那一节")
	}
	_, page = e.do(boss, "GET", "/admin/signin", nil, nil)
	contains(t, "后台", page, `id="sms"`, "短信认证")
	res, page := e.do(boss, "POST", "/admin/sms/test", url.Values{"phone": {"13800000000"}}, map[string]string{"HX-Request": "true"})
	expect(t, res, http.StatusOK)
	contains(t, "没配时发测试", page, "未配置")
	_, page = e.do(e.client(false), "GET", "/privacy", nil, nil)
	if strings.Contains(page, "手机号") {
		t.Error("没配时隐私政策提到手机号")
	}

	e, f := smsEnv(t)
	boss = regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	_, page = e.do(e.client(false), "GET", "/privacy", nil, nil)
	contains(t, "隐私政策", page, "验证码短信由阿里云发送")
	_, page = e.do(boss, "GET", "/admin/signin", nil, nil)
	contains(t, "后台", page, "阿里云短信认证", "【沉星】", "100001", "今天已发送 0 条，上限 100 条")
	if strings.Contains(page, "sms-key-secret") || strings.Contains(page, "sms-key-id") {
		t.Error("后台页上有密钥")
	}
	_, page = e.do(boss, "GET", "/admin/captcha", nil, nil)
	contains(t, "人机验证页", page, "发送短信验证码始终需要验证")

	hx := map[string]string{"HX-Request": "true"}
	_, page = e.do(boss, "POST", "/admin/sms/test", url.Values{"phone": {"13800000031"}}, hx)
	contains(t, "发一条试试", page, "已接收请求")
	f.code(t, "13800000031")
	_, page = e.do(boss, "POST", "/admin/sms/test", url.Values{"phone": {"13800000031"}}, hx)
	contains(t, "太快", page, " 秒后才能再次发送")
	_, page = e.do(boss, "POST", "/admin/sms/test", url.Values{"phone": {"123"}}, hx)
	contains(t, "号码不对", page, "手机号不正确")
	f.set(`{"Code":"InvalidAccessKeyId.NotFound","Message":"Specified access key is not found."}`, false)
	_, page = e.do(boss, "POST", "/admin/sms/test", url.Values{"phone": {"13800000032"}}, hx)
	contains(t, "密钥不对", page, "发送失败：InvalidAccessKeyId.NotFound: Specified access key is not found.")
	// 没开脚本：整页回来，结果和填的号码都在。
	res, page = e.do(boss, "POST", "/admin/sms/test", url.Values{"phone": {"13800000032"}}, nil)
	expect(t, res, http.StatusOK)
	contains(t, "没开脚本", page, "InvalidAccessKeyId.NotFound", `value="13800000032"`, `id="sms"`)

	res, _ = e.do(boss, "POST", "/admin/sms", url.Values{"limit": {" 30 "}}, nil)
	if location(res) != "/admin/signin?sms=saved#sms" {
		t.Fatalf("改上限：%d %s", res.StatusCode, location(res))
	}
	_, page = e.do(boss, "GET", "/admin/signin?sms=saved", nil, nil)
	contains(t, "改好了", page, "今天已发送 1 条，上限 30 条", "已保存")
	for _, bad := range []string{"", "0", "-1", "abc", "100001"} {
		res, page = e.do(boss, "POST", "/admin/sms", url.Values{"limit": {bad}}, nil)
		expect(t, res, http.StatusUnprocessableEntity)
		contains(t, "上限不对", page, "请填写 1 到 100000 的整数")
	}
	for _, p := range []string{"/admin/sms", "/admin/sms/test"} {
		if res, _ := e.do(alice, "POST", p, url.Values{"limit": {"5"}, "phone": {"13800000033"}}, nil); res.StatusCode != http.StatusForbidden {
			t.Errorf("普通用户 %s：%d", p, res.StatusCode)
		}
	}
}

// TestPhoneTexts 看每句带第三方网站名的话都有手机号和统一登录的说法（providerText 里在键后面加 _phone、_oidc）。
func TestPhoneTexts(t *testing.T) {
	src, err := os.ReadFile("../i18n/messages.go")
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob("views/*.templ")
	keys := map[string]bool{"oauth.login": true, "oauth.register": true, "oauth.linked": true, "oauth.unlinked": true} // 从变量里来的
	re := regexp.MustCompile(`providerText\(ctx, "([^"]+)"`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			keys[m[1]] = true
		}
	}
	if len(keys) < 10 {
		t.Fatalf("只找到 %v", keys)
	}
	for k := range keys {
		for _, as := range []string{"_phone", "_oidc"} {
			if k == "oauth.email_from" && as == "_phone" {
				continue // 手机号没有邮箱
			}
			if n := strings.Count(string(src), `"`+k+as+`"`); n != 2 {
				t.Errorf("%s%s 有 %d 处，要中英文各一处", k, as, n)
			}
		}
	}
}
