package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

// TestFollowPages 测网页上的关注和屏蔽：帖子页的小铃铛、通知里的"N 条新回复"、个人主页的关注按钮和人数、
// 关注和粉丝名单、首页的"关注"标签、屏蔽菜单、屏蔽以后折起来的楼层和评论、私信、设置页的屏蔽名单。
func TestFollowPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	hx := map[string]string{"HX-Request": "true"}
	reg := func(name string) *http.Client {
		c := e.client(false)
		res, _ := e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-" + name}}, nil)
		expect(t, res, http.StatusSeeOther)
		return c
	}
	reg("站长") // 第一个注册的是管理员
	alice, bob, carol, guest := reg("alice"), reg("bob"), reg("carol"), e.client(false)
	au, bu, cu := mustUser(t, e, "alice"), mustUser(t, e, "bob"), mustUser(t, e, "carol")
	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	th, err := e.svc.CreateThreadIn(ctx, au, forum.ThreadInput{BoardID: boards[0].ID, Title: "alice 的主题", Body: "正文"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/t/" + strconv.Itoa(th.ID)

	// ---- 关注主题 ----
	// 游客、楼主看不到铃铛；别人看到"关注"。
	if _, html := e.do(guest, "GET", path, nil, nil); strings.Contains(html, "bm-watch") {
		t.Fatal("游客看不到关注按钮")
	}
	if _, html := e.do(alice, "GET", path, nil, nil); strings.Contains(html, "bm-watch") {
		t.Fatal("楼主本来就收到回复通知，不显示关注按钮")
	}
	_, html := e.do(bob, "GET", path, nil, nil)
	contains(t, "关注按钮", html, `class="bm bm-watch"`, `action="`+path+`/watch"`, `name="on" value="1"`)
	res, _ := e.do(guest, "POST", path+"/watch", url.Values{"on": {"1"}}, nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatalf("游客关注应去登录，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	// 开了 JS：只换按钮；连点两下还是关注着。
	for range 2 {
		res, html = e.do(bob, "POST", path+"/watch", url.Values{"on": {"1"}}, hx)
		expect(t, res, http.StatusOK)
		contains(t, "关注以后的按钮", html, `class="bm bm-watch on"`, `aria-pressed="true"`, "已关注", `name="on" value="0"`)
		if strings.Contains(html, "<html") {
			t.Fatal("HTMX 只换按钮")
		}
	}
	if on, _ := e.svc.Watching(ctx, bu.ID, th.ID); !on {
		t.Fatal("bob 应该关注了这个主题")
	}
	_, html = e.do(bob, "GET", path, nil, nil)
	contains(t, "帖子页显示已关注", html, `class="bm bm-watch on"`)
	// 没开 JS：回到原来那一页。carol 关注了又取消。
	e.do(carol, "POST", path+"/watch", url.Values{"on": {"1"}}, nil)
	res, _ = e.do(carol, "POST", path+"/watch", url.Values{"on": {"0"}, "page": {"2"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != path+"?page=2" {
		t.Fatalf("没开 JS 应回到原来那一页，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if on, _ := e.svc.Watching(ctx, cu.ID, th.ID); on {
		t.Fatal("carol 取消了关注")
	}
	res, _ = e.do(bob, "POST", "/t/99999/watch", url.Values{"on": {"1"}}, nil)
	expect(t, res, http.StatusNotFound)

	// 有人回复：关注的人收到一条通知，再有回复也只有这一条，后面写着几条新回复。
	if _, err := e.svc.Reply(ctx, cu, th.ID, "carol 的第一条回复", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Reply(ctx, cu, th.ID, "carol 的第二条回复", 0); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(bob, "GET", "/notifications", nil, nil)
	contains(t, "关注的主题有新回复", html, "在你关注的帖子里回复了", "共 2 条新回复", "carol 的第一条回复")
	if strings.Count(html, "在你关注的帖子里回复了") != 1 {
		t.Fatal("同一个主题只有一条未读的新回复通知")
	}

	// ---- 关注用户 ----
	_, html = e.do(guest, "GET", "/u/bob", nil, nil)
	contains(t, "游客看人数", html, `id="profile-follow"`, `href="/u/bob?tab=followers"`)
	if strings.Contains(html, "/u/bob/follow") || strings.Contains(html, "/u/bob/block") {
		t.Fatal("游客没有关注和屏蔽按钮")
	}
	if _, html = e.do(bob, "GET", "/u/bob", nil, nil); strings.Contains(html, "/u/bob/follow") || strings.Contains(html, "/u/bob/block") {
		t.Fatal("自己的主页上不能关注、屏蔽自己")
	}
	res, _ = e.do(bob, "POST", "/u/bob/follow", url.Values{"on": {"1"}}, nil)
	expect(t, res, http.StatusBadRequest)
	_, html = e.do(alice, "GET", "/u/bob", nil, nil)
	contains(t, "别人的主页", html, `action="/u/bob/follow"`, `class="btn btn-primary btn-sm follow-btn"`, `action="/u/bob/block"`, "屏蔽 bob？")
	// 开了 JS：换按钮，粉丝数跟着换（hx-swap-oob）。
	res, html = e.do(alice, "POST", "/u/bob/follow", url.Values{"on": {"1"}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "关注以后", html, `follow-btn on`, "已关注", "取消关注", `id="profile-follow"`, `hx-swap-oob="true"`, `<b>1</b>`)
	// 没开 JS：回到他的主页。
	res, _ = e.do(carol, "POST", "/u/bob/follow", url.Values{"on": {"1"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/u/bob" {
		t.Fatalf("没开 JS 关注以后回到主页，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, followers, _ := e.svc.FollowCounts(ctx, bu.ID); followers != 2 {
		t.Fatalf("bob 应有 2 个粉丝，得到 %d", followers)
	}
	// 名单。
	_, html = e.do(guest, "GET", "/u/bob?tab=followers", nil, nil)
	contains(t, "粉丝名单", html, "bob 的粉丝", `href="/u/alice"`, `href="/u/carol"`)
	_, html = e.do(guest, "GET", "/u/alice?tab=following", nil, nil)
	contains(t, "关注名单", html, "alice 关注的用户", `class="people-link" href="/u/bob"`)
	_, html = e.do(carol, "GET", "/u/carol?tab=followers", nil, nil)
	contains(t, "自己没有粉丝", html, "暂无粉丝")

	// 关注的人发主题：粉丝收到通知；首页"关注"标签里有他的主题和自己关注的主题。
	if _, err := e.svc.CreateThreadIn(ctx, bu, forum.ThreadInput{BoardID: boards[0].ID, Title: "bob 的新主题", Body: "大家好"}); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(alice, "GET", "/notifications", nil, nil)
	contains(t, "关注的人发了新主题", html, "发了新主题", "bob 的新主题")
	_, html = e.do(alice, "GET", "/", nil, nil)
	contains(t, "登录以后首页有关注标签", html, `href="/?sort=follow"`)
	if _, html = e.do(guest, "GET", "/", nil, nil); strings.Contains(html, "sort=follow") {
		t.Fatal("游客没有关注标签")
	}
	res, _ = e.do(guest, "GET", "/?sort=follow", nil, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/login?next=%2F%3Fsort%3Dfollow" {
		t.Fatalf("游客看关注标签应去登录，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	e.wear(alice, "clean") // 潮汐的右栏还有本周热议，里面什么帖子都可能有
	_, html = e.do(alice, "GET", "/?sort=follow", nil, nil)
	contains(t, "alice 的关注标签", html, "bob 的新主题")
	if strings.Contains(html, "alice 的主题") {
		t.Fatal("自己发的主题不在关注标签里（没有关注它）")
	}
	_, html = e.do(bob, "GET", "/?sort=follow", nil, nil)
	contains(t, "bob 的关注标签", html, "alice 的主题")
	_, html = e.do(reg("dave"), "GET", "/?sort=follow", nil, nil)
	contains(t, "空的关注标签", html, "暂无关注的内容", "你关注的用户发布的主题")

	// ---- 屏蔽 ----
	// 管理员不能屏蔽：没有菜单，硬提交 403。不能屏蔽自己。
	if _, html = e.do(alice, "GET", "/u/"+url.PathEscape("站长"), nil, nil); strings.Contains(html, "/block") {
		t.Fatal("管理员的主页上没有屏蔽")
	}
	res, html = e.do(alice, "POST", "/u/"+url.PathEscape("站长")+"/block", url.Values{"on": {"1"}}, nil)
	expect(t, res, http.StatusForbidden)
	contains(t, "屏蔽管理员", html, "不能屏蔽版主和管理员")
	res, _ = e.do(alice, "POST", "/u/alice/block", url.Values{"on": {"1"}}, nil)
	expect(t, res, http.StatusBadRequest)

	// alice 屏蔽 bob：回到他的主页，换成提示条，关注按钮和菜单没了，关注也取消了。
	res, _ = e.do(alice, "POST", "/u/bob/block", url.Values{"on": {"1"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/u/bob" {
		t.Fatalf("屏蔽以后回到他的主页，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	_, html = e.do(alice, "GET", "/u/bob", nil, nil)
	contains(t, "屏蔽以后的主页", html, "你已屏蔽该用户", `class="profile-blocked"`, `name="on" value="0"`)
	if strings.Contains(html, "follow-btn") || strings.Contains(html, "block-menu") {
		t.Fatal("屏蔽以后没有关注按钮和屏蔽菜单")
	}
	if on, _ := e.svc.IsFollowing(ctx, au.ID, bu.ID); on {
		t.Fatal("屏蔽以后关注取消了")
	}
	// 屏蔽以后两边都不能关注。
	res, html = e.do(alice, "POST", "/u/bob/follow", url.Values{"on": {"1"}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "屏蔽了还想关注", html, "你已屏蔽对方，请先取消屏蔽再关注", `class="btn btn-primary btn-sm follow-btn"`)
	res, _ = e.do(alice, "POST", "/u/bob/follow", url.Values{"on": {"1"}}, nil)
	expect(t, res, http.StatusForbidden)
	_, html = e.do(bob, "POST", "/u/alice/follow", url.Values{"on": {"1"}}, hx)
	contains(t, "被屏蔽了还想关注", html, "当前无法关注该用户")

	// 列表里不显示 bob 的主题（别人照常看得到）；关注标签里也没有。
	if _, html = e.do(alice, "GET", "/", nil, nil); strings.Contains(html, "bob 的新主题") {
		t.Fatal("屏蔽的人的主题不在首页列表里")
	}
	if _, html = e.do(carol, "GET", "/", nil, nil); !strings.Contains(html, "bob 的新主题") {
		t.Fatal("别人照常看得到")
	}
	// bob 回帖、评论：alice 那里折起来，也不提醒她。
	bp, err := e.svc.Reply(ctx, bu, th.ID, "bob 来回帖了", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AddComment(ctx, bu, bp.ID, "bob 的评论", 0); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(alice, "GET", path, nil, nil)
	contains(t, "折起来的楼层", html, `class="post-hidden"`, "你已屏蔽该用户，点击查看此楼层", "bob 来回帖了", `class="cm-hidden"`, "已屏蔽，点击查看")
	if _, html = e.do(carol, "GET", path, nil, nil); strings.Contains(html, "post-hidden") || strings.Contains(html, "cm-hidden") {
		t.Fatal("别人看到的楼层不折")
	}
	if _, html = e.do(alice, "GET", "/notifications", nil, nil); strings.Contains(html, "bob 来回帖了") {
		t.Fatal("屏蔽的人回帖不提醒")
	}
	// 私信：两边都发不了。
	_, html = e.do(alice, "GET", "/messages/bob", nil, nil)
	contains(t, "屏蔽了的私信页", html, "你已屏蔽 bob，取消屏蔽后才能发私信")
	_, html = e.do(bob, "GET", "/messages/alice", nil, nil)
	contains(t, "被屏蔽的私信页", html, "当前无法给 alice 发私信")
	res, _ = e.do(bob, "POST", "/messages/alice", url.Values{"body": {"在吗"}}, nil)
	expect(t, res, http.StatusForbidden)

	// 设置页的屏蔽名单，取消屏蔽以后回到设置页。
	_, html = e.do(alice, "GET", "/settings/privacy", nil, nil)
	contains(t, "设置页的屏蔽名单", html, `id="blocked"`, `href="/u/bob" class="block-who"`, `name="next" value="settings"`)
	_, html = e.do(carol, "GET", "/settings/privacy", nil, nil)
	contains(t, "没有屏蔽谁", html, "未屏蔽任何用户")
	res, _ = e.do(alice, "POST", "/u/bob/block", url.Values{"on": {"0"}, "next": {"settings"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/settings/privacy?unblocked=1#blocked" {
		t.Fatalf("从设置页取消屏蔽回到设置页，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	_, html = e.do(alice, "GET", "/settings/privacy?unblocked=1", nil, nil)
	contains(t, "取消屏蔽的提示", html, "已取消屏蔽", "未屏蔽任何用户")
	_, html = e.do(alice, "GET", "/", nil, nil)
	contains(t, "取消屏蔽以后", html, "bob 的新主题")
	if _, html = e.do(alice, "GET", path, nil, nil); strings.Contains(html, "post-hidden") {
		t.Fatal("取消屏蔽以后楼层不再折起来")
	}
}

// 匿名版块里屏蔽不起作用：楼层不折、主题照常列出（不然等于告诉你代号背后是谁）。
func TestBlockAnonymous(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	reg := func(name string) *http.Client {
		c := e.client(false)
		res, _ := e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-" + name}}, nil)
		expect(t, res, http.StatusSeeOther)
		return c
	}
	reg("站长")
	alice := reg("alice")
	reg("bob")
	au, bu := mustUser(t, e, "alice"), mustUser(t, e, "bob")
	hole, err := e.svc.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Color: "teal", Position: 99, Anonymous: true})
	if err != nil {
		t.Fatal(err)
	}
	th, err := e.svc.CreateThreadIn(ctx, bu, forum.ThreadInput{BoardID: hole.ID, Title: "匿名的心事", Body: "说说"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Reply(ctx, bu, th.ID, "匿名回帖", 0); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetBlock(ctx, au, bu, true); err != nil {
		t.Fatal(err)
	}
	_, html := e.do(alice, "GET", "/t/"+strconv.Itoa(th.ID), nil, nil)
	contains(t, "匿名帖", html, "匿名回帖")
	if strings.Contains(html, "post-hidden") {
		t.Fatal("匿名帖里不折楼层")
	}
	_, html = e.do(alice, "GET", "/b/hole", nil, nil)
	contains(t, "匿名版块列表", html, "匿名的心事")
}
