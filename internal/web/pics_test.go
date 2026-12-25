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
	n := 0
	pic := func(w, h int) string {
		t.Helper()
		n++
		dir := filepath.Join(e.cfg.UploadDir(), "2026", "12")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		// 直接放进上传目录：一张张传会碰到限流
		name := fmt.Sprintf("%032x.png", n)
		if err := os.WriteFile(filepath.Join(dir, name), testPNG(t, w, h, color.RGBA{uint8(n * 9), 90, uint8(200 - n*7), 255}), 0o644); err != nil {
			t.Fatal(err)
		}
		return "/uploads/2026/12/" + name
	}
	floor1 := func(id int) *ent.Post {
		t.Helper()
		return e.db.Post.Query().Where(post.ThreadID(id), post.Floor(1)).OnlyX(ctx)
	}

	res, html := e.do(bob, "GET", "/pics", nil, nil)
	expect(t, res, 200)
	contains(t, "页面", html, "还没有图")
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
	contains(t, "页面", html, fmt.Sprintf(`href="/t/%d#f1"`, id), "带图的帖子", `<noscript><img class="pic-img" src="`+m[0][1], "看完了")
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
	notContains(t, "页面", html, "拿掉") // 用户没有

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
	contains(t, "页面", html, "拿掉", `hx-post="`+path+`"`)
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
	contains(t, "页面", html, "图不放进星图", "图放回星图")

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
		contains(t, "页面", html, `id="pics"`, "再看一些")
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
	contains(t, "页面", html, `class="pic"`, `id="pics-more"`, "看完了")
	_, html = e.do(bob, "GET", "/pics?by=mix", nil, nil)
	contains(t, "页面", html, `/pics?by=mix&amp;at=`)
	for _, bad := range []string{"/pics?before=x", "/pics?before=-1", "/pics?by=mix&at=99999999999999999999&to=-3", "/pics?by=%00"} {
		res, _ = e.do(bob, "GET", bad, nil, nil)
		expect(t, res, 200)
	}

	// 勾掉所有版块就都不放了；关了没有这一页，哪里都不提
	_, html = e.do(admin, "GET", "/admin/storage", nil, nil)
	contains(t, "页面", html, `id="pics"`, "放进去了 ", `<a href="/pics">去星图看看</a>`)
	notContains(t, "页面", html, "首页先不放入口") // 图够了
	_, html = e.do(admin, "GET", "/admin/find?q="+url.QueryEscape("瀑布流"), nil, nil)
	contains(t, "页面", html, "/admin/storage")
	res, _ = e.do(admin, "POST", "/admin/storage/pics", url.Values{"on": {"1"}}, nil)
	contains(t, "页面", res.Request.URL.String()+res.Header.Get("Location"), "/admin/storage?done=pics")
	e.web.WaitPics()
	_, html = e.do(bob, "GET", "/pics", nil, nil)
	contains(t, "页面", html, "还没有图")
	_, html = e.do(admin, "GET", "/admin/storage", nil, nil)
	contains(t, "页面", html, "图不到 12 张时，首页先不放入口")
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
