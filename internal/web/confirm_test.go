package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/theme"
)

// 后台能把数据送到外面、能改整站样子的几样：很久没证明过是本人的，先输密码，填的东西带着走。
func TestConfirmOutward(t *testing.T) {
	e := newEnv(t)
	admin, guest := regUser(t, e, "站长"), e.client(false)
	hook := url.Values{"name": {"我的程序"}, "url": {"http://127.0.0.1:9/in"}, "event": {forum.HookPost, forum.HookThread}}
	css := strings.Repeat("/* 很长的中文注释 */", 1800) + ".brand-name{color:teal}"
	sheet := url.Values{"css": {css}}
	with := func(v url.Values, pass string) url.Values {
		o := url.Values{"confirm_password": {pass}}
		for k, x := range v {
			o[k] = x
		}
		return o
	}

	e.web.ForgetProofs()
	res, page := e.do(admin, "POST", "/admin/webhooks", hook, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "群通知", page, "修改群通知", `name="url" value="http://127.0.0.1:9/in"`, `name="event" value="post.created"`, `name="event" value="thread.created"`)
	if ws, _ := e.svc.Webhooks(t.Context()); len(ws) != 0 {
		t.Fatal("还没输密码，不该存")
	}
	res, _ = e.do(admin, "POST", "/admin/webhooks", with(hook, "时间不正确"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	res, _ = e.do(admin, "POST", "/admin/webhooks", with(hook, "password-站长"), nil)
	expect(t, res, http.StatusSeeOther)
	ws, _ := e.svc.Webhooks(t.Context())
	if len(ws) != 1 {
		t.Fatal("输对了该存下来", len(ws))
	}
	e.web.ForgetProofs()
	res, _ = e.do(admin, "POST", "/admin/webhooks/"+ws[0].ID, hook, nil)
	expect(t, res, http.StatusForbidden)

	// 自定义样式：表单比平常的大也带得过去；确认页上不用站长写的样式。
	res, page = e.do(admin, "POST", "/admin/site/css", sheet, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "样式", page, "很长的中文注释", `href="/admin/site"`)
	res, _ = e.do(admin, "POST", "/admin/site/css", with(sheet, "password-站长"), nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(guest, "GET", "/", nil, nil)
	contains(t, "样式存上了", page, "/site/style.css?v=")
	e.web.ForgetProofs()
	_, page = e.do(admin, "POST", "/admin/site/css", sheet, nil)
	lacksText(t, "确认页", page, "/site/style.css")

	// 风格包带着文件，过不去：输完密码回来再选一次。
	res, page = e.sendPack(admin, theme.SamplePack+strings.Repeat("/* 填满 */", 25000))
	expect(t, res, http.StatusForbidden)
	contains(t, "风格包", page, "安装风格包", `action="/admin/site/packs"`)
	res, _ = e.do(admin, "POST", "/admin/site/packs", with(nil, "password-站长"), nil)
	goesTo(t, "确认完", res, "/admin/site/packs?done=again")
	_, page = e.do(admin, "GET", "/admin/site/packs?done=again", nil, nil)
	contains(t, "再选一次", page, "请重新选择文件进行安装")
	res, _ = e.sendPack(admin, theme.SamplePack)
	goesTo(t, "装上", res, "/admin/site/packs?done=new")
}
