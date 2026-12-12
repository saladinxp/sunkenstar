package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"sunkenstar/internal/mail/mailtest"
)

func siteForm(name, desc, skin, theme string) url.Values {
	return url.Values{"site_name": {name}, "site_desc": {desc}, "skin": {skin}, "theme": {theme}}
}

// TestSiteSettings：在后台改站名和默认外观，保存马上生效，写进配置文件。
func TestSiteSettings(t *testing.T) {
	fs := mailtest.Start(t, mailtest.Options{})
	e := newEnvArgs(t, "--base-url", "https://forum.example.com", "--smtp-host", fs.Host, "--smtp-port", "2525", "--smtp-security", "none", "--mail-from", "noreply@example.com")
	admin := e.client(false)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
	alice := e.client(false)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, from("203.0.113.2"))
	guest := e.client(false)

	// 只有管理员能看、能改。
	for _, c := range []*http.Client{alice, guest} {
		if res, _ := e.do(c, "GET", "/admin/site", nil, nil); res.StatusCode == http.StatusOK {
			t.Fatal("不该让别人看")
		}
		e.do(c, "POST", "/admin/site", siteForm("坏蛋", "", "nano", "ice"), nil)
	}
	if e.configFile() != "" {
		t.Fatal("别人提交的不该存")
	}

	_, html := e.do(guest, "GET", "/", nil, nil) // 存进游客的缓存
	if !strings.Contains(html, `data-skin="muse" data-theme="rose"`) {
		t.Fatal("默认是缪斯、玫瑰金")
	}
	res, html := e.do(admin, "GET", "/admin/site", nil, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, `value="rose" checked`) || !strings.Contains(html, `value="muse" checked`) {
		t.Fatal("应该选中现在的外观")
	}

	// 站长自己在页头选过别的配色，保存以后也换成新的默认。
	e.do(admin, "GET", "/theme/teal", nil, nil)
	res, _ = e.do(admin, "POST", "/admin/site", siteForm(" 星海茶馆 ", "喝茶聊天", "nano", "ice"), nil)
	expect(t, res, http.StatusSeeOther)
	if res.Header.Get("Location") != "/admin/site?done=1" {
		t.Fatal(res.Header.Get("Location"))
	}
	for _, c := range []*http.Client{admin, alice, guest} {
		_, html = e.do(c, "GET", "/", nil, nil)
		if !strings.Contains(html, `data-skin="nano" data-theme="ice"`) || !strings.Contains(html, "星海茶馆") || !strings.Contains(html, "喝茶聊天") {
			t.Fatal("保存以后应该马上看到新的站名和外观")
		}
	}
	for _, want := range []string{"SUNKENSTAR_SITE_NAME=星海茶馆\n", "SUNKENSTAR_SITE_DESC=喝茶聊天\n", "SUNKENSTAR_SKIN=nano\n", "SUNKENSTAR_THEME=ice\n"} {
		if !strings.Contains(e.configFile(), want) {
			t.Fatalf("配置文件里没有 %q：\n%s", want, e.configFile())
		}
	}
	if _, html = e.do(admin, "GET", "/admin/mail", nil, nil); !strings.Contains(html, "星海茶馆 &lt;noreply@example.com&gt;") {
		t.Fatal("邮件的发件人名字也要跟着换")
	}

	// 自己选过的访客不受影响。
	e.do(alice, "GET", "/theme/white", nil, nil)
	e.do(admin, "POST", "/admin/site", siteForm("", "", "clean", "nebula"), nil)
	if _, html = e.do(alice, "GET", "/", nil, nil); !strings.Contains(html, `data-skin="clean" data-theme="white"`) {
		t.Fatal("访客自己选的配色应该留着")
	}
	if strings.Contains(e.configFile(), "SITE_NAME") {
		t.Fatal("站名清空了，配置文件里也不该有")
	}

	// 填错了不存。
	res, html = e.do(admin, "POST", "/admin/site", siteForm(strings.Repeat("长", 41), "", "muse", "rose"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "站名最多 40 个字") || !strings.Contains(html, `value="rose" checked`) {
		t.Fatal("要说哪里不对，刚才选的留着")
	}
	res, _ = e.do(admin, "POST", "/admin/site", siteForm("", "", "muse", "nope"), nil)
	expect(t, res, http.StatusBadRequest)
	if !strings.Contains(e.configFile(), "SUNKENSTAR_THEME=nebula\n") {
		t.Fatal("填错了不该存")
	}
}

// TestSiteLocked：由环境变量或命令行参数定下的几项改不了，别的照样能改。
func TestSiteLocked(t *testing.T) {
	e := newEnvArgs(t, "--theme", "teal", "--site-name", "定下的站")
	admin := e.client(false)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
	if _, html := e.do(admin, "GET", "/admin/site", nil, nil); !strings.Contains(html, "由命令行参数 --theme 设置") || !strings.Contains(html, "由命令行参数 --site-name 设置") {
		t.Fatal("要说明在哪里设的")
	}
	e.do(admin, "POST", "/admin/site", siteForm("改名", "简介", "tide", "ice"), nil)
	if _, html := e.do(admin, "GET", "/", nil, nil); !strings.Contains(html, `data-skin="tide" data-theme="teal"`) || !strings.Contains(html, "定下的站") {
		t.Fatal("锁住的不变，没锁的要变")
	}
	if c := e.configFile(); strings.Contains(c, "THEME") || strings.Contains(c, "SITE_NAME") || !strings.Contains(c, "SUNKENSTAR_SKIN=tide\n") {
		t.Fatal(c)
	}
}
