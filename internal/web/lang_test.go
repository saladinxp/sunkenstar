package web_test

import (
	"net/http"
	"strings"
	"testing"
)

// 默认语言是繁体的站：默认版块、页面、接口说明都是繁体；游客还是按自己的浏览器看。
func TestTraditionalChinese(t *testing.T) {
	e, admin := confEnv(t, "--lang", "zh-TW")
	guest := e.client(false)
	e.wear(guest, "muse") // 首页上写着版块简介的是缪斯
	_, html := e.do(guest, "GET", "/", nil, nil)
	contains(t, "默认语言", html, `<html lang="zh-TW"`, "閒聊灌水", "熱門事件與話題討論", "登入", `class="on" hreflang="zh-TW">繁體中文`, `hreflang="zh-CN">简体中文`)

	// 游客的首页有缓存：几种语言不能串。
	for range 2 {
		for lang, want := range map[string]string{"zh-CN": "登录", "zh-HK,zh;q=0.9": "登入", "zh-Hant-TW": "登入", "en": "Log in"} {
			_, html := e.do(guest, "GET", "/", nil, map[string]string{"Accept-Language": lang})
			contains(t, lang, html, want)
		}
	}

	// 浏览器是英文，自己在页脚点了繁体。
	reader := e.client(false)
	res, _ := e.do(reader, "GET", "/lang/zh-TW?next=/login", nil, map[string]string{"Accept-Language": "en"})
	goesTo(t, "换语言", res, "/login")
	_, html = e.do(reader, "GET", "/login", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "换成繁体以后", html, `<html lang="zh-TW"`, "使用者名稱")

	_, html = e.do(admin, "GET", "/admin/site", nil, nil)
	contains(t, "默认语言的下拉", html, `<option value="zh-TW" selected>繁體中文</option>`, `<option value="zh-CN">简体中文</option>`)
	res, _ = e.do(admin, "POST", "/admin/site/locale", vals("lang", "zh-CN"), nil)
	expect(t, res, http.StatusSeeOther)
	if s := e.configFile(); strings.Contains(s, "SUNKENSTAR_LANG") { // 启动参数里写死的，页面上改不了
		t.Errorf("锁住的不该写进文件：\n%s", s)
	}
}

// 后台把默认语言换成繁体，马上就是。
func TestTraditionalChineseSetting(t *testing.T) {
	e, admin := confEnv(t)
	res, _ := e.do(admin, "POST", "/admin/site/locale", vals("lang", "zh-TW"), nil)
	goesTo(t, "换成繁体", res, "/admin/site?done=1")
	if c := e.reload(); c.Lang != "zh-TW" {
		t.Fatalf("存成了 %q", c.Lang)
	}
	_, html := e.do(e.client(false), "GET", "/", nil, nil)
	contains(t, "马上生效", html, `<html lang="zh-TW"`, "登入", "闲聊灌水") // 版块名是建好了的，不跟着变
	_, html = e.do(admin, "GET", "/admin/site", nil, nil)
	if !strings.Contains(html, `<option value="zh-TW" selected>`) || strings.Contains(html, `<option value="zh-CN" selected>`) {
		t.Error("下拉里选着的不是繁体")
	}
}
