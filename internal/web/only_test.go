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

// TestOnlyView 测帖子页的"只看楼主""只看 TA"。
func TestOnlyView(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	hx := map[string]string{"HX-Request": "true"}
	regUser(t, e, "admin1") // 第一个注册的是管理员
	regUser(t, e, "alice")
	bob := regUser(t, e, "bobby")
	a, b := mustUser(t, e, "alice"), mustUser(t, e, "bobby")
	guest := e.client(false)
	th, err := e.svc.CreateThread(ctx, b, boardBySlug(t, e, "chat").ID, "只看楼主", "一楼正文")
	if err != nil {
		t.Fatal(err)
	}
	tp := "/t/" + strconv.Itoa(th.ID)

	// 还没有回复时没什么可筛的。
	_, page := e.do(guest, "GET", tp, nil, nil)
	missing(t, "没有回复", page, "?by=")

	for _, u := range []struct {
		op   bool
		body string
	}{{false, "二楼的话"}, {true, "三楼楼主说"}, {false, "四楼的话"}} {
		who := a
		if u.op {
			who = b
		}
		if _, err := e.svc.Reply(ctx, who, th.ID, u.body, 0); err != nil {
			t.Fatal(err)
		}
	}
	_, page = e.do(guest, "GET", tp, nil, nil)
	contains(t, "整个帖子", page, `class="only-link" href="`+tp+`?by=1" rel="nofollow"`, `href="`+tp+`?by=2" rel="nofollow" class="act act-only">只看 TA</a>`, `href="`+tp+`?by=1" rel="nofollow" class="act act-only">只看楼主</a>`)
	missing(t, "整个帖子", page, "data-by=", "act-ctx", "?by=3")

	res, page := e.do(guest, "GET", tp+"?by=1", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "只看楼主", page, "楼主的发言", `id="f1"`, `id="f3"`, "三楼楼主说", `data-by="1"`, `href="`+tp+`#f3"`, `class="only-link on" href="`+tp+`"`, `rel="canonical" href="`, `data-live="/live?t=`)
	missing(t, "只看楼主", page, `id="f2"`, "四楼的话", "act-only", "application/ld+json")
	// 楼主写的别的楼层是同一回事；没有的楼层显示全部。
	_, page = e.do(guest, "GET", tp+"?by=3", nil, nil)
	contains(t, "by=3", page, `data-by="1"`)
	_, page = e.do(guest, "GET", tp+"?by=99", nil, nil)
	contains(t, "by=99", page, `id="f2"`, `id="f3"`)
	missing(t, "by=99", page, "data-by=")
	_, page = e.do(bob, "GET", tp+"?by=2", nil, nil)
	contains(t, "只看 alice", page, "alice 的发言", `id="f2"`, `id="f4"`, `<input type="hidden" name="page" value="0"`)
	missing(t, "只看 alice", page, `id="f1"`, `id="f3"`)

	// 回帖以后去完整的帖子里看。
	res, _ = e.do(bob, "POST", tp+"/reply", url.Values{"body": {"五楼楼主说"}, "page": {"0"}}, hx)
	if loc := res.Header.Get("HX-Redirect"); loc != tp+"#f5" {
		t.Fatalf("只看某人时回帖跳到 %q", loc)
	}

	// 实时：只取他的新楼层；断线以后问一声有没有他的。
	res, page = e.do(guest, "GET", tp+"/new?by=1&after=1", nil, hx)
	if !strings.Contains(page, `id="rc-top"`) || strings.Contains(page, `id="rc-list"`) {
		t.Fatal("只看某人时没有「全部回复」，只换另外两处回复数")
	}
	expect(t, res, http.StatusOK)
	contains(t, "就地加载", page, `id="f3"`, `id="f5"`, `href="`+tp+`#f5"`)
	missing(t, "就地加载", page, `id="f1"`, `id="f2"`, `id="f4"`)
	// 楼层深度尺标的是列出来的这几层，从第一层到刚加上的最后一层。
	_, page = e.do(guest, "GET", tp+"/new?by=1&page=1&after=3", nil, map[string]string{"HX-Request": "true", "Cookie": "skin=tide"})
	contains(t, "就地加载以后的尺子", page, `id="side-depth" hx-swap-oob="true"`, `title="这一页：1–5 楼"`)
	for q, want := range map[string]string{"by=1&after=3": "[5]", "by=2&after=1": "[2,4]", "by=2&after=4": "[]"} {
		if _, body := e.do(guest, "GET", tp+"/new?floors=1&"+q, nil, nil); strings.TrimSpace(body) != want {
			t.Errorf("%s 问到 %s，应该是 %s", q, body, want)
		}
	}

	// 分页带着 by；不在最后一页不订阅这个帖子的推送。
	for i := range forum.PostsPerPage {
		if _, err := e.svc.Reply(ctx, a, th.ID, "灌水 "+strconv.Itoa(i), 0); err != nil {
			t.Fatal(err)
		}
	}
	_, page = e.do(guest, "GET", tp+"?by=2", nil, nil)
	contains(t, "第一页", page, `href="`+tp+`?by=2&amp;page=2" rel="next"`)
	missing(t, "第一页", page, "data-live=")
	_, page = e.do(guest, "GET", tp+"?by=2&page=2", nil, nil)
	contains(t, "第二页", page, `href="`+tp+`?by=2" rel="prev"`, `id="f34"`, `id="f35"`, "data-live=")
	missing(t, "第二页", page, `id="f33"`)

	// 屏蔽的人不给"只看 TA"。
	if err := e.svc.SetBlock(ctx, b, a, true); err != nil {
		t.Fatal(err)
	}
	_, page = e.do(bob, "GET", tp, nil, nil)
	missing(t, "屏蔽了 alice", page, "?by=2")

	_, body := e.do(guest, "GET", "/robots.txt", nil, nil)
	contains(t, "robots.txt", body, "Disallow: /t/*?by=")
}

// TestOnlyViewAnonymous 匿名主题里只露代号，不露用户名。
func TestOnlyViewAnonymous(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	regUser(t, e, "admin1")
	regUser(t, e, "alice")
	regUser(t, e, "bobby")
	hole, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Color: "plum", Anonymous: true})
	if err != nil {
		t.Fatal(err)
	}
	th, err := e.svc.CreateThread(ctx, mustUser(t, e, "alice"), hole.ID, "说件事", "其实不会游泳")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Reply(ctx, mustUser(t, e, "bobby"), th.ID, "我也是", 0); err != nil {
		t.Fatal(err)
	}
	_, page := e.do(e.client(false), "GET", "/t/"+strconv.Itoa(th.ID)+"?by=2", nil, nil)
	contains(t, "匿名主题", page, anonName(th.ID, 1)+" 的发言", "我也是")
	missing(t, "匿名主题", page, "bobby", "alice", `id="f1"`)
}

// TestPreviewPage 测 POST /preview：登录的人能用，发不出去的返回 422 和原因，太快返回 429。
func TestPreviewPage(t *testing.T) {
	e := newEnv(t)
	c := regUser(t, e, "alice")
	res, _ := e.do(e.client(false), "POST", "/preview", url.Values{"body": {"x"}}, nil)
	if res.StatusCode != http.StatusSeeOther && res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("游客：%d", res.StatusCode)
	}
	res, page := e.do(c, "POST", "/preview", url.Values{"body": {"**好：**了"}}, nil)
	expect(t, res, http.StatusOK)
	contains(t, "预览", page, `<div class="post-body">`, "<strong>好：</strong>了")
	missing(t, "预览", page, "<html")
	res, page = e.do(c, "POST", "/preview", url.Values{"body": {" "}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if strings.Contains(page, "err.") || strings.Contains(page, "<") || page == "" {
		t.Fatalf("空的要说一句话：%q", page)
	}
	res, _ = e.do(c, "POST", "/preview", url.Values{"body": {"x"}, "post": {"999"}}, nil)
	expect(t, res, http.StatusNotFound)
	// 普通模式的编辑器要的：只有正文，不套 div；空的、骰子写错了不算错，太长的才算。
	res, page = e.do(c, "POST", "/preview", url.Values{"edit": {"1"}, "body": {"[红]{red}\n\n/roll 2d6"}}, nil)
	expect(t, res, http.StatusOK)
	contains(t, "给编辑器的", page, `<span class="fx-red">红</span>`, `data-dice="2d6"`)
	missing(t, "给编辑器的", page, "post-body")
	res, page = e.do(c, "POST", "/preview", url.Values{"edit": {"1"}, "body": {" "}}, nil)
	if expect(t, res, http.StatusOK); page != "" {
		t.Fatalf("空的就是空的：%q", page)
	}
	res, _ = e.do(c, "POST", "/preview", url.Values{"edit": {"1"}, "body": {strings.Repeat("长", 20001)}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	for range 30 {
		res, _ = e.do(c, "POST", "/preview", url.Values{"body": {"x"}}, nil)
	}
	expect(t, res, http.StatusTooManyRequests)

	_, page = e.do(c, "GET", "/new", nil, nil)
	contains(t, "发帖页", page, `class="ed-bar" data-editor="#body" hidden`, `data-ed="bold"`, `data-ed-preview`, `<dialog class="lightbox" id="lightbox"`,
		`data-ed-tab="visual"`, `data-ed="color" data-v="red"`, `/static/editor.js`)
	// 右边的速查只是说明，要点的都在上面。
	contains(t, "排版速查", page, `<dl class="md-cheat">`, `<code>[红色]{red}</code>`, `<span class="fx-red">红色</span>`)
}

func missing(t *testing.T, what, body string, bads ...string) {
	t.Helper()
	for _, b := range bads {
		if strings.Contains(body, b) {
			t.Errorf("%s里不该有 %q", what, b)
		}
	}
}
