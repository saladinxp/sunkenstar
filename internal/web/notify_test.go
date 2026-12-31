package web_test

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent/sitenote"
	"sunkenstar/internal/ent/user"
)

// 后台"发通知"：数人、填错、先发给自己看看、发出去、对方看到、收回。
func TestNotifyPages(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	admin, bob := e.signup(t, "alice"), e.signup(t, "bob")
	eve := e.signup(t, "eve")
	db := e.svc.DB()

	for _, c := range []struct{ method, path string }{{"GET", "/admin/notify"}, {"GET", "/admin/notify/count?to=all"}, {"POST", "/admin/notify"}, {"POST", "/admin/notify/1/recall"}} {
		res, _ := e.do(bob, c.method, c.path, nil, nil)
		expect(t, res, http.StatusForbidden)
	}
	res, page := e.do(admin, "GET", "/admin/notify", nil, nil)
	expect(t, res, 200)
	contains(t, "页面", page, "发送到用户的通知铃铛中", `<b>3</b>`, "尚未发送过通知", `value="all" checked`)
	notContains(t, "没发过时", page, "平均已读")
	_, part := e.do(admin, "GET", "/admin/notify/count?to=some&names=bob+nobody", nil, nil)
	contains(t, "数人", part, `id="sx-count"`, "<b>1</b>")
	res, _ = e.do(admin, "GET", "/admin/notify/count?to=x", nil, nil)
	expect(t, res, http.StatusForbidden)

	form := url.Values{"to": {"some"}, "names": {"nobody"}, "title": {"放<b>电影"}, "body": {"周六"}, "link": {"//evil.example"}, "do": {"send"}}
	res, page = e.do(admin, "POST", "/admin/notify", form, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "填错", page, "未找到用户“nobody”", "请填写站内地址（例如 /t/12）或完整的网址", `value="放&lt;b&gt;电影"`)
	form.Set("names", "Bob、eve")
	form.Set("link", "/t/12")
	form.Set("do", "test")
	res, page = e.do(admin, "POST", "/admin/notify", form, nil)
	expect(t, res, 200)
	contains(t, "先发给自己", page, "已发送给你", `value="/t/12"`, "尚未发送过通知")
	_, page = e.do(admin, "GET", "/notifications", nil, nil)
	contains(t, "自己看到", page, "放&lt;b&gt;电影", "站长通知")
	_, page = e.do(bob, "GET", "/notifications", nil, nil)
	notContains(t, "别人还没有", page, "站长通知")

	form.Set("do", "send")
	res, page = e.do(admin, "POST", "/admin/notify", form, nil)
	expect(t, res, 200)
	contains(t, "发出去", page, "已发送", "bob、eve · alice 发送", "0</b> / 2 已读", "收回")
	_, page = e.do(bob, "GET", "/notifications?filter=unread", nil, nil)
	contains(t, "没看过的", page, "放&lt;b&gt;电影", `href="/t/12"`, "notif-new")
	_, page = e.do(bob, "GET", "/notifications", nil, nil)
	contains(t, "看过以后", page, "放&lt;b&gt;电影", "今天")
	if strings.Contains(page, `notif-site notif-new`) {
		t.Error("看过一次就不亮了")
	}
	_, page = e.do(bob, "GET", "/notifications?filter=unread", nil, nil)
	notContains(t, "未读里没有了", page, "放&lt;b&gt;电影")

	id := db.SiteNote.Query().Where(sitenote.Kind("")).OnlyIDX(ctx)
	res, page = e.do(admin, "POST", fmt.Sprintf("/admin/notify/%d/recall", id), url.Values{}, nil)
	expect(t, res, 200)
	contains(t, "收回", page, "1 位未读用户将不再看到", "已收回</span>", "50<small>%</small>")
	res, _ = e.do(admin, "POST", fmt.Sprintf("/admin/notify/%d/recall", id), url.Values{}, nil)
	expect(t, res, http.StatusNotFound)
	_, page = e.do(eve, "GET", "/notifications", nil, nil)
	notContains(t, "收回以后", page, "站长通知")
	_, page = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "日志", page, "收回通知", "发送通知")
}

// 看过的站长通知按时间和别的通知排在一起，翻页时不丢也不重。
func TestNotifyAmongOthers(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.signup(t, "alice")
	bob := e.signup(t, "bob")
	db := e.svc.DB()
	alice, me := db.User.Query().Where(user.Username("alice")).OnlyX(ctx), db.User.Query().Where(user.Username("bob")).OnlyX(ctx)
	if _, err := e.svc.CreateThread(ctx, me, db.Board.Query().FirstIDX(ctx), "标题", "正文"); err != nil {
		t.Fatal(err)
	}
	start := e.svc.Now().Add(-100 * time.Hour).Truncate(time.Second)
	first := db.Post.Query().FirstX(ctx)
	for i := range 65 { // 每小时一条，三页
		post := db.Post.Create().SetThreadID(first.ThreadID).SetAuthorID(alice.ID).SetFloor(i + 2).SetBody("x").SetBodyHTML("<p>x</p>").SaveX(ctx)
		db.Notification.Create().SetUserID(me.ID).SetActorID(alice.ID).SetPostID(post.ID).SetKind("reply").SetCreatedAt(start.Add(time.Duration(i) * time.Hour)).ExecX(ctx)
	}
	for _, h := range []int{-5, 3, 20, 40, 64} {
		at := start.Add(time.Duration(h)*time.Hour + time.Minute)
		n := db.SiteNote.Create().SetActorID(alice.ID).SetTitle(fmt.Sprintf("通知%d号", h)).SetTotal(1).SetDoneAt(at).SetCreatedAt(at).SaveX(ctx)
		db.SiteNoteTo.Create().SetNoteID(n.ID).SetUserID(me.ID).SetReadAt(at).SetCreatedAt(at).ExecX(ctx)
	}
	all := ""
	for p := 1; p <= 4; p++ {
		_, page := e.do(bob, "GET", fmt.Sprintf("/notifications?page=%d", p), nil, nil)
		all += page
	}
	last := -1
	for _, h := range []int{64, 40, 20, 3, -5} {
		s := fmt.Sprintf("通知%d号", h)
		if strings.Count(all, s) != 1 {
			t.Errorf("%s 出现了 %d 次", s, strings.Count(all, s))
		}
		if at := strings.Index(all, s); at < last {
			t.Errorf("%s 的位置不对", s)
		} else {
			last = at
		}
	}
}
