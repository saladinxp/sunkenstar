package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/forum"
)

// TestBoardAccessPages 把一个有内容的版块改成登录可见、仅版主可见，游客、普通用户、楼主、版主把每个地址都走一遍。
func TestBoardAccessPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := regUser(t, e, "站长")
	alice, bob := regUser(t, e, "alice"), regUser(t, e, "bobby")
	guest := e.client(false)
	b := boardBySlug(t, e, "chat")
	a := mustUser(t, e, "alice")
	th, err := e.svc.CreateThreadIn(ctx, a, forum.ThreadInput{BoardID: b.ID, Title: "暗号标题", Body: "暗号正文",
		Poll: &forum.PollInput{Question: "选哪个", Options: []string{"甲", "乙"}, MaxChoices: 1}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.svc.Reply(ctx, mustUser(t, e, "bobby"), th.ID, "暗号回帖 @alice", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AddComment(ctx, a, p.ID, "暗号评论", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.ToggleReaction(ctx, mustUser(t, e, "站长"), p.ID, "👍"); err != nil {
		t.Fatal(err)
	}
	tp, pp := "/t/"+strconv.Itoa(th.ID), "/p/"+strconv.Itoa(p.ID)

	// 直接指着这个版块、主题、楼层的地址。
	direct := []string{"/b/chat", tp, tp + "?page=1", tp + "/new?after=1", tp + "/poll", tp + "/draw", pp + "/comments", pp + "/edit", pp + "/history"}
	feeds := []string{"/b/chat/feed.xml", tp + "/feed.xml"}
	// 汇总的页面：打得开，只是不该有这个版块里的东西。
	lists := []string{"/", "/?sort=new", "/top", "/search?q=" + url.QueryEscape("暗号"), "/u/alice", "/u/bobby?tab=replies", "/feed.xml", "/sitemap.xml", "/new", "/notifications", "/wallet"}
	noLeak := func(who string, c *http.Client, name bool) {
		t.Helper()
		for _, path := range lists {
			res, body := e.do(c, "GET", path, nil, nil)
			if res.StatusCode != 200 && res.StatusCode != http.StatusSeeOther {
				t.Errorf("%s 打开 %s：%d", who, path, res.StatusCode)
			}
			bad := []string{"暗号标题", "暗号正文", "暗号回帖", "暗号评论", tp + `"`, tp + "#", tp + "<"}
			if name {
				bad = append(bad, "/b/chat", "闲聊灌水")
			}
			for _, s := range bad {
				if strings.Contains(body, s) {
					t.Errorf("%s 在 %s 里看到了 %q", who, path, s)
				}
			}
		}
	}
	set := func(view board.ViewAccess, thread board.ThreadAccess, reply board.ReplyAccess) {
		t.Helper()
		res, body := e.do(admin, "POST", "/admin/boards/"+strconv.Itoa(b.ID), url.Values{"name": {b.Name}, "color": {b.Color}, "position": {"10"},
			"view_access": {string(view)}, "thread_access": {string(thread)}, "reply_access": {string(reply)}, "min_level": {"0"}, "min_days": {"0"}}, nil)
		if res.StatusCode != http.StatusSeeOther {
			t.Fatalf("改权限：%d %s", res.StatusCode, body)
		}
	}
	// 先把公共的缓存装满，改权限以后不能还留着旧的。
	for _, path := range []string{"/", "/top"} {
		_, body := e.do(guest, "GET", path, nil, nil)
		contains(t, "公开时的 "+path, body, "暗号标题")
	}

	// ---- 登录可见 ----
	set("members", "all", "all")
	for _, path := range direct {
		res, body := e.do(guest, "GET", path, nil, nil)
		if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login?") {
			t.Errorf("登录可见时游客打开 %s：%d %s", path, res.StatusCode, res.Header.Get("Location"))
		}
		notContains(t, "跳转 "+path, body, "暗号")
	}
	res, _ := e.do(guest, "GET", tp+"?page=1", nil, nil)
	if got := res.Header.Get("Location"); got != "/login?why=board&next="+url.QueryEscape(tp+"?page=1") {
		t.Errorf("登录后该回到原来的地址：%s", got)
	}
	_, body := e.do(guest, "GET", res.Header.Get("Location"), nil, nil)
	contains(t, "登录页", body, "此版块登录后才能查看", `value="`+tp+`?page=1"`)
	res, _ = e.do(guest, "GET", tp+"/new?after=1", nil, map[string]string{"HX-Request": "true"})
	if res.Header.Get("HX-Redirect") == "" && res.StatusCode == 200 {
		t.Errorf("HTMX 请求：%d %v", res.StatusCode, res.Header)
	}
	for _, path := range feeds {
		for who, c := range map[string]*http.Client{"游客": guest, "alice": alice, "站长": admin} {
			if res, body := e.do(c, "GET", path, nil, nil); res.StatusCode != http.StatusNotFound || strings.Contains(body, "暗号") {
				t.Errorf("登录可见时 %s 订阅 %s：%d", who, path, res.StatusCode)
			}
		}
	}
	noLeak("登录可见时游客", guest, false)
	_, body = e.do(guest, "GET", "/", nil, nil)
	contains(t, "游客的导航", body, "闲聊灌水", "登录可见") // 看得到名字，点了去登录
	_, body = e.do(guest, "GET", "/search?q=x", nil, nil)
	notContains(t, "游客的搜索下拉框", body, "闲聊灌水")
	_, body = e.do(guest, "GET", "/sitemap.xml?part=site", nil, nil)
	notContains(t, "站点地图", body, "/b/chat")
	res, body = e.do(bob, "GET", tp, nil, nil)
	expect(t, res, 200)
	contains(t, "用户看登录可见的帖子", body, "暗号正文", "登录可见", `name="robots" content="noindex`)
	notContains(t, "没有订阅链接", body, tp+"/feed.xml")
	res, body = e.do(bob, "GET", "/b/chat", nil, nil)
	expect(t, res, 200)
	contains(t, "用户看登录可见的版块", body, "暗号标题", "登录后才能查看")
	notContains(t, "没有订阅链接", body, "/b/chat/feed.xml")
	if l := e.live(guest, "/live?t="+strconv.Itoa(th.ID)); l.res.StatusCode != http.StatusForbidden {
		t.Errorf("游客连实时推送：%d", l.res.StatusCode)
	}

	// ---- 仅版主可见 ----
	set("staff", "all", "all")
	for who, c := range map[string]*http.Client{"游客": guest, "alice（楼主）": alice, "bobby": bob} {
		for _, path := range append(direct, feeds...) {
			res, body := e.do(c, "GET", path, nil, nil)
			login := who == "游客" && strings.HasPrefix(res.Header.Get("Location"), "/login") // 本来就要登录的地址
			if res.StatusCode != http.StatusNotFound && !login {
				t.Errorf("仅版主时 %s 打开 %s：%d", who, path, res.StatusCode)
			}
			notContains(t, who+" 打开 "+path, body, "暗号", "闲聊灌水")
		}
		noLeak("仅版主时 "+who, c, true)
		if who != "游客" {
			if l := e.live(c, "/live?t="+strconv.Itoa(th.ID)); l.res.StatusCode == http.StatusOK {
				t.Errorf("%s 还能连这个主题的实时推送", who)
			}
			for path, form := range map[string]url.Values{
				tp + "/reply": {"body": {"还能回"}}, tp + "/poll": {"option": {"1"}}, tp + "/bookmark": {"on": {"1"}}, tp + "/watch": {"on": {"1"}},
				pp + "/react": {"e": {"👍"}}, pp + "/tip": {"amount": {"1"}}, pp + "/comments": {"body": {"还能评"}}, pp + "/report": {"reason": {"spam"}}, pp + "/delete": {},
				tp + "/help": {"action": {"open"}}, pp + "/accept": {},
			} {
				if res, body := e.do(c, "POST", path, form, nil); res.StatusCode != http.StatusNotFound || strings.Contains(body, "暗号") {
					t.Errorf("仅版主时 %s 提交 %s：%d", who, path, res.StatusCode)
				}
			}
			res, body := e.do(c, "POST", "/new", url.Values{"board": {strconv.Itoa(b.ID)}, "title": {"偷偷发"}, "body": {"正文"}}, nil)
			if res.StatusCode != http.StatusUnprocessableEntity || strings.Contains(body, "闲聊灌水") {
				t.Errorf("仅版主时 %s 发帖：%d", who, res.StatusCode)
			}
		}
	}
	res, body = e.do(admin, "GET", tp, nil, nil)
	expect(t, res, 200)
	contains(t, "管理员看仅版主的帖子", body, "暗号正文", "仅版主可见")
	// 公共的榜单管理员看也没有（大家看的是同一份）。
	_, body = e.do(admin, "GET", "/top", nil, nil)
	notContains(t, "管理员看排行榜", body, "暗号标题")
	if n, _ := e.svc.Boards(ctx); len(n) == 0 {
		t.Fatal("版块没了")
	}
}

// TestBoardAccessPosting 测公告版、门槛和只读版在页面上的样子：没有按钮、有说明，硬提交也不行。
func TestBoardAccessPosting(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	guest := e.client(false)
	bs, _ := e.svc.Boards(ctx)
	b, other := bs[0], bs[1]
	id := strconv.Itoa(b.ID)
	th, err := e.svc.CreateThread(ctx, mustUser(t, e, "站长"), b.ID, "公告", "正文")
	if err != nil {
		t.Fatal(err)
	}
	mine, err := e.svc.CreateThread(ctx, mustUser(t, e, "alice"), other.ID, "alice 的帖子", "正文")
	if err != nil {
		t.Fatal(err)
	}
	tp := "/t/" + strconv.Itoa(th.ID)
	posts, _ := e.svc.Posts(ctx, th, 1)
	set := func(form url.Values) (*http.Response, string) {
		t.Helper()
		f := url.Values{"name": {b.Name}, "color": {b.Color}, "position": {"10"}, "view_access": {"all"}, "thread_access": {"all"}, "reply_access": {"all"}, "min_level": {"0"}, "min_days": {"0"}}
		for k, v := range form {
			f[k] = v
		}
		return e.do(admin, "POST", "/admin/boards/"+id, f, nil)
	}
	ok := func(res *http.Response, _ string) { t.Helper(); expect(t, res, http.StatusSeeOther) }

	// 后台表单：修改页带着现在的值，填错了留在页面上说明，不改。
	res, body := set(url.Values{"thread_access": {"trusted"}, "min_level": {"0"}})
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没填门槛", body, "等级（2 级以上）和天数须至少填写一项", `value="trusted" selected`)
	res, body = set(url.Values{"view_access": {"everyone"}})
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "认不出的选项", body, "请从列表中选择一项")
	res, _ = set(url.Values{"min_days": {"abc"}})
	expect(t, res, http.StatusUnprocessableEntity)

	// 公告版。
	ok(set(url.Values{"thread_access": {"staff"}}))
	_, body = e.do(admin, "GET", "/admin/boards/"+id, nil, nil)
	contains(t, "修改版块页", body, `value="staff" selected`)
	_, body = e.do(admin, "GET", "/admin/boards", nil, nil)
	contains(t, "后台版块表", body, "发主题受限")
	for who, c := range map[string]*http.Client{"alice": alice, "游客": guest} {
		_, body = e.do(c, "GET", "/b/"+b.Slug, nil, nil)
		contains(t, who+"看公告版", body, "仅版主可以发主题")
		notContains(t, who+"看公告版没有发帖按钮", body, "/new?board="+b.Slug)
	}
	_, body = e.do(admin, "GET", "/b/"+b.Slug, nil, nil)
	contains(t, "管理员看公告版", body, "/new?board="+b.Slug)
	res, body = e.do(alice, "GET", "/new?board="+b.Slug, nil, nil)
	expect(t, res, 200)
	contains(t, "发帖页", body, b.Name+"：此版块仅版主可以发主题。", b.Name+"（仅版主可发布）", `value="`+id+`" disabled`)
	res, body = e.do(alice, "POST", "/new", url.Values{"board": {id}, "title": {"我也发公告"}, "body": {"写了好多字"}}, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "硬发公告", body, b.Name+"：此版块仅版主可以发主题。", "我也发公告", "写了好多字")
	res, body = e.do(alice, "GET", tp, nil, nil)
	expect(t, res, 200)
	contains(t, "公告能回", body, `action="`+tp+`/reply"`)
	res, _ = e.do(alice, "POST", tp+"/reply", url.Values{"body": {"收到"}}, nil)
	expect(t, res, http.StatusSeeOther)

	// 移不进公告版：版块版主看不到这个选项，硬提交也不行。
	if _, err := e.svc.SetBoardMod(ctx, mustUser(t, e, "站长"), other.ID, mustUser(t, e, "alice"), true); err != nil {
		t.Fatal(err)
	}
	mp := "/t/" + strconv.Itoa(mine.ID)
	_, body = e.do(alice, "GET", mp, nil, nil)
	contains(t, "版块版主能移动", body, `value="`+strconv.Itoa(bs[2].ID)+`"`)
	notContains(t, "移动的下拉框", body, `<option value="`+id+`"`)
	res, _ = e.do(alice, "POST", mp+"/mod", url.Values{"action": {"move"}, "board": {id}}, nil)
	expect(t, res, http.StatusForbidden)

	// 门槛。
	ok(set(url.Values{"thread_access": {"trusted"}, "reply_access": {"trusted"}, "min_level": {"3"}, "min_days": {"7"}}))
	_, body = e.do(alice, "GET", "/b/"+b.Slug, nil, nil)
	contains(t, "门槛说明", body, "达到 Lv.3、注册满 7 天才能发主题和回帖", "你当前为 Lv.1，已注册 0 天")
	_, body = e.do(alice, "GET", tp, nil, nil)
	contains(t, "回帖框换成说明", body, "在此版块回帖须达到 Lv.3、注册满 7 天。你当前为 Lv.1，已注册 0 天。")
	notContains(t, "没有回帖框，也没有去回复的按钮", body, `action="`+tp+`/reply"`, `href="#reply"`)
	_, body = e.do(guest, "GET", tp, nil, nil)
	contains(t, "游客先登录", body, "/login?next=", `href="#reply"`)
	res, body = e.do(alice, "POST", tp+"/reply", url.Values{"body": {"硬回"}}, map[string]string{"HX-Request": "true"})
	if res.Header.Get("HX-Retarget") != "#reply-error" || !strings.Contains(body, "达到 Lv.3") {
		t.Errorf("硬回帖：%d %v %s", res.StatusCode, res.Header, body)
	}
	res, body = e.do(alice, "POST", tp+"/reply", url.Values{"body": {"硬回"}}, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "没开 JS 时硬回帖", body, "达到 Lv.3")
	res, body = e.do(alice, "POST", "/p/"+strconv.Itoa(posts[0].ID)+"/comments", url.Values{"body": {"硬评"}}, map[string]string{"HX-Request": "true"})
	if !strings.Contains(body, "达到 Lv.3") {
		t.Errorf("硬评论：%d %s", res.StatusCode, body)
	}
	_, body = e.do(alice, "GET", "/p/"+strconv.Itoa(posts[0].ID)+"/comments", nil, map[string]string{"HX-Request": "true"})
	notContains(t, "评论区没有输入框", body, "<textarea")

	// 所有版块都不能发时，发帖页说一声。
	for _, x := range bs {
		if _, err := e.svc.UpdateBoard(ctx, x.ID, forum.BoardInput{Name: x.Name, Color: x.Color, Thread: board.ThreadAccessStaff}); err != nil {
			t.Fatal(err)
		}
	}
	carol := regUser(t, e, "carol-c")
	_, body = e.do(carol, "GET", "/new", nil, nil)
	contains(t, "一个版块都不能发", body, "当前没有你可以发主题的版块")

	// 英文界面。
	ok(set(url.Values{"view_access": {"members"}, "thread_access": {"trusted"}, "min_level": {"2"}}))
	e.do(carol, "GET", "/lang/en?next=/", nil, nil)
	_, body = e.do(carol, "GET", "/b/"+b.Slug, nil, nil)
	contains(t, "英文界面", body, "Sign in to view", "To start threads here, reach Lv.2", "Members only")
}
