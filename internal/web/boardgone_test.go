package web_test

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/forum"
)

// 删版块：空的直接删，有帖子的先看确认页，老网址转过去。
func TestDeleteBoardPages(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	admin, bob, guest := e.signup(t, "alice"), e.signup(t, "bob"), e.client(false)
	mk := func(in forum.BoardInput) string {
		t.Helper()
		in.Color = "blue"
		b, err := e.svc.CreateBoardIn(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		return strconv.Itoa(b.ID)
	}
	melon := mk(forum.BoardInput{Slug: "seeds", Name: "吃瓜子", Position: 1, Tags: &forum.TagsInput{List: []forum.BoardTag{{Name: "五香"}}}})
	sea := mk(forum.BoardInput{Slug: "sea", Name: "海边", Position: 2})
	room := mk(forum.BoardInput{Slug: "room", Name: "办公室", View: board.ViewAccessStaff})
	empty := mk(forum.BoardInput{Slug: "empty", Name: "空空的"})
	res, _ := e.do(bob, "POST", "/new", url.Values{"board": {melon}, "title": {"瓜子好吃吗"}, "body": {"正文"}}, nil)
	expect(t, res, 200)
	thread := res.Request.URL.Path
	res, _ = e.do(admin, "POST", "/admin/boards/"+melon+"/mods", url.Values{"op": {"add"}, "username": {"bob"}}, nil)
	expect(t, res, 200)

	_, html := e.do(admin, "GET", "/admin/boards", nil, nil)
	contains(t, "列表", html, `href="/admin/boards/`+melon+`/delete"`, `action="/admin/boards/`+empty+`/delete"`, "删除「空空的」？", "仅版主可见", "/b/seeds")
	notContains(t, "有帖子的", html, `action="/admin/boards/`+melon+`/delete"`)

	path := "/admin/boards/" + melon + "/delete"
	res, _ = e.do(bob, "GET", path, nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(bob, "POST", path, url.Values{"to": {sea}, "seen": {sea}}, nil)
	expect(t, res, http.StatusForbidden)
	_, html = e.do(admin, "GET", path+"?to="+sea, nil, nil)
	contains(t, "确认页", html, "版块内有 1 个主题、0 条回复", "移动 1 个主题", "0 变为 1 个主题", "/b/seeds 会自动跳转到 /b/sea", "版主bob将无法管理这些帖子", `name="seen" value="`+sea+`"`)
	notContains(t, "一样公开的", html, "这些帖子的可见范围将扩大", "部分用户将无法查看这些帖子")
	_, html = e.do(admin, "GET", path+"?to="+room, nil, nil)
	contains(t, "挪去只有版主看得到的", html, "部分用户将无法查看这些帖子", "原为所有人可见，移动后仅版主可见")
	_, html = e.do(admin, "GET", "/admin/boards/"+empty+"/delete", nil, nil)
	contains(t, "空的", html, "版块内没有帖子，可直接删除")
	notContains(t, "空的", html, `name="to"`)
	res, _ = e.do(admin, "GET", "/admin/boards/9999/delete", nil, nil)
	expect(t, res, http.StatusNotFound)

	// 没有脚本时换了一个版块：先看一遍新的说明，还没删
	res, html = e.do(admin, "POST", path, url.Values{"to": {room}, "seen": {sea}}, nil)
	expect(t, res, 200)
	contains(t, "换了一个", html, "部分用户将无法查看这些帖子", `name="seen" value="`+room+`"`)
	res, html = e.do(admin, "POST", path, url.Values{}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没挑", html, "版块内有帖子")

	res, html = e.do(admin, "POST", path, url.Values{"to": {sea}, "seen": {sea}}, nil)
	expect(t, res, 200)
	contains(t, "删掉以后", html, "1 个主题已移到", `href="/b/sea">海边`)
	res, html = e.do(admin, "GET", thread, nil, nil)
	expect(t, res, 200)
	contains(t, "帖子还在", html, "瓜子好吃吗", "/b/sea")
	for from, to := range map[string]string{"/b/seeds": "/b/sea", "/b/seeds?sort=new&tag=1": "/b/sea?sort=new", "/b/seeds/feed.xml": "/b/sea/feed.xml"} {
		res, _ = e.do(guest, "GET", from, nil, nil)
		if res.StatusCode != http.StatusMovedPermanently || res.Header.Get("Location") != to || !strings.Contains(res.Header.Get("Cache-Control"), "max-age=3600") {
			t.Errorf("%s 转到 %d %q %q", from, res.StatusCode, res.Header.Get("Location"), res.Header.Get("Cache-Control"))
		}
	}
	// 机器人里还写着老的 slug：发到挪去的那个版块
	api := newToken(t, e, "alice", forum.ScopePost)
	if x := api.call(201, "POST", "/threads", obj{"board": "SEEDS", "title": "机器人发的", "body": "正文"}); at(x, "thread", "board") != "sea" {
		t.Error(x)
	}
	api.call(422, "POST", "/threads", obj{"board": "nothing", "title": "机器人发的", "body": "正文"})

	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "日志", html, "删除版块", "吃瓜子", "1 个主题已移到「海边」")

	res, html = e.do(admin, "POST", "/admin/boards/"+empty+"/delete", nil, nil)
	expect(t, res, 200)
	contains(t, "删空的", html, "版块已删除。")
	res, _ = e.do(guest, "GET", "/b/empty", nil, nil)
	expect(t, res, http.StatusNotFound)

	// 挪去的版块改成只有版主能看：别人访问老网址只看到 404，不说有这个版块
	bid, _ := strconv.Atoi(sea)
	if _, err := e.svc.UpdateBoard(ctx, bid, forum.BoardInput{Name: "海边", Color: "blue", View: board.ViewAccessStaff}); err != nil {
		t.Fatal(err)
	}
	res, _ = e.do(guest, "GET", "/b/seeds", nil, nil)
	expect(t, res, http.StatusNotFound)
	res, _ = e.do(admin, "GET", "/b/seeds", nil, nil)
	if res.Request.URL.Path != "/b/sea" {
		t.Errorf("站长转到 %s", res.Request.URL.Path)
	}

	// 只剩一个版块：不给删
	bs, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	me, err := e.svc.UserByName(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bs {
		if b.ID != bid {
			if _, err := e.svc.DeleteBoard(ctx, me, b.ID, bid); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, html = e.do(admin, "GET", "/admin/boards", nil, nil)
	notContains(t, "最后一个", html, "/admin/boards/"+sea+"/delete")
	_, html = e.do(admin, "GET", "/admin/boards/"+sea+"/delete", nil, nil)
	contains(t, "最后一个", html, "这是最后一个版块")
	notContains(t, "最后一个", html, `method="post" action="/admin/boards/`+sea+`/delete"`)
}
