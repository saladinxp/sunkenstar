package web_test

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// regUser 注册一个人，返回登录着的浏览器。
func regUser(t *testing.T, e *env, name string) *http.Client {
	t.Helper()
	c := e.client(false)
	res, _ := e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-" + name}}, map[string]string{"X-Forwarded-For": "198.51.100." + strconv.Itoa(len(name))})
	expect(t, res, http.StatusSeeOther)
	return c
}

// TestExportWeb 测设置页"我的数据"：按钮在、下载到的是 ZIP、文件名、没登录不能下、按人限次数、临时文件删掉了。
func TestExportWeb(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	a := mustUser(t, e, "alice")

	res, html := e.do(alice, "GET", "/settings/data", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "设置页的我的数据", html, `id="data"`, `action="/settings/export"`, "我的数据", "打包下载", "messages")

	res, body := e.do(alice, "POST", "/settings/export", url.Values{}, nil)
	expect(t, res, http.StatusOK)
	if ct := res.Header.Get("Content-Type"); ct != "application/zip" {
		t.Fatalf("Content-Type = %q", ct)
	}
	cd := res.Header.Get("Content-Disposition")
	if !regexp.MustCompile(`^attachment; filename="sunkenstar-data-` + strconv.Itoa(a.ID) + `-\d{8}\.zip"$`).MatchString(cd) {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", res.Header.Get("Cache-Control"))
	}
	zr, err := zip.NewReader(bytes.NewReader([]byte(body)), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	var account string
	for _, f := range zr.File {
		if f.Name == "account.json" {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			account = string(b)
		}
	}
	if !strings.Contains(account, `"username": "alice"`) || strings.Contains(account, a.PasswordHash) {
		t.Fatalf("account.json = %s", account)
	}

	// 没登录：去登录。
	res, _ = e.do(e.client(false), "POST", "/settings/export", url.Values{}, nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatalf("guest export: %d %s", res.StatusCode, res.Header.Get("Location"))
	}

	// 按人算次数：一共能连着下 3 次，第 4 次回到设置页说太频繁了；换个 IP 也一样。
	for range 2 {
		res, _ = e.do(alice, "POST", "/settings/export", url.Values{}, nil)
		expect(t, res, http.StatusOK)
	}
	res, html = e.do(alice, "POST", "/settings/export", url.Values{}, map[string]string{"X-Forwarded-For": "192.0.2.99"})
	expect(t, res, http.StatusTooManyRequests)
	contains(t, "太频繁", html, "打包过于频繁", `id="data"`)

	// 临时文件都删掉了。
	ents, err := os.ReadDir(e.cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, de := range ents {
		if strings.HasPrefix(de.Name(), ".export-") {
			t.Fatalf("临时文件没删：%s", de.Name())
		}
	}
}

// TestDeleteAccountWeb 测网页上的注销：设置页有这一节、填错了留在设置页、注销以后退出登录到告别页，
// 帖子里显示"已注销用户"、个人主页 410、私信页能看不能发、管理员唯一时不让注销。
func TestDeleteAccountWeb(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	bob := regUser(t, e, "bob")
	a := mustUser(t, e, "alice")

	// alice 发个帖子，给 bob 发条私信。
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {"1"}, "title": {"alice 的告别帖"}, "body": {"写点什么留个念想"}}, nil)
	expect(t, res, http.StatusSeeOther)
	thread := res.Header.Get("Location")
	res, _ = e.do(alice, "POST", "/messages/bob", url.Values{"body": {"有空一起吃饭"}}, nil)
	expect(t, res, http.StatusSeeOther)

	res, html := e.do(alice, "GET", "/settings/data", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "设置页的注销", html, `id="delete"`, `action="/settings/delete"`, "注销账号", "输入你的用户名 alice 确认", `name="password"`)

	// 名字填错：422，留在设置页，确认框是展开的。
	res, html = e.do(alice, "POST", "/settings/delete", url.Values{"confirm": {"bob"}, "password": {"password-alice"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "名字不对", html, "输入的用户名不正确", `class="del-open" open`)
	// 唯一的管理员不能注销。
	res, html = e.do(admin, "POST", "/settings/delete", url.Values{"confirm": {"站长"}, "password": {"password-站长"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "唯一管理员", html, "你是本站唯一的管理员")

	// 注销：跳到告别页，登录 Cookie 清掉。
	res, _ = e.do(alice, "POST", "/settings/delete", url.Values{"confirm": {"Alice"}, "password": {"password-alice"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if res.Header.Get("Location") != "/goodbye" {
		t.Fatalf("Location = %q", res.Header.Get("Location"))
	}
	res, html = e.do(alice, "GET", "/goodbye", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "告别页", html, "账号已注销", "感谢你在本站度过的时光", `name="robots" content="noindex`)
	res, _ = e.do(alice, "GET", "/settings", nil, nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("still logged in after delete: %d", res.StatusCode)
	}
	if !strings.Contains(e.logs.String(), "注销账号") || strings.Contains(e.logs.String(), "alice@example.com") {
		t.Fatalf("log: %s", e.logs.String())
	}

	// 帖子还在，作者是"已注销用户"，不链到主页。
	gone := "deleted-" + strconv.Itoa(a.ID)
	res, html = e.do(bob, "GET", thread, nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "帖子里的作者", html, "alice 的告别帖", "已注销用户", "av-gone")
	if strings.Contains(html, `href="/u/`+gone) || strings.Contains(html, `href="/u/alice"`) {
		t.Fatalf("帖子页还链到注销了的人")
	}
	// 个人主页 410。
	res, html = e.do(bob, "GET", "/u/"+gone, nil, nil)
	expect(t, res, http.StatusGone)
	contains(t, "注销了的主页", html, "该账号已注销")
	res, _ = e.do(bob, "GET", "/u/alice", nil, nil)
	expect(t, res, http.StatusNotFound)
	// 私信：列表里显示"已注销用户"，对话还能看，不能再发。
	res, html = e.do(bob, "GET", "/messages", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "私信列表", html, "已注销用户")
	res, html = e.do(bob, "GET", "/messages/"+gone, nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "和注销了的人的对话", html, "有空一起吃饭", "已注销用户", "对方已注销账号，无法再发送私信")
	if strings.Contains(html, `id="dm-body"`) {
		t.Fatal("还显示了输入框")
	}
	res, _ = e.do(bob, "POST", "/messages/"+gone, url.Values{"body": {"在吗"}}, nil)
	if res.StatusCode < 400 {
		t.Fatalf("message to deleted user: %d", res.StatusCode)
	}
	// 关注注销了的人：当作不存在。
	res, _ = e.do(bob, "POST", "/u/"+gone+"/follow", url.Values{}, nil)
	if res.StatusCode != http.StatusGone {
		t.Fatalf("follow deleted user: %d", res.StatusCode)
	}
	// 原来的名字可以重新注册。
	regUser(t, e, "alice")
}

// TestPoliciesWeb 测隐私政策和用户协议：默认文本带站名、页脚和注册页有链接、后台能改能清空、
// 只有管理员能改、英文界面用英文的默认文本。
func TestPoliciesWeb(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	guest := e.client(false)

	res, html := e.do(guest, "GET", "/privacy", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "默认隐私政策", html, "隐私政策", "我们存储的信息", "这是沉星自带的默认文本", `href="/terms"`, `rel="canonical"`)
	if strings.Contains(html, `href="/admin/policies"`) {
		t.Fatal("游客看到了后台链接")
	}
	res, html = e.do(guest, "GET", "/terms", nil, map[string]string{"Accept-Language": "en"})
	expect(t, res, http.StatusOK)
	contains(t, "英文用户协议", html, "Terms of use", "Welcome to", "Your account")

	// 页脚和注册页。
	res, html = e.do(guest, "GET", "/register", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "注册页", html, "注册即表示你同意", `class="foot-links"`, `href="/privacy"`)

	// 管理员在页面上看到去后台的链接；后台能改。
	res, html = e.do(admin, "GET", "/privacy", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "管理员看条款页", html, `href="/admin/policies"`)
	res, html = e.do(admin, "GET", "/admin/policies", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "后台条款页", html, "隐私和条款", `action="/admin/policies/privacy"`, `action="/admin/policies/terms"`, "使用默认文本",
		`data-fill="#policy-privacy"`, "基于默认文本编写", "我们存储的信息")

	res, _ = e.do(admin, "POST", "/admin/policies/privacy", url.Values{"body": {"## 我们自己的规矩\n\n只存**必要**的东西。<script>alert(1)</script>"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/admin/policies?saved=privacy#privacy" {
		t.Fatalf("Location = %q", loc)
	}
	res, html = e.do(admin, "GET", "/admin/policies?saved=privacy", nil, nil)
	contains(t, "保存以后", html, "已保存。", "已自定义", "我们自己的规矩")
	res, html = e.do(guest, "GET", "/privacy", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "自己写的隐私政策", html, "<h2", "我们自己的规矩", "<strong>必要</strong>")
	if strings.Contains(html, "<script>alert") || strings.Contains(html, "我们存储的信息") || strings.Contains(html, "这是沉星自带的默认文本") {
		t.Fatal("自己写的条款没换掉默认文本，或者原样输出了 HTML")
	}

	// 太长：422，填的内容留着。
	res, html = e.do(admin, "POST", "/admin/policies/terms", url.Values{"body": {strings.Repeat("长", 20001)}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "太长", html, "内容过长，最多 20000 字", "长长长长")
	// 清空回到默认文本。
	res, _ = e.do(admin, "POST", "/admin/policies/privacy", url.Values{"body": {""}}, nil)
	expect(t, res, http.StatusSeeOther)
	res, html = e.do(guest, "GET", "/privacy", nil, nil)
	contains(t, "清空以后", html, "我们存储的信息")

	// 普通用户进不了后台，也改不了；不存在的页面 404。
	res, _ = e.do(alice, "GET", "/admin/policies", nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(alice, "POST", "/admin/policies/privacy", url.Values{"body": {"x"}}, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(admin, "POST", "/admin/policies/cookies", url.Values{"body": {"x"}}, nil)
	expect(t, res, http.StatusNotFound)
}

// 打包下载不受服务器给普通请求的写超时限制：传过很多图的人，一分钟下不完。
func TestExportSlow(t *testing.T) {
	e := newEnv(t)
	alice := regUser(t, e, "alice")
	srv := httptest.NewUnstartedServer(e.web)
	srv.Config.WriteTimeout = time.Millisecond // 查数据库、打包肯定不止这么久
	srv.Start()
	defer srv.Close()
	req, _ := http.NewRequest("POST", srv.URL+"/settings/export", nil)
	home, _ := url.Parse(e.srv.URL)
	for _, c := range alice.Jar.Cookies(home) {
		req.AddCookie(c)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatal(res.StatusCode, err)
	}
	if _, err := zip.NewReader(bytes.NewReader(body), int64(len(body))); err != nil {
		t.Error("下到的包打不开：", err)
	}
}

// 注销了的人在版务、流水、编辑历史、引用里也写"已注销用户"，不露出内部的名字（deleted-编号），不链到 410 的主页。
func TestGoneNames(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	admin, mod := regUser(t, e, "站长"), regUser(t, e, "moddy")
	bob, dave := regUser(t, e, "bob"), regUser(t, e, "dave")
	regUser(t, e, "carol")
	boss, m := mustUser(t, e, "站长"), mustUser(t, e, "moddy")
	if _, err := e.svc.SetRole(ctx, boss, m.ID, user.RoleModerator); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AdjustCoins(ctx, boss, m.ID, 50, "测试"); err != nil {
		t.Fatal(err)
	}
	hole, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Color: "plum", Anonymous: true})
	if err != nil {
		t.Fatal(err)
	}
	do := func(c *http.Client, path string, form url.Values) string {
		t.Helper()
		res, html := e.do(c, "POST", path, form, nil)
		if res.StatusCode >= 400 {
			t.Fatalf("%s：%d %.300s", path, res.StatusCode, html)
		}
		return res.Header.Get("Location")
	}
	th, err := e.svc.CreateThread(ctx, mustUser(t, e, "bob"), 1, "bob 的帖子", "原来的正文")
	if err != nil {
		t.Fatal(err)
	}
	rp, err := e.svc.Reply(ctx, mustUser(t, e, "dave"), th.ID, "dave 说的话", 0)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := e.svc.CreateThread(ctx, mustUser(t, e, "dave"), hole.ID, "树洞里的话", "谁也别告诉")
	if err != nil {
		t.Fatal(err)
	}
	op := "/p/" + strconv.Itoa(e.svc.DB().Post.Query().Where(post.ThreadID(th.ID), post.Floor(1)).OnlyIDX(ctx))
	do(mod, op+"/edit", url.Values{"title": {"bob 的帖子"}, "body": {"版主改过的正文"}})
	do(mod, op+"/tip", url.Values{"amount": {"5"}})
	do(mod, "/p/"+strconv.Itoa(rp.ID)+"/report", url.Values{"reason": {"spam"}})
	do(dave, op+"/report", url.Values{"reason": {"spam"}})
	do(mod, "/u/carol/restrict", url.Values{"kind": {"mute"}, "duration": {"7d"}, "reason": {"刷屏"}})
	for _, x := range []struct {
		c    *http.Client
		name string
	}{{mod, "moddy"}, {dave, "dave"}} {
		do(x.c, "/settings/delete", url.Values{"confirm": {x.name}, "password": {"password-" + x.name}})
	}

	tp := "/t/" + strconv.Itoa(th.ID)
	for _, x := range []struct {
		name, path string
		c          *http.Client
	}{
		{"编辑历史", op + "/history", bob},
		{"帖子页", tp, bob},
		{"星砂流水", "/wallet", bob},
		{"举报", "/admin/reports", admin},
		{"封禁名单", "/admin/bans", admin},
		{"管理日志", "/admin/log", admin},
		{"被禁言的人的主页", "/u/carol", admin},
		{"匿名帖", "/t/" + strconv.Itoa(secret.ID), admin},
	} {
		res, html := e.do(x.c, "GET", x.path, nil, nil)
		expect(t, res, http.StatusOK)
		contains(t, x.name, html, "已注销用户")
		if i := strings.Index(html, "deleted-"); i >= 0 {
			t.Errorf("%s里露出了内部的名字：%s", x.name, html[max(0, i-120):min(len(html), i+60)])
		}
	}
	// 注销了的作者没什么可处理的；名字和后面的字之间要空开
	_, html := e.do(admin, "GET", "/admin/reports", nil, nil)
	if !regexp.MustCompile(`已注销用户</span>\s+<span class="muted">广告`).MatchString(html) {
		t.Error("举报人和理由连在一起了")
	}
	if n := strings.Count(html, "#ban"); n != 1 || !strings.Contains(html, "/u/bob#ban") {
		t.Errorf("只有 bob 还在，处理作者的链接有 %d 个", n)
	}
	_, html = e.do(admin, "GET", "/u/carol", nil, nil)
	if !regexp.MustCompile(`已注销用户</span>\s+<span class="muted">·`).MatchString(html) {
		t.Error("处理人和时间连在一起了")
	}
}
