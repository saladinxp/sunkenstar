package web_test

import (
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// 后台"欢迎私信"：写好的话、预览、先发给自己、打开、新来的人收到、回了数得到、关掉。
func TestWelcomePages(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	admin, bob := e.signup(t, "alice"), e.signup(t, "bob")
	for _, c := range []struct{ method, path string }{{"GET", "/admin/welcome"}, {"POST", "/admin/welcome"}, {"POST", "/admin/welcome/preview"}} {
		res, _ := e.do(bob, c.method, c.path, nil, nil)
		expect(t, res, http.StatusForbidden)
	}
	res, page := e.do(admin, "GET", "/admin/welcome", nil, nil)
	expect(t, res, 200)
	contains(t, "没存过时", page, "你好 {名字}，我是站长alice，欢迎来到{站名}。", "你好 小鱼干，我是站长alice", "](/b/", `value="verified" checked`, `value="on" aria-checked="false"`, "当前注册无需验证邮箱", `<span class="badge">管理员</span>`)

	form := url.Values{"from": {"bob"}, "when": {"join"}, "body": {"嗨 {名字} <b>x</b>"}, "do": {"on"}}
	res, page = e.do(admin, "POST", "/admin/welcome", form, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "bob 不是版主", page, "须填写一位可以发言的版主或管理员", "嗨 {名字} &lt;b&gt;x&lt;/b&gt;", `value="on" aria-checked="false"`)
	res, page = e.do(admin, "POST", "/admin/welcome/preview", url.Values{"from": {"nobody"}, "when": {"join"}, "body": {"**嗨** {名字}"}}, map[string]string{"HX-Request": "true"})
	expect(t, res, 200)
	contains(t, "预览", page, "<strong>嗨</strong> 小鱼干", "尚未填写发送人", `id="sx-face" class="av av-gone"`, `hx-swap-oob="true"`)
	notContains(t, "预览只有两块", page, "<html", "admin-wrap")

	// 先发给自己看看，不保存
	form.Set("from", "alice")
	form.Set("do", "test")
	res, page = e.do(admin, "POST", "/admin/welcome", form, nil)
	expect(t, res, 200)
	contains(t, "发给自己了", page, "已发送给你自己", `href="/messages/alice"`, "嗨 {名字}", `value="on" aria-checked="false"`)
	_, page = e.do(admin, "GET", "/messages", nil, nil)
	contains(t, "自己的私信", page, `href="/messages/alice"`, "dm-conv-new")
	res, page = e.do(admin, "GET", "/messages/alice", nil, nil)
	expect(t, res, 200)
	contains(t, "自己的对话", page, "嗨 alice", "dm-theirs", "这是发送给你自己的预览")
	notContains(t, "自己的对话", page, `id="dm-body"`, "dm-mine")
	res, _ = e.do(admin, "POST", "/messages/alice", url.Values{"body": {"自言自语"}}, nil)
	expect(t, res, 200) // 跳回列表
	if n := e.svc.DB().Message.Query().CountX(ctx); n != 1 {
		t.Errorf("有 %d 条私信", n)
	}
	res, _ = e.do(admin, "POST", "/messages/alice/clear", url.Values{}, nil)
	expect(t, res, 200)
	_, page = e.do(admin, "GET", "/messages", nil, nil)
	notContains(t, "删掉以后", page, `href="/messages/alice"`)

	// 没打开时注册的人收不到
	eve := e.signup(t, "eve")
	_, page = e.do(eve, "GET", "/messages", nil, nil)
	notContains(t, "没打开", page, "alice")
	form.Set("do", "on")
	res, page = e.do(admin, "POST", "/admin/welcome", form, nil)
	expect(t, res, 200)
	contains(t, "打开了", page, "已开启。此后注册的用户会收到", `value="off" aria-checked="true"`)
	carol := e.signup(t, "carol")
	_, page = e.do(carol, "GET", "/messages", nil, nil)
	contains(t, "新来的人", page, `href="/messages/alice"`, "嗨 carol", "dm-conv-new")
	_, page = e.do(admin, "GET", "/messages", nil, nil)
	notContains(t, "站长的收件箱", page, "carol")
	res, _ = e.do(carol, "POST", "/messages/alice", url.Values{"body": {"谢谢"}}, nil)
	expect(t, res, 200)
	_, page = e.do(admin, "GET", "/messages", nil, nil)
	contains(t, "回了以后", page, `href="/messages/carol"`, "谢谢")
	// 站长添加的人也有
	res, _ = e.do(admin, "POST", "/admin/users/add", url.Values{"username": {"dave"}, "email": {"dave@example.com"}}, nil)
	expect(t, res, 200)
	_, page = e.do(admin, "GET", "/admin/welcome", nil, nil)
	contains(t, "数字", page, "<dd>2</dd>", "<dd>1</dd>")

	// 保存不动开关；日志里有
	form.Set("do", "save")
	form.Set("body", "换一句 {站名}")
	res, page = e.do(admin, "POST", "/admin/welcome", form, nil)
	expect(t, res, 200)
	contains(t, "保存", page, "已保存并生效。", "换一句 {站名}", `aria-checked="true"`)
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "日志", page, "欢迎私信", "欢迎私信的内容", "欢迎私信的发送时机", "注册后立即发送")

	// 用来发的人不是管理员了：页面上说一声，还关得掉
	e.svc.DB().User.Update().Where(user.Username("bob")).SetRole(user.RoleModerator).ExecX(ctx)
	form.Set("from", "bob")
	res, _ = e.do(admin, "POST", "/admin/welcome", form, nil)
	expect(t, res, 200)
	e.svc.DB().User.Update().Where(user.Username("bob")).SetRole(user.RoleMember).ExecX(ctx)
	_, page = e.do(admin, "GET", "/admin/welcome", nil, nil)
	contains(t, "发不了", page, "当前已暂停发送", `value="bob"`)
	form.Set("do", "off")
	form.Set("body", "")
	res, page = e.do(admin, "POST", "/admin/welcome", form, nil)
	expect(t, res, 200)
	contains(t, "关掉", page, "已关闭，不再发送", `value="on" aria-checked="false"`)
	if set, err := e.svc.WelcomeSettings(ctx); err != nil || set.On || set.Body != "换一句 {站名}" {
		t.Errorf("关掉以后：%+v %v", set, err)
	}
}

// 选了验证了邮箱再发的，注册时没有，站长标成验证过了就发。
func TestWelcomeAfterVerify(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	admin := e.signup(t, "alice")
	e.svc.VerifyEmail.Store(true)
	boss := e.svc.DB().User.Query().Where(user.Username("alice")).OnlyX(ctx)
	if err := e.svc.SetWelcome(ctx, boss, forum.WelcomeInput{From: "alice", When: forum.WelcomeVerified, Body: "你好 {名字}"}, true); err != nil {
		t.Fatal(err)
	}
	bob, eve := e.signup(t, "bob"), e.signup(t, "eve")
	_, page := e.do(bob, "GET", "/messages", nil, nil)
	notContains(t, "还没验证", page, "你好 bob")
	res, _ := e.do(admin, "POST", "/u/bob/verify", url.Values{}, nil)
	expect(t, res, 200)
	_, page = e.do(bob, "GET", "/messages", nil, nil)
	contains(t, "验证了", page, "你好 bob")
	id := e.svc.DB().User.Query().Where(user.Username("eve")).OnlyIDX(ctx)
	res, _ = e.do(admin, "POST", "/admin/users", url.Values{"id": {strconv.Itoa(id)}, "action": {"verify"}}, nil)
	expect(t, res, 200)
	_, page = e.do(eve, "GET", "/messages", nil, nil)
	contains(t, "成批验证了", page, "你好 eve")
}
