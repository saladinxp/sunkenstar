package web_test

import (
	"encoding/json"
	"html"
	"io"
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
	bob := reg("bob")
	au := mustUser(t, e, "alice")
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
	contains(t, "发帖页", page, `data-uid="`+strconv.Itoa(au.ID)+`"`, `data-draft="new"`, `data-draft-note`, `data-draft-discard`, "丢弃草稿", "已恢复上次未发布的内容")
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {""}, "body": {"未填写标题"}}, nil)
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
	// alice 发帖回帖已经用完了频率额度（按人算），私信让 bob 发。
	dm := "dm-" + strconv.Itoa(au.ID)
	_, page = e.do(bob, "GET", "/messages/alice", nil, nil)
	contains(t, "私信页", page, `data-draft="`+dm+`"`, `data-draft-note`)
	res, _ = e.do(bob, "POST", "/messages/alice", url.Values{"body": {""}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	wantDone("私信出错", res, "")
	res, _ = e.do(bob, "POST", "/messages/alice", url.Values{"body": {"在吗"}}, nil)
	expect(t, res, http.StatusSeeOther)
	wantDone("私信成功", res, dm)
	res, _ = e.do(bob, "POST", "/messages/alice", url.Values{"body": {"再来一条"}}, hx)
	expect(t, res, http.StatusOK)
	wantDone("HTMX 私信成功", res, dm)

	// 别的页面（比如个人主页）不带这个 Cookie。
	res, _ = e.do(alice, "GET", "/u/bob", nil, nil)
	wantDone("个人主页", res, "")
}

// TestDraftSync 测存到服务器上的草稿：页面上带着、接口怎么回话、发出去以后删掉、没选要哪份就发出去时留着，草稿箱只有自己看得到。
func TestDraftSync(t *testing.T) {
	e := newEnv(t)
	reg := func(name string) *http.Client {
		c := e.client(false)
		res, _ := e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-" + name}}, nil)
		expect(t, res, http.StatusSeeOther)
		return c
	}
	reg("站长")
	alice, bob, guest := reg("alice"), reg("bob"), e.client(false)
	board := strconv.Itoa(boardBySlug(t, e, "chat").ID)
	tid := strconv.Itoa(e.postThread(bob, "处理他人的帖子", "内容"))
	key := "reply-" + tid

	type state struct {
		Rev string
		Age int64
		Now int64
		F   [][]any
	}
	parse := func(b string) (st state) {
		t.Helper()
		if err := json.Unmarshal([]byte(b), &st); err != nil {
			t.Fatalf("不是 JSON：%s", b)
		}
		return st
	}
	put := func(c *http.Client, key, body string, status int) string {
		t.Helper()
		res, err := c.Post(e.srv.URL+"/drafts/"+key, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != status {
			t.Fatalf("存 %s %s：%d %s，应为 %d", key, body, res.StatusCode, b, status)
		}
		return string(b)
	}
	// cloud 是页面上的表单带着的草稿
	cloud := func(page string) state {
		t.Helper()
		m := regexp.MustCompile(`data-draft-cloud="([^"]*)"`).FindStringSubmatch(page)
		if m == nil {
			t.Fatal("表单上没带草稿")
		}
		return parse(html.UnescapeString(m[1]))
	}

	// 没登录的
	put(guest, "new", `{"rev":"aaaaaaaa","base":[""],"f":[[0,"body","x"]]}`, http.StatusUnauthorized)
	res, _ := e.do(guest, "GET", "/drafts/new", nil, nil)
	expect(t, res, http.StatusUnauthorized)
	res, _ = e.do(alice, "GET", "/drafts/dm-1", nil, nil)
	expect(t, res, http.StatusNotFound)

	_, page := e.do(alice, "GET", "/t/"+tid, nil, nil)
	if st := cloud(page); st.Rev != "" || st.Now == 0 || len(st.F) != 0 {
		t.Fatalf("还没有草稿：%+v", st)
	}
	contains(t, "帖子页", page, "data-draft-sync")

	st := parse(put(alice, key, `{"rev":"aaaaaaaa","base":[""],"f":[[0,"body","写到\"一半\" <b>"],[0,"no_pics",true]]}`, http.StatusOK))
	if st.Rev != "aaaaaaaa" || len(st.F) != 0 {
		t.Fatalf("存好了：%+v", st)
	}
	_, page = e.do(alice, "GET", "/t/"+tid, nil, nil)
	if st = cloud(page); st.Rev != "aaaaaaaa" || len(st.F) != 2 || st.F[0][2] != `写到"一半" <b>` || st.F[1][2] != true {
		t.Fatalf("换台设备打开要带着：%+v", st)
	}
	_, page = e.do(bob, "GET", "/t/"+tid, nil, nil)
	if st = cloud(page); st.Rev != "" || strings.Contains(page, "一半") {
		t.Fatalf("别人的页面上不能有：%+v", st)
	}
	res, body := e.do(alice, "GET", "/drafts/"+key, nil, nil)
	expect(t, res, http.StatusOK)
	if st = parse(body); st.Rev != "aaaaaaaa" || st.F[0][1] != "body" {
		t.Fatalf("去问的时候：%+v", st)
	}

	// 对不上：回 409 和这里的那份，什么都不改
	if st = parse(put(alice, key, `{"rev":"bbbbbbbb","base":[""],"f":[[0,"body","另一台"]]}`, http.StatusConflict)); st.Rev != "aaaaaaaa" || st.F[0][2] != `写到"一半" <b>` {
		t.Fatalf("要把这里的给它：%+v", st)
	}
	put(alice, key, `{"rev":"bbbbbbbb","base":["aaaaaaaa"],"f":[[0,"body","另一台"]]}`, http.StatusOK)
	put(alice, key, `不是 JSON`, http.StatusBadRequest)
	put(alice, key, `{"rev":"短","base":["bbbbbbbb"],"f":[[0,"body","x"]]}`, http.StatusBadRequest)
	put(alice, "dm-1", `{"rev":"cccccccc","base":[""],"f":[[0,"body","私信"]]}`, http.StatusNotFound)
	put(alice, "reply-99999", `{"rev":"cccccccc","base":[""],"f":[[0,"body","x"]]}`, http.StatusNotFound)

	// 草稿箱
	put(alice, "new", `{"rev":"dddddddd","base":[""],"f":[[0,"board","`+board+`"],[0,"title","新帖标题"],[0,"body","新帖正文"]]}`, http.StatusOK)
	_, page = e.do(alice, "GET", "/u/alice?tab=drafts", nil, nil)
	contains(t, "草稿箱", page, "新帖标题", "新帖正文", "处理他人的帖子", "另一台", `href="/t/`+tid+`#reply"`, `href="/new"`, `action="/drafts/`+key+`/drop"`, `<meta name="robots" content="noindex`)
	if n := strings.Count(page, `<a class="board-tag`); n != 2 {
		t.Fatalf("新帖、回复都要有版块标签，有 %d 个", n)
	}
	for who, c := range map[string]*http.Client{"bob": bob, "游客": guest} {
		if _, page = e.do(c, "GET", "/u/alice?tab=drafts", nil, nil); strings.Contains(page, "新帖正文") || strings.Contains(page, "tab=drafts\"") {
			t.Fatal(who + "看到了别人的草稿箱")
		}
	}
	res, _ = e.do(bob, "POST", "/drafts/"+key+"/drop", url.Values{}, nil)
	expect(t, res, http.StatusSeeOther)
	if _, page = e.do(alice, "GET", "/u/alice?tab=drafts", nil, nil); !strings.Contains(page, "另一台") {
		t.Fatal("别人能删我的草稿")
	}
	res, _ = e.do(alice, "POST", "/drafts/new/drop", url.Values{}, nil)
	expect(t, res, http.StatusSeeOther)
	if to := res.Header.Get("Location"); to != "/u/alice?tab=drafts" || res.Cookies()[0].Value != "new" {
		t.Fatalf("删掉以后回草稿箱，这台设备上的也删：%s %v", to, res.Cookies())
	}
	if _, page = e.do(alice, "GET", "/u/alice?tab=drafts", nil, nil); strings.Contains(page, "新帖正文") {
		t.Fatal("没删掉")
	}

	// 发的时候出错：草稿留着，页面说这是带回来的
	res, page = e.do(alice, "POST", "/t/"+tid+"/reply", url.Values{"body": {strings.Repeat("长", 20001)}, "page": {"1"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "出错重新显示", page, "data-draft-back")
	if st = cloud(page); st.Rev != "bbbbbbbb" {
		t.Fatalf("出错了草稿要留着：%+v", st)
	}
	if _, page = e.do(alice, "GET", "/t/"+tid, nil, nil); strings.Contains(page, "data-draft-back") {
		t.Fatal("平时打开不是带回来的")
	}

	// 别处有一份更新的、还没选就发出去了：那一份留着
	res, _ = e.do(alice, "POST", "/t/"+tid+"/reply", url.Values{"body": {"先发了"}, "page": {"1"}, "draft_keep": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if _, body = e.do(alice, "GET", "/drafts/"+key, nil, nil); parse(body).Rev != "bbbbbbbb" {
		t.Fatalf("没留着：%s", body)
	}
	// 平时发出去就删
	res, _ = e.do(alice, "POST", "/t/"+tid+"/reply", url.Values{"body": {"重新发送"}, "page": {"1"}}, map[string]string{"HX-Request": "true"})
	expect(t, res, http.StatusOK)
	if _, body = e.do(alice, "GET", "/drafts/"+key, nil, nil); parse(body).Rev != "" {
		t.Fatalf("发出去了还在：%s", body)
	}
	put(alice, "new", `{"rev":"eeeeeeee","base":[""],"f":[[0,"body","新帖"]]}`, http.StatusOK)
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"已发送"}, "body": {"新帖"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if _, body = e.do(alice, "GET", "/drafts/new", nil, nil); parse(body).Rev != "" {
		t.Fatalf("新帖发出去了还在：%s", body)
	}
}
