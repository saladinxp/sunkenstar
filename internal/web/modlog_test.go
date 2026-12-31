package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"sunkenstar/internal/ent/user"
)

// signup 注册一个人，返回登录着的浏览器。第一个注册的是站长。
func (e *env) signup(t *testing.T, name string) *http.Client {
	t.Helper()
	c := e.client(true)
	res, _ := e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-" + name}}, nil)
	expect(t, res, 200)
	return c
}

// 管理日志页：后台改了设置会记，能分类、搜、往前翻；设置只有管理员看得到。
func TestModLogPage(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	admin, bob := e.signup(t, "alice"), e.signup(t, "bob")
	e.signup(t, "carol")
	boss, err := e.svc.UserByName(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.UserByName(ctx, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetRole(ctx, boss, b.ID, user.RoleModerator); err != nil {
		t.Fatal(err)
	}
	ok := func(c *http.Client, path string, form url.Values) {
		t.Helper()
		if res, html := e.do(c, "POST", path, form, nil); res.StatusCode != 200 {
			t.Fatalf("POST %s：%d %s", path, res.StatusCode, html)
		}
	}
	ok(admin, "/admin/captcha", url.Values{"place": {"register", "login"}})
	ok(admin, "/admin/pace", url.Values{"wait": {"0"}, "gap": {"15"}, "threads": {"0"}, "replies": {"0"}, "edit": {"0"}})
	ok(admin, "/admin/site", url.Values{"site_name": {"我的海"}, "skin": {"clean"}, "theme": {"teal"}})
	ok(admin, "/admin/boards", url.Values{"slug": {"beach"}, "name": {"海边"}, "color": {"blue"}})
	ok(admin, "/u/carol/restrict", url.Values{"kind": {"mute"}, "duration": {"7d"}, "reason": {"连着发广告"}})

	page := func(c *http.Client, path string) string {
		t.Helper()
		res, html := e.do(c, "GET", path, nil, nil)
		expect(t, res, 200)
		return html
	}
	html := page(admin, "/admin/log")
	contains(t, "管理日志", html, "人机验证", "注册时需验证", "发帖限制", "两次发言间隔（秒）", "<b>15</b>", "站名", "<b>我的海</b>", "新建版块", "/b/beach", "禁言 7 天", "连着发广告", "近七天修改设置")
	if strings.Count(html, `<h2 class="lg-day">`) != 1 {
		t.Error("都是今天的，应该只有一段")
	}
	// 版主看不到设置，连有这一类都看不出来
	html = page(bob, "/admin/log?kind=setting")
	contains(t, "版主看到的", html, "禁言 7 天", "新建版块")
	for _, no := range []string{"人机验证", "两次发言间隔（秒）", "kind=setting", "近七天修改设置"} {
		if strings.Contains(html, no) {
			t.Errorf("版主看到了 %q", no)
		}
	}
	if html = page(bob, "/admin/log?q="+url.QueryEscape("我的海")); strings.Contains(html, "<b>我的海</b>") {
		t.Error("版主搜得到设置里的内容")
	}
	for q, want := range map[string]string{"kind=user": "禁言 7 天", "kind=board": "新建版块", "kind=setting": "人机验证", "q=" + url.QueryEscape("人机"): "注册时需验证", "q=" + url.QueryEscape("连着发"): "禁言 7 天", "q=" + url.QueryEscape("两次发言"): "发帖限制", "q=carol": "禁言 7 天"} {
		html = page(admin, "/admin/log?"+q)
		if n := strings.Count(html, `<span class="lg-i`); !strings.Contains(html, want) || n == 0 || n > 3 {
			t.Errorf("%s：%d 条，没有 %q", q, n, want)
		}
	}
	contains(t, "没有对得上的", page(admin, "/admin/log?q=zzz"), "没有符合条件的记录", "清除条件")
	contains(t, "最早的以前", page(admin, "/admin/log?before=1"), "返回最新记录")
	contains(t, "乱填的条件", page(admin, "/admin/log?before=x&by=-1&days=3&kind=zz&page=9"), "禁言 7 天")
	contains(t, "后台首页", page(admin, "/admin"), "ov-log", "禁言 7 天")
}
