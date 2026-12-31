package web_test

import (
	"image/color"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"sunkenstar/internal/web/views"
)

// 后台左边只有几个大类，现在这一类展开着，窄屏上这几页是一排标签；每一页都打得开，菜单里标着自己在哪；普通用户一个都进不去。版主看不到后台菜单。
func TestAdminMenu(t *testing.T) {
	e := newEnv(t)
	admin, bob := regUser(t, e, "站长"), regUser(t, e, "bob")
	_, html := e.do(admin, "GET", "/admin", nil, nil)
	links := func(html, class string) (urls []string) { // class 这个菜单里的链接
		_, menu, ok := strings.Cut(html, `<nav class="`+class+`"`)
		if !ok {
			t.Fatal("没有", class)
		}
		menu, _, _ = strings.Cut(menu, "</nav>")
		for _, part := range strings.Split(menu, `<a href="`)[1:] {
			urls = append(urls, part[:strings.IndexByte(part, '"')])
		}
		return urls
	}
	kinds := links(html, "side-links") // 窄屏的那一份只有大类
	if len(kinds) != 9 {               // 再多就又是一长条了
		t.Fatalf("左边有 %d 类：%v", len(kinds), kinds)
	}
	of := map[string]string{} // 每一页在哪一类
	var pages []string
	for _, k := range kinds {
		_, html := e.do(admin, "GET", k, nil, nil)
		tabs := links(html, "admin-tabs")
		if len(tabs) < 2 || len(tabs) > 6 || tabs[0] != k {
			t.Errorf("%s 这一类有 %v", k, tabs)
		}
		if side := links(html, "side-links admin-nav"); len(side) != len(kinds)+len(tabs) { // 一次只展开一类
			t.Errorf("在 %s 时左边有 %v", k, side)
		}
		for _, p := range tabs {
			of[p] = k
		}
		pages = append(pages, tabs...)
	}
	if len(pages) != 40 || len(of) != 40 {
		t.Fatalf("一共有 %d 页：%v", len(pages), pages)
	}
	for _, p := range pages {
		res, html := e.do(admin, "GET", p, nil, nil)
		expect(t, res, http.StatusOK)
		menu, _, ok := strings.Cut(html, `<div class="admin-main`) // 正文里的标签（按类、按排法）也会标自己在哪，不算
		if !ok {
			t.Errorf("%s 不是后台的样子", p)
		}
		if n := strings.Count(menu, `<a href="`+p+`" class="on" aria-current="page">`); n != 2 { // 宽屏和窄屏各一份
			t.Errorf("%s 在菜单里标了 %d 次", p, n)
		}
		if n := strings.Count(menu, `" aria-current="true">`); n != 2 || !strings.Contains(menu, `<a href="`+of[p]+`" class="on`) {
			t.Errorf("%s 所在的大类标了 %d 次", p, n)
		}
		notContains(t, p+" 没翻译的文案", html, "admin.group", "admin.check", "side.all", "find.", "ov.")
		_, en := e.do(admin, "GET", p, nil, map[string]string{"Accept-Language": "en"})
		contains(t, p+" 英文", en, "Accounts", "Posting rules")
		res, _ = e.do(bob, "GET", p, nil, nil)
		expect(t, res, http.StatusForbidden)
	}

	// 首页写着运行状况：要去弄一下的在前面，带按钮。
	contains(t, "概况", html, "需关注", "前往设置", "尚未备份", "未配置，用户无法自行找回密码", `href="/admin/ai"`)
	// 传过图片以后，没有异地备份就提醒一句。
	notContains(t, "还没有图片", html, "图片备份")
	res, _ := e.upload(admin, "a.png", testPNG(t, 20, 20, color.RGBA{40, 90, 200, 255}))
	expect(t, res, http.StatusOK)
	_, html = e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "有图片了", html, "图片备份", "仅这台服务器上有一份")

	res, _ = e.do(admin, "POST", "/u/bob/role", url.Values{"role": {"moderator"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(bob, "GET", "/admin/reports", nil, nil)
	contains(t, "版主的举报页", html, "mod-tabs", `href="/admin/bans"`)
	notContains(t, "版主的举报页", html, "admin-nav", "admin-tabs", "/admin/backup")
	_, html = e.do(admin, "GET", "/admin/reports", nil, nil)
	notContains(t, "管理员的举报页", html, "mod-tabs")
}

// 后台"找设置"：打几个字就列出那一页，中文英文都认；边打边找只回列表，回车是整页；空着时整页列出全部，列表什么都不回。
func TestAdminFind(t *testing.T) {
	e := newEnv(t)
	admin, bob := regUser(t, e, "站长"), regUser(t, e, "bob")
	hx := map[string]string{"HX-Request": "true"}
	res, html := e.do(admin, "GET", "/admin/find", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "全部功能", html, "<html", "发帖规则", `<a href="/admin/captcha">`, `<a href="/admin/api">`)
	if n := strings.Count(html, "<small>"); n != 40 {
		t.Errorf("全部功能列了 %d 页", n)
	}
	for q, want := range map[string]string{
		"logo": "/admin/site", "LOGO": "/admin/site", "favicon": "/admin/site", "备案": "/admin/links", "关站": "/admin/notice", "灌水": "/admin/pace",
		"smtp": "/admin/mail", "R2 备份": "/admin/backup", "github": "/admin/signin", "验证码": "/admin/captcha", "违禁词": "/admin/words", "backup": "/admin/backup",
	} {
		res, html := e.do(admin, "GET", "/admin/find?q="+url.QueryEscape(q), nil, hx)
		expect(t, res, http.StatusOK)
		contains(t, "找 "+q, html, `<a href="`+want+`">`)
		notContains(t, "找 "+q, html, "<html", `<a href="/admin/bans">`)
	}
	_, html = e.do(admin, "GET", "/admin/find?q=%3Cb%3E", nil, hx)
	contains(t, "没有的", html, "未找到结果")
	_, html = e.do(admin, "GET", "/admin/find?q=%3Cb%3Elogo", nil, nil)
	contains(t, "整页", html, "<html", `value="&lt;b&gt;logo"`, "未找到结果")
	if res, html = e.do(admin, "GET", "/admin/find?q=+", nil, hx); res.StatusCode != http.StatusOK || html != "" {
		t.Errorf("空着时回了 %d %q", res.StatusCode, html)
	}
	res, _ = e.do(bob, "GET", "/admin/find?q=logo", nil, hx)
	expect(t, res, http.StatusForbidden)
	_, html = e.do(admin, "GET", "/admin/find", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文", html, "Posting rules")
	notContains(t, "英文", html, "发帖规则", `"find.`, ">find.")
}

// 账号设置：每页只有自己那几节，首页是一览，点得到每一节；没通过的表单落在自己那一页。
func TestSettingsPages(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	secs := map[string][]string{
		"/settings/login": {"password", "passkeys"}, "/settings/security": {"twofactor", "devices"},
		"/settings/privacy": {"push", "privacy", "blocked"}, "/settings/data": {"data", "delete"},
	}
	_, home := e.do(alice, "GET", "/settings", nil, nil)
	notContains(t, "首页", home, "settings-sec")
	for p, ids := range secs {
		res, html := e.do(alice, "GET", p, nil, nil)
		expect(t, res, http.StatusOK)
		if n := strings.Count(html, `class="card settings-sec`); n != len(ids) {
			t.Errorf("%s 上有 %d 节", p, n)
		}
		for _, id := range ids {
			contains(t, p, html, `id="`+id+`"`)
			if id != "delete" && id != "passkeys" { // 用 IP 打开时用不了 Passkey，一览里不列
				contains(t, "一览", home, `href="`+p+"#"+id+`"`)
			}
		}
		contains(t, p, html, `<a href="`+p+`" class="on" aria-current="page">`, `<a href="/settings">`)
	}
	if len(secs) != len(views.SettingsTabs) {
		t.Fatal("加了新的一页，这里也要加")
	}
	res, _ := e.do(alice, "GET", "/settings/nope", nil, nil)
	expect(t, res, http.StatusNotFound)

	res, html := e.do(alice, "POST", "/settings/password", url.Values{"password": {"wrong"}, "new_password": {"password-2"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "密码不对", html, `<a href="/settings/login" class="on" aria-current="page">`, `id="pw-current"`)
	notContains(t, "密码不对", html, `id="devices"`)
}
