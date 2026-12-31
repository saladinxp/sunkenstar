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

// TestSearchPage 测搜索页：游客能用，关键词高亮，版块和"只搜标题"，分页链接，限流，robots.txt。
func TestSearchPage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	guest := e.client(true)

	au, _ := e.svc.UserByName(ctx, "alice")
	boards, _ := e.svc.Boards(ctx)
	if len(boards) < 2 {
		t.Fatal("测试需要至少两个版块")
	}
	b0, b1 := boards[0], boards[1]
	th, err := e.svc.CreateThread(ctx, au, b0.ID, "楼下快递站<关门>了", "早上去取件，门口贴着通知。")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Reply(ctx, au, th.ID, "新的**快递站**在东门，营业到晚上九点。", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateThread(ctx, au, b1.ID, "周末去哪儿", "听说东门新开了一家面馆。"); err != nil {
		t.Fatal(err)
	}

	// 空搜索：只有搜索框和提示，输入框自动获得焦点。
	res, page := e.do(guest, "GET", "/search", nil, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(page, `role="search"`) || !strings.Contains(page, "多个关键词用空格分隔") || !strings.Contains(page, " autofocus") {
		t.Fatalf("空搜索页不对：%d", res.StatusCode)
	}
	// 页头有放大镜。
	if !strings.Contains(page, `<a class="icon-btn nav-search" href="/search"`) {
		t.Fatal("页头应该有搜索入口")
	}

	// 游客搜"快递站"：标题命中的 1 楼和内容命中的 2 楼都在，新的在前，关键词包在 <mark> 里，标题里的 < 被转义。
	_, page = e.do(guest, "GET", "/search?q="+url.QueryEscape("快递站"), nil, nil)
	f1 := `href="/t/` + strconv.Itoa(th.ID) + `#f1"`
	f2 := `href="/t/` + strconv.Itoa(th.ID) + `#f2"`
	for _, s := range []string{
		`<title>快递站 · 搜索`,
		`value="快递站"`,
		`楼下<mark>快递站</mark>&lt;关门&gt;了`,
		`新的<mark>快递站</mark>在东门`,
		f1,
		f2,
		`class="search-meta"`,
	} {
		if !strings.Contains(page, s) {
			t.Fatalf("搜索结果应该有 %q", s)
		}
	}
	if i, j := strings.Index(page, "新的<mark>"), strings.Index(page, "早上去取件"); i < 0 || j < 0 || i > j {
		t.Fatal("新的楼层应该排在前面")
	}
	// 同一个帖子的两层合成一张卡片。
	if strings.Count(page, `class="search-group card"`) != 1 || strings.Count(page, `class="search-item"`) != 2 {
		t.Fatal("同一个帖子命中的楼层应该在一张卡片里")
	}
	if strings.Contains(page, " autofocus") {
		t.Fatal("有搜索词时不该自动聚焦")
	}

	// 多个关键词都要出现：东门 + 面馆 只有第二个主题。
	_, page = e.do(guest, "GET", "/search?q="+url.QueryEscape("东门 面馆"), nil, nil)
	if !strings.Contains(page, "<mark>面馆</mark>") || strings.Contains(page, "营业到晚上九点") {
		t.Fatal("多个关键词应该都要出现")
	}
	// 只搜标题：东门只出现在内容里，搜不到。
	_, page = e.do(guest, "GET", "/search?in=title&q="+url.QueryEscape("东门"), nil, nil)
	if !strings.Contains(page, "未找到包含“东门”的帖子。") || !strings.Contains(page, `value="title" checked`) {
		t.Fatal("只搜标题时内容里的词不算")
	}
	// 限定版块：快递站在第一个版块，换到第二个就没有了；下拉框记住选了哪个。
	_, page = e.do(guest, "GET", "/search?board="+strconv.Itoa(b1.ID)+"&q="+url.QueryEscape("快递站"), nil, nil)
	if !strings.Contains(page, "未找到") || !strings.Contains(page, `value="`+strconv.Itoa(b1.ID)+`" selected`) {
		t.Fatal("限定版块不对")
	}

	// 时间范围：下拉框记住选了哪个，没搜到时能去掉再搜；乱填的当作不限。
	other := map[string]string{"X-Forwarded-For": "203.0.113.78"} // 换个 IP，不占上面的搜索次数
	_, page = e.do(guest, "GET", "/search?in=title&when=week&q="+url.QueryEscape("快递站"), nil, other)
	if !strings.Contains(page, f1) || !strings.Contains(page, `<option value="week" selected>一周内</option>`) {
		t.Fatal("一周内应该搜得到")
	}
	_, page = e.do(guest, "GET", "/search?in=title&when=old&q="+url.QueryEscape("快递站"), nil, other)
	if !strings.Contains(page, "此时间段内未找到包含“快递站”的帖子。") || !strings.Contains(page, `href="/search?in=title&amp;q=`+url.QueryEscape("快递站")+`">不限时间重新搜索`) {
		t.Fatal("一年以前没有，应该能去掉时间再搜")
	}
	_, page = e.do(guest, "GET", "/search?when=nonsense&q="+url.QueryEscape("快递站"), nil, other)
	if !strings.Contains(page, f1) || strings.Contains(page, `" selected>`) {
		t.Fatal("不认识的时间范围当作不限")
	}

	// 分页：多造一些楼层，第一页 20 条，有"下一页"，链接带着条件。
	for i := range forum.SearchPerPage {
		if _, err := e.svc.Reply(ctx, au, th.ID, "第 "+strconv.Itoa(i)+" 个快递", 0); err != nil {
			t.Fatal(err)
		}
	}
	_, page = e.do(guest, "GET", "/search?board="+strconv.Itoa(b0.ID)+"&q="+url.QueryEscape("快递"), nil, nil)
	next := `href="/search?board=` + strconv.Itoa(b0.ID) + `&amp;page=2&amp;q=` + url.QueryEscape("快递") + `" rel="next"`
	if strings.Count(page, `class="search-item"`) != forum.SearchPerPage || !strings.Contains(page, next) {
		t.Fatal("第一页应该是 20 条，带下一页链接")
	}
	if _, page = e.do(guest, "GET", "/search?when=month&q="+url.QueryEscape("快递"), nil, other); !strings.Contains(page, `&amp;when=month" rel="next"`) {
		t.Fatal("下一页应该带着时间范围")
	}
	_, page = e.do(guest, "GET", "/search?board="+strconv.Itoa(b0.ID)+"&q="+url.QueryEscape("快递"), nil, other)
	// 都在一个帖子里：直接显示 3 层，其余收进"还有几处"。
	if strings.Count(page, `class="search-group card"`) != 1 || !strings.Contains(page, "此帖子中还有 17 处") {
		t.Fatal("一个帖子命中太多时应该收起来")
	}
	_, page = e.do(guest, "GET", "/search?board="+strconv.Itoa(b0.ID)+"&page=2&q="+url.QueryEscape("快递"), nil, nil)
	if strings.Count(page, `class="search-item"`) != 2 || !strings.Contains(page, `rel="prev"`) || strings.Contains(page, `rel="next"`) {
		t.Fatal("第二页应该是剩下的 2 条（1 楼、2 楼加 20 楼，一共 22 条）")
	}
	// 翻过头：没有结果，还能回到上一页。
	_, page = e.do(guest, "GET", "/search?page=9&q="+url.QueryEscape("快递"), nil, nil)
	if !strings.Contains(page, "未找到") || !strings.Contains(page, `rel="prev"`) {
		t.Fatal("翻过头应该能回上一页")
	}

	// 删掉的主题搜不到。
	if _, err := e.svc.DeleteThread(ctx, au, th.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, page = e.do(guest, "GET", "/search?q="+url.QueryEscape("快递站"), nil, nil)
	if !strings.Contains(page, "未找到") {
		t.Fatal("删掉的主题不该出现在结果里")
	}

	// 限流：同一个 IP 连着搜，突发用完以后是 429；空搜索不算。
	ip := map[string]string{"X-Forwarded-For": "203.0.113.77"}
	var last *http.Response
	for range 11 {
		last, page = e.do(guest, "GET", "/search?q=x", nil, ip)
	}
	if last.StatusCode != http.StatusTooManyRequests || !strings.Contains(page, `class="form-error"`) {
		t.Fatalf("搜太快应该被限流：%d", last.StatusCode)
	}
	if res, _ := e.do(guest, "GET", "/search", nil, ip); res.StatusCode != http.StatusOK {
		t.Fatal("空搜索不该被限流")
	}

	// robots.txt 不让爬搜索页。
	if _, body := e.do(guest, "GET", "/robots.txt", nil, nil); !strings.Contains(body, "Disallow: /search\n") {
		t.Fatal("robots.txt 应该禁止 /search")
	}
}

func TestSearchUsersPage(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "站长")
	regUser(t, e, "小猫钓鱼")
	guest := e.client(false)
	for _, x := range []struct{ what, path, want, not string }{
		{"空着", "/search?type=user", "按用户名查找用户", `class="card people"`},
		{"找到了", "/search?type=user&q=" + url.QueryEscape("猫"), "小<mark>猫</mark>钓鱼", "站长"},
		{"没有", "/search?type=user&q=" + url.QueryEscape("狗"), "未找到名字中包含“", `class="card people"`},
		{"换成搜帖子还带着词", "/search?type=user&q=" + url.QueryEscape("猫"), `href="/search?q=%E7%8C%AB"`, ""},
		{"搜帖子时顺带列出来", "/search?q=" + url.QueryEscape("猫"), `class="sp-who" href="/u/%E5%B0%8F%E7%8C%AB%E9%92%93%E9%B1%BC"`, "更多用户"},
		{"名字对不上的不列", "/search?q=" + url.QueryEscape("狗"), "未找到包含“", "sp-who"},
	} {
		res, body := e.do(guest, "GET", x.path, nil, nil)
		expect(t, res, http.StatusOK)
		if !strings.Contains(body, x.want) || x.not != "" && strings.Contains(body, x.not) {
			t.Errorf("%s：要有 %q，不能有 %q", x.what, x.want, x.not)
		}
	}
}

// 搜索页的四格条件：按作者、标签；填了的变色，有一句说明和"清掉条件"；没有这个人时直说。
func TestSearchByPage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, alice := e.signup(t, "boss"), e.signup(t, "alice")
	boards, _ := e.svc.Boards(ctx)
	b := boards[0]
	res, _ := e.do(admin, "POST", "/admin/boards/"+strconv.Itoa(b.ID)+"/tags", url.Values{"tag_new": {"电影\n剧集"}}, nil)
	expect(t, res, 200)
	b, _ = e.svc.DB().Board.Get(ctx, b.ID)
	tag := forum.TagValue(b.ID, forum.TagsOf(b).List[1].ID)
	e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(b.ID)}, "tag": {tag}, "title": {"追剧的快递"}, "body": {"好看"}}, nil)
	e.do(admin, "POST", "/new", url.Values{"board": {strconv.Itoa(b.ID)}, "title": {"站长的快递"}, "body": {"通知"}}, nil)
	get := func(q url.Values) string {
		t.Helper()
		res, html := e.do(e.client(true), "GET", "/search?"+q.Encode(), nil, nil)
		expect(t, res, 200)
		return html
	}
	html := get(url.Values{"author": {"@Alice"}})
	contains(t, "只填作者", html, "alice 发布的内容 · 搜索", "追剧的快递", "<b>alice</b> 发布的内容，找到 <b>1</b> 处", `href="/search">清除条件`, `value="alice"`)
	if strings.Contains(html, "站长的快递") || strings.Contains(html, " autofocus") {
		t.Error("混进了别人的，或者抢了焦点")
	}
	html = get(url.Values{"q": {"快递"}, "tag": {tag}})
	contains(t, "只选标签", html, "追剧的<mark>快递</mark>", "在 <b>"+b.Name+" · 剧集</b> 中", `value="`+tag+`" selected`, `href="/search?q=`)
	if strings.Contains(html, "站长的") {
		t.Error("没有这个标签的也出来了")
	}
	html = get(url.Values{"q": {"快递"}, "tag": {tag}, "board": {strconv.Itoa(boards[1].ID)}})
	contains(t, "标签是别的版块的", html, "未找到包含“快递”的帖子")
	if strings.Contains(html, `value="`+tag+`" selected`) {
		t.Error("别的版块的标签还选着")
	}
	contains(t, "没有这个人", get(url.Values{"author": {"nobody"}, "q": {"快递"}}), "未找到名为“nobody”的用户")
	contains(t, "没找到", get(url.Values{"author": {"alice"}, "q": {"没有的词"}}), "此范围内未找到包含“没有的词”的帖子")
	contains(t, "什么都不填", get(url.Values{}), "也可以只填写作者", " autofocus")
}
