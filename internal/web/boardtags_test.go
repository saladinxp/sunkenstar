package web_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

// TestBoardTagsPages 测版块标签的网页：后台改标签、发帖选、列表筛选、编辑、版务菜单，都不靠页面脚本。
func TestBoardTagsPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, bob := regUser(t, e, "阿猫"), regUser(t, e, "bob")
	guest := e.client(true)
	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b, b2 := boards[0], boards[1]
	home, board := "/b/"+b.Slug, "/admin/boards/"+strconv.Itoa(b.ID)

	// 没有标签的时候，哪儿都不出现
	_, page := e.do(bob, "GET", "/new", nil, nil)
	lacksText(t, "没有标签的发帖页", page, `name="tag"`)
	_, page = e.do(guest, "GET", home, nil, nil)
	lacksText(t, "没有标签的版块页", page, "tag-bar")

	res, _ := e.do(bob, "POST", board+"/tags", url.Values{"tag_new": {"电影"}}, nil)
	expect(t, res, http.StatusForbidden)
	res, page = e.do(admin, "POST", board+"/tags", url.Values{"tag_new": {"电影\r\n电影"}, "tag_must": {"1"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "重名", page, "有两个标签的名称相同", "电影\r\n电影</textarea>", `name="tag_must" value="1" checked`)
	res, _ = e.do(admin, "POST", board+"/tags", url.Values{"tag_new": {"电影<b>\r\n\r\n 剧集 \n动漫"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if to := res.Header.Get("Location"); to != board+"#tags" {
		t.Fatal(to)
	}
	_, page = e.do(admin, "GET", board, nil, nil)
	contains(t, "修改版块页", page, `value="电影&lt;b&gt;"`, `value="剧集"`, `value="30"`, "3/20")

	// 游客看的版块页马上更新；四种外观都有标签栏
	for _, skin := range []string{"muse", "tide", "nano", "clean"} {
		e.do(guest, "GET", "/skin/"+skin+"?next=/", nil, nil)
		_, page = e.do(guest, "GET", home+"?sort=new", nil, nil)
		contains(t, skin+"的版块页", page, `class="tag-bar`, home+"?sort=new&amp;tag=1", "电影&lt;b&gt;")
		_, page = e.do(guest, "GET", home+"?tag=2&sort=new", nil, nil)
		contains(t, skin+"没有主题的标签", page, "该标签下暂无主题", home+"?sort=active&amp;tag=2")
	}

	// 发帖
	_, page = e.do(bob, "GET", "/new?board="+b.Slug+"&tag=2", nil, nil)
	contains(t, "发帖页", page, `name="tag"`, fmt.Sprintf(`<option value="%d-2" selected>剧集`, b.ID))
	_, page = e.do(bob, "GET", home+"?tag=2", nil, nil)
	contains(t, "只看剧集时的发帖按钮", page, "/new?board="+b.Slug+"&amp;tag=2")
	post := func(board int, tag string) (*http.Response, string) {
		t.Helper()
		return e.do(bob, "POST", "/new", url.Values{"board": {strconv.Itoa(board)}, "tag": {tag}, "title": {"求一部老剧"}, "body": {"九十年代的"}}, nil)
	}
	res, _ = post(b.ID, forum.TagValue(b.ID, 2))
	expect(t, res, http.StatusSeeOther)
	path := res.Header.Get("Location")
	res, page = post(b2.ID, forum.TagValue(b.ID, 2)) // 没有脚本时选了别的版块的标签
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "选错版块的标签", page, "此版块没有该标签，请重新选择", "九十年代的")

	e.web.ForgetCaches()
	for _, skin := range []string{"muse", "tide", "nano", "clean"} {
		e.do(guest, "GET", "/skin/"+skin+"?next=/", nil, nil)
		_, page = e.do(guest, "GET", home+"?tag=2&sort=new", nil, nil)
		contains(t, skin+"剧集", page, "求一部老剧", `class="tag tag-b" href="`+home+`?tag=2">剧集</a>`)
		_, page = e.do(guest, "GET", home+"?tag=3&sort=new", nil, nil)
		lacksText(t, skin+"动漫", page, "求一部老剧")
		_, page = e.do(guest, "GET", path, nil, nil)
		contains(t, skin+"帖子页", page, home+`?tag=2">剧集</a>`)
		_, page = e.do(guest, "GET", "/?sort=new", nil, nil)
		contains(t, skin+"首页", page, home+`?tag=2">剧集</a>`)
	}
	_, page = e.do(guest, "GET", home+"?tag=2&sort=new", nil, nil)
	contains(t, "标题和规范地址", page, "<title>剧集 · "+b.Name, home+`?tag=2"`)

	// 乱写的、删掉的编号跳到不带标签的页
	for v, want := range map[string]string{"9": home + "?sort=new", "x": home + "?sort=new", "02": home + "?sort=new&tag=2", "-1": home + "?sort=new"} {
		res, _ = e.do(e.client(false), "GET", home+"?sort=new&tag="+v, nil, nil)
		expect(t, res, http.StatusSeeOther)
		if to := res.Header.Get("Location"); to != want {
			t.Errorf("tag=%s 跳到 %s，该是 %s", v, to, want)
		}
	}
	res, _ = e.do(guest, "GET", "/?tag=2", nil, nil)
	expect(t, res, http.StatusOK)

	// 作者编辑
	id := strings.SplitN(strings.TrimPrefix(path, "/t/"), "?", 2)[0]
	tid, _ := strconv.Atoi(strings.SplitN(id, "#", 2)[0])
	th, err := e.svc.Thread(ctx, tid)
	if err != nil {
		t.Fatal(path, err)
	}
	ps, err := e.svc.Posts(ctx, th, 1)
	if err != nil {
		t.Fatal(err)
	}
	edit := "/p/" + strconv.Itoa(ps[0].ID) + "/edit"
	_, page = e.do(bob, "GET", edit, nil, nil)
	contains(t, "编辑页", page, `<option value="2" selected>剧集</option>`, `<option value="0">不选标签</option>`)
	form := url.Values{"title": {"求一部老剧"}, "body": {"九十年代的"}, "tag": {"3"}}
	res, _ = e.do(bob, "POST", edit, form, nil)
	expect(t, res, http.StatusSeeOther)
	form.Set("tag", "9")
	res, page = e.do(bob, "POST", edit, form, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "编辑时选了没有的", page, "此版块没有该标签")

	// 版务菜单
	th, _ = e.svc.Thread(ctx, tid)
	if th.Tag != 3 {
		t.Fatal(th.Tag)
	}
	mod := "/t/" + strconv.Itoa(tid) + "/mod"
	_, page = e.do(admin, "GET", "/t/"+strconv.Itoa(tid), nil, nil)
	contains(t, "版务菜单", page, `name="action" value="tag"`, `<option value="3" selected>动漫</option>`)
	_, page = e.do(bob, "GET", "/t/"+strconv.Itoa(tid), nil, nil)
	lacksText(t, "普通人的帖子页", page, `value="tag"`)
	res, _ = e.do(bob, "POST", mod, url.Values{"action": {"tag"}, "tag": {"1"}}, nil)
	expect(t, res, http.StatusForbidden)
	res, page = e.do(admin, "POST", mod, url.Values{"action": {"tag"}, "tag": {"9"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "版主选了没有的", page, "此版块没有该标签")
	res, _ = e.do(admin, "POST", mod, url.Values{"action": {"tag"}, "tag": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", page, "换标签", "电影&lt;b&gt;")

	// 改顺序、改名、删掉、必须选
	res, _ = e.do(admin, "POST", board+"/tags", url.Values{
		"tag_id": {"1", "2", "3"}, "tag_pos": {"30", "", "5"}, "tag_name": {"影片", "", "动漫"}, "tag_new": {"综艺"}, "tag_must": {"1"},
	}, nil)
	expect(t, res, http.StatusSeeOther)
	nb, _ := e.svc.Board(ctx, b.ID)
	if got := fmt.Sprint(forum.TagsOf(nb)); got != "{5 true [{3 动漫} {1 影片} {4 综艺}]}" {
		t.Fatal(got)
	}
	res, page = post(b.ID, "")
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "必须选没选", page, "须选择一个标签", "data-must")
	res, _ = e.do(admin, "POST", board+"/tags", url.Values{"tag_id": {"1"}, "tag_pos": {"1", "2"}, "tag_name": {"a"}}, nil)
	expect(t, res, http.StatusBadRequest)
	res, _ = e.do(admin, "POST", "/admin/boards/999/tags", url.Values{}, nil)
	expect(t, res, http.StatusNotFound)
}

// TestBoardTagsPaging：翻页、换排序的链接带着标签。
func TestBoardTagsPaging(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	regUser(t, e, "阿猫")
	u, _ := e.svc.UserByName(ctx, "阿猫")
	boards, _ := e.svc.Boards(ctx)
	b := boards[0]
	if _, err := e.svc.SetBoardTags(ctx, b.ID, forum.TagsInput{List: []forum.BoardTag{{Name: "电影"}, {Name: "剧集"}}}); err != nil {
		t.Fatal(err)
	}
	for i := range forum.ThreadsPerPage + 1 {
		if _, err := e.svc.CreateThreadIn(ctx, u, forum.ThreadInput{BoardID: b.ID, Title: fmt.Sprint("第几篇 ", i), Body: "内容", Tag: 1}); err != nil {
			t.Fatal(err)
		}
	}
	guest := e.client(true)
	home := "/b/" + b.Slug
	for _, skin := range []string{"muse", "tide", "nano", "clean"} {
		e.do(guest, "GET", "/skin/"+skin+"?next=/", nil, nil)
		_, page := e.do(guest, "GET", home+"?sort=new&tag=1", nil, nil)
		contains(t, skin+"第一页", page, home+"?page=2&amp;sort=new&amp;tag=1")
		_, page = e.do(guest, "GET", home+"?page=2&sort=new&tag=1", nil, nil)
		contains(t, skin+"第二页", page, "第几篇 0", home+"?sort=new&amp;tag=1")
		_, page = e.do(guest, "GET", home+"?page=2&sort=new&tag=2", nil, nil)
		lacksText(t, skin+"剧集第二页", page, "第几篇 0")
	}
}

// TestAPITags 测接口里的标签。
func TestAPITags(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "阿猫")
	a := newToken(t, e, "阿猫", forum.ScopeBoards, forum.ScopePost, forum.ScopeModerate)
	b := a.call(201, "POST", "/boards", obj{"slug": "wants", "name": "求片", "tags": []string{"电影", "剧集"}, "tag_required": true})
	if fmt.Sprint(at(b, "tags")) != "[电影 剧集]" || at(b, "tag_required") != true {
		t.Fatal(b)
	}
	plain := a.call(201, "POST", "/boards", obj{"slug": "plain", "name": "闲聊"})
	if fmt.Sprint(at(plain, "tags")) != "[]" {
		t.Fatal(plain)
	}
	field := func(bad obj, name string) {
		t.Helper()
		if at(bad, "error", "fields", name) == nil {
			t.Fatal(name, bad)
		}
	}
	field(a.call(422, "POST", "/boards", obj{"slug": "x1", "name": "x", "tags": []string{"a", "A"}}), "tags")
	field(a.call(422, "POST", "/threads", obj{"board": "wants", "title": "求一部", "body": "内容"}), "tag")
	field(a.call(422, "POST", "/threads", obj{"board": "wants", "title": "求一部", "body": "内容", "tag": "综艺"}), "tag")
	th := a.call(201, "POST", "/threads", obj{"board": "wants", "title": "求一部", "body": "内容", "tag": "剧集"})
	if at(th, "thread", "tag") != "剧集" {
		t.Fatal(th)
	}
	id := strconv.Itoa(idOf(th, "thread", "id"))
	count := func(q string, want int) {
		t.Helper()
		l := a.call(200, "GET", "/threads?"+q, nil)
		if ths, _ := at(l, "threads").([]any); len(ths) != want {
			t.Fatalf("%s：%v", q, l)
		}
	}
	count("board=wants&tag="+url.QueryEscape("剧集"), 1)
	count("board=wants&tag="+url.QueryEscape("电影"), 0)
	field(a.call(422, "GET", "/threads?tag="+url.QueryEscape("剧集"), nil), "tag")

	if x := a.call(200, "PATCH", "/threads/"+id, obj{"tag": "电影"}); at(x, "tag") != "电影" {
		t.Fatal(x)
	}
	field(a.call(422, "PATCH", "/threads/"+id, obj{"tag": ""}), "tag") // 必须选的版块不能去掉
	// 只改别的，标签不动；整组换掉时同名的留着
	if x := a.call(200, "PATCH", "/boards/wants", obj{"name": "求片区"}); fmt.Sprint(at(x, "tags")) != "[电影 剧集]" {
		t.Fatal(x)
	}
	if x := a.call(200, "PATCH", "/boards/wants", obj{"tags": []string{"综艺", "电影"}, "tag_required": false}); fmt.Sprint(at(x, "tags")) != "[综艺 电影]" || at(x, "tag_required") != false {
		t.Fatal(x)
	}
	if x := a.call(200, "GET", "/threads/"+id, nil); at(x, "thread", "tag") != "电影" {
		t.Fatal(x)
	}
	if x := a.call(200, "PATCH", "/threads/"+id, obj{"tag": ""}); at(x, "tag") != nil {
		t.Fatal(x)
	}
	// 移到别的版块，同时说标签：按新版块的标签找
	a.call(200, "PATCH", "/boards/plain", obj{"tags": []string{"影视"}})
	if x := a.call(200, "PATCH", "/threads/"+id, obj{"board": "plain", "tag": "影视"}); at(x, "tag") != "影视" || at(x, "board") != "plain" {
		t.Fatal(x)
	}
}
