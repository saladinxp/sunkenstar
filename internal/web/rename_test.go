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
	contains(t, "改名页", page, "当前用户名", "90 天内只能修改一次", "amy 将为你保留", `action="/settings/username"`)
	for name, want := range map[string]string{"小艾": "可用", "bob": "该用户名已被使用", "a b": "只能使用文字、数字、下划线和横线", "客服": "该用户名不可用"} {
		_, part := e.do(amy, "GET", "/settings/username/check?username="+url.QueryEscape(name), nil, nil)
		contains(t, "边填边查 "+name, part, want, `hx-swap-oob="true"`)
		if strings.Contains(part, "<html") {
			t.Error("应该只回一小段")
		}
	}
	res, page := e.do(amy, "POST", "/settings/username", url.Values{"username": {"bob"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "撞名", page, "该用户名已被使用", `value="bob"`)
	res, page = e.do(amy, "POST", "/settings/username", url.Values{"username": {"小艾"}}, nil)
	expect(t, res, 200)
	contains(t, "改好了", page, "你当前的用户名是 小艾", " 后才能再次修改")
	notContains(t, "没到时间不摆输入框", page, `name="username"`)
	_, page = e.do(amy, "GET", "/settings", nil, nil)
	contains(t, "设置里写着什么时候能再改", page, " 后可以再次修改")

	res, _ = e.do(guest, "GET", "/u/AMY?tab=replies", nil, nil)
	if res.StatusCode != http.StatusMovedPermanently || res.Header.Get("Location") != "/u/%E5%B0%8F%E8%89%BE?tab=replies" || res.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("老地址：%d %q %q", res.StatusCode, res.Header.Get("Location"), res.Header.Get("Cache-Control"))
	}
	res, page = e.do(guest, "GET", "/u/小艾", nil, nil)
	expect(t, res, 200)
	contains(t, "主页", page, "曾用名：amy")

	// 站长替人改
	res, _ = e.do(amy, "POST", "/u/bob/rename", url.Values{"username": {"老鲍"}}, nil)
	expect(t, res, http.StatusForbidden)
	_, page = e.do(admin, "GET", "/u/小艾", nil, nil)
	contains(t, "版务卡", page, `id="name-row"`, "曾用名：amy", " 点击后仍会转到该用户的主页")
	res, page = e.do(admin, "POST", "/u/bob/rename", url.Values{"username": {"Amy"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "别人的老名字", page, "该名字曾被其他用户使用", `value="Amy"`)
	res, page = e.do(admin, "POST", "/u/bob/rename", url.Values{"username": {"官方老鲍"}}, nil)
	expect(t, res, 200)
	contains(t, "改完", page, "官方老鲍")
	bob := e.client(true)
	res, _ = e.do(bob, "POST", "/login", url.Values{"login": {"BOB"}, "password": {"password-bob"}}, nil)
	expect(t, res, 200)
	_, page = e.do(bob, "GET", "/notifications", nil, nil)
	contains(t, "告诉本人", page, "你的用户名已修改", "从 bob 改为 官方老鲍")
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "日志", page, "修改用户名", "官方老鲍")

	// 站长关掉以后
	set := url.Values{"names": {""}, "mail_only": {""}, "mail_deny": {""}, "reg_per_ip": {"0"}, "rename": {"off"}}
	_, page = e.do(admin, "GET", "/admin/register", nil, nil)
	contains(t, "注册规则", page, "用户能否自行改名", `name="rename" value="90" checked`)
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
