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
	if !strings.Contains(html, "请先选择要处理的项目") {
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
	res, html = e.do(admin, "POST", "/admin/users/add", url.Values{"username": {"新用户"}, "email": {"new@example.com"}}, nil)
	expect(t, res, http.StatusOK)
	link := regexp.MustCompile(`value="https://forum\.example\.com(/reset/[^"]+)"`).FindStringSubmatch(html)
	if link == nil {
		t.Fatal("没有设密码的链接")
	}
	if res, _ = e.do(guest, "GET", link[1], nil, nil); res.StatusCode != http.StatusOK && res.StatusCode != http.StatusSeeOther {
		t.Fatal(res.StatusCode)
	}
	res, html = e.do(admin, "POST", "/admin/users/add", url.Values{"username": {"新用户"}, "email": {"b@example.com"}}, nil)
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

// TestRemoveUsersPages：后台删掉没发过东西的账号，列表、名单页、个人主页三处都能点。
func TestRemoveUsersPages(t *testing.T) {
	e, admin, alice, guest := lookEnv(t)
	bob, eve := regUser(t, e, "bob"), regUser(t, e, "eve")
	regUser(t, e, "空号一")
	regUser(t, e, "空号二")
	manageThread(e, bob, "鲍勃的帖子")
	id := func(name string) string {
		t.Helper()
		u, err := e.svc.UserByName(t.Context(), name)
		if err != nil {
			t.Fatal(name, err)
		}
		return strconv.Itoa(u.ID)
	}
	gone := func(name string) bool {
		t.Helper()
		_, err := e.svc.UserByName(t.Context(), name)
		return err != nil
	}
	bin := func(name string) string { return `aria-label="删除 ` + name + ` 的账号"` }

	// 列表：没发过东西的那几行有垃圾桶，发过的、管理员没有
	_, html := e.do(admin, "GET", "/admin/users", nil, nil)
	contains(t, "列表", html, bin("alice"), bin("eve"), bin("空号一"), `href="/admin/users?kind=empty"`)
	notContains(t, "列表", html, bin("bob"), bin("阿猫"))
	_, html = e.do(admin, "GET", "/admin/users?kind=empty", nil, nil)
	contains(t, "没发过东西的", html, "alice@example.com", "eve@example.com")
	notContains(t, "没发过东西的", html, "bob@example.com", "cat@example.com")

	// 主页：能删的有按钮，不能删的写着为什么；别人看不到
	_, html = e.do(admin, "GET", "/u/eve", nil, nil)
	contains(t, "eve 的主页", html, `action="/admin/users/delete"`, "删除 eve？")
	_, html = e.do(admin, "GET", "/u/bob", nil, nil)
	contains(t, "bob 的主页", html, "该用户发布过 1 个主题、0 条回复")
	notContains(t, "bob 的主页", html, `action="/admin/users/delete"`)
	for who, c := range map[string]*http.Client{"普通用户": alice, "访客": guest} {
		_, html = e.do(c, "GET", "/u/eve", nil, nil)
		notContains(t, who+"看 eve 的主页", html, "/admin/users/delete", "eve@example.com")
	}

	// 普通用户、访客删不了
	res, _ := e.do(alice, "POST", "/admin/users/delete", url.Values{"id": {id("eve")}}, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(guest, "POST", "/admin/users/delete", url.Values{"id": {id("eve")}}, nil)
	expect(t, res, http.StatusSeeOther)
	if gone("eve") {
		t.Fatal("他们删不了")
	}

	// 勾一批：先看名单，还没删
	batch := url.Values{"action": {"delete"}, "id": {id("空号一"), id("空号二"), id("bob"), id("阿猫")}}
	res, html = e.do(admin, "POST", "/admin/users?q=o&sort=old", batch, nil)
	expect(t, res, http.StatusOK)
	contains(t, "名单", html, "删除这 2 个账号？", "这 2 个将跳过", "发布过帖子或评论", "你自己", `name="id" value="`+id("空号一")+`"`, `action="/admin/users/delete?q=o&amp;sort=old"`)
	notContains(t, "名单", html, `name="id" value="`+id("bob")+`"`, `name="id" value="`+id("阿猫")+`"`)
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("有邮箱的页面不该留在缓存里")
	}
	if gone("空号一") {
		t.Fatal("看名单时还不该删")
	}
	_, html = e.do(admin, "POST", "/admin/users", url.Values{"action": {"delete"}, "id": {id("bob")}}, nil)
	contains(t, "都不能删", html, "选中的账号均不能删除", "发布过帖子或评论")
	notContains(t, "都不能删", html, "删除 0 个")

	// 隔久了没输过密码：先再输一次，勾的人带着走
	e.web.ForgetProofs()
	two := url.Values{"id": {id("空号一"), id("空号二"), id("bob")}}
	res, html = e.do(admin, "POST", "/admin/users/delete?q=o&sort=old", two, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "再输一次密码", html, `name="id" value="`+id("空号一")+`"`, `name="id" value="`+id("空号二")+`"`)
	if gone("空号一") {
		t.Fatal("还没输密码，不该删")
	}
	two.Set("confirm_password", "password-1")
	res, _ = e.do(admin, "POST", "/admin/users/delete?q=o&sort=old", two, nil)
	expect(t, res, http.StatusSeeOther)
	to := res.Header.Get("Location")
	contains(t, "删完回去", to, "/admin/users?", "q=o", "sort=old", "done=2", "skipped=1", "removed=1")
	if !gone("空号一") || !gone("空号二") || gone("bob") {
		t.Fatal("该删的删，发过东西的留着")
	}
	_, html = e.do(admin, "GET", to, nil, nil)
	contains(t, "删完", html, "已删除 2 个账号", "已跳过 1 个")

	// 从主页删；他马上退出登录，名字别人能再注册
	res, _ = e.do(admin, "POST", "/u/eve/email", url.Values{"email": {"eve2@example.com"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "还在的时候", html, `href="/u/eve"`)
	res, _ = e.do(admin, "POST", "/admin/users/delete", url.Values{"id": {id("eve")}}, nil)
	expect(t, res, http.StatusSeeOther)
	if res, _ = e.do(eve, "GET", "/settings", nil, nil); res.StatusCode == http.StatusOK {
		t.Fatal("删了以后应该退出登录")
	}
	if res, _ = e.do(admin, "GET", "/u/eve", nil, nil); res.StatusCode != http.StatusNotFound {
		t.Fatal("主页应该没了", res.StatusCode)
	}
	res, _ = e.do(admin, "POST", "/admin/users/delete", url.Values{}, nil)
	expect(t, res, http.StatusUnprocessableEntity)

	// 管理日志记着，名字不给链接：主页没了，名字被别人注册走了也不能链过去。他以前的那几条也一样。
	regUser(t, e, "eve")
	for page, list := range map[string]string{"/admin/log": `<ul class="card lg`, "/admin": `<ul class="ov-list ov-log`} {
		_, html = e.do(admin, "GET", page, nil, nil)
		_, html, _ = strings.Cut(html, list)
		html, _, _ = strings.Cut(html, `</section>`) // 概况下面还有"新用户"，重新注册的 eve 在那里
		contains(t, page, html, "删除账号", "eve", "空号二")
		notContains(t, page, html, `href="/u/eve"`)
	}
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
