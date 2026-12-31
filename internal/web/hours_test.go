package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/forum"
)

// restForm 是"现在是休息时间"的表单：只有三天以后的那天开放（昨天、今天、明天都不开，跨零点跑也不会变）。
func restForm() (url.Values, string) {
	d := time.Now().AddDate(0, 0, 3).Weekday()
	k := "day_" + strconv.Itoa(int(d))
	return url.Values{"on": {"1"}, k + "_on": {"1"}, k + "_from": {"08:00"}, k + "_to": {"23:00"}},
		[]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}[d] + " 08:00"
}

// openForm 是一直开放。
func openForm() url.Values {
	f := url.Values{"on": {"1"}}
	for i := range 7 {
		k := "day_" + strconv.Itoa(i)
		f.Set(k+"_on", "1")
		f.Set(k+"_from", "00:00")
		f.Set(k+"_to", "00:00")
	}
	return f
}

func with(f url.Values, kv ...string) url.Values {
	out := url.Values{}
	for k, v := range f {
		out[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		out.Set(kv[i], kv[i+1])
	}
	return out
}

// TestHoursAdmin 测后台"发言时段"页：只有管理员能进、保存 PRG、出错 422 留着填的、列出单独设的版块。
func TestHoursAdmin(t *testing.T) {
	e := newEnv(t)
	admin, alice := regUser(t, e, "站长"), regUser(t, e, "alice")
	rest, _ := restForm()
	for _, c := range []struct {
		c    *http.Client
		want int
	}{{alice, http.StatusForbidden}, {e.client(false), http.StatusSeeOther}} {
		res, _ := e.do(c.c, "GET", "/admin/hours", nil, nil)
		expect(t, res, c.want)
		res, _ = e.do(c.c, "POST", "/admin/hours", rest, nil)
		expect(t, res, c.want)
	}

	res, html := e.do(admin, "GET", "/admin/hours", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "设置页", html, "发言时段", "没有限制，随时可以发言", "站点时间现在是", `name="day_1_on" value="1" checked`, `name="day_0_to" value="23:00"`,
		`href="/admin/hours" class="on" aria-current="page"`)
	contains(t, "默认没打开", html, `name="on" value="1" form="hours-form"`)

	res, html = e.do(admin, "POST", "/admin/hours", url.Values{"on": {"1"}, "day_2_from": {"09:15"}, "day_2_to": {"10:00"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "一天都没勾", html, "请至少勾选一天", `name="day_2_from" value="09:15"`, `name="on" value="1" checked`)
	res, html = e.do(admin, "POST", "/admin/hours", url.Values{"on": {"1"}, "day_2_on": {"1"}, "day_2_from": {"09:15"}, "day_2_to": {"<b>"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "时间没填对", html, "例如 08:00 到 23:00", `value="&lt;b&gt;"`)

	res, _ = e.do(admin, "POST", "/admin/hours", rest, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/admin/hours?saved=1" {
		t.Fatalf("Location = %q", loc)
	}
	_, html = e.do(admin, "GET", "/admin/hours?saved=1", nil, nil)
	contains(t, "保存以后", html, "已保存", "现在是休息时间", `name="on" value="1" checked`)

	// 版块单独设：填错了 422 留着填的，设好了在这里列出来，版块表里有标签。
	b := boardBySlug(t, e, "chat")
	edit := "/admin/boards/" + strconv.Itoa(b.ID)
	base := url.Values{"name": {b.Name}, "color": {b.Color}, "position": {"10"}}
	res, html = e.do(admin, "POST", edit, with(base, "hours", "own", "day_1_from", "09:15"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "版块一天都没勾", html, "请至少勾选一天", `value="own" selected`, `name="day_1_from" value="09:15"`)
	res, _ = e.do(admin, "POST", edit, with(base, "hours", "x"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	res, _ = e.do(admin, "POST", edit, with(base, "hours", "own", "day_1_on", "1", "day_1_from", "18:00", "day_1_to", "02:00", "day_2_on", "1", "day_2_from", "18:00", "day_2_to", "02:00"), nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(admin, "GET", edit, nil, nil)
	contains(t, "修改版块", html, `value="own" selected`, `name="day_1_to" value="02:00"`, `<span class="hours-next">第二天</span>`)
	// 画的是今天这一天，所以把今天定下来：周一是 18:00 到半夜，周三只有周二夜里剩下的两个小时。
	real := e.svc.Now
	noon := time.Now().UTC().Truncate(24 * time.Hour).Add(4 * time.Hour) // 北京时间的中午
	for day, width := range map[time.Weekday]string{time.Monday: `width="25.00%"`, time.Wednesday: `width="8.33%"`} {
		at := noon.AddDate(0, 0, int(day-noon.Weekday()+7)%7)
		e.svc.Now = func() time.Time { return at }
		_, html = e.do(admin, "GET", "/admin/hours", nil, nil)
		contains(t, "列出来", html, "周一到周二 18:00 到第二天 02:00", `href="`+edit+`"`, width)
	}
	e.svc.Now = real
	_, html = e.do(admin, "GET", "/admin/boards", nil, nil)
	contains(t, "版块表的标签", html, "单独的发言时段")

	// 别的地方改版块（老的表单里没有这一项）当作跟全站一样；新建版块也能设。
	res, _ = e.do(admin, "POST", "/admin/boards", url.Values{"slug": {"night"}, "name": {"深夜"}, "color": {"ink"}, "hours": {"always"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if n := boardBySlug(t, e, "night"); n.Hours != forum.HoursAlways {
		t.Errorf("新版块：%q", n.Hours)
	}
	_, html = e.do(admin, "GET", "/admin/hours", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文", html, "Posting hours", "At any time", "Mon–Tue 18:00 to 02:00 the next day")
}

// TestRestingPages 测休息时间里每个页面：普通用户、游客看到说明，没有发言的按钮；提交回 403，写的东西留着；版主照常。
func TestRestingPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, alice, guest := regUser(t, e, "站长"), regUser(t, e, "alice"), e.client(false)
	b := boardBySlug(t, e, "chat")
	th, err := e.svc.CreateThread(ctx, mustUser(t, e, "站长"), b.ID, "白天发的主题", "正文")
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.svc.Reply(ctx, mustUser(t, e, "alice"), th.ID, "白天发的回帖", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.svc.EditPost(ctx, mustUser(t, e, "alice"), p.ID, "", "白天改过的回帖"); err != nil {
		t.Fatal(err)
	}
	tp, pp := "/t/"+strconv.Itoa(th.ID), "/p/"+strconv.Itoa(p.ID)
	hx := map[string]string{"HX-Request": "true"}
	board := strconv.Itoa(b.ID)

	// 开着的时候什么说明都没有。
	res, _ := e.do(admin, "POST", "/admin/hours", openForm(), nil)
	expect(t, res, http.StatusSeeOther)
	for _, path := range []string{tp, "/b/chat", "/new"} {
		_, html := e.do(alice, "GET", path, nil, nil)
		notContains(t, "开着时的 "+path, html, "休息", "data-opens-in")
	}

	rest, when := restForm()
	res, _ = e.do(admin, "POST", "/admin/hours", rest, nil)
	expect(t, res, http.StatusSeeOther)
	note := "现在是休息时间，只能浏览。" + when + " 开始可以发言（还有 "
	for who, c := range map[string]*http.Client{"会员": alice, "游客": guest} {
		res, html := e.do(c, "GET", tp, nil, nil)
		expect(t, res, http.StatusOK)
		contains(t, who+"看帖子", html, note, "data-opens-in=", "白天改过的回帖")
		notContains(t, who+"看帖子", html, `id="reply-body"`, `class="cm-form"`, "act act-reply", "act act-quote", `href="`+pp+`/edit"`)
		_, html = e.do(c, "GET", "/b/chat", nil, nil)
		contains(t, who+"看版块", html, "现在是休息时间，"+when, "发言时段：周", "白天发的主题")
		notContains(t, who+"看版块", html, "在本版发帖")
	}
	_, html := e.do(alice, "GET", tp, nil, nil)
	contains(t, "表情、删除照常", html, "rx-pick", pp+"/delete")
	_, html = e.do(alice, "GET", tp+"?quote=1", nil, nil)
	notContains(t, "带着引用打开", html, `id="reply-body"`)
	_, html = e.do(alice, "GET", tp+"?sub="+strconv.Itoa(p.ID), nil, nil)
	notContains(t, "带着评论框打开", html, `class="cm-form"`)
	_, html = e.do(alice, "GET", pp+"/comments", nil, hx)
	notContains(t, "楼中楼片段", html, `class="cm-form"`)
	_, html = e.do(alice, "GET", "/new", nil, nil)
	contains(t, "发帖页", html, `data-compose-rest data-opens-in="`, "闲聊灌水（休息中，"+when+" 开始）", `data-rest="`+note)
	notContains(t, "发帖页", html, "当前没有你可以发主题的版块", " disabled")
	_, html = e.do(alice, "GET", "/new?board=melon", nil, nil)
	contains(t, "指定了在休息的版块", html, `value="`+strconv.Itoa(boardBySlug(t, e, "melon").ID)+`" selected`)
	notContains(t, "指定了在休息的版块", html, "吃瓜：")

	// 写着的时候到点了：整页提交的回来时写的都在，HTMX 的只回一句话。
	res, html = e.do(alice, "POST", tp+"/reply", url.Values{"body": {"写了一半的回帖"}}, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "回帖", html, note, "写了一半的回帖</textarea>")
	res, html = e.do(alice, "POST", tp+"/reply", url.Values{"body": {"写了一半的回帖"}}, hx)
	expect(t, res, http.StatusOK) // HTMX 只换 2xx 的内容，错误放进回复框下面
	if !strings.HasPrefix(html, note) || res.Header.Get("HX-Retarget") != "#reply-error" {
		t.Errorf("HTMX 回帖：%q %q", res.Header.Get("HX-Retarget"), html)
	}
	res, html = e.do(alice, "POST", pp+"/comments", url.Values{"body": {"写了一半的评论"}}, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "楼中楼", html, note, `value="写了一半的评论"`)
	if n := strings.Count(html, `class="cm-form"`); n != 1 {
		t.Errorf("评论框有 %d 个", n)
	}
	res, html = e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"写了一半的标题"}, "body": {"写了一半的正文"}}, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "发主题", html, `data-compose-rest data-opens-in="`, `value="`+board+`" selected`, `value="写了一半的标题"`, "写了一半的正文</textarea>")
	notContains(t, "发主题", html, "field-err")
	res, html = e.do(alice, "POST", pp+"/edit", url.Values{"body": {"改了一半"}}, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "编辑", html, note, "改了一半</textarea>")
	res, html = e.do(alice, "GET", pp+"/edit", nil, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "打开编辑页", html, note)
	_, html = e.do(alice, "GET", pp+"/history", nil, nil)
	notContains(t, "编辑历史", html, "/restore")
	if got, err := e.svc.ThreadFor(ctx, th.ID, nil); err != nil || got.ReplyCount != 1 {
		t.Errorf("回帖数 %v %v", got, err)
	}
	res, _ = e.do(alice, "POST", pp+"/react", url.Values{"e": {"👍"}}, nil)
	expect(t, res, http.StatusSeeOther)

	// 版主照常；英文；版块一直能发言。
	_, html = e.do(admin, "GET", tp, nil, nil)
	contains(t, "站长看帖子", html, `id="reply-body"`, "act act-reply")
	notContains(t, "站长看帖子", html, "休息时间")
	res, _ = e.do(admin, "POST", tp+"/reply", url.Values{"body": {"半夜值班"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(guest, "GET", tp, nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文", html, "s quiet hours, so this is read-only for now. Posting opens on ", "2 d ")
	res, _ = e.do(admin, "POST", "/admin/boards/"+board, url.Values{"name": {b.Name}, "color": {b.Color}, "position": {"10"}, "hours": {"always"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(alice, "GET", "/new", nil, nil)
	contains(t, "有一个版块能发", html, "吃瓜（休息中，", `data-compose-rest hidden>`, `value="`+board+`" selected`)
	notContains(t, "有一个版块能发", html, "闲聊灌水（休息中")
	res, _ = e.do(alice, "POST", tp+"/reply", url.Values{"body": {"这个版块不休息"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(guest, "GET", tp, nil, nil)
	contains(t, "游客请登录", html, "/login?next=")
	notContains(t, "游客请登录", html, "休息时间")
}

// TestRestingSoon 测快到休息时间的提醒。
func TestRestingSoon(t *testing.T) {
	e := newEnv(t)
	admin, alice := regUser(t, e, "站长"), regUser(t, e, "alice")
	b := boardBySlug(t, e, "chat")
	th, err := e.svc.CreateThread(context.Background(), mustUser(t, e, "站长"), b.ID, "主题", "正文")
	if err != nil {
		t.Fatal(err)
	}
	now := e.svc.LocalNow()
	end := now.Add(11 * time.Minute).Truncate(time.Minute)
	f := openForm()
	for i := range 7 { // 每天都从结束的那一刻过一小时开始，开二十三小时
		k := "day_" + strconv.Itoa(i)
		f.Set(k+"_from", end.Add(time.Hour).Format("15:04"))
		f.Set(k+"_to", end.Format("15:04"))
	}
	res, _ := e.do(admin, "POST", "/admin/hours", f, nil)
	expect(t, res, http.StatusSeeOther)
	path := "/t/" + strconv.Itoa(th.ID)
	_, html := e.do(alice, "GET", path, nil, nil)
	contains(t, "快休息了", html, end.Format("15:04")+" 开始为休息时间，还有 1", `id="reply-body"`)
	_, html = e.do(alice, "GET", "/new", nil, nil)
	contains(t, "发帖页", html, "闲聊灌水（"+end.Format("15:04")+" 开始休息）")
	_, html = e.do(admin, "GET", path, nil, nil)
	notContains(t, "站长不用提醒", html, "休息时间")
}
