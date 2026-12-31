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

// 收藏：帖子页的按钮（开 JS 换按钮、不开 JS 回原页）、游客去登录、个人主页的收藏标签只有本人看得到。
func TestBookmarkPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := e.client(true) // 第一个注册的是管理员
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-2"}}, nil)
	guest := e.client(false)
	boards, _ := e.svc.Boards(ctx)
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"值得收藏的帖子"}, "body": {"正文"}}, nil)
	expect(t, res, http.StatusOK)
	path := res.Request.URL.Path
	id := strings.TrimPrefix(path, "/t/")

	// 游客：按钮是去登录的链接，登录完回到这个帖子。
	_, html := e.do(guest, "GET", path, nil, nil)
	if !strings.Contains(html, `href="/login?next=%2Ft%2F`+id+`"`) || !strings.Contains(html, "登录后才能收藏") {
		t.Fatal("游客应该看到去登录的收藏按钮")
	}
	res, _ = e.do(guest, "POST", path+"/bookmark", url.Values{"on": {"1"}}, nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatalf("游客收藏应去登录，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}

	// 开了 JS：只换按钮。
	hx := map[string]string{"HX-Request": "true"}
	res, html = e.do(bob, "POST", path+"/bookmark", url.Values{"on": {"1"}}, hx)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, `class="bm on"`) || !strings.Contains(html, `aria-pressed="true"`) || !strings.Contains(html, `<span class="bm-n">1</span>`) || strings.Contains(html, "<html") {
		t.Fatalf("应只返回收藏了的按钮：%s", html)
	}
	// 再点一次同样的请求（连点）：还是收藏着，数字不变。
	_, html = e.do(bob, "POST", path+"/bookmark", url.Values{"on": {"1"}}, hx)
	if !strings.Contains(html, `<span class="bm-n">1</span>`) {
		t.Fatal("连点两下不应重复收藏")
	}
	_, html = e.do(bob, "GET", path, nil, nil)
	if !strings.Contains(html, `class="bm on"`) || !strings.Contains(html, `name="on" value="0"`) {
		t.Fatal("帖子页应显示已收藏，按下去是取消")
	}

	// 个人主页：自己有收藏标签，别人没有；别人直接打开地址看到的是主题标签。
	_, html = e.do(bob, "GET", "/u/bob?tab=bookmarks", nil, nil)
	if !strings.Contains(html, "值得收藏的帖子") || !strings.Contains(html, "仅你自己可以查看收藏了哪些帖子") || !strings.Contains(html, `?tab=bookmarks" class="on"`) {
		t.Fatal("本人的收藏标签应列出收藏的帖子")
	}
	_, html = e.do(alice, "GET", "/u/bob?tab=bookmarks", nil, nil)
	if strings.Contains(html, "?tab=bookmarks") || strings.Contains(html, "值得收藏的帖子") {
		t.Fatal("别人看不到收藏")
	}
	_, html = e.do(alice, "GET", "/u/alice", nil, nil)
	if !strings.Contains(html, "?tab=bookmarks") {
		t.Fatal("看自己的主页应有收藏标签")
	}
	_, html = e.do(alice, "GET", "/u/alice?tab=bookmarks", nil, nil)
	if !strings.Contains(html, "暂无收藏的帖子") {
		t.Fatal("没有收藏时应有提示")
	}

	// 没开 JS：取消收藏以后回到原来那一页。
	noJS := e.client(false)
	e.do(noJS, "POST", "/login", url.Values{"login": {"bob"}, "password": {"password-2"}}, nil)
	res, _ = e.do(noJS, "POST", path+"/bookmark", url.Values{"on": {"0"}, "page": {"2"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != path+"?page=2" {
		t.Fatalf("没开 JS 应回到原来那一页，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if th, _ := e.svc.Thread(ctx, mustAtoi(t, id)); th.BookmarkCount != 0 {
		t.Fatalf("取消以后收藏数应为 0，得到 %d", th.BookmarkCount)
	}
	_, html = e.do(bob, "GET", "/u/bob?tab=bookmarks", nil, nil)
	if strings.Contains(html, "值得收藏的帖子") {
		t.Fatal("取消以后收藏标签里不再有")
	}

	// 第二页没有 1 楼：收藏按钮在标题下面那行，带着页码。
	alice0, _ := e.svc.UserByName(ctx, "alice")
	for i := range forum.PostsPerPage {
		if _, err := e.svc.Reply(ctx, alice0, mustAtoi(t, id), "第 "+strconv.Itoa(i+2)+" 楼", 0); err != nil {
			t.Fatal(err)
		}
	}
	_, html = e.do(bob, "GET", path+"?page=2", nil, nil)
	row := html[strings.Index(html, `class="topic-meta-row"`):]
	row = row[:strings.Index(row, "</div>")]
	if !strings.Contains(row, `class="bm"`) || !strings.Contains(row, `name="page" value="2"`) {
		t.Fatalf("第二页的收藏按钮应在标题下面：%s", row)
	}
	_, html = e.do(bob, "GET", path, nil, nil)
	row = html[strings.Index(html, `class="topic-meta-row"`):]
	row = row[:strings.Index(row, "</div>")]
	if strings.Contains(row, `class="bm`) {
		t.Fatal("第一页的收藏按钮在 1 楼底部，标题下面不再放")
	}

	// 没有的帖子：404。
	res, _ = e.do(bob, "POST", "/t/99999/bookmark", url.Values{"on": {"1"}}, nil)
	expect(t, res, http.StatusNotFound)
}

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
