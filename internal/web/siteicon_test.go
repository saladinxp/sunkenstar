package web_test

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
)

var iconRe = regexp.MustCompile(`<link rel="icon" href="(/site/icon\.svg\?v=[0-9a-f]{10})" type="image/svg\+xml">`)

// 标签上的站标跟着站点的默认配色，不看访客自己选的；颜色变了地址跟着变。
func TestSiteIcon(t *testing.T) {
	e, admin := confEnv(t)
	guest := e.client(false)
	icon := func(what string, colors ...string) string {
		t.Helper()
		_, html := e.do(guest, "GET", "/", nil, nil)
		m := iconRe.FindStringSubmatch(html)
		if m == nil {
			t.Fatalf("%s：页面里没有站标", what)
		}
		res, svg := e.do(guest, "GET", m[1], nil, nil)
		expect(t, res, http.StatusOK)
		if res.Header.Get("Content-Type") != "image/svg+xml" || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
			t.Errorf("%s：%v", what, res.Header)
		}
		contains(t, what, svg, colors...)
		return m[1]
	}
	ice := icon("默认冰蓝", `fill="#3679aa"`, `fill="#6a9cc0"`, `fill="#ffffff"`)
	e.do(guest, "GET", "/theme/teal", nil, nil)
	if icon("访客自己换了配色", `fill="#3679aa"`) != ice {
		t.Error("不该跟着访客选的变")
	}

	res, _ := e.do(admin, "POST", "/admin/site", siteForm("", "", "tide", "rose"), nil)
	expect(t, res, http.StatusSeeOther)
	if icon("站点换成玫瑰金", `fill="#9a4e58"`, `fill="#fffaf8"`) == ice {
		t.Error("颜色变了，地址也要变")
	}
	// 旧地址拿到的是新的，不能让人一直存着
	if res, svg := e.do(guest, "GET", ice, nil, nil); !strings.Contains(svg, "#9a4e58") || res.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("旧地址：%s", res.Header.Get("Cache-Control"))
	}
	if res, _ := e.do(guest, "GET", "/favicon.ico", nil, nil); !strings.HasPrefix(res.Header.Get("Location"), "/site/icon.svg?v=") {
		t.Errorf("/favicon.ico 去了 %q", res.Header.Get("Location"))
	}
	if _, xml := e.do(guest, "GET", "/feed.xml", nil, nil); !strings.Contains(xml, "/site/icon.svg?v=") {
		t.Error("订阅里的图标也用它")
	}
}
