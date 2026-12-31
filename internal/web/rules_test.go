package web_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

// 注册规则和发帖限制：后台填了马上生效，填错了原样留着。
func TestRulesPages(t *testing.T) {
	e, admin, alice, _ := lookEnv(t)
	for _, p := range []string{"/admin/register", "/admin/pace", "/admin/points", "/admin/ip"} {
		if res, _ := e.do(alice, "GET", p, nil, nil); res.StatusCode != http.StatusForbidden {
			t.Fatal(p, res.StatusCode)
		}
		if res, _ := e.do(alice, "POST", p, url.Values{}, nil); res.StatusCode != http.StatusForbidden {
			t.Fatal(p, res.StatusCode)
		}
	}
	_, html := e.do(admin, "GET", "/admin/register", nil, nil)
	contains(t, "自带的名单", html, "*管理员*\n", "当前为系统自带的名单")
	res, html := e.do(admin, "POST", "/admin/register", url.Values{"names": {"*管理*"}, "mail_deny": {"不是域名"}, "reg_per_ip": {"abc"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "填错了", html, "此行格式不正确：不是域名", "须填写 0 到 100000 的整数", "*管理*</textarea>", `value="abc"`)
	res, _ = e.do(admin, "POST", "/admin/register", url.Values{"names": {"*管理*"}, "reg_per_ip": {"2"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(admin, "GET", "/admin/register?saved=1", nil, nil)
	contains(t, "保存好了", html, "已保存，立即生效", "*管理*</textarea>", `value="2"`)

	signup := func(name, ip string) (*http.Response, string) {
		return e.do(e.client(false), "POST", "/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-9"}}, from(ip))
	}
	res, html = signup("大管理员", "203.0.113.50")
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "保留的名字", html, "该用户名不可用")
	for _, name := range []string{"one", "two"} {
		res, _ = signup(name, "203.0.113.50")
		expect(t, res, http.StatusSeeOther)
	}
	res, html = signup("three", "203.0.113.50")
	expect(t, res, http.StatusTooManyRequests)
	contains(t, "同一个 IP 太多", html, "你所在的网络今日注册的账号过多", `value="three"`)
	res, _ = signup("three", "203.0.113.51")
	expect(t, res, http.StatusSeeOther)

	// 发帖限制
	res, html = e.do(admin, "POST", "/admin/pace", url.Values{"wait": {"-1"}, "gap": {"5"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "填错了", html, "须填写 0 到", `value="-1"`, `value="5"`)
	res, _ = e.do(admin, "POST", "/admin/pace", url.Values{"wait": {"0"}, "gap": {"600"}, "edit": {"0"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(admin, "GET", "/admin/pace?saved=1", nil, nil)
	contains(t, "保存好了", html, "已保存，立即生效", `value="600"`, `<span data-tl="gap">600</span> 秒`, "no-wait no-threads no-replies no-edit", "</em>后可发言<span>，</span>", "注册后即可发言，</span>", "两次发言至少间隔")
	boards, err := e.svc.Boards(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b := strconv.Itoa(boards[0].ID)
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {b}, "title": {"第一个主题"}, "body": {"正文"}}, nil)
	expect(t, res, http.StatusSeeOther)
	th := res.Header.Get("Location")
	res, html = e.do(alice, "POST", "/new", url.Values{"board": {b}, "title": {"第二个主题"}, "body": {"写了很久的正文"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "发太快了", html, "发言过于频繁，请 ", "写了很久的正文")
	res, html = e.do(alice, "POST", regexp.MustCompile(`/t/\d+`).FindString(th)+"/reply", url.Values{"body": {"自己顶一下"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "回帖太快了", html, "发言过于频繁", "自己顶一下")
}

// 经验和星砂：改了以后页面上写的、签到给的都跟着变，能恢复默认。
func TestPointsPage(t *testing.T) {
	e, admin, alice, _ := lookEnv(t)
	_, html := e.do(admin, "GET", "/admin/points", nil, nil)
	contains(t, "默认的", html, "默认 200", "每满 7 天发放一次。默认 20")
	f := url.Values{}
	for _, name := range forum.PointFields {
		f.Set(name, "7")
	}
	f.Set("coin_salvage", "0")
	f.Set("exp_cap", "9999999")
	res, html := e.do(admin, "POST", "/admin/points", f, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "太大了", html, "须填写 0 到 100000", `value="9999999"`)
	f.Set("exp_cap", "77")
	res, _ = e.do(admin, "POST", "/admin/points", f, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(alice, "GET", "/u/alice?tab=levels", nil, nil)
	contains(t, "等级页", html, "每日签到得 7 点", "最多获得 77 点")
	_, html = e.do(alice, "GET", "/wallet", nil, nil)
	contains(t, "钱包", html, "+7", "N×7")
	notContains(t, "钱包里不给的不写", html, "今日沉星</dt>")
	res, _ = e.do(alice, "POST", "/checkin", nil, nil)
	expect(t, res, http.StatusSeeOther)
	if u := mustUser(t, e, "alice"); u.Exp != 7 || u.Coins != 7 {
		t.Fatal(u.Exp, u.Coins)
	}
	// 签到不给经验和星砂：照样能签，只是不写“+0”
	for _, name := range forum.PointFields {
		f.Set(name, "0")
	}
	res, _ = e.do(admin, "POST", "/admin/points", f, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(admin, "GET", "/", nil, nil)
	contains(t, "首页能签到", html, "checkin-slot")
	notContains(t, "首页不写加 0", html, "+0")
	_, html = e.do(alice, "GET", "/u/alice?tab=levels", nil, nil)
	notContains(t, "等级页不写给 0 点的", html, "每日签到得", "发主题 0 点", "最多获得 0 点")
	res, html = e.do(admin, "POST", "/checkin", nil, map[string]string{"HX-Request": "true"})
	expect(t, res, http.StatusOK)
	contains(t, "签到成功", html, "签到成功")
	notContains(t, "签到不写加 0", html, "+0")
	res, _ = e.do(admin, "POST", "/admin/points", url.Values{"do": {"reset"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if e.svc.Points() != forum.DefaultPoints {
		t.Fatal(e.svc.Points())
	}
}

// 封 IP：打不开的只看得到说明，还能登录；只能看的不能注册和发言；管理员不受限制。
func TestIPBanPage(t *testing.T) {
	e, admin, alice, guest := lookEnv(t)
	add := func(net, kind string) {
		t.Helper()
		res, _ := e.do(admin, "POST", "/admin/ip", url.Values{"net": {net}, "kind": {kind}, "duration": {"7d"}, "note": {"灌水的"}}, from("203.0.113.1"))
		expect(t, res, http.StatusSeeOther)
	}
	res, html := e.do(admin, "POST", "/admin/ip", url.Values{"net": {"203.0.113.0/24"}, "duration": {"7d"}}, from("203.0.113.1"))
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "封到自己了", html, "你当前正在使用此 IP", `value="203.0.113.0/24"`)
	res, _ = e.do(guest, "GET", "/", nil, from("198.51.100.7"))
	expect(t, res, http.StatusOK) // 先让首页进缓存
	add("198.51.100.7", "all")
	add("198.51.100.8", "read")
	_, html = e.do(admin, "GET", "/admin/ip?done=ban", nil, from("203.0.113.1"))
	contains(t, "名单", html, "已封禁", "198.51.100.7", "198.51.100.8", "灌水的", "你当前的 IP 是 203.0.113.1", `/admin/users?q=198.51.100.7`)

	// 打不开的
	for _, p := range []string{"/", "/register", "/oauth/signup", "/feed", "/uploads"} {
		res, html = e.do(guest, "GET", p, nil, from("198.51.100.7"))
		if res.StatusCode != http.StatusForbidden || !strings.Contains(html, "你的网络已被限制访问") {
			t.Errorf("%s：%d", p, res.StatusCode)
		}
	}
	for _, p := range []string{"/login", "/healthz", "/robots.txt"} {
		if res, _ = e.do(guest, "GET", p, nil, from("198.51.100.7")); res.StatusCode != http.StatusOK {
			t.Errorf("%s：%d", p, res.StatusCode)
		}
	}
	if res, _ = e.do(guest, "GET", "/", nil, from("198.51.100.9")); res.StatusCode != http.StatusOK {
		t.Fatal("别的 IP 不受影响", res.StatusCode)
	}
	if res, _ = e.do(alice, "GET", "/", nil, from("198.51.100.7")); res.StatusCode != http.StatusForbidden {
		t.Fatal("登录了的用户也打不开", res.StatusCode)
	}
	if res, _ = e.do(admin, "GET", "/", nil, from("198.51.100.7")); res.StatusCode != http.StatusOK {
		t.Fatal("管理员不受限制", res.StatusCode)
	}

	// 只能看的
	res, html = e.do(alice, "GET", "/", nil, from("198.51.100.8"))
	expect(t, res, http.StatusOK)
	contains(t, "提示", html, "仅可浏览，无法注册和发言")
	res, _ = e.do(alice, "POST", "/checkin", nil, from("198.51.100.8"))
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(guest, "GET", "/register", nil, from("198.51.100.8"))
	expect(t, res, http.StatusForbidden)
	_, html = e.do(guest, "GET", "/", nil, from("198.51.100.9"))
	notContains(t, "别人的页面", html, "仅可浏览，无法注册和发言")

	// 解开
	res, _ = e.do(admin, "POST", "/admin/ip/remove", url.Values{"net": {"198.51.100.7"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if res, _ = e.do(guest, "GET", "/", nil, from("198.51.100.7")); res.StatusCode != http.StatusOK {
		t.Fatal("解开以后能打开", res.StatusCode)
	}
}
