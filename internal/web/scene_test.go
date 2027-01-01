package web_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var svgRef = regexp.MustCompile(`(?:url\(#|<use href="#)([\w-]+)`)

// 图里的渐变、水雷、第二条海底都按 id 找。一页里 id 重了就会用错，没有的话那一块整个不显示，页面不报错。
func TestSceneIDs(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "站长")
	check := func(name, html string) {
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
		if n := strings.Count(html, `id="sc-sea"`); n != 1 {
			t.Errorf("%s：海底有 %d 个", name, n)
		}
		if strings.Contains(html, ` style="`) {
			t.Errorf("%s：有行内样式，会被 CSP 拦下", name)
		}
	}
	for _, path := range []string{"/admin/review/settings", "/admin/captcha", "/admin/ai", "/admin/invites"} {
		res, html := e.do(admin, "GET", path, nil, nil)
		expect(t, res, http.StatusOK)
		check(path, html)
	}
	// 填错了重新显示的那一页也一样
	res, html := e.do(admin, "POST", "/admin/invites", url.Values{"count": {"999"}, "max_uses": {"0"}, "days": {"999"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	check("生成邀请码填错了", html)
}
