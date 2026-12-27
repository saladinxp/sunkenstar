package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

// 改用户名的几页：自己改、边填边查、站长替人改、老地址转过去、主页上的"原来叫"。
func TestRenamePages(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	admin, amy, guest := e.signup(t, "alice"), e.signup(t, "amy"), e.client(false)
	e.signup(t, "bob")

	_, page := e.do(amy, "GET", "/settings", nil, nil)
	contains(t, "账号设置", page, `href="/settings/username"`)
	_, page = e.do(amy, "GET", "/settings/username", nil, nil)
	contains(t, "改名页", page, "现在的名字", "90 天里只能改一次", "amy 给你留着", `action="/settings/username"`)
	for name, want := range map[string]string{"小艾": "能用", "bob": "已经有人用了", "a b": "只能用文字", "客服": "这个用户名不能用"} {
		_, part := e.do(amy, "GET", "/settings/username/check?username="+url.QueryEscape(name), nil, nil)
		contains(t, "边填边查 "+name, part, want, `hx-swap-oob="true"`)
		if strings.Contains(part, "<html") {
			t.Error("应该只回一小段")
		}
	}
	res, page := e.do(amy, "POST", "/settings/username", url.Values{"username": {"bob"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "撞名", page, "已经有人用了", `value="bob"`)
	res, page = e.do(amy, "POST", "/settings/username", url.Values{"username": {"小艾"}}, nil)
	expect(t, res, 200)
	contains(t, "改好了", page, "你现在叫 小艾", "以后才能再改")
	notContains(t, "没到时间不摆输入框", page, `name="username"`)
	_, page = e.do(amy, "GET", "/settings", nil, nil)
	contains(t, "设置里写着什么时候能再改", page, "以后能再改")

	res, _ = e.do(guest, "GET", "/u/AMY?tab=replies", nil, nil)
	if res.StatusCode != http.StatusMovedPermanently || res.Header.Get("Location") != "/u/%E5%B0%8F%E8%89%BE?tab=replies" || res.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("老地址：%d %q %q", res.StatusCode, res.Header.Get("Location"), res.Header.Get("Cache-Control"))
	}
	res, page = e.do(guest, "GET", "/u/小艾", nil, nil)
	expect(t, res, 200)
	contains(t, "主页", page, "原来叫 amy")

	// 站长替人改
	res, _ = e.do(amy, "POST", "/u/bob/rename", url.Values{"username": {"老鲍"}}, nil)
	expect(t, res, http.StatusForbidden)
	_, page = e.do(admin, "GET", "/u/小艾", nil, nil)
	contains(t, "版务卡", page, `id="name-row"`, "以前叫：amy", "点了还是到 TA 这里")
	res, page = e.do(admin, "POST", "/u/bob/rename", url.Values{"username": {"Amy"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "别人的老名字", page, "这是别人以前用的名字", `value="Amy"`)
	res, page = e.do(admin, "POST", "/u/bob/rename", url.Values{"username": {"官方老鲍"}}, nil)
	expect(t, res, 200)
	contains(t, "改完", page, "官方老鲍")
	bob := e.client(true)
	res, _ = e.do(bob, "POST", "/login", url.Values{"login": {"BOB"}, "password": {"password-bob"}}, nil)
	expect(t, res, 200)
	_, page = e.do(bob, "GET", "/notifications", nil, nil)
	contains(t, "告诉本人", page, "你的用户名改了", "从 bob 改成了 官方老鲍")
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "日志", page, "改用户名", "官方老鲍")

	// 站长关掉以后
	set := url.Values{"names": {""}, "mail_only": {""}, "mail_deny": {""}, "reg_per_ip": {"0"}, "rename": {"off"}}
	_, page = e.do(admin, "GET", "/admin/register", nil, nil)
	contains(t, "注册规则", page, "用户能不能自己改名", `name="rename" value="90" checked`)
	res, page = e.do(admin, "POST", "/admin/register", set, nil)
	expect(t, res, 200)
	contains(t, "保存以后", page, `name="rename" value="off" checked`)
	_, page = e.do(amy, "GET", "/settings", nil, nil)
	notContains(t, "关掉以后", page, `href="/settings/username"`)
	res, _ = e.do(amy, "GET", "/settings/username", nil, nil)
	expect(t, res, http.StatusNotFound)
	res, _ = e.do(amy, "POST", "/settings/username", url.Values{"username": {"艾米"}}, nil)
	expect(t, res, http.StatusNotFound)
	if r, err := e.svc.Rules(ctx); err != nil || r.Rename != "off" {
		t.Error(r, err)
	}
	set.Set("rename", forum.RenameDefault)
	e.do(admin, "POST", "/admin/register", set, nil)
	if r, _ := e.svc.Rules(ctx); r.Rename != "" {
		t.Errorf("默认的存成空的：%q", r.Rename)
	}
}
