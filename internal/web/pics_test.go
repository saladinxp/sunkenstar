package web_test

import (
	"context"
	"fmt"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// 星图：发了图就有，小图是缩过的；点了去那层楼；不放、拿掉、放回来；关了就没有这一页。
func TestPicsPage(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "http://forum.test")
	ctx := context.Background()
	admin := regUser(t, e, "admin") // 第一个注册的是管理员
	alice, bob := regUser(t, e, "alice"), regUser(t, e, "bob")
	pic := picMaker(t, e)
	floor1 := func(id int) *ent.Post {
		t.Helper()
		return e.db.Post.Query().Where(post.ThreadID(id), post.Floor(1)).OnlyX(ctx)
	}

	res, html := e.do(bob, "GET", "/pics", nil, nil)
	expect(t, res, 200)
	contains(t, "页面", html, "暂无图片")
	_, html = e.do(bob, "GET", "/", nil, nil)
	notContains(t, "页面", html, `href="/pics"`)

	big, tiny := pic(1200, 800), pic(120, 120)
	id := e.postThread(alice, "带图的帖子", "![]("+big+") ![]("+tiny+") ![](https://other.example/x.jpg)")
	e.web.WaitPics()
	_, html = e.do(bob, "GET", "/pics", nil, nil)
	m := regexp.MustCompile(`<img class="pic-img" data-src="([^"]+)" data-big="([^"]+)" width="(\d+)" height="(\d+)"`).FindAllStringSubmatch(html, -1)
	if len(m) != 1 || m[0][3] != "480" || m[0][4] != "320" || m[0][1] == big || !strings.HasPrefix(m[0][1], "/uploads/") {
		t.Fatalf("应该只有大图的小图：%q", m)
	}
	contains(t, "页面", html, fmt.Sprintf(`href="/t/%d#f1"`, id), "带图的帖子", `<noscript><img class="pic-img" src="`+m[0][1], "已全部显示")
	for i, w := range []int{480, 900} {
		_, body := e.do(bob, "GET", m[0][1+i], nil, nil)
		if c, err := jpeg.DecodeConfig(strings.NewReader(body)); err != nil || c.Width != w {
			t.Fatalf("缩小的图：%v %+v", err, c)
		}
	}
	// 白天是浅色的，黑夜是夜空，底是这一页自己的；别的页没有
	res, _ = e.do(bob, "GET", "/mode/light?next=/pics", nil, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(bob, "GET", "/pics", nil, nil)
	contains(t, "页面", html, `data-mode="light" data-sky`, `<section class="pics-day"`, "今天")
	_, html = e.do(bob, "GET", "/", nil, nil)
	contains(t, "页面", html, `data-mode="light"`)
	notContains(t, "页面", html, "data-sky")

	// 发帖时勾了不放；楼层菜单里能改，别人没有这个按钮
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {boardID(t, e)}, "title": {"不放的帖子"}, "body": {"![](" + pic(600, 600) + ")"}, "no_pics": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	hidden, _ := strconv.Atoi(strings.TrimPrefix(res.Header.Get("Location"), "/t/"))
	e.web.WaitPics()
	_, html = e.do(bob, "GET", "/pics", nil, nil)
	notContains(t, "页面", html, "不放的帖子")
	path := fmt.Sprintf("/p/%d/pics", floor1(hidden).ID)
	_, html = e.do(alice, "GET", fmt.Sprintf("/t/%d", hidden), nil, nil)
	contains(t, "页面", html, `action="`+path+`"`, "放回星图")
	_, html = e.do(bob, "GET", fmt.Sprintf("/t/%d", hidden), nil, nil)
	notContains(t, "页面", html, path)
	res, _ = e.do(bob, "POST", path, nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(e.client(false), "POST", path, nil, nil)
	expect(t, res, http.StatusSeeOther) // 去登录
	res, _ = e.do(alice, "POST", path, nil, nil)
	expect(t, res, http.StatusSeeOther)
	if to := res.Header.Get("Location"); to != fmt.Sprintf("/t/%d#f1", hidden) {
		t.Fatalf("放回来以后去了 %s", to)
	}
	e.web.WaitPics()
	_, html = e.do(bob, "GET", "/pics", nil, nil)
	contains(t, "页面", html, "不放的帖子")
	notContains(t, "页面", html, "移除") // 用户没有

	// 回帖勾了不放：没发出去时勾还在
	res, html = e.do(bob, "POST", fmt.Sprintf("/t/%d/reply", id), url.Values{"body": {""}, "no_pics": {"1"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "页面", html, `name="no_pics" value="1" checked`)
	res, _ = e.do(bob, "POST", fmt.Sprintf("/t/%d/reply", id), url.Values{"body": {"![](" + pic(700, 500) + ")"}, "no_pics": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	e.web.WaitPics()
	if p := e.db.Post.Query().Where(post.ThreadID(id), post.Floor(2)).OnlyX(ctx); p.PicsOff != forum.PicsOffByOP {
		t.Fatalf("回帖勾了不放，记下的是 %d", p.PicsOff)
	}

	// 版主在星图上拿掉
	_, html = e.do(admin, "GET", "/pics", nil, nil)
	contains(t, "页面", html, "移除", `hx-post="`+path+`"`)
	res, html = e.do(admin, "POST", path, url.Values{"off": {"1"}, "from": {"pics"}}, map[string]string{"HX-Request": "true"})
	expect(t, res, 200)
	if html != "" {
		t.Fatalf("拿掉以后回了 %q", html)
	}
	_, html = e.do(bob, "GET", "/pics", nil, nil)
	notContains(t, "页面", html, "不放的帖子")
	_, html = e.do(alice, "GET", fmt.Sprintf("/t/%d", hidden), nil, nil)
	notContains(t, "页面", html, path) // 版主拿掉的，作者没有按钮
	res, html = e.do(admin, "POST", path, nil, map[string]string{"HX-Request": "true"})
	expect(t, res, 200)
	contains(t, "页面", html, `name="off" value="1"`, "不放进星图")
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "页面", html, "图片不放进星图", "图片放回星图")

	// 图多了：首页有入口，站点地图里有；往下翻只要图块
	boss := e.db.User.Query().Where(user.Username("admin")).OnlyX(ctx)
	first, _ := strconv.Atoi(boardID(t, e))
	for i := range 36 {
		_, err := e.svc.CreateThread(ctx, boss, first, fmt.Sprintf("第 %d 个带图的", i), "![]("+pic(500+i, 400)+")")
		if err != nil {
			t.Fatal(err)
		}
	}
	e.web.WaitPics()
	e.do(admin, "POST", "/admin/storage/pics", url.Values{"on": {"1"}, "board": boardIDs(t, e)}, nil) // 重新数一遍
	e.web.WaitPics()
	for _, skin := range []string{"tide", "clean", "muse", "nano"} {
		e.wear(bob, skin)
		_, html = e.do(bob, "GET", "/", nil, nil)
		contains(t, "页面", html, `href="/pics"`)
		res, html = e.do(bob, "GET", "/pics", nil, nil)
		expect(t, res, 200)
		contains(t, "页面", html, `id="pics"`, "查看更多")
	}
	_, html = e.do(bob, "GET", "/sitemap.xml?part=site", nil, nil)
	contains(t, "页面", html, "<loc>http://forum.test/pics</loc>")
	_, html = e.do(bob, "GET", "/privacy", nil, nil)
	contains(t, "页面", html, "星图")
	next := regexp.MustCompile(`href="(/pics\?before=\d+)"`)
	_, html = e.do(bob, "GET", "/pics", nil, nil)
	part := next.FindStringSubmatch(html)
	if part == nil {
		t.Fatal("没有下一批的地址")
	}
	_, html = e.do(bob, "GET", part[1]+"&part=1", nil, nil)
	notContains(t, "页面", html, "<html", "<noscript>")
	contains(t, "页面", html, `class="pic"`, `id="pics-more"`, "已全部显示")
	_, html = e.do(bob, "GET", "/pics?by=mix", nil, nil)
	contains(t, "页面", html, `/pics?by=mix&amp;at=`)
	for _, bad := range []string{"/pics?before=x", "/pics?before=-1", "/pics?by=mix&at=99999999999999999999&to=-3", "/pics?by=%00"} {
		res, _ = e.do(bob, "GET", bad, nil, nil)
		expect(t, res, 200)
	}

	// 勾掉所有版块就都不放了；关了没有这一页，哪里都不提
	_, html = e.do(admin, "GET", "/admin/storage", nil, nil)
	contains(t, "页面", html, `id="pics"`, "已放进 ", `<a href="/pics">前往星图</a>`)
	notContains(t, "页面", html, "首页暂不显示入口") // 图够了
	_, html = e.do(admin, "GET", "/admin/find?q="+url.QueryEscape("瀑布流"), nil, nil)
	contains(t, "页面", html, "/admin/storage")
	res, _ = e.do(admin, "POST", "/admin/storage/pics", url.Values{"on": {"1"}}, nil)
	contains(t, "页面", res.Request.URL.String()+res.Header.Get("Location"), "/admin/storage?done=pics")
	e.web.WaitPics()
	_, html = e.do(bob, "GET", "/pics", nil, nil)
	contains(t, "页面", html, "暂无图片")
	_, html = e.do(admin, "GET", "/admin/storage", nil, nil)
	contains(t, "页面", html, "图片不足 12 张时，首页暂不显示入口")
	e.do(admin, "POST", "/admin/storage/pics", url.Values{}, nil)
	res, _ = e.do(bob, "GET", "/pics", nil, nil)
	expect(t, res, http.StatusNotFound)
	for _, path := range []string{"/", "/new", fmt.Sprintf("/t/%d", id), "/privacy", "/sitemap.xml?part=site"} {
		_, html = e.do(alice, "GET", path, nil, nil)
		notContains(t, "页面", html, "星图", "/pics", "no_pics")
	}
	res, _ = e.do(bob, "POST", "/admin/storage/pics", url.Values{"on": {"1"}}, nil)
	if res.StatusCode != http.StatusForbidden && res.StatusCode != http.StatusNotFound {
		t.Fatalf("用户打开了星图：%d", res.StatusCode)
	}
}

// 开着星图的站，以前的帖子也会补上（老站升级以后在后台打开）。
func TestPicsBackfill(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := regUser(t, e, "alice")
	boss := &ent.User{Role: user.RoleAdmin}
	if err := e.svc.SetPics(ctx, boss, forum.PicSettings{}); err != nil {
		t.Fatal(err)
	}
	_, up := e.upload(alice, "a.png", testPNG(t, 800, 600, color.RGBA{9, 90, 200, 255}))
	e.postThread(alice, "以前的帖子", "![]("+up.URL+")\n\n![](/uploads/2020/01/gone.jpg)")
	e.web.WaitPics()
	e.db.Pic.Delete().ExecX(ctx) // 升级上来的老站
	if err := e.svc.SetPics(ctx, boss, forum.PicSettings{On: true}); err != nil {
		t.Fatal(err)
	}
	e.web.BackfillPics(ctx)
	_, html := e.do(alice, "GET", "/pics", nil, nil)
	contains(t, "页面", html, "以前的帖子")
	if strings.Count(html, `class="pic"`) != 1 {
		t.Fatal("找不到文件的图也放上去了")
	}
	contains(t, "页面", e.logs.String(), "给以前的帖子做了星图的小图")
}

// picMaker 给出一张张不一样的图。直接放进上传目录：一张张传会碰到限流。
func picMaker(t *testing.T, e *env) func(w, h int) string {
	n := 0
	return func(w, h int) string {
		t.Helper()
		n++
		dir := filepath.Join(e.cfg.UploadDir(), "2026", "12")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("%032x.png", n)
		if err := os.WriteFile(filepath.Join(dir, name), testPNG(t, w, h, color.RGBA{uint8(n * 9), 90, uint8(200 - n*7), 255}), 0o644); err != nil {
			t.Fatal(err)
		}
		return "/uploads/2026/12/" + name
	}
}

// picIDs 是页面上一块块图的编号，按先后。
func picIDs(html string) (ids []string) {
	for _, m := range regexp.MustCompile(`data-pic="(\d+)"`).FindAllStringSubmatch(html, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

// 按版块看、接龙帖的"还有几张"、看大图时旁边那一栏。
func TestPicsByBoard(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, alice, bob := regUser(t, e, "admin"), regUser(t, e, "alice"), regUser(t, e, "bob")
	a := e.db.User.Query().Where(user.Username("alice")).OnlyX(ctx)
	bs, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	one, two := bs[0], bs[1]
	pic := picMaker(t, e)
	post1 := func(b *ent.Board, title, body string) *ent.Thread {
		t.Helper()
		th, err := e.svc.CreateThread(ctx, a, b.ID, title, body)
		if err != nil {
			t.Fatal(err)
		}
		return th
	}
	lone := post1(two, "另一个版块的", "看看这张\n\n![]("+pic(600, 400)+") ![]("+pic(600, 401)+") ![]("+pic(600, 402)+") ![]("+pic(600, 403)+")")
	e.web.WaitPics()
	_, html := e.do(bob, "GET", "/pics", nil, nil)
	notContains(t, "只有一个版块有图", html, `class="pics-row"`)

	chain := post1(one, "接龙", "![]("+pic(500, 400)+")")
	for i := range 6 {
		if _, err := e.svc.Reply(ctx, a, chain.ID, "![]("+pic(500, 410+i)+")", 0); err != nil {
			t.Fatal(err)
		}
	}
	e.web.WaitPics()
	_, html = e.do(bob, "GET", "/pics", nil, nil)
	contains(t, "两个版块", html, `class="pics-row"`, `href="/pics?b=`+one.Slug+`"`, `href="/pics?b=`+two.Slug+`"`, "用户在帖子中发布的图片",
		`data-rest-n="3"`, "<b>+3</b>本帖其余图片")
	if i, j := strings.Index(html, "/pics?b="+one.Slug), strings.Index(html, "/pics?b="+two.Slug); i > j {
		t.Error("图多的版块应该在前")
	}
	res, html := e.do(bob, "GET", "/pics?b="+two.Slug, nil, nil)
	expect(t, res, 200)
	contains(t, "按版块看", html, "“"+two.Name+"”中发布的图片", `href="/b/`+two.Slug+`"`, "另一个版块的", "已全部显示", `href="/pics?b=`+two.Slug+`&amp;by=mix"`,
		two.Name+" · 星图")
	notContains(t, "按版块看", html, "接龙", "data-rest")
	res, _ = e.do(bob, "GET", "/pics?b=no-such-board", nil, nil)
	expect(t, res, http.StatusNotFound)

	// 盖着"+3"的那张点开，接着翻这个帖子的：从它起，后面刚好 3 张，一张不重
	rest := regexp.MustCompile(`data-rest="([^"]+)"`).FindStringSubmatch(html2(e, bob, "/pics"))
	if rest == nil {
		t.Fatal("没有接着翻的地址")
	}
	shown := picIDs(html2(e, bob, "/pics?b="+one.Slug))
	res, html = e.do(bob, "GET", strings.ReplaceAll(rest[1], "&amp;", "&")+"&part=1", nil, nil)
	expect(t, res, 200)
	more := picIDs(html)
	if len(shown) != 4 || len(more) != 4 || more[0] != shown[3] || slices.ContainsFunc(more[1:], func(id string) bool { return slices.Contains(shown, id) }) {
		t.Errorf("墙上 %v，接着翻 %v", shown, more)
	}
	res, _ = e.do(bob, "GET", fmt.Sprintf("/pics?t=%d", chain.ID), nil, nil)
	expect(t, res, http.StatusSeeOther) // 不是给人看的地址，去帖子

	// 旁边那一栏：没登录也能看；不能放的没有
	p := e.db.Post.Query().Where(post.ThreadID(lone.ID), post.Floor(1)).OnlyX(ctx)
	side := fmt.Sprintf("/p/%d/pics", p.ID)
	res, html = e.do(e.client(false), "GET", side, nil, nil)
	expect(t, res, 200)
	contains(t, "旁边那一栏", html, "alice", "<h2>另一个版块的</h2>", "看看这张", two.Name, "0 条回复", fmt.Sprintf(`href="/t/%d#f1"`, lone.ID), "本楼共 4 张", ">+1</a>")
	notContains(t, "旁边那一栏", html, "<html", "👍", "/uploads/2026/12/"+fmt.Sprintf("%032x.png", 4))
	if n := strings.Count(html, "data-lb-pic="); n != 3 {
		t.Errorf("放了 %d 张小图", n)
	}
	if _, err := e.svc.SetReaction(ctx, e.db.User.Query().Where(user.Username("bob")).OnlyX(ctx), p.ID, "👍", true); err != nil {
		t.Fatal(err)
	}
	contains(t, "有人点了表情", html2(e, bob, side), "👍 1")
	e.do(admin, "POST", side, url.Values{"off": {"1"}}, nil)
	res, _ = e.do(bob, "GET", side, nil, nil)
	expect(t, res, http.StatusNotFound)
	res, _ = e.do(bob, "GET", "/p/999999/pics", nil, nil)
	expect(t, res, http.StatusNotFound)
	contains(t, "这个版块没有图了", html2(e, bob, "/pics?b="+two.Slug), "该版块暂无图片")

	// 站长勾掉的版块不在那一排，也不能按它看
	e.do(admin, "POST", "/admin/storage/pics", url.Values{"on": {"1"}, "board": {strconv.Itoa(two.ID)}}, nil)
	res, _ = e.do(bob, "GET", "/pics?b="+one.Slug, nil, nil)
	expect(t, res, http.StatusNotFound)
	e.do(admin, "POST", "/admin/storage/pics", url.Values{}, nil) // 关了就都没有
	res, _ = e.do(alice, "GET", side, nil, nil)
	expect(t, res, http.StatusNotFound)
}

func html2(e *env, c *http.Client, path string) string {
	_, html := e.do(c, "GET", path, nil, nil)
	return html
}

// 个人主页上的星图：谁都能看，本人能关；关了以后别人（管理员也一样）连这一栏都没有，公共星图不受影响。
func TestUserWall(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, alice, bob := regUser(t, e, "admin"), regUser(t, e, "alice"), regUser(t, e, "bob")
	a := e.db.User.Query().Where(user.Username("alice")).OnlyX(ctx)
	first, _ := strconv.Atoi(boardID(t, e))
	pic := picMaker(t, e)

	notContains(t, "没发过图", html2(e, bob, "/u/alice?tab=pics"), "tab=pics", `id="wall"`)
	const all = 50
	for i := range all {
		if _, err := e.svc.CreateThread(ctx, a, first, fmt.Sprintf("第 %d 个", i), "![]("+pic(500+i, 400)+")"); err != nil {
			t.Fatal(err)
		}
	}
	e.web.WaitPics()
	for _, c := range []*http.Client{e.client(false), bob, admin} {
		contains(t, "主页", html2(e, c, "/u/alice"), `href="/u/alice?tab=pics"`)
		html := html2(e, c, "/u/alice?tab=pics")
		contains(t, "别人看", html, `id="wall"`, "50 张", `class="pics-day"`, "查看更多", `href="/t/`)
		notContains(t, "别人看", html, "/settings/pics", "其他人可见", `name="from" value="pics"`)
	}
	html := html2(e, alice, "/u/alice?tab=pics")
	contains(t, "自己看", html, "其他人可见", `aria-checked="true"`, `action="/settings/pics"`, "匿名")

	// 一批批翻完：一张不漏、不重，和没有脚本时点"再看一些"看到的一样
	next := regexp.MustCompile(`id="pics-more"[^<]*<a href="([^"]+)"`)
	for _, part := range []string{"", "&part=1"} {
		seen, page := []string{}, html2(e, bob, "/u/alice?tab=pics"+part)
		for range 10 {
			seen = append(seen, picIDs(page)...)
			m := next.FindStringSubmatch(page)
			if m == nil {
				break
			}
			page = html2(e, bob, strings.ReplaceAll(m[1], "&amp;", "&")+part)
			if part != "" {
				notContains(t, "只要图块", page, "<html", "<noscript>")
			} else {
				contains(t, "接着看", page, "回到最新")
			}
		}
		want := slices.Clone(seen)
		slices.Sort(want)
		if len(seen) != all || len(slices.Compact(want)) != all {
			t.Errorf("翻完是 %d 张，应该 %d 张不重的", len(seen), all)
		}
	}
	for _, bad := range []string{"after=x", "after=1-", "after=-5-3", "m=2026-99", "m=%00", "after=99999999999999999999-1"} {
		res, _ := e.do(bob, "GET", "/u/alice?tab=pics&"+bad, nil, nil)
		expect(t, res, 200)
	}

	// 关掉
	res, _ := e.do(e.client(false), "POST", "/settings/pics", url.Values{"show": {"0"}}, nil)
	expect(t, res, http.StatusSeeOther) // 去登录
	res, html = e.do(alice, "POST", "/settings/pics", url.Values{"show": {"0"}}, map[string]string{"HX-Request": "true"})
	expect(t, res, 200)
	contains(t, "开关", html, "仅自己可见", `aria-checked="false"`, `value="1"`)
	for _, c := range []*http.Client{e.client(false), bob, admin} {
		notContains(t, "关了", html2(e, c, "/u/alice?tab=pics"), "tab=pics", `id="wall"`, "data-pic")
		notContains(t, "关了，只要图块", html2(e, c, "/u/alice?tab=pics&part=1"), "data-pic")
	}
	contains(t, "自己还看得到", html2(e, alice, "/u/alice?tab=pics"), "仅自己可见", "data-pic")
	contains(t, "公共星图不受影响", html2(e, bob, "/pics"), "alice")
	res, _ = e.do(alice, "POST", "/settings/pics", url.Values{"show": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if to := res.Header.Get("Location"); to != "/u/alice?tab=pics" {
		t.Errorf("没有脚本时回到 %s", to)
	}
	contains(t, "打开了又有", html2(e, bob, "/u/alice"), "tab=pics")

	// 站长关了整个星图，个人的也没有
	e.do(admin, "POST", "/admin/storage/pics", url.Values{}, nil)
	notContains(t, "星图关了", html2(e, alice, "/u/alice?tab=pics"), "tab=pics", `id="wall"`)
}

func boardIDs(t *testing.T, e *env) (ids []string) {
	t.Helper()
	bs, err := e.svc.Boards(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bs {
		ids = append(ids, strconv.Itoa(b.ID))
	}
	return ids
}

func boardID(t *testing.T, e *env) string { t.Helper(); return boardIDs(t, e)[0] }
