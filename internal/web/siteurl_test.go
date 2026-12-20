package web_test

import (
	"net/http"
	"strings"
	"testing"
)

// 先用 IP 装、后来绑了域名：在后台换对外网址，马上生效，只收现在正在用的那个。
func TestChangeBaseURL(t *testing.T) {
	e := newEnvArgs(t)
	admin := e.client(false)
	res, _ := e.do(admin, "POST", "/register", vals("username", "阿猫", "email", "cat@example.com", "password", "password-1"), from("203.0.113.1"))
	expect(t, res, http.StatusSeeOther)

	_, html := e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "没设时概况要提一句", html, "对外网址", `href="/admin/site#base"`)
	_, html = e.do(admin, "GET", "/admin/mail", nil, nil)
	contains(t, "发信页说去哪里设", html, `href="/admin/site#base"`)

	// 浏览器在提交表单时会带上 Origin；反向代理转发了 Host，Host 也是新域名。
	via := func(origin, host string) map[string]string {
		h := map[string]string{"Origin": origin}
		if host != "" {
			h["Host"] = host
		}
		return h
	}
	old := e.srv.URL
	res, _ = e.do(admin, "POST", "/admin/site/url", vals("base_url", old+"/"), via(old, ""))
	goesTo(t, "填现在的地址", res, "/admin/site?done=1")
	if _, html = e.do(admin, "GET", "/admin", nil, nil); strings.Contains(html, `href="/admin/site#base"`) {
		t.Error("用 IP 打开、填的也是它，没什么要提的")
	}

	// 用新域名打开，要重新登录一次；概况和设置页都看得出两边不一样。
	admin = e.client(false)
	res, _ = e.do(admin, "POST", "/login", vals("login", "阿猫", "password", "password-1"), via("https://bbs.example.com", "bbs.example.com"))
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(admin, "GET", "/admin", nil, map[string]string{"Host": "bbs.example.com"})
	contains(t, "概况", html, `href="/admin/site#base"`, "bbs.example.com")
	_, html = e.do(admin, "GET", "/admin/site", nil, map[string]string{"Host": "bbs.example.com"})
	contains(t, "设置页", html, "你现在是用 bbs.example.com 打开的", `value="`+old+`"`)

	for in, want := range map[string]string{
		"":                                 "要写成完整的地址",
		"ftp://bbs.example.com":            "要写成完整的地址",
		"https://bbs.example.com/x y":      "子路径只能由",
		"https://bbs.example.com/forum":    "子路径不能在这里改",
		"https://other.example.com":        "和你现在打开后台的网址不一样",
		"http://bbs.example.com":           "和你现在打开后台的网址不一样", // 只有 https 那边打得开
		"https://bbs.example.com:8443":     "和你现在打开后台的网址不一样",
		"https://bbs.example.com.evil.com": "和你现在打开后台的网址不一样",
	} {
		res, html = e.do(admin, "POST", "/admin/site/url", vals("base_url", in), via("https://bbs.example.com", "bbs.example.com"))
		if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(html, want) {
			t.Errorf("%q：%d，要说“%s”", in, res.StatusCode, want)
		}
		if in != "" && !strings.Contains(html, `value="`+in+`"`) {
			t.Errorf("%q：填的东西没留着", in)
		}
	}
	if res, _ = e.do(admin, "POST", "/admin/site/url", vals("base_url", "https://bbs.example.com"), map[string]string{"Host": "bbs.example.com"}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Error("不知道是从哪个网址来的，不能换", res.StatusCode)
	}
	if !strings.Contains(e.configFile(), "SUNKENSTAR_BASE_URL="+old) {
		t.Errorf("没通过的不该存：\n%s", e.configFile())
	}

	// 只填域名、大写、带默认端口都认得。
	for _, in := range []string{"BBS.example.com", "https://bbs.example.com:443/", "https://bbs.example.com"} {
		res, _ = e.do(admin, "POST", "/admin/site/url", vals("base_url", in), via("https://bbs.example.com", "bbs.example.com"))
		goesTo(t, in, res, "/admin/site?done=1")
		if !strings.Contains(e.configFile(), "SUNKENSTAR_BASE_URL=https://bbs.example.com\n") {
			t.Errorf("%q：存成了\n%s", in, e.configFile())
		}
	}

	// 马上生效：站点地图、登录 Cookie、跨站防护都按新的来，不用重启。
	guest := e.client(false)
	_, robots := e.do(guest, "GET", "/robots.txt", nil, nil)
	contains(t, "robots.txt", robots, "https://bbs.example.com/sitemap.xml")
	// 反向代理没转发 Host：Origin 和 Host 对不上，靠对外网址认。
	res, _ = e.do(guest, "POST", "/login", vals("login", "阿猫", "password", "password-1"), via("https://bbs.example.com", ""))
	expect(t, res, http.StatusSeeOther)
	secure := false
	for _, c := range res.Cookies() {
		secure = secure || strings.HasSuffix(c.Name, "session") && c.Secure
	}
	if !secure {
		t.Error("对外是 https，登录 Cookie 该带 Secure")
	}
	if res, _ = e.do(e.client(false), "POST", "/login", vals("login", "阿猫", "password", "password-1"), via("https://other.example.com", "")); res.StatusCode != http.StatusForbidden {
		t.Error("别的网站发来的要挡住", res.StatusCode)
	}
}

// 用环境变量或启动参数设的，后台改不了，说清楚在哪里改。
func TestBaseURLLocked(t *testing.T) {
	e, admin := confEnv(t)
	_, html := e.do(admin, "GET", "/admin/site", nil, nil)
	contains(t, "站点页", html, "--base-url", `value="http://forum.test"`)
	res, _ := e.do(admin, "POST", "/admin/site/url", vals("base_url", e.srv.URL), map[string]string{"Origin": e.srv.URL})
	goesTo(t, "锁住的", res, "/admin/site#base")
	if strings.Contains(e.configFile(), "BASE_URL") {
		t.Errorf("不该写进文件：\n%s", e.configFile())
	}
}
