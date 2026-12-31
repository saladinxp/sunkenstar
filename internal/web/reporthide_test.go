package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

// TestReportHidePage 测后台的"多人举报"：只有管理员能进、默认不藏、出错 422 留着填的、保存以后 PRG、菜单和"找设置"里有。
func TestReportHidePage(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "站长")
	mod := regUser(t, e, "bob")
	res, _ := e.do(admin, "POST", "/u/bob/role", url.Values{"role": {"moderator"}}, nil)
	expect(t, res, http.StatusSeeOther)
	res, _ = e.do(mod, "GET", "/admin/report-hide", nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(mod, "POST", "/admin/report-hide", url.Values{"people": {"2"}, "days": {"0"}}, nil)
	expect(t, res, http.StatusForbidden)

	res, html := e.do(admin, "GET", "/admin/report-hide", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "设置页", html, "多人举报", `name="people" value="0" checked`, `name="people" value="3" aria-label="3 人"`, `name="people" value="more" data-rh-more`, `name="people_n" type="number" inputmode="numeric" min="2" max="100" value="10"`, `name="days" type="number" inputmode="numeric" min="0" max="365" value="3"`,
		`href="/admin/report-hide" class="on" aria-current="page"`, "以下内容不会隐藏", `href="/admin/reports"`)
	for _, bad := range []string{"1", "101", "abc", ""} { // 空着的不能当成 0，那是不隐藏
		res, html = e.do(admin, "POST", "/admin/report-hide", url.Values{"people": {"more"}, "people_n": {bad}, "days": {"400"}}, nil)
		expect(t, res, http.StatusUnprocessableEntity)
		contains(t, "填得不对", html, "请填写 0，或 2 到 100", "天数须在 0 到 365 之间", `name="people" value="more" checked`, `max="100" value="`+bad+`"`, `value="400"`)
	}
	res, _ = e.do(admin, "POST", "/admin/report-hide", url.Values{"people": {"1"}, "days": {"3"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if h, err := e.svc.ReportHide(context.Background()); err != nil || h.People != 0 {
		t.Fatalf("没存成 %+v %v", h, err)
	}
	res, _ = e.do(admin, "POST", "/admin/report-hide", url.Values{"people": {"4"}, "days": {"7"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/admin/report-hide?saved=1" {
		t.Fatalf("Location = %q", loc)
	}
	_, html = e.do(admin, "GET", "/admin/report-hide?saved=1", nil, nil)
	contains(t, "保存以后", html, "已保存", `name="people" value="4" checked`, `value="7"`)
	if h, err := e.svc.ReportHide(context.Background()); err != nil || h != (forum.ReportHide{People: 4, Days: 7}) {
		t.Fatalf("存下的设置 %+v %v", h, err)
	}
	res, _ = e.do(admin, "POST", "/admin/report-hide", url.Values{"people": {"more"}, "people_n": {" 25 "}, "days": {"7"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(admin, "GET", "/admin/report-hide", nil, nil)
	contains(t, "自己填的人数", html, `name="people" value="more" checked`, `max="100" value="25"`)
	_, html = e.do(admin, "GET", "/admin/find?q="+url.QueryEscape("自动隐藏"), nil, nil)
	contains(t, "找设置", html, `href="/admin/report-hide"`)
	_, html = e.do(admin, "GET", "/admin/report-hide", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文设置页", html, "Auto-hide on reports", "Never hidden, only queued")
}

// TestReportHideFlow 走一遍：两个人举报还在，第三个人举报以后主题看不到了，举报的人回到版块；
// 首页的榜单里没有它；版主看到是几个人举报的，点放回去；作者看得到、收到通知。回帖用 HTMX 举报。
func TestReportHideFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, alice := regUser(t, e, "站长"), regUser(t, e, "alice")
	us := []*http.Client{regUser(t, e, "u1"), regUser(t, e, "u2"), regUser(t, e, "u3")}
	guest := e.client(false)
	res, _ := e.do(admin, "POST", "/admin/report-hide", url.Values{"people": {"3"}, "days": {"0"}}, nil)
	expect(t, res, http.StatusSeeOther)

	boards, _ := e.svc.Boards(ctx)
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"低价出号"}, "body": {"加我聊"}}, nil)
	expect(t, res, http.StatusSeeOther)
	th := strings.SplitN(res.Header.Get("Location"), "#", 2)[0]
	op, err := e.svc.PostAt(ctx, idFrom(t, th), 1)
	if err != nil {
		t.Fatal(err)
	}
	report := func(c *http.Client, id int, hd map[string]string) *http.Response {
		t.Helper()
		res, _ := e.do(c, "POST", "/p/"+strconv.Itoa(id)+"/report", url.Values{"reason": {"spam"}}, hd)
		return res
	}
	e.do(guest, "GET", "/", nil, nil)
	for i, c := range us {
		res = report(c, op.ID, nil)
		expect(t, res, http.StatusSeeOther)
		want := th + "#f1"
		if i == 2 {
			want = "/b/" + boards[0].Slug
		}
		if loc := res.Header.Get("Location"); loc != want {
			t.Fatalf("第 %d 个人举报以后去了 %q，想要 %q", i+1, loc, want)
		}
	}
	for _, c := range append(us, guest) {
		res, _ = e.do(c, "GET", th, nil, nil)
		expect(t, res, http.StatusNotFound)
		_, html := e.do(c, "GET", "/", nil, nil)
		notContains(t, "首页", html, "低价出号")
	}

	_, html := e.do(alice, "GET", "/", nil, nil)
	contains(t, "作者的首页", html, "你有 1 条帖子已暂时隐藏", `href="/pending"`)
	_, html = e.do(alice, "GET", "/pending", nil, nil)
	contains(t, "我的待审核", html, "暂时隐藏", "低价出号", "该内容被举报")
	notContains(t, "我的待审核", html, "该内容被判定为广告", "u1", "u2", "3 人")

	_, html = e.do(admin, "GET", "/admin/reports", nil, nil)
	contains(t, "举报队列", html, "低价出号", "已暂时隐藏", "×3", "恢复显示")
	res, html = e.do(admin, "GET", th, nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "版主看藏起来的主题", html, "有 3 人举报此主题，已暂时隐藏", `name="action" value="restore"`)
	notContains(t, "版主看藏起来的主题", html, "AI 判断", "AI 的理由")
	_, html = e.do(admin, "GET", th, nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文", html, "3 people reported this thread")
	res, _ = e.do(admin, "POST", "/admin/reports/"+strconv.Itoa(op.ID)+"/dismiss", url.Values{}, nil)
	expect(t, res, http.StatusSeeOther)
	res, _ = e.do(guest, "GET", th, nil, nil)
	expect(t, res, http.StatusOK)
	_, html = e.do(alice, "GET", "/notifications", nil, nil)
	contains(t, "通知", html, "低价出号", "已通过审核")
	for _, c := range us {
		expect(t, report(c, op.ID, nil), http.StatusSeeOther)
	}
	res, _ = e.do(guest, "GET", th, nil, nil)
	expect(t, res, http.StatusOK) // 版主看过没问题的，再举报也不藏

	// 回帖：HTMX 举报，第三个人看到的还是"已举报"，刷新以后别人看到先藏起来了，版主看到几个人举报。
	res, _ = e.do(alice, "POST", th+"/reply", url.Values{"body": {"再发一次广告"}}, nil)
	expect(t, res, http.StatusSeeOther)
	p, err := e.svc.PostAt(ctx, idFrom(t, th), 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range us {
		res, html = e.do(c, "POST", "/p/"+strconv.Itoa(p.ID)+"/report", url.Values{"reason": {"spam"}}, map[string]string{"HX-Request": "true"})
		expect(t, res, http.StatusOK)
		contains(t, "举报以后", html, "已举报")
	}
	_, html = e.do(guest, "GET", th, nil, nil)
	contains(t, "游客看楼层", html, "此楼层已暂时隐藏")
	notContains(t, "游客看楼层", html, "再发一次广告", "触发隐藏的举报人数")
	_, html = e.do(admin, "GET", th, nil, nil)
	contains(t, "版主看楼层", html, "3 人举报，已暂时隐藏", "再发一次广告", "恢复显示")
}
