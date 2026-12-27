package web_test

import (
	"net/http"
	"net/url"
	"regexp"
	"testing"
)

// 每一页都有一个大标题（h1），也只有一个：读屏软件的人靠它知道到了哪一页。
func TestHeadings(t *testing.T) {
	e, admin := confEnv(t)
	alice := regUser(t, e, "alice")
	res, html := e.do(alice, "GET", "/messages/"+url.PathEscape("阿猫"), nil, nil)
	if n := len(h1.FindAllString(html, -1)); res.StatusCode != http.StatusOK || n != 1 {
		t.Errorf("私信对话页：%d，有 %d 个 h1", res.StatusCode, n)
	}
	for _, k := range []string{"shop", "vip"} {
		res, _ := e.do(admin, "POST", "/admin/plugins/"+k+"/toggle", url.Values{"on": {"1"}}, nil)
		expect(t, res, http.StatusSeeOther)
	}
	for _, p := range []string{"/", "/?page=2", "/?sort=new", "/b/chat", "/b/chat?page=2", "/wallet", "/messages", "/notifications", "/top", "/search", "/u/alice", "/new", "/settings", "/settings/username",
		"/shop", "/shop/orders", "/vip", "/admin/users", "/admin/log", "/admin/boards", "/admin/notify", "/admin/welcome", "/admin/webhooks", "/admin/plugins/shop", "/admin/plugins/topup", "/admin/plugins/vip"} {
		for _, skin := range []string{"muse", "nano", "clean", "tide"} {
			res, html := e.do(admin, "GET", p, nil, map[string]string{"Cookie": "skin=" + skin})
			if res.StatusCode != http.StatusOK {
				t.Fatalf("%s：%d", p, res.StatusCode)
			}
			if n := len(h1.FindAllString(html, -1)); n != 1 {
				t.Errorf("%s（%s）有 %d 个 h1", p, skin, n)
			}
		}
	}
}

var h1 = regexp.MustCompile(`<h1[ >]`)
