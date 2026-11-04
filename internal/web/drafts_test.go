package web_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestDraftSignals 测草稿自动保存在服务器这边的部分：发帖、回帖（普通提交和 HTMX）、编辑、发私信成功以后
// 带一个 draft_done Cookie 告诉页面脚本删哪份草稿，出错重新显示表单时不带（草稿要留着）；
// 四个表单上有草稿的名字和提示条，登录以后 body 上有用户编号（草稿按账号分开存），游客没有。
func TestDraftSignals(t *testing.T) {
	e := newEnv(t)
	hx := map[string]string{"HX-Request": "true"}
	reg := func(name string) *http.Client {
		c := e.client(false)
		res, _ := e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-" + name}}, nil)
		expect(t, res, http.StatusSeeOther)
		return c
	}
	reg("站长")
	alice, guest := reg("alice"), e.client(false)
	reg("bob")
	au, bu := mustUser(t, e, "alice"), mustUser(t, e, "bob")
	board := strconv.Itoa(boardBySlug(t, e, "chat").ID)

	// done 取出响应里的 draft_done Cookie；没有就是空串。
	done := func(res *http.Response) string {
		t.Helper()
		for _, c := range res.Cookies() {
			if c.Name != "draft_done" {
				continue
			}
			if c.Path != "/" || c.MaxAge != 60 || c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
				t.Fatalf("draft_done Cookie 的属性不对（脚本要能读到，一分钟过期）：%+v", c)
			}
			return c.Value
		}
		return ""
	}
	wantDone := func(what string, res *http.Response, want string) {
		t.Helper()
		if got := done(res); got != want {
			t.Fatalf("%s：draft_done 是 %q，应为 %q", what, got, want)
		}
	}

	// 游客的 body 上没有用户编号，页面上也没有草稿表单。
	_, page := e.do(guest, "GET", "/", nil, nil)
	if strings.Contains(page, "data-uid=") || strings.Contains(page, "data-draft=") {
		t.Fatal("游客的页面上不该有 data-uid 和草稿表单")
	}

	// ---- 发新帖 ----
	_, page = e.do(alice, "GET", "/new", nil, nil)
	contains(t, "发帖页", page, `data-uid="`+strconv.Itoa(au.ID)+`"`, `data-draft="new"`, `data-draft-note`, `data-draft-discard`, "丢弃草稿", "已恢复上次没发出去的内容")
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {""}, "body": {"没写标题"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	wantDone("发帖出错", res, "")
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"草稿测试"}, "body": {"一楼"}}, nil)
	expect(t, res, http.StatusSeeOther)
	wantDone("发帖成功", res, "new")
	m := regexp.MustCompile(`^/t/(\d+)`).FindStringSubmatch(res.Header.Get("Location"))
	if m == nil {
		t.Fatalf("发帖以后跳到哪了：%q", res.Header.Get("Location"))
	}
	tid := m[1]
	threadPath := "/t/" + tid

	// ---- 回帖 ----
	_, page = e.do(alice, "GET", threadPath, nil, nil)
	contains(t, "帖子页的回复框", page, `data-draft="reply-`+tid+`"`, `data-draft-note`)
	res, _ = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"  "}, "page": {"1"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	wantDone("回帖出错", res, "")
	res, _ = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"  "}, "page": {"1"}}, hx)
	wantDone("HTMX 回帖出错", res, "")
	res, _ = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"沙发"}, "page": {"1"}}, hx)
	expect(t, res, http.StatusOK)
	wantDone("HTMX 回帖成功", res, "reply-"+tid)
	res, _ = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"板凳"}, "page": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	wantDone("普通回帖成功", res, "reply-"+tid)

	// ---- 编辑 ----
	m = regexp.MustCompile(`href="/p/(\d+)/edit"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatal("帖子页上找不到编辑一楼的链接")
	}
	pid := m[1]
	_, page = e.do(alice, "GET", "/p/"+pid+"/edit", nil, nil)
	contains(t, "编辑页", page, `data-draft="edit-`+pid+`"`, `data-draft-note`)
	res, _ = e.do(alice, "POST", "/p/"+pid+"/edit", url.Values{"title": {"草稿测试"}, "body": {""}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	wantDone("编辑出错", res, "")
	res, _ = e.do(alice, "POST", "/p/"+pid+"/edit", url.Values{"title": {"草稿测试"}, "body": {"一楼改过了"}}, nil)
	expect(t, res, http.StatusSeeOther)
	wantDone("编辑成功", res, "edit-"+pid)

	// ---- 私信：草稿按对方的编号分，不按名字（改名以后还认得） ----
	// 发帖回帖已经用完了这个地址的频率额度，私信换个地址发。
	dm := "dm-" + strconv.Itoa(bu.ID)
	ip := map[string]string{"X-Forwarded-For": "198.51.100.7"}
	hxIP := map[string]string{"HX-Request": "true", "X-Forwarded-For": "198.51.100.7"}
	_, page = e.do(alice, "GET", "/messages/bob", nil, nil)
	contains(t, "私信页", page, `data-draft="`+dm+`"`, `data-draft-note`)
	res, _ = e.do(alice, "POST", "/messages/bob", url.Values{"body": {""}}, ip)
	expect(t, res, http.StatusUnprocessableEntity)
	wantDone("私信出错", res, "")
	res, _ = e.do(alice, "POST", "/messages/bob", url.Values{"body": {"在吗"}}, ip)
	expect(t, res, http.StatusSeeOther)
	wantDone("私信成功", res, dm)
	res, _ = e.do(alice, "POST", "/messages/bob", url.Values{"body": {"再来一条"}}, hxIP)
	expect(t, res, http.StatusOK)
	wantDone("HTMX 私信成功", res, dm)

	// 别的页面（比如个人主页）不带这个 Cookie。
	res, _ = e.do(alice, "GET", "/u/bob", nil, nil)
	wantDone("个人主页", res, "")
}
