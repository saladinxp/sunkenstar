package web_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestUsersAdmin：后台的用户管理，找人、批量处理、添加用户、改邮箱。
func TestUsersAdmin(t *testing.T) {
	e, admin, alice, guest := lookEnv(t)
	if res, _ := e.do(alice, "GET", "/admin/users", nil, nil); res.StatusCode != http.StatusForbidden {
		t.Fatal("普通用户进不来", res.StatusCode)
	}
	if res, _ := e.do(alice, "POST", "/admin/users", url.Values{"id": {"1"}, "action": {"ban"}}, nil); res.StatusCode != http.StatusForbidden {
		t.Fatal(res.StatusCode)
	}
	res, html := e.do(admin, "GET", "/admin/users?q=alice", nil, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, "alice@example.com") || strings.Contains(html, "cat@example.com") || !strings.Contains(html, "203.0.113.2") {
		t.Fatal("应该只找到 alice，带着邮箱和 IP")
	}
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("有邮箱和 IP 的页面不该留在缓存里")
	}
	id := regexp.MustCompile(`name="id" value="(\d+)"`).FindStringSubmatch(html)[1]

	// 一个都没勾
	res, html = e.do(admin, "POST", "/admin/users", url.Values{"action": {"ban"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "先勾上要处理的") {
		t.Fatal("要说一声")
	}
	// 理由太长
	res, _ = e.do(admin, "POST", "/admin/users", url.Values{"action": {"ban"}, "id": {id}, "reason": {strings.Repeat("长", 201)}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	// 处理完回到同样的筛选
	res, _ = e.do(admin, "POST", "/admin/users?q=alice&sort=exp", url.Values{"action": {"ban"}, "id": {id}}, nil)
	expect(t, res, http.StatusSeeOther)
	if to := res.Header.Get("Location"); !strings.Contains(to, "q=alice") || !strings.Contains(to, "sort=exp") || !strings.Contains(to, "done=1") {
		t.Fatal(to)
	}
	if _, html = e.do(admin, "GET", "/admin/users?kind=restricted", nil, nil); !strings.Contains(html, "alice@example.com") {
		t.Fatal("封了的应该筛得出来")
	}
	if res, _ = e.do(alice, "GET", "/settings", nil, nil); res.StatusCode == http.StatusOK {
		t.Fatal("封了以后应该退出登录")
	}

	// 添加用户：拿到链接，点开能设密码
	res, html = e.do(admin, "POST", "/admin/users/add", url.Values{"username": {"新来的"}, "email": {"new@example.com"}}, nil)
	expect(t, res, http.StatusOK)
	link := regexp.MustCompile(`value="https://forum\.example\.com(/reset/[^"]+)"`).FindStringSubmatch(html)
	if link == nil {
		t.Fatal("没有设密码的链接")
	}
	if res, _ = e.do(guest, "GET", link[1], nil, nil); res.StatusCode != http.StatusOK && res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	res, html = e.do(admin, "POST", "/admin/users/add", url.Values{"username": {"新来的"}, "email": {"b@example.com"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, `value="b@example.com"`) {
		t.Fatal("填过的不该丢")
	}

	// 改邮箱
	res, _ = e.do(admin, "POST", "/u/alice/email", url.Values{"email": {"a2@example.com"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if _, html = e.do(admin, "GET", "/admin/users?q=a2%40example.com", nil, nil); !strings.Contains(html, ">alice<") {
		t.Fatal("邮箱没改")
	}
	res, _ = e.do(admin, "POST", "/u/alice/email", url.Values{"email": {"new@example.com"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
}

// manageThread 发一个主题，返回它的编号。
func manageThread(e *env, c *http.Client, title string) string {
	e.t.Helper()
	_, html := e.do(c, "GET", "/new", nil, nil)
	board := regexp.MustCompile(`name="board"[^>]*value="(\d+)"|<option value="(\d+)"`).FindStringSubmatch(html)
	if board == nil {
		e.t.Fatal("发帖页上没有版块")
	}
	res, _ := e.do(c, "POST", "/new", url.Values{"board": {board[1] + board[2]}, "title": {title}, "body": {"正文"}}, nil)
	to := res.Header.Get("Location")
	if !strings.HasPrefix(to, "/t/") {
		e.t.Fatal("没发出去", res.StatusCode, to)
	}
	return regexp.MustCompile(`\d+`).FindString(to)
}

// TestPostsAdmin：后台的帖子管理和回收站。
func TestPostsAdmin(t *testing.T) {
	e, admin, alice, guest := lookEnv(t)
	if res, _ := e.do(alice, "GET", "/admin/posts", nil, nil); res.StatusCode != http.StatusForbidden {
		t.Fatal(res.StatusCode)
	}
	if res, _ := e.do(guest, "GET", "/admin/posts", nil, nil); res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	for _, p := range []string{"/admin/posts?tab=bin&page=3&done=1", "/admin/users?page=9&done=1"} {
		res, _ := e.do(admin, "GET", p, nil, nil) // 最后一页的都处理完了：回到有东西的那一页，结果还在
		expect(t, res, http.StatusSeeOther)
		if to := res.Header.Get("Location"); !strings.Contains(to, "page=1") || !strings.Contains(to, "done=1") {
			t.Fatal(p, to)
		}
	}
	th := manageThread(e, alice, "要被删的主题")
	manageThread(e, admin, "留着的主题")
	res, html := e.do(admin, "GET", "/admin/posts?author=alice", nil, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, "要被删的主题") || strings.Contains(html, "留着的主题") {
		t.Fatal("应该只有 alice 的")
	}
	res, _ = e.do(admin, "POST", "/admin/posts?author=alice", url.Values{"id": {th}, "action": {"delete"}, "reason": {"广告"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if to := res.Header.Get("Location"); !strings.Contains(to, "author=alice") || !strings.Contains(to, "done=1") {
		t.Fatal(to)
	}
	if res, _ = e.do(guest, "GET", "/t/"+th, nil, nil); res.StatusCode == http.StatusOK {
		t.Fatal("没删掉")
	}
	_, html = e.do(admin, "GET", "/admin/posts?tab=bin", nil, nil)
	if !strings.Contains(html, "要被删的主题") || !strings.Contains(html, "阿猫") {
		t.Fatal("回收站里应该有，还说谁删的")
	}
	res, _ = e.do(admin, "POST", "/admin/posts?tab=bin", url.Values{"id": {th}, "action": {"restore"}}, nil)
	expect(t, res, http.StatusSeeOther)
	res, _ = e.do(guest, "GET", "/t/"+th, nil, nil)
	expect(t, res, http.StatusOK)

	// 移进不是谁都能看的版块、删掉以后，公共的榜单上马上没有
	secret := boardBySlug(t, e, "melon")
	res, _ = e.do(admin, "POST", "/admin/boards/"+strconv.Itoa(secret.ID), url.Values{"name": {secret.Name}, "color": {secret.Color}, "position": {"10"},
		"view_access": {"members"}, "thread_access": {"all"}, "reply_access": {"all"}, "min_level": {"0"}, "min_days": {"0"}}, nil)
	expect(t, res, http.StatusSeeOther)
	hush, gone := manageThread(e, alice, "要藏起来的主题"), manageThread(e, alice, "要清掉的主题")
	for _, id := range []string{hush, gone} {
		res, _ = e.do(admin, "POST", "/t/"+id+"/reply", url.Values{"body": {"顶一下"}}, nil)
		expect(t, res, http.StatusSeeOther)
	}
	e.web.ForgetCaches()
	if _, html = e.do(guest, "GET", "/top", nil, nil); !strings.Contains(html, "要藏起来的主题") || !strings.Contains(html, "要清掉的主题") {
		t.Fatal("榜上应该有这两个")
	}
	res, _ = e.do(admin, "POST", "/admin/posts", url.Values{"id": {hush}, "action": {"move"}, "to": {strconv.Itoa(secret.ID)}}, nil)
	expect(t, res, http.StatusSeeOther)
	if _, html = e.do(guest, "GET", "/top", nil, nil); strings.Contains(html, "要藏起来的主题") {
		t.Fatal("移进登录可见的版块以后，游客还在榜上看得到标题")
	}
	res, _ = e.do(admin, "POST", "/admin/posts", url.Values{"id": {gone}, "action": {"delete"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if _, html = e.do(guest, "GET", "/top", nil, nil); strings.Contains(html, "要清掉的主题") {
		t.Fatal("删掉的还在榜上")
	}
	// 在主题页上一个一个删的也一样
	e.do(admin, "POST", "/admin/posts?tab=bin", url.Values{"id": {gone}, "action": {"restore"}}, nil)
	if _, html = e.do(guest, "GET", "/top", nil, nil); !strings.Contains(html, "要清掉的主题") {
		t.Fatal("恢复以后应该回到榜上")
	}
	_, html = e.do(admin, "GET", "/t/"+gone, nil, nil)
	op := regexp.MustCompile(`action="(/p/\d+/delete)"`).FindStringSubmatch(html)
	if op == nil {
		t.Fatal("主题页上没有删除")
	}
	res, _ = e.do(admin, "POST", op[1], url.Values{"reason": {"广告"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if _, html = e.do(guest, "GET", "/top", nil, nil); strings.Contains(html, "要清掉的主题") {
		t.Fatal("一个一个删的还在榜上")
	}
	// 作者自己删的也一样
	own := manageThread(e, alice, "后悔发了的主题")
	res, _ = e.do(alice, "POST", "/t/"+own+"/reply", url.Values{"body": {"自己补一句"}}, nil)
	expect(t, res, http.StatusSeeOther)
	e.web.ForgetCaches()
	if _, html = e.do(guest, "GET", "/top", nil, nil); !strings.Contains(html, "后悔发了的主题") {
		t.Fatal("榜上应该有")
	}
	_, html = e.do(alice, "GET", "/t/"+own, nil, nil)
	res, _ = e.do(alice, "POST", regexp.MustCompile(`action="(/p/\d+/delete)"`).FindStringSubmatch(html)[1], nil, nil)
	expect(t, res, http.StatusSeeOther)
	if _, html = e.do(guest, "GET", "/top", nil, nil); strings.Contains(html, "后悔发了的主题") {
		t.Fatal("作者自己删的还在榜上")
	}
	// 封人时顺便清掉他最近发的，主题也跟着没了
	spam := regUser(t, e, "spammer")
	ad := manageThread(e, spam, "低价出号的主题")
	res, _ = e.do(admin, "POST", "/t/"+ad+"/reply", url.Values{"body": {"顶一下"}}, nil)
	expect(t, res, http.StatusSeeOther)
	e.web.ForgetCaches()
	if _, html = e.do(guest, "GET", "/top", nil, nil); !strings.Contains(html, "低价出号的主题") {
		t.Fatal("榜上应该有")
	}
	res, _ = e.do(admin, "POST", "/u/spammer/restrict", url.Values{"kind": {"ban"}, "duration": {"forever"}, "purge": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if _, html = e.do(guest, "GET", "/top", nil, nil); strings.Contains(html, "低价出号的主题") {
		t.Fatal("封人时清掉的还在榜上")
	}

	// 回复
	res, _ = e.do(admin, "POST", "/t/"+th+"/reply", url.Values{"body": {"加 VX 领红包"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(admin, "GET", "/admin/posts?tab=replies&q=vx", nil, nil)
	m := regexp.MustCompile(`name="id" value="(\d+)"`).FindStringSubmatch(html)
	if m == nil || !strings.Contains(html, "加 VX 领红包") {
		t.Fatal("没找到回复")
	}
	res, _ = e.do(admin, "POST", "/admin/posts?tab=replies", url.Values{"id": {m[1]}, "action": {"delete"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if _, html = e.do(admin, "GET", "/admin/posts?tab=replies_bin", nil, nil); !strings.Contains(html, "加 VX 领红包") {
		t.Fatal("回收站里没有回复")
	}
	// 乱填的筛选不出错
	for _, q := range []string{"from=2026-13-40&to=x", "board=-3&page=-1", "tab=zzz", "author=%25&q=%25"} {
		res, _ = e.do(admin, "GET", "/admin/posts?"+q, nil, nil)
		expect(t, res, http.StatusOK)
	}
}
