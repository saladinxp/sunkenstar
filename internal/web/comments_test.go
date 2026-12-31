package web_test

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/web/views"
)

// TestCommentsFlow 测网页上的楼中楼：评论框、普通提交和 HTMX 提交、出错、展开和翻页、通知链接、删除。
func TestCommentsFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	hx := map[string]string{"HX-Request": "true"}
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-3"}}, nil)
	bobNoFollow := e.client(false)
	e.do(bobNoFollow, "POST", "/login", url.Values{"login": {"bob"}, "password": {"password-3"}}, nil)
	guest := e.client(true)

	au, _ := e.svc.UserByName(ctx, "alice")
	bu, _ := e.svc.UserByName(ctx, "bob")
	boards, _ := e.svc.Boards(ctx)
	th, err := e.svc.CreateThread(ctx, au, boards[0].ID, "楼中楼", "一楼")
	if err != nil {
		t.Fatal(err)
	}
	f2, err := e.svc.Reply(ctx, bu, th.ID, "二楼", 0)
	if err != nil {
		t.Fatal(err)
	}
	tp := "/t/" + strconv.Itoa(th.ID)
	pid := strconv.Itoa(f2.ID)

	// 能回复的人看到"评论"和收着的评论框；游客都看不到。
	_, page := e.do(alice, "GET", tp, nil, nil)
	for _, s := range []string{`class="act act-cm" data-cm-open="` + pid + `"`, `id="cf` + pid + `"`, `id="cm` + pid + `"`} {
		if !strings.Contains(page, s) {
			t.Fatalf("帖子页应该有 %q", s)
		}
	}
	closed := `hx-target="#cm` + pid + `" hx-swap="outerHTML" hx-sync="this:drop" data-placeholder="写评论……" data-tpl="回复 {name}：" hidden>`
	if !strings.Contains(page, closed) {
		t.Fatal("评论框默认收着")
	}
	_, page = e.do(guest, "GET", tp, nil, nil)
	if strings.Contains(page, "act-cm") || strings.Contains(page, `id="cf`) {
		t.Fatal("游客不该看到评论框")
	}
	// 没开 JS：?sub= 打开评论框。
	_, page = e.do(alice, "GET", tp+"?sub="+pid, nil, nil)
	if strings.Contains(page, closed) || !strings.Contains(page, `hx-target="#cm`+pid+`" hx-swap="outerHTML" hx-sync="this:drop" data-placeholder="写评论……" data-tpl="回复 {name}：">`) {
		t.Fatal("?sub= 应该打开评论框")
	}

	// alice 普通提交：跳到那条评论；bob 是楼层作者又被 @ 了，收到"在评论里提到了你"，链接到那条评论。
	res, page := e.do(alice, "POST", "/p/"+pid+"/comments", url.Values{"body": {"说得 **好** @bob"}}, nil)
	expect(t, res, http.StatusOK)
	cs, _, _, _ := e.svc.Comments(ctx, f2.ID, 1)
	if len(cs) != 1 {
		t.Fatalf("应该有 1 条评论，有 %d 条", len(cs))
	}
	c1 := cs[0]
	cid := strconv.Itoa(c1.ID)
	if res.Request.URL.RawQuery != "page=1&c="+cid || !strings.Contains(page, `id="c`+cid+`"`) || !strings.Contains(page, "<strong>好</strong>") {
		t.Fatalf("发表以后应该跳到那条评论：%s", res.Request.URL)
	}
	_, page = e.do(bob, "GET", "/notifications", nil, nil)
	if !strings.Contains(page, "在评论里提到了你") || !strings.Contains(page, `href="`+html.EscapeString(views.CommentURL(th.ID, 2, c1.ID))+`"`) || !strings.Contains(page, "说得 好 @bob") {
		t.Fatal("bob 应该收到通知，链接到那条评论，摘要是评论内容，不带 Markdown 记号")
	}

	// bob 用 HTMX 回复 alice 的评论：返回整块楼中楼，新评论带 cm-new；alice 收到"回复了你的评论"。
	res, page = e.do(bob, "POST", "/p/"+pid+"/comments", url.Values{"body": {"谢谢"}, "reply_to": {cid}}, hx)
	expect(t, res, http.StatusOK)
	if !strings.HasPrefix(page, `<div class="cm" id="cm`+pid+`">`) || !strings.Contains(page, `class="cm-item cm-new"`) ||
		!strings.Contains(page, `<span class="cm-to">回复</span><a class="cm-author" href="/u/alice">alice</a>`) {
		t.Fatalf("HTMX 应该返回整块楼中楼：%s", page)
	}
	_, page = e.do(alice, "GET", "/notifications", nil, nil)
	if !strings.Contains(page, "回复了你的评论") {
		t.Fatal("alice 应该收到回复通知")
	}

	// 出错：HTMX 只回错误文字；普通提交重新显示整页，评论框打开、内容和回复对象保留。
	res, page = e.do(bob, "POST", "/p/"+pid+"/comments", url.Values{"body": {"  "}}, hx)
	if res.Header.Get("HX-Retarget") != "#cerr"+pid || page != "内容不能为空。" {
		t.Fatalf("HTMX 出错应该把错误放进评论框下面：%q %q", res.Header.Get("HX-Retarget"), page)
	}
	res, page = e.do(bob, "POST", "/p/"+pid+"/comments", url.Values{"body": {strings.Repeat("长", 501)}, "reply_to": {cid}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	for _, s := range []string{"评论过长（最多 500 字）", `value="` + cid + `" class="cm-reply-to"`, `placeholder="回复 alice："`, `value="` + strings.Repeat("长", 501) + `"`} {
		if !strings.Contains(page, s) {
			t.Fatalf("出错重新显示时应该有 %q", s)
		}
	}

	// 多了以后先显示 3 条和"还有 N 条"，HTMX 翻页；没开 JS 时跳到帖子页展开。
	for i := 0; i < 23; i++ {
		if _, err := e.svc.AddComment(ctx, au, f2.ID, "第 "+strconv.Itoa(i+3)+" 条", 0); err != nil {
			t.Fatal(err)
		}
	}
	_, page = e.do(guest, "GET", tp, nil, nil)
	if strings.Count(page, `class="cm-item"`) != 3 || !strings.Contains(page, "还有 22 条评论") {
		t.Fatal("应该先显示 3 条和“还有 22 条评论”")
	}
	_, page = e.do(guest, "GET", "/p/"+pid+"/comments?page=2", nil, hx)
	if strings.Count(page, `class="cm-item"`) != 5 || !strings.Contains(page, "第 2 / 2 页") || !strings.Contains(page, ">收起</a>") {
		t.Fatalf("第 2 页应该有 5 条和翻页：%s", page)
	}
	res, _ = e.do(bobNoFollow, "GET", "/p/"+pid+"/comments?page=2", nil, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != tp+"?page=1&open="+pid+"&cpage=2#cm"+pid {
		t.Fatalf("没开 JS 应该跳到帖子页展开：%q", loc)
	}
	// 通知里的 ?c= 展开到那条评论所在的页。
	all, _, _, _ := e.svc.Comments(ctx, f2.ID, 2)
	last := all[len(all)-1]
	_, page = e.do(guest, "GET", views.CommentURL(th.ID, 2, last.ID), nil, nil)
	if !strings.Contains(page, `id="c`+strconv.Itoa(last.ID)+`"`) || !strings.Contains(page, "第 2 / 2 页") {
		t.Fatal("?c= 应该展开到那条评论所在的页")
	}

	// 删除：别人不能删；自己能删，HTMX 返回删掉以后的整块；版主删别人的写管理日志。
	res, _ = e.do(bob, "POST", "/c/"+cid+"/delete", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)
	_, page = e.do(bob, "GET", tp, nil, nil)
	if strings.Contains(page, `action="/c/`+cid+`/delete"`) {
		t.Fatal("bob 不该看到删别人评论的按钮")
	}
	res, page = e.do(alice, "POST", "/c/"+cid+"/delete", url.Values{"page": {"0"}}, hx)
	expect(t, res, http.StatusOK)
	if strings.Contains(page, `id="c`+cid+`"`) || !strings.Contains(page, "还有 21 条评论") {
		t.Fatalf("删掉以后不该再显示：%s", page)
	}
	res, _ = e.do(admin, "POST", "/c/"+strconv.Itoa(last.ID)+"/delete", url.Values{"page": {"2"}}, nil)
	expect(t, res, http.StatusOK)
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	if !strings.Contains(page, "删除评论") || !strings.Contains(page, "@alice: 第 25 条") {
		t.Fatal("版主删评论应该写管理日志")
	}
}
