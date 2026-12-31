package web_test

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/web/views"
)

// 收藏旁边的"提醒我"：挑现成的、自己选时间写备注、取消；没开 JS 的走整页；个人主页的清单；到点以后通知页上的样子。
func TestRemindPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	boss, bob := signUp(e, "boss"), signUp(e, "bob")
	path := "/t/" + strconv.Itoa(openThread(e, boss, "周六桌游局报名", "谁来"))
	hx := map[string]string{"HX-Request": "true"}
	post := func(form url.Values, h map[string]string) string {
		t.Helper()
		res, html := e.do(bob, "POST", path+"/remind", form, h)
		expect(t, res, http.StatusOK)
		return html
	}

	// 没登录的去登录；没收藏的没有"提醒我"，收藏了才有。
	res, _ := e.do(e.client(false), "POST", path+"/remind", url.Values{"pick": {"x"}}, nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d", res.StatusCode)
	}
	_, html := e.do(bob, "GET", path, nil, nil)
	notContains(t, "提醒", html, "remind-menu")
	_, html = e.do(bob, "POST", path+"/bookmark", url.Values{"on": {"1"}}, hx)
	contains(t, "提醒", html, `class="bm-box"`, "remind-menu", "提醒我", "明早", "一个月后", "自定义时间和备注")
	notContains(t, "提醒", html, "取消提醒", "<html", `<details class="act-menu remind-menu" open`)

	// 按钮上写的是哪个点，定的就是哪个点。
	picks := regexp.MustCompile(`name="pick" value="([^"]+)"`).FindAllStringSubmatch(html, -1)
	if len(picks) < 4 {
		t.Fatalf("现成的时间：%v", picks)
	}
	html = post(url.Values{"pick": {picks[1][1]}}, hx)
	contains(t, "提醒", html, "取消提醒", "更改时间", "bm-remind on", "取消收藏，并同时取消已设置的提醒")
	notContains(t, "提醒", html, "<html", "form-error")
	me, _ := e.svc.UserByName(ctx, "bob")
	l, err := e.svc.UserReminders(ctx, me.ID)
	if err != nil || len(l) != 1 || l[0].RemindAt.In(e.svc.LocalNow().Location()).Format(views.LockTimeForm) != picks[1][1] {
		t.Fatalf("%v %v", l, err)
	}

	// 自己选时间，写备注。时间过去了、认不出来：说一声，填的留着，框开着；原来定的不动。
	at := e.svc.LocalNow().AddDate(0, 0, 10).Format(views.LockTimeForm)
	html = post(url.Values{"at": {at}, "note": {"带 <骰子>"}}, hx)
	contains(t, "提醒", html, "带 &lt;骰子&gt;", `value="`+at+`"`)
	for _, bad := range []string{"2020-01-01T09:00", "明天", ""} {
		html = post(url.Values{"at": {bad}, "note": {"没写完"}}, hx)
		contains(t, "提醒", html, "请选择当前时间之后的时间", `value="没写完"`, `<details class="act-menu remind-menu" open`)
	}
	html = post(url.Values{"at": {at}, "note": {strings.Repeat("长", 101)}}, hx)
	contains(t, "提醒", html, "备注最多 100 个字")
	html = post(url.Values{"pick": {"2020-01-01T09:00"}}, hx)
	contains(t, "提醒", html, "请选择当前时间之后的时间", `value="带 &lt;骰子&gt;"`)

	// 没开 JS：定好了回到帖子，时间不对的是一页错误。
	res, html = e.do(bob, "POST", path+"/remind", url.Values{"at": {at}, "note": {"带骰子"}, "page": {"1"}}, nil)
	if res.Request.URL.Path != path {
		t.Fatalf("回到 %s", res.Request.URL)
	}
	contains(t, "提醒", html, "带骰子", "取消提醒")
	res, html = e.do(bob, "POST", path+"/remind", url.Values{"at": {"2020-01-01T09:00"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "提醒", html, "提醒设置失败", "请选择当前时间之后的时间")

	// 个人主页的收藏标签：最上面列着；别人看不到；在这里取消的回到这里。
	_, html = e.do(bob, "GET", "/u/bob?tab=bookmarks", nil, nil)
	contains(t, "提醒", html, "待提醒的帖子", "周六桌游局报名", "带骰子")
	_, html = e.do(boss, "GET", "/u/bob?tab=bookmarks", nil, nil)
	notContains(t, "提醒", html, "待提醒的帖子", "带骰子")
	res, html = e.do(bob, "POST", path+"/remind", url.Values{"act": {"clear"}, "from": {"list"}}, nil)
	if res.Request.URL.RequestURI() != "/u/bob?tab=bookmarks" {
		t.Fatalf("回到 %s", res.Request.URL)
	}
	notContains(t, "提醒", html, "待提醒的帖子")
	contains(t, "提醒", html, "周六桌游局报名")

	// 到点了：通知页写着备注，点过去是这个帖子；打开以后就算看过了。
	post(url.Values{"at": {at}, "note": {"带骰子"}}, hx)
	real := e.svc.Now
	e.svc.Now = func() time.Time { return real().AddDate(0, 0, 11) }
	n, err := e.svc.SendReminders(ctx)
	e.svc.Now = real
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	_, html = e.do(bob, "GET", "/notifications?filter=unread", nil, nil)
	contains(t, "提醒", html, "收藏提醒", "已到设定的提醒时间", "带骰子", "notif-remind", `href="`+path+`#f1"`)
	_, html = e.do(bob, "GET", path, nil, nil)
	contains(t, "提醒", html, "提醒我")
	notContains(t, "提醒", html, "取消提醒")
	_, html = e.do(bob, "GET", "/notifications?filter=unread", nil, nil)
	notContains(t, "提醒", html, "已到设定的提醒时间")
}
