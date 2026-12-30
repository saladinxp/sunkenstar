package web_test

import (
	"context"
	"image/color"
	"net/url"
	"strconv"
	"testing"
)

// 指定的人才能看的版块：后台选好、加人、移出；外人哪里都看不到，图的地址拿出去也打不开。
func TestBoardGuestsPage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, alice, bob, guest := regUser(t, e, "站长"), regUser(t, e, "alice"), regUser(t, e, "bobby"), e.client(false)
	b := boardBySlug(t, e, "chat")
	edit := "/admin/boards/" + strconv.Itoa(b.ID)
	form := url.Values{"name": {"内测群"}, "color": {b.Color}, "position": {"10"}, "view_access": {"guests"}, "thread_access": {"all"}, "reply_access": {"all"}}
	_, html := e.do(admin, "GET", edit, nil, nil)
	contains(t, "还没选时", html, `<option value="guests">指定的人</option>`)
	notContains(t, "还没选时没有名单", html, `id="guests"`)
	res, _ := e.do(admin, "POST", edit, form, nil)
	expect(t, res, 303)
	_, html = e.do(admin, "GET", edit, nil, nil)
	contains(t, "名单", html, `id="guests"`, "还没有加人", "0 个人")

	res, html = e.do(admin, "POST", edit+"/guests", url.Values{"guests": {"alice nobody 站长"}}, nil)
	expect(t, res, 422)
	contains(t, "有没找到的", html, "没有找到：nobody。", "别的名字已经加进去了", "站长 是版主，本来就看得到", `value="nobody"`, "1 个人", "把 alice 移出名单")
	res, _ = e.do(alice, "POST", edit+"/guests", url.Values{"guests": {"bobby"}}, nil)
	expect(t, res, 403)

	res, up := e.upload(alice, "a.png", testPNG(t, 400, 300, color.RGBA{220, 30, 30, 255}))
	expect(t, res, 200)
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(b.ID)}, "title": {"暗号标题"}, "body": {"暗号正文 ![图](" + up.URL + ")"}}, nil)
	expect(t, res, 303)
	tp := res.Header.Get("Location")
	res, html = e.do(alice, "GET", tp, nil, nil)
	expect(t, res, 200)
	contains(t, "名单里的人", html, "暗号正文", "指定的人可见")
	_, board := e.do(alice, "GET", "/b/chat", nil, nil)
	contains(t, "版块页", board, "暗号标题", "只有名单里的人看得到这个版块")
	notContains(t, "没有图原来的地址", html, "/uploads/20")
	pics := picRe.FindStringSubmatch(html)
	if pics == nil {
		t.Fatal("图没换地址")
	}
	res, _ = e.do(alice, "GET", pics[1], nil, nil)
	expect(t, res, 200)
	for _, c := range []struct {
		who string
		i   int
	}{{"外人", 0}, {"游客", 1}} {
		cl := bob
		if c.i == 1 {
			cl = guest
		}
		for _, path := range []string{tp, "/b/chat", pics[1]} {
			res, _ := e.do(cl, "GET", path, nil, nil)
			expect(t, res, 404)
		}
		for _, path := range []string{"/", "/boards", "/u/alice", "/search?q=" + url.QueryEscape("暗号"), "/search?author=alice", "/feed.xml", "/sitemap.xml"} {
			_, html := e.do(cl, "GET", path, nil, nil)
			notContains(t, c.who+" "+path, html, "内测群", "暗号标题", "暗号正文")
		}
	}

	a, _ := e.svc.UserByName(ctx, "alice")
	res, _ = e.do(admin, "POST", edit+"/guests/"+strconv.Itoa(a.ID)+"/delete", url.Values{}, nil)
	expect(t, res, 303)
	res, _ = e.do(alice, "GET", tp, nil, nil)
	expect(t, res, 404)
	res, _ = e.do(alice, "GET", pics[1], nil, nil)
	expect(t, res, 404)
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "日志", html, "让人能看版块", "不让人看版块", "内测群")

	// 交易版块的勾选框：存得下，和匿名一起勾时说清楚。
	form.Set("trade", "1")
	res, _ = e.do(admin, "POST", edit, form, nil)
	expect(t, res, 303)
	_, html = e.do(admin, "GET", edit, nil, nil)
	contains(t, "交易版块", html, `name="trade" value="1" checked`)
	form.Set("anonymous", "1")
	res, html = e.do(admin, "POST", edit, form, nil)
	expect(t, res, 422)
	contains(t, "和匿名一起勾", html, "匿名版块不能同时是交易版块")
}
