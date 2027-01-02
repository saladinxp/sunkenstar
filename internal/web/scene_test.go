package web_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"sunkenstar/internal/mail/mailtest"
)

var svgRef = regexp.MustCompile(`(?:url\(#|<use href="#)([\w-]+)`)

// checkScene 查一页上的图：用到的渐变、水雷、第二条海底都按 id 找，一页里 id 重了就会用错，没有的话那一块整个不显示，页面不报错。
// seas 是这一页该有几个海底。
func checkScene(t *testing.T, name, html string, seas int) {
	t.Helper()
	refs := svgRef.FindAllStringSubmatch(html, -1)
	if len(refs) == 0 {
		t.Errorf("%s：图里没有用到渐变，这一页的图不见了", name)
	}
	seen := map[string]bool{}
	for _, m := range refs {
		if seen[m[1]] {
			continue
		}
		seen[m[1]] = true
		if n := strings.Count(html, ` id="`+m[1]+`"`); n != 1 {
			t.Errorf("%s：图里用到 #%s，页面上有 %d 个", name, m[1], n)
		}
	}
	if n := strings.Count(html, `id="sc-sea"`); n != seas {
		t.Errorf("%s：海底有 %d 个，应该是 %d 个", name, n, seas)
	}
	if strings.Contains(html, ` style="`) {
		t.Errorf("%s：有行内样式，会被 CSP 拦下", name)
	}
}

func TestSceneIDs(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "站长")
	get := func(path string, seas int) string {
		t.Helper()
		res, html := e.do(admin, "GET", path, nil, nil)
		expect(t, res, http.StatusOK)
		checkScene(t, path, html, seas)
		return html
	}
	for _, path := range []string{"/admin/review/settings", "/admin/captcha", "/admin/ai", "/admin/picreview", "/admin/invites", "/admin/ip", "/admin/words", "/admin/mail", "/admin/badges", "/settings/security"} {
		get(path, 1)
	}
	// 填错了重新显示的那一页也一样
	for path, form := range map[string]url.Values{
		"/admin/invites": {"count": {"999"}, "max_uses": {"0"}, "days": {"999"}},
		"/admin/ip":      {"net": {"不是地址"}, "kind": {"read"}, "duration": {"7d"}},
		"/admin/words":   {"flag": {"！！"}},
	} {
		res, html := e.do(admin, "POST", path, form, nil)
		expect(t, res, http.StatusUnprocessableEntity)
		checkScene(t, path+" 填错了", html, 1)
	}
	// 勋章：做了一枚以后是打开的宝箱，再做一枚、改一枚是另外两页
	res, _ := e.badgeForm(admin, "/admin/badges", map[string]string{"name": "内测功臣", "tier": "gold", "glyph": "rocket"}, nil)
	expect(t, res, http.StatusSeeOther)
	for _, q := range []string{"", "?new=1", "?open=1&edit=1"} {
		get("/admin/badges"+q, 1)
	}
	// 封禁的名单里一条一艘小潜艇，颜色用的是大的那艘的
	for net, kind := range map[string]string{"198.51.100.7": "all", "192.0.2.0/24": "read"} {
		res, _ := e.do(admin, "POST", "/admin/ip", url.Values{"net": {net}, "kind": {kind}, "duration": {"7d"}}, nil)
		expect(t, res, http.StatusSeeOther)
	}
	if html := get("/admin/ip", 1); strings.Count(html, `class="su-mini`) != 2 {
		t.Error("名单里应该有两艘小潜艇")
	}
	// 会员页和后台的预览是夜里的海，没有海底
	res, _ = e.do(admin, "POST", "/admin/plugins/vip/toggle", url.Values{"on": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	get("/vip", 0)
	get("/admin/plugins/vip", 0)
	giveVIP(t, e, "站长", 30)
	get("/vip", 0)
}

// 邮件配好以后，四只瓶子里有两只有自己的开关：验证邮箱跟着邮件表单，回复提醒跟着提醒邮件的表单。
func TestMailBottles(t *testing.T) {
	e, _ := mailEnv(t, mailtest.Options{})
	admin := regUser(t, e, "站长")
	_, html := e.do(admin, "GET", "/admin/mail", nil, nil)
	checkScene(t, "邮件配好了", html, 1)
	contains(t, "配好了", html, "正在为论坛寄出邮件", `name="verify" value="1" checked form="mail-form"`, `name="on" value="1" form="notes-form"`, `id="notes-form"`, `id="mail-form"`)
	if n := strings.Count(html, `name="verify"`); n != 1 {
		t.Errorf("验证邮箱的开关有 %d 个", n)
	}
	if n := strings.Count(html, `name="on" value="1" form="notes-form"`); n != 1 {
		t.Errorf("回复提醒的开关有 %d 个", n)
	}
	// 拨了开关回到图那里，只改条数回到提醒邮件那张卡
	res, _ := e.do(admin, "POST", "/admin/mail/notes", url.Values{"on": {"1"}, "limit": {"30"}}, nil)
	goesTo(t, "打开回复提醒", res, "/admin/mail?done=saved#mail-top")
	res, _ = e.do(admin, "POST", "/admin/mail/notes", url.Values{"on": {"1"}, "limit": {"40"}}, nil)
	goesTo(t, "只改条数", res, "/admin/mail?done=notes#notes")
	_, html = e.do(admin, "GET", "/admin/mail?done=saved", nil, nil)
	contains(t, "打开以后", html, "已保存并生效。", `name="on" value="1" checked form="notes-form"`)
}
