package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// TestNotificationsFlow 测网页上的通知：@ 变成链接、铃铛数字、通知页、打开帖子算已读、全部标为已读。
func TestNotificationsFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-3"}}, nil)
	guest := e.client(false)

	bell := func(c *http.Client, n string) {
		t.Helper()
		res, html := e.do(c, "GET", "/notifications/bell", nil, nil)
		expect(t, res, http.StatusOK)
		if n == "" {
			if strings.Contains(html, "bell-count") {
				t.Fatalf("不该有未读数：%s", html)
			}
			return
		}
		if !strings.Contains(html, `<span class="bell-count" aria-hidden="true">`+n+`</span>`) {
			t.Fatalf("铃铛上应该是 %s：%s", n, html)
		}
	}

	// 刚注册就拿到"元老"勋章：铃铛上算 1，打开通知页看过以后就没了。
	for _, c := range []*http.Client{alice, bob} {
		bell(c, "1")
		_, html := e.do(c, "GET", "/notifications", nil, nil)
		if !strings.Contains(html, "新勋章") || !strings.Contains(html, "元老") || !strings.Contains(html, `class="nb-item nb-new"`) {
			t.Fatal("通知页顶上应该列出新勋章")
		}
		bell(c, "")
	}

	// 没登录：铃铛片段返回 204，通知页跳去登录。
	res, _ := e.do(guest, "GET", "/notifications/bell", nil, nil)
	expect(t, res, http.StatusNoContent)
	res, _ = e.do(guest, "GET", "/notifications", nil, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); !strings.HasPrefix(loc, "/login") {
		t.Fatalf("没登录看通知应该去登录页，去了 %q", loc)
	}

	// alice 发帖 @bob：正文里是链接，bob 的铃铛和标题上有 1。
	boards, _ := e.svc.Boards(ctx)
	res, html := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"叫人来看"}, "body": {"@bob 快来看"}}, nil)
	threadPath := res.Request.URL.Path
	if !strings.Contains(html, `<a class="mention" href="/u/bob">@bob</a> 快来看`) {
		t.Fatal("@bob 应该变成个人主页链接")
	}
	// alice 发了第一个主题，拿到"开荒"：铃铛上的 1 是新勋章。
	if !strings.Contains(html, `id="bell"`) || !strings.Contains(html, `<span class="bell-count" aria-hidden="true">1</span>`) {
		t.Fatal("alice 的铃铛上应该是新勋章的 1")
	}
	_, html = e.do(alice, "GET", "/notifications", nil, nil)
	if !strings.Contains(html, "开荒") || strings.Contains(html, "全部标为已读") {
		t.Fatal("alice 的通知页只有新勋章，没有未读通知")
	}
	bell(alice, "")
	bell(bob, "1")
	_, html = e.do(bob, "GET", "/", nil, nil)
	if !strings.Contains(html, "<title>(1) ") || !strings.Contains(html, `hx-get="/notifications/bell"`) {
		t.Fatal("bob 的页面标题和铃铛应该带着未读数")
	}

	res, html = e.do(bob, "GET", "/notifications", nil, nil)
	expect(t, res, http.StatusOK)
	for _, s := range []string{`class="card notif notif-new"`, "<b>alice</b>", "在帖子里提到了你", "叫人来看", `href="` + threadPath + `#f1"`, "@bob 快来看", "全部标为已读"} {
		if !strings.Contains(html, s) {
			t.Fatalf("通知页应该有 %q", s)
		}
	}

	// bob 打开帖子：看到的楼层算读过，这一页的铃铛就没有数字了。
	_, html = e.do(bob, "GET", threadPath, nil, nil)
	if strings.Contains(html, "bell-count") || strings.Contains(html, "<title>(") {
		t.Fatal("打开帖子后通知应该算已读")
	}
	bell(bob, "")
	_, html = e.do(bob, "GET", "/notifications", nil, nil)
	if strings.Contains(html, "notif-new") || strings.Contains(html, "全部标为已读") {
		t.Fatal("读过的通知不该再高亮，也不需要“全部标为已读”")
	}

	// bob 回复主题，alice 收到"回复了你的主题"；全部标为已读之后数字消失。
	e.do(bob, "POST", threadPath+"/reply", url.Values{"body": {"来了"}}, nil)
	e.do(bob, "POST", threadPath+"/reply", url.Values{"body": {"@alice 再顶一下"}, "reply_to": {"1"}}, nil)
	bell(alice, "2")
	_, html = e.do(alice, "GET", "/notifications", nil, nil)
	if !strings.Contains(html, "回复了你的主题") || !strings.Contains(html, "回复了你的楼层") {
		t.Fatal("alice 应该收到回复主题和回复楼层两条通知")
	}
	// 未读筛选：只列未读的，翻页保留筛选；标签上是未读数。
	_, html = e.do(alice, "GET", "/notifications?filter=unread", nil, nil)
	if !strings.Contains(html, `<a href="/notifications?filter=unread" class="on" aria-current="page">`) || !strings.Contains(html, `<span class="num">2</span>`) || strings.Count(html, `class="card notif notif-new"`) != 2 {
		t.Fatal("未读筛选应高亮、带着未读数、列出两条未读")
	}
	res, html = e.do(alice, "POST", "/notifications/read-all", url.Values{}, nil)
	expect(t, res, http.StatusOK)
	if res.Request.URL.Path != "/notifications" || strings.Contains(html, "notif-new") || strings.Contains(html, "bell-count") {
		t.Fatal("全部标为已读后应该回到通知页、没有未读")
	}

	_, html = e.do(alice, "GET", "/notifications?filter=unread", nil, nil)
	if !strings.Contains(html, "没有未读的通知了。") || strings.Contains(html, `class="notif-list`) {
		t.Fatal("全部读过以后未读筛选应是空状态")
	}
	_, html = e.do(alice, "GET", "/notifications", nil, nil)
	if !strings.Contains(html, `<a href="/notifications" class="on" aria-current="page">全部</a>`) || strings.Count(html, `class="card notif"`) != 2 {
		t.Fatal("全部标签里读过的通知还在")
	}

	// 英文界面的文案。
	_, html = e.do(alice, "GET", "/notifications", nil, map[string]string{"Accept-Language": "en"})
	if !strings.Contains(html, "replied to your thread") {
		t.Fatal("英文界面应该显示英文文案")
	}
}
