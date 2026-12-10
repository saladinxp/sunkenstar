package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// TestGuestCache 测没登录的人看的列表页：十秒里给存着的，风格、语言、地址不一样的分开存，
// 登录的人不受影响，版主动过手的马上更新，带别的参数的不存。
func TestGuestCache(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	au, _ := e.svc.UserByName(ctx, "alice")
	boards, _ := e.svc.Boards(ctx)
	b := boards[0]
	guest := e.client(true)
	has := func(c *http.Client, path, s string, want bool) {
		t.Helper()
		res, page := e.do(c, "GET", path, nil, nil)
		expect(t, res, http.StatusOK)
		if strings.Contains(page, s) != want {
			t.Fatalf("%s 有没有 %q 应该是 %v", path, s, want)
		}
	}
	lists := []string{"/", "/?sort=new", "/b/" + b.Slug, "/b/" + b.Slug + "?sort=active"}
	for _, p := range lists {
		has(guest, p, "刚发的主题", false)
	}
	th, err := e.svc.CreateThread(ctx, au, b.ID, "刚发的主题", "内容")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range lists {
		has(guest, p, "刚发的主题", false) // 存着的
		has(alice, p, "刚发的主题", true)  // 登录的人看到的一直是最新的
	}
	// 没存过的（带别的参数、换了风格、换了语言）现渲染。
	has(guest, "/?utm_source=x", "刚发的主题", true)
	has(guest, "/?sort=new&sort=new", "刚发的主题", true)
	e.do(guest, "GET", "/skin/nano?next=/", nil, nil)
	has(guest, "/", "刚发的主题", true)
	has(guest, "/", `data-skin="nano"`, true)
	other := e.client(true)
	has(other, "/", `data-skin="nano"`, false) // 别人的风格不受影响
	has(other, "/", "刚发的主题", false)
	e.do(other, "GET", "/lang/en?next=/", nil, nil)
	has(other, "/", `lang="en"`, true)
	// 页面里的绝对地址跟着访问的域名走，不能串。
	_, page := e.do(e.client(true), "GET", "/", nil, map[string]string{"Host": "forum.example.org"})
	if !strings.Contains(page, "http://forum.example.org/") {
		t.Fatal("换了域名，规范地址应该跟着换")
	}
	has(e.client(true), "/", "forum.example.org", false)

	// 普通成员发帖不清；版主做了什么马上清。
	fresh := e.client(true)
	has(fresh, "/", "刚发的主题", false)
	res, _ := e.do(alice, "POST", "/t/"+strconv.Itoa(th.ID)+"/reply", url.Values{"body": {"顶一下"}}, nil)
	expect(t, res, http.StatusOK)
	has(fresh, "/", "刚发的主题", false)
	res, _ = e.do(admin, "POST", "/t/"+strconv.Itoa(th.ID)+"/reply", url.Values{"body": {"收到"}}, nil)
	expect(t, res, http.StatusOK)
	has(fresh, "/", "刚发的主题", true)

	// 不是 200 的不存：不存在的版块照样 404，关注列表照样跳去登录。
	for range 2 {
		res, _ = e.do(fresh, "GET", "/b/nope", nil, nil)
		expect(t, res, http.StatusNotFound)
		res, _ = e.do(e.client(false), "GET", "/?sort=follow", nil, nil)
		if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login?next=") {
			t.Fatalf("关注列表：%d %s", res.StatusCode, res.Header.Get("Location"))
		}
	}
	// 存着的一页响应头也齐全，HEAD 照常。
	for range 2 {
		res, _ = e.do(fresh, "GET", "/", nil, nil)
		if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") || res.Header.Get("Content-Security-Policy") == "" || res.Header.Get("Set-Cookie") != "" {
			t.Fatalf("响应头：%v", res.Header)
		}
	}
	res, _ = e.do(fresh, "HEAD", "/", nil, nil)
	expect(t, res, http.StatusOK)
}

// TestGuestCacheOff：SUNKENSTAR_GUEST_CACHE 是 0 时每次都现渲染。
func TestGuestCacheOff(t *testing.T) {
	e := newEnvArgs(t, "--guest-cache=0", "--live-max=0")
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	guest := e.client(true)
	e.do(guest, "GET", "/", nil, nil)
	au, _ := e.svc.UserByName(ctx, "站长")
	boards, _ := e.svc.Boards(ctx)
	th, err := e.svc.CreateThread(ctx, au, boards[0].ID, "刚发的主题", "内容")
	if err != nil {
		t.Fatal(err)
	}
	if _, page := e.do(guest, "GET", "/", nil, nil); !strings.Contains(page, "刚发的主题") {
		t.Fatal("没开缓存，应该马上看到")
	}
	// 关掉了实时推送：页面不连，直接请求也连不上。
	path := "/t/" + strconv.Itoa(th.ID)
	if _, page := e.do(admin, "GET", path, nil, nil); strings.Contains(page, "data-live") {
		t.Fatal("关掉了实时推送，页面不该去连")
	}
	res, _ := e.do(guest, "GET", "/live?t="+strconv.Itoa(th.ID), nil, nil)
	expect(t, res, http.StatusTooManyRequests)
}
