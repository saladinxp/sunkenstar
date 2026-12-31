package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

func TestSlowPage(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
	e.svc.Now, e.svc.Loc = func() time.Time { return now }, time.UTC
	admin, alice := signUp(e, "boss"), signUp(e, "alice")
	guest := e.client(true)
	id := openThread(e, alice, "甜的咸的", "来吵")
	path := "/t/" + strconv.Itoa(id)
	posts, _ := e.svc.Posts(ctx, mustThread(t, e, id), 1)
	hx := map[string]string{"HX-Request": "true"}

	// 只有版主看得到、打得开。
	_, html := e.do(alice, "GET", path, nil, nil)
	notContains(t, "普通人的帖子页", html, path+"/slow", "慢速")
	contains(t, "普通人的帖子页", html, `id="pace-notes"`) // 空的留着，回帖以后换
	for _, m := range []string{"GET", "POST"} {
		res, _ := e.do(alice, m, path+"/slow", url.Values{"act": {"slow"}, "slow": {"5"}}, nil)
		expect(t, res, http.StatusForbidden)
	}
	_, html = e.do(admin, "GET", path, nil, nil)
	contains(t, "版务菜单", html, path+`/slow"`)
	res, html := e.do(admin, "GET", path+"/slow", nil, nil)
	expect(t, res, 200)
	contains(t, "设置页", html, `<option value="0" selected>不限</option>`, "10 分钟", "到时锁定", "立即锁定，到时解锁", "当前为 2026-12-01 04:00", `value="2026-12-02T04:00"`)
	notContains(t, "设置页", html, "不改", "取消定时")

	// 开慢速模式，回到帖子里能看到。
	res, html = e.do(admin, "POST", path+"/slow", url.Values{"act": {"slow"}, "slow": {"10"}, "for": {"1440"}}, nil)
	expect(t, res, 200)
	if res.Request.URL.Path != path {
		t.Fatalf("应该回到帖子：%s", res.Request.URL)
	}
	contains(t, "版主的帖子页", html, "慢速模式：每人须间隔 10 分钟才能再次回复，楼中楼也计算在内。", "持续至明天 04:00。", "你是版主，不受限制。")
	_, html = e.do(alice, "GET", path, nil, nil)
	contains(t, "用户的帖子页", html, "慢速模式：每人须间隔 10 分钟")
	notContains(t, "用户的帖子页", html, "你还需等待", "不受限制")
	_, html = e.do(guest, "GET", path, nil, nil)
	contains(t, "游客的帖子页", html, ">慢速</span>")

	// 就地回一条，说明跟着换成还要等多久；马上再回被拦，写的还在。
	_, html = e.do(alice, "POST", path+"/reply", url.Values{"body": {"咸的"}, "page": {"1"}}, hx)
	contains(t, "回帖的回应", html, `id="pace-notes" hx-swap-oob="true"`, "你还需等待", `data-opens-in="600"`, "<span data-left>10 分钟</span>")
	_, html = e.do(alice, "POST", path+"/reply", url.Values{"body": {"就是咸的"}, "page": {"1"}}, hx) // htmx 只认 200，错误放进回复框下面
	contains(t, "再回一条", html, "请等待 10 分钟后再回复")
	res, html = e.do(alice, "POST", path+"/reply", url.Values{"body": {"就是咸的"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没开 JS 再回一条", html, "请等待 10 分钟后再回复", ">就是咸的</textarea>")
	now = now.Add(9*time.Minute + 30*time.Second)
	_, html = e.do(alice, "POST", "/p/"+strconv.Itoa(posts[0].ID)+"/comments", url.Values{"body": {"咸的"}}, hx)
	contains(t, "楼中楼", html, "请等待 30 秒后再回复")
	now = now.Add(30 * time.Second)
	_, html = e.do(alice, "POST", "/p/"+strconv.Itoa(posts[0].ID)+"/comments", url.Values{"body": {"咸的"}}, hx)
	contains(t, "楼中楼的回应", html, "咸的", `id="pace-notes" hx-swap-oob="true"`, `data-opens-in="600"`)
	_, html = e.do(alice, "GET", "/p/"+strconv.Itoa(posts[0].ID)+"/comments", nil, hx)
	notContains(t, "翻楼中楼", html, "pace-notes")

	// 再打开设置页，是现在的样子；"不改"留着原来的时间；填错了留在页面上。
	_, html = e.do(admin, "GET", path+"/slow", nil, nil)
	contains(t, "再打开设置页", html, `<option value="10" selected>10 分钟</option>`, `<option value="keep" selected>至明天 04:00，保持不变</option>`)
	until := *mustThread(t, e, id).SlowUntil
	e.do(admin, "POST", path+"/slow", url.Values{"act": {"slow"}, "slow": {"30"}, "for": {"keep"}}, nil)
	if th := mustThread(t, e, id); th.Slow != 30 || th.SlowUntil == nil || !th.SlowUntil.Equal(until) {
		t.Fatalf("时间不该变：%d %v", th.Slow, th.SlowUntil)
	}
	for _, v := range []url.Values{
		{"act": {"slow"}, "slow": {"x"}}, {"act": {"slow"}, "slow": {"99999"}},
		{"act": {"slow"}, "slow": {"5"}, "for": {"x"}},
	} {
		res, _ = e.do(admin, "POST", path+"/slow", v, nil)
		expect(t, res, http.StatusUnprocessableEntity)
	}
	// 接口能设成下拉框里没有的数，页面上也要显示得出来。
	if _, err := e.svc.SetSlow(ctx, mustUser(t, e, "boss"), id, 45, time.Time{}); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(admin, "GET", path+"/slow", nil, nil)
	contains(t, "45 分钟", html, `<option value="45" selected>45 分钟</option>`, `<option value="" selected>始终开启</option>`)
	e.do(admin, "POST", path+"/slow", url.Values{"act": {"slow"}, "slow": {"0"}}, nil)
	_, html = e.do(alice, "GET", path, nil, nil)
	notContains(t, "关了以后", html, "慢速")

	// 定时锁上：自己选时间，填错了留着。
	res, html = e.do(admin, "POST", path+"/slow", url.Values{"act": {"lock"}, "do": {"lock"}, "when": {"at"}, "at": {"2026-11-01T08:00"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "过去的时间", html, "请选择当前时间之后的时间", `value="2026-11-01T08:00"`, `<option value="at" selected>`)
	_, html = e.do(admin, "POST", path+"/slow", url.Values{"act": {"lock"}, "do": {"lock"}, "when": {"at"}, "at": {"2026-12-03T08:30:00"}}, nil)
	contains(t, "定好以后", html, "这个帖子将于星期四 08:30 自动锁定。")
	_, html = e.do(alice, "GET", path, nil, nil)
	contains(t, "用户看到的", html, "这个帖子将于星期四 08:30 自动锁定。")
	_, html = e.do(admin, "GET", path+"/slow", nil, nil)
	contains(t, "设置页上的定时", html, "这个帖子将于星期四 08:30 自动锁定。", `name="act" value="clear"`)
	// 取消：按钮和表单里别的一起交上来。
	e.do(admin, "POST", path+"/slow", url.Values{"act": {"lock", "clear"}, "do": {"lock"}, "when": {"60"}}, nil)
	if th := mustThread(t, e, id); th.TurnAt != nil {
		t.Fatal("没取消")
	}

	// 现在就锁，到时候解开。用户看到什么时候解开，到了整页刷新就能回。
	_, html = e.do(admin, "POST", path+"/slow", url.Values{"act": {"lock"}, "do": {"until"}, "when": {"60"}}, nil)
	contains(t, "版主看锁着的", html, "已锁定，仅版主可以回复。", "今天 05:10 自动解锁。", `id="reply-body"`)
	_, html = e.do(alice, "GET", path, nil, nil)
	contains(t, "用户看锁着的", html, "这个帖子已锁定，不能再回复。", "今天 05:10 自动解锁。", `data-opens-in="3602"`, "帖子已解锁")
	notContains(t, "用户看锁着的", html, `id="reply-body"`)
	_, html = e.do(admin, "GET", path+"/slow", nil, nil)
	contains(t, "锁着时的设置页", html, "这个帖子当前已锁定", `type="hidden" name="do" value="until"`)
	notContains(t, "锁着时的设置页", html, "到时锁定")
	now = now.Add(time.Hour)
	if n, err := e.svc.TurnLocks(ctx); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	_, html = e.do(alice, "GET", path, nil, nil)
	contains(t, "解开以后", html, `id="reply-body"`)

	// 管理日志上说得清楚。
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", html, "开启慢速模式", "每人间隔 10 分钟，至 2026-12-02 04:00", "每人间隔 45 分钟", "关闭慢速模式",
		"定时锁定", "2026-12-03 08:30 锁定", "锁定至 2026-12-01 05:10", "取消定时锁定", "到时自动解锁")

	// 英文。
	en := map[string]string{"Cookie": "lang=en"}
	if _, err := e.svc.SetSlow(ctx, mustUser(t, e, "boss"), id, 60, now.AddDate(0, 0, 10)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.LockAt(ctx, mustUser(t, e, "boss"), id, now.AddDate(0, 0, 40)); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(guest, "GET", path, nil, en)
	contains(t, "英文", html, ">Slow</span>")
	notContains(t, "英文", html, "slow.", "turn.")
}

func mustThread(t *testing.T, e *env, id int) *ent.Thread {
	t.Helper()
	th, err := e.svc.Thread(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return th
}

// TestSlowAPI 接口里的慢速模式和定时锁定。
func TestSlowAPI(t *testing.T) {
	e := newEnv(t)
	now := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
	signUp(e, "boss")
	bob := signUp(e, "bob")
	id := openThread(e, bob, "甜的咸的", "来吵")
	path := "/threads/" + strconv.Itoa(id)
	mod, post := newToken(t, e, "boss", forum.ScopeModerate), newToken(t, e, "boss", forum.ScopePost)
	e.svc.Now, e.svc.Loc = func() time.Time { return now }, time.UTC

	y := mod.call(200, "PATCH", path, obj{"slow": 15, "lock_at": "2026-12-02T08:00:30+08:00"})
	if idOf(y, "slow") != 15 || at(y, "lock_at") != "2026-12-02T00:00:00Z" || at(y, "unlock_at") != nil || at(y, "locked") != false {
		t.Fatal(y)
	}
	// 填错了说是哪一项。
	for _, c := range []struct {
		args  obj
		field string
	}{
		{obj{"slow": 9999}, "slow"}, {obj{"lock_at": "明天"}, "lock_at"},
		{obj{"unlock_at": "2020-01-01T00:00:00Z"}, "unlock_at"},
	} {
		if y = mod.call(422, "PATCH", path, c.args); at(y, "error", "fields", c.field) == nil {
			t.Errorf("%v：%v", c.args, y)
		}
	}
	if y = mod.call(200, "PATCH", path, obj{"slow": 0, "lock_at": ""}); at(y, "slow") != nil || at(y, "lock_at") != nil {
		t.Fatal(y)
	}
	if y = mod.call(200, "PATCH", path, obj{"unlock_at": "2026-12-01T05:00:00Z"}); at(y, "locked") != true || at(y, "unlock_at") != "2026-12-01T05:00:00Z" || at(y, "lock_at") != nil {
		t.Fatal(y)
	}
	if y = mod.call(422, "PATCH", path, obj{"lock_at": "2026-12-01T06:00:00Z"}); at(y, "error", "fields", "lock_at") == nil {
		t.Fatal(y)
	}
	post.call(403, "PATCH", path, obj{"slow": 5})
}
