package web_test

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

func TestRegisterModesWeb(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	ip := 0
	at := func() map[string]string {
		ip++
		return map[string]string{"X-Forwarded-For": "203.0.113." + strconv.Itoa(ip)}
	}
	signup := func(c *http.Client, name string, extra url.Values) (*http.Response, string) {
		t.Helper()
		f := url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-" + name}}
		for k, v := range extra {
			f[k] = v
		}
		return e.do(c, "POST", "/register", f, at())
	}
	where := func(res *http.Response) string { return res.Header.Get("Location") }
	inviteOf := func(name string) *int {
		t.Helper()
		return mustUser(t, e, name).InviteID
	}

	admin := e.client(false)
	if res, _ := signup(admin, "站长", nil); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("站长注册：%d", res.StatusCode)
	}
	member := e.client(false)
	signup(member, "路人", nil)
	boss := mustUser(t, e, "站长")

	// 只有管理员能进后台的"注册和邀请"。
	for _, p := range []struct{ method, path string }{
		{"GET", "/admin/invites"}, {"POST", "/admin/invites"}, {"POST", "/admin/invites/mode"}, {"POST", "/admin/invites/1/revoke"},
	} {
		if res, _ := e.do(member, p.method, p.path, url.Values{"count": {"1"}, "mode": {"closed"}}, nil); res.StatusCode != http.StatusForbidden {
			t.Errorf("普通用户 %s %s：%d", p.method, p.path, res.StatusCode)
		}
	}
	res, page := e.do(admin, "GET", "/admin/invites", nil, nil)
	expect(t, res, 200)
	contains(t, "后台邀请页", page, "注册和邀请", `value="open" checked`, "暂无邀请码", `href="/admin/invites" class="on"`)
	if _, page = e.do(admin, "GET", "/admin", nil, nil); !strings.Contains(page, `href="/admin/invites"`) {
		t.Error("后台导航里有注册和邀请")
	}

	// 生成：填错了原样放回去。
	res, page = e.do(admin, "POST", "/admin/invites", url.Values{"count": {"0"}, "max_uses": {"2"}, "days": {"0"}, "note": {"留着"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "生成数量不对", page, `class="has-err"`, "每次可生成 1 到 50 个", `name="count" type="number" inputmode="numeric" min="1" max="50" value="0"`, `value="留着"`, `name="days" type="number" inputmode="numeric" min="0" max="365" value="0"`)
	if res, page = e.do(admin, "POST", "/admin/invites", url.Values{"count": {"1"}, "max_uses": {"abc"}}, nil); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "每个邀请码可使用 1 到 1000 次") {
		t.Fatalf("次数不是数字：%d", res.StatusCode)
	}
	res, _ = e.do(admin, "POST", "/admin/invites", url.Values{"count": {"3"}, "max_uses": {"2"}, "days": {"7"}, "note": {"给新同事"}}, nil)
	if res.StatusCode != http.StatusSeeOther || where(res) != "/admin/invites?made=3" {
		t.Fatalf("生成三个：%d %s", res.StatusCode, where(res))
	}
	_, page = e.do(admin, "GET", "/admin/invites?made=3", nil, nil)
	rows, total, err := e.svc.Invites(ctx, boss, 1)
	if err != nil || total != 3 || len(rows) != 3 {
		t.Fatalf("邀请码：%v %d", err, total)
	}
	for _, r := range rows {
		contains(t, "刚生成的邀请链接", page, "/register?invite="+forum.FormatInvite(r.Code), `<code class="inv-code">`+forum.FormatInvite(r.Code)+"</code>")
	}
	contains(t, "刚生成的邀请链接", page, `id="inv-fresh-links"`, "inv-new-row", "给新同事", "0</b><span>/2", "剩余 7 天", "可用")
	if strings.Count(page, "inv-new-row") != 3 {
		t.Errorf("刚生成的三个标出来：%d", strings.Count(page, "inv-new-row"))
	}
	if _, page = e.do(admin, "GET", "/admin/invites", nil, nil); strings.Contains(page, "inv-fresh-links") {
		t.Error("不是刚生成完不显示链接框")
	}
	codeA, codeB, codeC := rows[0], rows[1], rows[2]

	// ---- 开放注册：带着邀请链接来的记下邀请码 ----
	guest := e.client(false)
	res, page = e.do(guest, "GET", "/register?invite="+url.QueryEscape(strings.ToLower(forum.FormatInvite(codeA.Code))), nil, nil)
	expect(t, res, 200)
	contains(t, "开放注册的邀请链接", page, "你已受邀注册", `<input type="hidden" name="invite" value="`+codeA.Code+`">`)
	if strings.Contains(page, `id="invite"`) {
		t.Error("开放注册不用填邀请码")
	}
	if !strings.Contains(res.Header.Get("Set-Cookie"), "invite="+codeA.Code) {
		t.Fatalf("邀请码记在 Cookie 里：%q", res.Header.Get("Set-Cookie"))
	}
	// 中途走开，回来注册页时表单里没带邀请码，用 Cookie 里的。
	res, _ = signup(guest, "被邀请的", nil)
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("带邀请码注册：%d", res.StatusCode)
	}
	if !strings.Contains(res.Header.Get("Set-Cookie"), "invite=;") {
		t.Errorf("注册完清掉邀请码：%q", res.Header.Values("Set-Cookie"))
	}
	if id := inviteOf("被邀请的"); id == nil || *id != codeA.ID {
		t.Fatalf("记下用的邀请码：%v", id)
	}
	// 开放注册时邀请码不对也不拦着。
	if res, _ = signup(e.client(false), "瞎填的", url.Values{"invite": {"NOPE-NOPE"}}); res.StatusCode != http.StatusSeeOther || inviteOf("瞎填的") != nil {
		t.Fatalf("开放注册填错邀请码：%d", res.StatusCode)
	}
	if id := inviteOf("路人"); id != nil {
		t.Fatal("没带邀请码的没有邀请码")
	}
	if _, page = e.do(admin, "GET", "/admin/invites", nil, nil); !strings.Contains(page, `href="/u/%E8%A2%AB%E9%82%80%E8%AF%B7%E7%9A%84" class="inv-user"`) {
		t.Errorf("列表里看得到谁用它注册的")
	}

	// ---- 凭邀请码 ----
	if res, page = e.do(admin, "POST", "/admin/invites/mode", url.Values{"mode": {"secret"}}, nil); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "请选择一种注册方式") {
		t.Fatalf("不认识的注册方式：%d", res.StatusCode)
	}
	res, _ = e.do(admin, "POST", "/admin/invites/mode", url.Values{"mode": {"invite"}}, nil)
	if where(res) != "/admin/invites?done=mode" {
		t.Fatalf("改成凭邀请码：%d %s", res.StatusCode, where(res))
	}
	if _, page = e.do(admin, "GET", "/admin/invites?done=mode", nil, nil); !strings.Contains(page, "注册方式已保存") || !strings.Contains(page, `value="invite" checked`) {
		t.Fatal("保存以后的提示和选中")
	}
	_, page = e.do(e.client(false), "GET", "/register", nil, nil)
	contains(t, "凭邀请码的注册页", page, "本站凭邀请码注册", `id="invite" name="invite"`, `placeholder="ABCDE-FGHJK" autofocus`)
	if res, page = signup(e.client(false), "没邀请码", nil); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "须填写邀请码才能注册") {
		t.Fatalf("没填邀请码：%d", res.StatusCode)
	}
	res, page = signup(e.client(false), "填错了", url.Values{"invite": {"abcde-23456"}})
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "邀请码不正确") || !strings.Contains(page, `value="ABCDE-23456"`) {
		t.Fatalf("邀请码不对：%d", res.StatusCode)
	}
	// 邀请链接带来的已经填好，用户名框先拿到焦点。
	g2 := e.client(false)
	_, page = e.do(g2, "GET", "/register?invite="+codeB.Code, nil, nil)
	contains(t, "带邀请码的注册页", page, `value="`+forum.FormatInvite(codeB.Code)+`"`, "已通过邀请链接自动填写", `autocomplete="username" autofocus`)
	if res, _ = signup(g2, "二号", url.Values{"invite": {strings.ToLower(forum.FormatInvite(codeB.Code))}}); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("凭邀请码注册：%d", res.StatusCode)
	}
	if id := inviteOf("二号"); id == nil || *id != codeB.ID {
		t.Fatal("凭邀请码注册记下邀请码")
	}
	signup(e.client(false), "三号", url.Values{"invite": {codeB.Code}})
	if res, page = signup(e.client(false), "四号", url.Values{"invite": {codeB.Code}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "该邀请码已用完") {
		t.Fatalf("用完的邀请码：%d", res.StatusCode)
	}
	if _, page = e.do(admin, "GET", "/admin/invites", nil, nil); !strings.Contains(page, "已用完") || !strings.Contains(page, "2</b><span>/2") {
		t.Error("用完的显示用完了")
	}

	// 作废：用 HTMX 提交时整页跳回来。
	res, _ = e.do(admin, "POST", "/admin/invites/"+strconv.Itoa(codeC.ID)+"/revoke", url.Values{}, map[string]string{"HX-Request": "true"})
	if res.Header.Get("HX-Redirect") != "/admin/invites?done=revoked" {
		t.Fatalf("作废：%d %q", res.StatusCode, res.Header.Get("HX-Redirect"))
	}
	if res, _ = e.do(admin, "POST", "/admin/invites/99999/revoke", url.Values{}, nil); res.StatusCode != http.StatusNotFound {
		t.Fatalf("作废不存在的：%d", res.StatusCode)
	}
	if res, page = signup(e.client(false), "五号", url.Values{"invite": {codeC.Code}}); res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "该邀请码已作废") {
		t.Fatalf("作废的邀请码：%d", res.StatusCode)
	}
	if _, page = e.do(admin, "GET", "/admin/invites?done=revoked", nil, nil); !strings.Contains(page, "邀请码已作废") || !strings.Contains(page, "inv-tag-revoked") {
		t.Error("作废以后的提示和标记")
	}

	// ---- 关闭注册：所有注册入口都藏起来 ----
	e.do(admin, "POST", "/admin/invites/mode", url.Values{"mode": {"closed"}}, nil)
	g3 := e.client(false)
	res, page = e.do(g3, "GET", "/register?invite="+codeA.Code, nil, nil)
	expect(t, res, 200)
	contains(t, "关闭注册的注册页", page, "暂时不开放注册", "邀请码须待重新开放注册后才能使用")
	if strings.Contains(page, `action="/register"`) || strings.Contains(page, `href="/register`) {
		t.Error("关闭注册时没有注册表单和注册链接")
	}
	for _, p := range []string{"/", "/login", "/t/1"} {
		if _, page = e.do(g3, "GET", p, nil, nil); strings.Contains(page, `href="/register`) {
			t.Errorf("%s 上还有注册链接", p)
		}
	}
	if _, page = e.do(member, "GET", "/", nil, nil); strings.Contains(page, "暂时不开放注册") {
		t.Error("登录了的人看不到注册的事")
	}
	if res, page = signup(g3, "六号", url.Values{"invite": {codeA.Code}}); res.StatusCode != http.StatusForbidden || !strings.Contains(page, "暂时不开放注册") {
		t.Fatalf("关闭时注册：%d", res.StatusCode)
	}
	// 已有的账号照常登录。
	res, _ = e.do(e.client(false), "POST", "/login", url.Values{"login": {"路人"}, "password": {"password-路人"}}, at())
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("关闭注册时登录：%d", res.StatusCode)
	}
}

func TestOAuthRegisterModes(t *testing.T) {
	t.Setenv("SUNKENSTAR_OAUTH_GITHUB_SECRET", "github-secret")
	e := newEnvArgs(t, "--base-url", "http://forum.test", "--oauth-github-id", "github-id")
	fake := newFakeOAuth(t)
	e.web.SetOAuthBase(fake.srv.URL)
	ctx := t.Context()
	at := func(ip string) map[string]string { return map[string]string{"X-Forwarded-For": ip} }
	where := func(res *http.Response) string { return res.Header.Get("Location") }
	// back 走一遍 GitHub 登录，返回回调跳到哪里。
	back := func(c *http.Client, id int, login, ip string) string {
		t.Helper()
		res, _ := e.do(c, "GET", "/oauth/github?next=%2Fb%2Ftalk", nil, at(ip))
		cb := fake.authorize(res.Header.Get("Location"), map[string]any{"id": id, "login": login},
			[]map[string]any{{"email": login + "@example.com", "primary": true, "verified": true}})
		res, _ = e.do(c, "GET", cb, nil, at(ip))
		return where(res)
	}

	e.do(e.client(false), "POST", "/register", url.Values{"username": {"站长"}, "email": {"boss@example.com"}, "password": {"password-boss"}}, at("198.51.102.1"))
	boss := mustUser(t, e, "站长")
	made, err := e.svc.CreateInvites(ctx, boss, forum.InviteInput{Count: 1, MaxUses: 5})
	if err != nil {
		t.Fatal(err)
	}
	code := made[0].Code

	// 凭邀请码：第三方注册页也要填邀请码，邀请链接带来的已经填好。
	if err := e.svc.SetRegisterMode(ctx, boss, forum.RegisterInvite); err != nil {
		t.Fatal(err)
	}
	octo := e.client(false)
	if to := back(octo, 7, "octo", "198.51.102.2"); to != "/oauth/signup" {
		t.Fatalf("凭邀请码时去注册页：%s", to)
	}
	_, page := e.do(octo, "GET", "/oauth/signup", nil, nil)
	contains(t, "第三方注册页", page, `id="invite" name="invite"`, `value=""`)
	if strings.Count(page, "autofocus") != 1 {
		t.Error("只有一个框拿焦点")
	}
	res, page := e.do(octo, "POST", "/oauth/signup", url.Values{"username": {"octo"}}, at("198.51.102.2"))
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(page, "须填写邀请码才能注册") || !strings.Contains(page, `value="octo"`) {
		t.Fatalf("没填邀请码：%d", res.StatusCode)
	}
	if res, _ = e.do(octo, "POST", "/oauth/signup", url.Values{"username": {"octo"}, "invite": {code}}, at("198.51.102.2")); where(res) != "/b/talk" {
		t.Fatalf("凭邀请码用 GitHub 注册：%d %s", res.StatusCode, where(res))
	}
	if id := mustUser(t, e, "octo").InviteID; id == nil || *id != made[0].ID {
		t.Fatal("第三方注册也记下邀请码")
	}
	cat := e.client(false)
	e.do(cat, "GET", "/register?invite="+code, nil, nil) // 先打开了邀请链接
	back(cat, 8, "cat", "198.51.102.3")
	if _, page = e.do(cat, "GET", "/oauth/signup", nil, nil); !strings.Contains(page, `value="`+forum.FormatInvite(code)+`"`) {
		t.Fatal("邀请链接带来的邀请码填在第三方注册页上")
	}

	// 关闭注册：没注册过的回登录页，绑定过的照常登录。
	if err := e.svc.SetRegisterMode(ctx, boss, forum.RegisterClosed); err != nil {
		t.Fatal(err)
	}
	// 填表的时候关了注册。
	res, _ = e.do(cat, "POST", "/oauth/signup", url.Values{"username": {"cat"}, "invite": {code}}, at("198.51.102.3"))
	if !strings.Contains(where(res), "e=closed") {
		t.Fatalf("填表时关了注册：%d %s", res.StatusCode, where(res))
	}
	to := back(e.client(false), 9, "newbie", "198.51.102.4")
	if !strings.HasPrefix(to, "/login?") || !strings.Contains(to, "e=closed") {
		t.Fatalf("关闭时没注册过的：%s", to)
	}
	if _, page = e.do(e.client(false), "GET", to, nil, nil); !strings.Contains(page, "已绑定的第三方账号仍可正常登录") {
		t.Error("登录页说明关闭了注册")
	}
	if to := back(e.client(false), 7, "octo", "198.51.102.5"); to != "/b/talk" {
		t.Fatalf("关闭时绑定过的照常登录：%s", to)
	}
	if _, page = e.do(e.client(false), "GET", "/register", nil, nil); strings.Contains(page, "oauth-btn") {
		t.Error("关闭注册时注册页没有第三方注册按钮")
	}
	if _, page = e.do(e.client(false), "GET", "/login", nil, nil); !strings.Contains(page, "oauth-btn") {
		t.Error("关闭注册时登录页还有第三方登录按钮")
	}
}
