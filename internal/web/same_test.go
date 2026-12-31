package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent/user"
)

// 浏览器编号：登录时发，退出换号还是那一个；图片这些请求不发；关掉以后不发也不记。
func TestBrowserCookie(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := regUser(t, e, "站长")
	cookie := func(res *http.Response) *http.Cookie {
		for _, c := range res.Cookies() {
			if c.Name == "browser" {
				return c
			}
		}
		return nil
	}
	c := e.client(false)
	res, _ := e.do(c, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password123"}, "password2": {"password123"}}, nil)
	expect(t, res, 303)
	ck := cookie(res)
	if ck == nil || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || len(ck.Value) < 32 || ck.MaxAge < 300*24*3600 {
		t.Fatalf("登录时没发浏览器编号：%+v", ck)
	}
	feet := func() int { return e.svc.DB().Footprint.Query().CountX(ctx) }
	n := feet()
	if n < 2 { // 站长和 alice
		t.Errorf("记了 %d 行", n)
	}
	res, _ = e.do(c, "POST", "/logout", url.Values{}, nil)
	expect(t, res, 303)
	res, _ = e.do(c, "POST", "/register", url.Values{"username": {"bobby"}, "email": {"bobby@example.com"}, "password": {"password123"}, "password2": {"password123"}}, nil)
	expect(t, res, 303)
	if again := cookie(res); again == nil || again.Value != ck.Value {
		t.Errorf("换了号，编号也换了：%+v", again)
	}

	// 升级以前就登录着的：打开网页时补发，图片不发。
	u, _ := url.Parse(e.srv.URL)
	c.Jar.SetCookies(u, []*http.Cookie{{Name: "browser", Value: "", Path: "/", MaxAge: -1}})
	res, _ = e.do(c, "GET", "/", nil, map[string]string{"Accept": "image/avif,*/*"})
	if cookie(res) != nil {
		t.Error("图片的请求也发了编号")
	}
	res, _ = e.do(c, "GET", "/", nil, map[string]string{"Accept": "text/html,*/*"})
	if cookie(res) == nil {
		t.Error("打开网页时没补发")
	}
	res, _ = e.do(e.client(false), "GET", "/", nil, map[string]string{"Accept": "text/html,*/*"})
	if cookie(res) != nil {
		t.Error("没登录的也发了")
	}

	res, _ = e.do(admin, "POST", "/admin/same/settings", url.Values{}, nil)
	expect(t, res, 303)
	if feet() != 0 {
		t.Error("关掉以后没删")
	}
	c = e.client(false)
	res, _ = e.do(c, "POST", "/login", url.Values{"login": {"alice"}, "password": {"password123"}}, nil)
	expect(t, res, 303)
	if cookie(res) != nil || feet() != 0 {
		t.Error("关掉以后还发、还记")
	}
	for _, path := range []string{"/same", "/same?a=alice&b=bobby"} {
		res, _ = e.do(c, "GET", path, nil, nil)
		expect(t, res, 404)
	}
	_, html := e.do(admin, "GET", "/admin/same", nil, nil)
	contains(t, "关着时的版主页", html, "此功能已关闭", `name="on"`)
	notContains(t, "关着时不能查", html, `name="a"`)
}

// 用户自己查、帖子里有没有托、版主看证据下结论、交易版块提醒，一路走下来。
func TestSamePages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := regUser(t, e, "站长")
	me, carol, mod := regUser(t, e, "buyer"), regUser(t, e, "carol"), regUser(t, e, "modo")
	e.svc.DB().User.Update().Where(user.Username("modo")).SetRole(user.RoleModerator).ExecX(ctx)
	duo := regUser(t, e, "alice") // 一个浏览器上两个号
	b := boardBySlug(t, e, "chat")
	post := func(c *http.Client, title string) string {
		t.Helper()
		res, body := e.do(c, "POST", "/new", url.Values{"board": {strconv.Itoa(b.ID)}, "title": {title}, "body": {"先付款后发货"}}, nil)
		if res.StatusCode != 303 {
			t.Fatalf("发帖：%d %s", res.StatusCode, body)
		}
		return res.Header.Get("Location")
	}
	reply := func(c *http.Client, tp, text string) {
		t.Helper()
		res, _ := e.do(c, "POST", tp+"/reply", url.Values{"body": {text}}, nil)
		expect(t, res, 303)
	}
	tp := post(duo, "出 4070 显卡")
	_, html := e.do(me, "GET", tp, nil, nil)
	notContains(t, "还没人回过", html, "检查关联账号")
	reply(carol, tp, "有图吗")
	res, _ := e.do(duo, "POST", "/logout", url.Values{}, nil)
	expect(t, res, 303)
	res, _ = e.do(duo, "POST", "/register", url.Values{"username": {"bobby"}, "email": {"bobby@example.com"}, "password": {"password123"}, "password2": {"password123"}}, nil)
	expect(t, res, 303)
	reply(duo, tp, "买过，当天就发货了")

	// 帖子里有没有托
	_, html = e.do(me, "GET", tp, nil, nil)
	contains(t, "回复栏", html, `href="`+tp+`?shill=1#replies"`, "检查关联账号")
	notContains(t, "没点的时候", html, "很可能是同一人", "很可能是楼主本人")
	_, html = e.do(e.client(false), "GET", tp+"?shill=1", nil, nil)
	notContains(t, "没登录的查不了", html, "检查关联账号", "很可能是同一人")
	res, html = e.do(me, "GET", tp+"?shill=1", nil, nil)
	expect(t, res, 200)
	contains(t, "查出来", html, "“bobby”与楼主很可能是同一人", "该用户在本帖中发言 1 次", "很可能是楼主本人", "今天还可核查 9 次", "查看第 3 楼")
	if strings.Count(html, "很可能是楼主本人") != 1 {
		t.Error("只该标在 bobby 那一层")
	}

	// 自己查两个人
	res, html = e.do(e.client(false), "GET", "/same", nil, nil)
	expect(t, res, 303)
	res, html = e.do(me, "GET", "/same", nil, nil)
	expect(t, res, 200)
	contains(t, "查的页面", html, "是否为同一人", "填写两个用户名，核查是否为同一人使用", "今天还可核查 9 次", "只能核查有往来的用户", "每天可核查 10 次")
	res, html = e.do(me, "GET", "/same?a=alice&b=bobby", nil, nil)
	expect(t, res, 200)
	contains(t, "很像", html, "很可能是同一人", "请暂勿付款", "今天还可核查 8 次", `href="/u/alice"`)
	_, html = e.do(me, "GET", "/same?a=alice&b=carol", nil, nil)
	contains(t, "没看出来", html, "未发现关联", "这不代表一定不是同一人", "今天还可核查 7 次")
	for q, want := range map[string]string{"a=alice&b=nobody": "未找到该用户", "a=buyer&b=alice": "不能核查自己的账号", "a=alice&b=modo": "版主和机器人的账号不能核查", "a=alice&b=Alice": "两个用户名相同"} {
		res, html = e.do(me, "GET", "/same?"+q, nil, nil)
		expect(t, res, 422)
		contains(t, q, html, want, "今天还可核查 7 次")
	}
	_, html = e.do(me, "GET", "/u/alice", nil, nil)
	contains(t, "主页上的入口", html, `href="/same?a=alice"`)
	_, html = e.do(me, "GET", "/messages/alice", nil, nil)
	contains(t, "私信里的入口", html, `href="/same?a=alice"`)
	for _, who := range []string{"modo", "buyer"} {
		_, html = e.do(me, "GET", "/u/"+who, nil, nil)
		notContains(t, who+" 的主页", html, `href="/same?`)
	}

	// 交易版块
	form := url.Values{"name": {b.Name}, "color": {b.Color}, "position": {"10"}, "trade": {"1"}}
	res, _ = e.do(admin, "POST", "/admin/boards/"+strconv.Itoa(b.ID), form, nil)
	expect(t, res, 303)
	_, html = e.do(me, "GET", "/new?board=chat", nil, nil)
	contains(t, "发帖页", html, "这是交易版块", "data-trade")
	guest := func() string {
		t.Helper()
		_, html := e.do(e.client(false), "GET", tp, nil, nil)
		return html
	}
	contains(t, "游客看到的提醒", guest(), "注意：楼主很可能另有账号", "请暂勿付款", "bobby · 发言 1 次", "今天注册，首次发帖")
	notContains(t, "游客看不到版主的链接", guest(), "/admin/same")
	buy := post(duo, "高价收 4070 显卡")
	_, html = e.do(me, "GET", tp, nil, nil)
	contains(t, "另一个号的帖子", html, "高价收 4070 显卡", `href="`+buy+`"`, "也在此版块")
	_, html = e.do(me, "GET", buy, nil, nil)
	contains(t, "那边也提醒", html, "注意：楼主很可能另有账号", "alice")
	_, html = e.do(mod, "GET", tp, nil, nil)
	contains(t, "版主", html, `href="/admin/same?a=alice&amp;b=bobby"`)

	// 版主
	res, _ = e.do(me, "GET", "/admin/same", nil, nil)
	expect(t, res, 403)
	res, _ = e.do(me, "POST", "/admin/same", url.Values{"a": {"alice"}, "b": {"bobby"}, "say": {"no"}}, nil)
	expect(t, res, 403)
	_, html = e.do(mod, "GET", "/u/alice", nil, nil)
	contains(t, "版务卡", html, "很可能另有账号", `href="/admin/same?a=alice&amp;b=bobby"`)
	_, html = e.do(mod, "GET", "/admin/same?a=alice", nil, nil)
	contains(t, "只填一个", html, "另有 1 个账号很可能是同一人", "bobby", "待核查", `href="/admin/same?a=alice&amp;b=bobby"`)
	res, html = e.do(mod, "GET", "/admin/same?b=alice", nil, nil)
	expect(t, res, 200)
	contains(t, "只填在第二个框里", html, "另有 1 个账号很可能是同一人")
	for q, want := range map[string]string{"a=nobody": "未找到该用户", "a=站长": "你无权核查此账号"} {
		res, html = e.do(mod, "GET", "/admin/same?"+q, nil, nil)
		expect(t, res, 422)
		contains(t, "只填一个："+q, html, want)
	}
	_, html = e.do(mod, "GET", "/admin/same", nil, nil)
	contains(t, "还没填", html, "是否曾在同一浏览器登录", "第二个用户名，选填")
	notContains(t, "版主没有开关", html, "same-set")
	res, html = e.do(mod, "GET", "/admin/same?a=alice&b=bobby", nil, nil)
	expect(t, res, 200)
	contains(t, "证据", html, "基本确定为同一人", "最有力证据", "曾在同一浏览器登录", "共切换账号 1 次", "都在 1 个帖子中发过言", "出 4070 显卡", `value="yes"`, `value="no"`)
	res, html = e.do(mod, "GET", "/admin/same?a=alice&b=站长", nil, nil)
	expect(t, res, 422)
	contains(t, "版主查站长", html, "你无权核查此账号")

	say := func(what string, shown bool) {
		t.Helper()
		f := url.Values{"a": {"bobby"}, "b": {"alice"}, "say": {what}}
		if shown {
			f.Set("shown", "1")
		}
		res, _ := e.do(mod, "POST", "/admin/same", f, nil)
		expect(t, res, 303)
	}
	say("no", true)
	_, html = e.do(me, "GET", tp, nil, nil)
	notContains(t, "说了不是", html, "注意：楼主很可能另有账号", "不是同一人")
	_, html = e.do(me, "GET", "/same?a=alice&b=bobby", nil, nil)
	contains(t, "说了不是，再查", html, "版主核查后认定不是同一人")
	say("yes", true)
	contains(t, "公开了", guest(), "已由版主确认", "与 alice 为同一人", "与 bobby 为同一人")
	_, html = e.do(me, "GET", "/u/alice", nil, nil)
	contains(t, "主页上的标", html, "与 bobby 为同一人")
	_, html = e.do(me, "GET", "/same?a=alice&b=bobby", nil, nil)
	contains(t, "确认过，再查", html, "为同一人，已由版主确认")
	_, html = e.do(mod, "GET", "/admin/same?a=alice&b=bobby", nil, nil)
	contains(t, "版主再看", html, "已确认为同一人", "modo", `value="undo"`)
	say("undo", false)
	notContains(t, "收回了", guest(), "已由版主确认", "与 alice 为同一人")
	_, html = e.do(mod, "GET", "/u/alice", nil, nil)
	contains(t, "收回以后的版务卡", html, "很可能另有账号")
	notContains(t, "结论不算前科", html, "认定为同一人")
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "日志", html, "认定为同一人", "认定不是同一人", "撤销“是否为同一人”的认定", "alice", "bobby")

	// 只关掉普通用户的
	res, _ = e.do(mod, "POST", "/admin/same/settings", url.Values{"on": {"1"}}, nil)
	expect(t, res, 403)
	res, _ = e.do(admin, "POST", "/admin/same/settings", url.Values{"on": {"1"}}, nil)
	expect(t, res, 303)
	res, _ = e.do(me, "GET", "/same", nil, nil)
	expect(t, res, 404)
	_, html = e.do(me, "GET", tp+"?shill=1", nil, nil)
	notContains(t, "关了以后的帖子", html, "检查关联账号", "注意：楼主很可能另有账号")
	contains(t, "新来的还是标", html, "今天注册")
	res, _ = e.do(mod, "GET", "/admin/same?a=alice&b=bobby", nil, nil)
	expect(t, res, 200)
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "改设置的日志", html, "普通用户也可核查")
}
