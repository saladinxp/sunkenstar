package web_test

import (
	"image/color"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"sunkenstar/internal/web/views"
)

// 后台菜单上的每一项都能打开，菜单里标着自己；普通用户一个都进不去。版主看不到后台菜单。
func TestAdminMenu(t *testing.T) {
	e := newEnv(t)
	admin, bob := regUser(t, e, "站长"), regUser(t, e, "bob")
	_, html := e.do(admin, "GET", "/admin", nil, nil)
	menu := html[strings.Index(html, `<nav class="side-links side-nav"`):]
	menu = menu[:strings.Index(menu, "</nav>")]
	var pages []string
	for _, part := range strings.Split(menu, `<a href="`)[1:] {
		pages = append(pages, part[:strings.IndexByte(part, '"')])
	}
	if len(pages) != 29 {
		t.Fatalf("菜单上有 %d 项：%v", len(pages), pages)
	}
	for _, p := range pages {
		res, html := e.do(admin, "GET", p, nil, nil)
		expect(t, res, http.StatusOK)
		if n := strings.Count(html, `<a href="`+p+`" class="on" aria-current="page">`); n != 2 { // 宽屏和窄屏各一份
			t.Errorf("%s 在菜单上标了 %d 次", p, n)
		}
		notContains(t, p+" 没翻译的文案", html, "admin.group", "admin.check", "side.all")
		_, en := e.do(admin, "GET", p, nil, map[string]string{"Accept-Language": "en"})
		contains(t, p+" 英文", en, "Boards and sections", "Posting rules")
		res, _ = e.do(bob, "GET", p, nil, nil)
		expect(t, res, http.StatusForbidden)
	}

	// 首页写着运行状况。
	contains(t, "概况", html, "运行状况", "还没有备份过", "没配置，大家没法自己找回密码", `href="/admin/ai"`)
	// 传过图片以后，没有异地备份就提醒一句。
	notContains(t, "还没有图片", html, "图片备份")
	res, _ := e.upload(admin, "a.png", testPNG(t, 20, 20, color.RGBA{40, 90, 200, 255}))
	expect(t, res, http.StatusOK)
	_, html = e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "有图片了", html, "图片备份", "只有这台服务器上有一份")

	res, _ = e.do(admin, "POST", "/u/bob/role", url.Values{"role": {"moderator"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(bob, "GET", "/admin/reports", nil, nil)
	contains(t, "版主的举报页", html, "mod-tabs", `href="/admin/bans"`)
	notContains(t, "版主的举报页", html, "side-nav", "/admin/backup")
	_, html = e.do(admin, "GET", "/admin/reports", nil, nil)
	notContains(t, "管理员的举报页", html, "mod-tabs")
}

// 账号设置：每页只有自己那几节，首页是一览，点得到每一节；没通过的表单落在自己那一页。
func TestSettingsPages(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	secs := map[string][]string{
		"/settings/login": {"password", "passkeys"}, "/settings/security": {"twofactor", "devices"},
		"/settings/privacy": {"privacy", "blocked"}, "/settings/data": {"data", "delete"},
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
