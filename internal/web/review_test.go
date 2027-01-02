package web_test

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/post"
)

// TestReviewSettingsPage 测后台的"先审后发"设置：只有管理员能进、保存以后 PRG、出错 422 留着填的、目录里有链接。
func TestReviewSettingsPage(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	mod := regUser(t, e, "bob")
	res, _ := e.do(admin, "POST", "/u/bob/role", url.Values{"role": {"moderator"}}, nil)
	expect(t, res, http.StatusSeeOther)
	for _, c := range []*http.Client{alice, mod} {
		res, _ = e.do(c, "GET", "/admin/review/settings", nil, nil)
		expect(t, res, http.StatusForbidden)
		res, _ = e.do(c, "POST", "/admin/review/settings", url.Values{"mode": {"all"}}, nil)
		expect(t, res, http.StatusForbidden)
	}

	res, html := e.do(admin, "GET", "/admin/review/settings", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "设置页", html, "先审后发", `name="mode" value="off" checked`, `name="posts"`, `value="3"`, `name="days"`, `name="flagged"`,
		`href="/admin/review/settings" class="on" aria-current="page"`, `href="/admin/words"`, `href="/admin/review"`)
	res, html = e.do(admin, "GET", "/admin/words", nil, nil)
	contains(t, "同一类别的页上面的标签", html, `href="/admin/review/settings"`)

	res, html = e.do(admin, "POST", "/admin/review/settings", url.Values{"mode": {"new"}, "posts": {"0"}, "days": {""}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "篇数天数都没填", html, "篇数和天数至少须填写一项", `name="mode" value="new" checked`)
	res, html = e.do(admin, "POST", "/admin/review/settings", url.Values{"mode": {"new"}, "posts": {"abc"}, "days": {"999"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "填得不对", html, "篇数须在 0 到 100 之间", "天数须在 0 到 365 之间", `value="abc"`, `value="999"`, "no-posts")
	if n := strings.Count(html, `class="lk-num has-err"`); n != 2 {
		t.Errorf("两个数字框都标出来：%d", n)
	}

	res, _ = e.do(admin, "POST", "/admin/review/settings", url.Values{"mode": {"new"}, "posts": {"2"}, "days": {"7"}, "flagged": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/admin/review/settings?saved=1" {
		t.Fatalf("Location = %q", loc)
	}
	res, html = e.do(admin, "GET", "/admin/review/settings?saved=1", nil, nil)
	contains(t, "保存以后", html, "已保存", `name="mode" value="new" checked`, `value="2"`, `value="7"`, `name="flagged" value="1" checked`)
	rs, err := e.svc.ReviewSettings(context.Background())
	if err != nil || rs.Mode != "new" || rs.Posts != 2 || rs.Days != 7 || !rs.Flagged {
		t.Fatalf("存下的设置 %+v %v", rs, err)
	}
	res, html = e.do(admin, "GET", "/admin/review/settings", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文设置页", html, "Pre-moderation", "New members", "Also hold posts that match the Flag list")
}

// TestReviewFlow 测整个流程：新人发主题去"我的待审核"、回帖变成只有自己看得到的占位卡；版务导航上的数字；
// 队列只给管得了的版主看；通过以后作者收到通知；驳回以后页头提醒、看过就不提醒；撤回；处理过的、发不出去的。
func TestReviewFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	bob := regUser(t, e, "bob")
	carol := regUser(t, e, "carol")
	boards, _ := e.svc.Boards(ctx)
	board := strconv.Itoa(boards[0].ID)
	// carol 是第二个版块的版块版主：看不到第一个版块的待审核。
	carolUser, _ := e.svc.UserByName(ctx, "carol")
	adminUser, _ := e.svc.UserByName(ctx, "站长")
	if _, err := e.svc.SetBoardMod(ctx, adminUser, boards[1].ID, carolUser, true); err != nil {
		t.Fatal(err)
	}
	res, _ := e.do(admin, "POST", "/new", url.Values{"board": {board}, "title": {"站长的主题"}, "body": {"一楼"}}, nil)
	expect(t, res, http.StatusSeeOther)
	loc, _ := url.Parse(res.Header.Get("Location"))
	threadPath := loc.Path
	res, _ = e.do(admin, "POST", "/admin/review/settings", url.Values{"mode": {"new"}, "posts": {"1"}, "days": {"0"}}, nil)
	expect(t, res, http.StatusSeeOther)

	// 新人发主题：去"我的待审核"，上面说交上去了。
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"新人报到"}, "body": {"大家好，**第一次**来"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if l := res.Header.Get("Location"); l != "/pending?sent=1" {
		t.Fatalf("压下来以后去 %q", l)
	}
	res, html := e.do(alice, "GET", "/pending?sent=1", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "我的待审核", html, "主题已提交", "新人报到", "<strong>第一次</strong>", "等待审核", "撤回", `name="next" value="/pending"`)

	// 回帖：HTMX 在最后一页时追加一张占位卡；整页提交跳到最后一页的占位卡。
	hx := map[string]string{"HX-Request": "true"}
	res, html = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"我也来回一个"}, "page": {"1"}}, hx)
	expect(t, res, http.StatusOK)
	if res.Header.Get("HX-Retarget") != "#held-posts" || res.Header.Get("HX-Reswap") != "beforeend" {
		t.Fatalf("占位卡的响应头 %v", res.Header)
	}
	contains(t, "占位卡", html, `class="post post-held"`, "我也来回一个", "仅你可见", "等待审核")
	notContains(t, "占位卡是片段", html, "<html")
	res, _ = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"再回一个"}, "reply_to": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if l := res.Header.Get("Location"); !strings.HasPrefix(l, threadPath) || !strings.Contains(l, "#held-") {
		t.Fatalf("整页回帖去 %q", l)
	}
	res, html = e.do(alice, "GET", threadPath, nil, nil)
	contains(t, "主题页上自己的占位卡", html, `id="held-posts"`, "我也来回一个", "再回一个", "回复 #1")
	res, html = e.do(bob, "GET", threadPath, nil, nil)
	notContains(t, "别人看主题页", html, "我也来回一个", "再回一个")
	res, html = e.do(alice, "GET", "/notifications", nil, nil)
	contains(t, "通知页的提醒", html, "你有 3 条帖子正在等待审核", `href="/pending"`)

	// 版务：导航上的数字、队列、谁看得到。
	res, html = e.do(admin, "GET", "/", nil, nil)
	contains(t, "导航上的数字", html, `title="3 条帖子待审核"`)
	res, html = e.do(admin, "GET", "/admin/review", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "审核队列", html, "新人报到", "我也来回一个", "再回一个", "新主题", "回帖", "今天注册", "尚未发过帖子", "held-yes", ">驳回<",
		`hx-post="/admin/review/`, `href="/u/alice#ban"`, `class="on"`)
	res, _ = e.do(bob, "GET", "/admin/review", nil, nil)
	expect(t, res, http.StatusForbidden)
	res, html = e.do(carol, "GET", "/admin/review", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "别的版块的版主", html, "暂无等待审核的帖子")
	notContains(t, "别的版块的版主", html, "新人报到")

	items, err := e.svc.DB().HeldPost.Query().Order(heldpost.ByID()).All(ctx)
	if err != nil || len(items) != 3 {
		t.Fatalf("待审核 %v %v", items, err)
	}
	thID, r1, r2 := items[0].ID, items[1].ID, items[2].ID
	res, _ = e.do(carol, "POST", "/admin/review/"+strconv.Itoa(thID)+"/approve", url.Values{}, hx)
	expect(t, res, http.StatusOK)
	if n, _ := e.svc.DB().HeldPost.Query().Count(ctx); n != 3 {
		t.Fatal("别的版块的版主通过了")
	}

	// 通过主题：卡片换成一行字，带着去看看；作者收到通知。
	res, html = e.do(admin, "POST", "/admin/review/"+strconv.Itoa(thID)+"/approve", url.Values{}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "通过以后", html, "已通过并发布", `href="/t/`)
	// 导航上、后台菜单里的数字跟着变：三条剩两条。
	contains(t, "还有几条", html, `hx-swap-oob="innerHTML:.n-mod"`, `hx-swap-oob="innerHTML:.n-held"`, `>2</span>`)
	_, menu := e.do(admin, "GET", "/admin/review", nil, nil)
	if n := strings.Count(menu, `<span class="n-held">`); n != 2 {
		t.Errorf("后台菜单里等审核的数字有 %d 处能换，应该是 2 处（宽屏的菜单、窄屏的标签）", n)
	}
	res, html = e.do(alice, "GET", "/notifications", nil, nil)
	contains(t, "通过的通知", html, "你的帖子已通过审核并发布", "新人报到", "notif-ok")
	notContains(t, "不说是谁通过的", html, "站长")
	// 再点一次：已经处理过了。
	res, html = e.do(admin, "POST", "/admin/review/"+strconv.Itoa(thID)+"/approve", url.Values{}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "处理过的", html, "该内容已处理过")

	// 发不出去：主题锁了。HTMX 把错误写在卡片上，整页是 409。
	res, _ = e.do(admin, "POST", threadPath+"/mod", url.Values{"action": {"lock"}}, nil)
	expect(t, res, http.StatusSeeOther)
	res, html = e.do(admin, "POST", "/admin/review/"+strconv.Itoa(r1)+"/approve", url.Values{}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "锁了的主题", html, "主题已锁定", `class="form-error held-error"`, "我也来回一个")
	res, html = e.do(admin, "POST", "/admin/review/"+strconv.Itoa(r1)+"/approve", url.Values{}, nil)
	expect(t, res, http.StatusConflict)
	contains(t, "整页的错误", html, "主题已锁定", "再回一个")
	res, _ = e.do(admin, "POST", threadPath+"/mod", url.Values{"action": {"unlock"}}, nil)
	expect(t, res, http.StatusSeeOther)

	// 驳回（没开 JS）：回到队列；作者页头上提醒，看过"我的待审核"以后不再提醒。
	res, _ = e.do(admin, "POST", "/admin/review/"+strconv.Itoa(r1)+"/reject", url.Values{"reason": {"别灌水"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if l := res.Header.Get("Location"); l != "/admin/review?done=rejected" {
		t.Fatalf("驳回以后去 %q", l)
	}
	res, html = e.do(admin, "GET", "/admin/review?done=rejected", nil, nil)
	contains(t, "驳回以后的队列", html, "已驳回。", "再回一个")
	notContains(t, "驳回以后的队列", html, "我也来回一个")
	res, html = e.do(alice, "GET", "/", nil, nil)
	contains(t, "页头提醒", html, "held-bar", "你有 1 条帖子未通过审核")
	res, html = e.do(alice, "GET", "/pending", nil, nil)
	contains(t, "驳回的", html, "未通过", "版主的理由：", "别灌水", "原文", "我也来回一个</textarea>", ">删除<")
	res, html = e.do(alice, "GET", "/", nil, nil)
	notContains(t, "看过以后", html, "held-bar")
	res, html = e.do(alice, "GET", threadPath, nil, nil)
	contains(t, "主题页上驳回的", html, "post-held-rejected", "别灌水")

	// 驳回理由太长：HTMX 把错误写在卡片上，理由留着。
	long := strings.Repeat("长", 201)
	res, html = e.do(admin, "POST", "/admin/review/"+strconv.Itoa(r2)+"/reject", url.Values{"reason": {long}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "理由太长", html, "held-error", `value="`+long+`"`)

	// 撤回：别人撤不了，自己 HTMX 撤回以后什么都不回。
	res, _ = e.do(bob, "POST", "/pending/"+strconv.Itoa(r2)+"/withdraw", url.Values{}, nil)
	expect(t, res, http.StatusNotFound)
	res, html = e.do(alice, "POST", "/pending/"+strconv.Itoa(r2)+"/withdraw", url.Values{}, hx)
	expect(t, res, http.StatusOK)
	if html != "" {
		t.Fatalf("撤回回了 %q", html)
	}
	res, _ = e.do(alice, "POST", "/pending/"+strconv.Itoa(r1)+"/withdraw", url.Values{"next": {"https://evil.example/"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if l := res.Header.Get("Location"); l != "/" {
		t.Fatalf("撤回以后去 %q", l)
	}
	res, html = e.do(admin, "POST", "/admin/review/"+strconv.Itoa(r2)+"/reject", url.Values{}, hx)
	contains(t, "撤回了的", html, "该内容已处理过")

	// alice 发过一篇（通过的主题），不再审。
	res, _ = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"这回直接发"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if l := res.Header.Get("Location"); strings.Contains(l, "held") {
		t.Fatalf("发够了还在审：%q", l)
	}

	// 管理日志、英文。
	res, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", html, "通过审核", "驳回待审核的帖子", "理由和原文", "别灌水 · 我也来回一个")
	res, html = e.do(admin, "GET", "/admin/review", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文队列", html, "Review", "Nothing waiting for review")
}

// TestReviewCommentFlow 走一遍楼中楼的先审后发：压下来以后接在自己看到的那层楼下面，别人看不到，
// 展开、翻页、别人的操作换掉整块时也还在；审核队列、"我的待审核"、通过、驳回、撤回和通知。
func TestReviewCommentFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	bob := regUser(t, e, "bob")
	boards, _ := e.svc.Boards(ctx)
	res, _ := e.do(admin, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"站长的主题"}, "body": {"一楼"}}, nil)
	expect(t, res, http.StatusSeeOther)
	loc, _ := url.Parse(res.Header.Get("Location"))
	threadPath := loc.Path
	res, _ = e.do(admin, "POST", threadPath+"/reply", url.Values{"body": {"二楼"}}, nil)
	expect(t, res, http.StatusSeeOther)
	p2, err := e.svc.DB().Post.Query().Where(post.Floor(2)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	part := "/p/" + strconv.Itoa(p2.ID) + "/comments"
	res, _ = e.do(admin, "POST", "/admin/review/settings", url.Values{"mode": {"new"}, "posts": {"1"}, "days": {"0"}}, nil)
	expect(t, res, http.StatusSeeOther)
	res, html := e.do(admin, "GET", "/admin/review/settings", nil, nil)
	contains(t, "设置页", html, "符合条件的用户发布的新主题、回帖和楼中楼会先进入“版务 → 待审核”", "主题、回帖和楼中楼均计入", "私信和编辑不审")

	// HTMX：换掉这层楼的楼中楼，后面多出自己等审核的那条，闪一下；评论框收起来。
	hx := map[string]string{"HX-Request": "true"}
	res, html = e.do(alice, "POST", part, url.Values{"body": {"新人来 **评论** 一句"}, "page": {"0"}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "压下来的评论", html, `id="cm`+strconv.Itoa(p2.ID)+`"`, "cm-item cm-held cm-new", "新人来 <strong>评论</strong> 一句", "等待审核", "仅你可见", ">撤回<")
	notContains(t, "压下来的评论是片段", html, "<html")
	// 没开 JS：跳到那一条上。
	res, _ = e.do(alice, "POST", part, url.Values{"body": {"再评论一句"}}, nil)
	expect(t, res, http.StatusSeeOther)
	items, err := e.svc.DB().HeldPost.Query().Order(heldpost.ByID()).All(ctx)
	if err != nil || len(items) != 2 {
		t.Fatalf("待审核 %v %v", items, err)
	}
	h1, h2 := strconv.Itoa(items[0].ID), strconv.Itoa(items[1].ID)
	if l := res.Header.Get("Location"); l != threadPath+"#held-"+h2 {
		t.Fatalf("没开 JS 时去 %q", l)
	}
	// 主题页和片段里自己都看得到，不在回帖的占位卡里；别人看不到。
	res, html = e.do(alice, "GET", threadPath, nil, nil)
	contains(t, "主题页", html, `id="held-`+h1+`"`, `id="held-`+h2+`"`, "再评论一句")
	notContains(t, "主题页", html, "post post-held")
	res, html = e.do(alice, "GET", part+"?page=1", nil, hx)
	contains(t, "展开的片段", html, `id="held-`+h1+`"`, `id="held-`+h2+`"`)
	res, html = e.do(bob, "GET", threadPath, nil, nil)
	notContains(t, "别人看主题页", html, "再评论一句", `id="held-`+h1+`"`)
	res, html = e.do(e.client(false), "GET", part, nil, hx)
	notContains(t, "没登录看片段", html, "再评论一句")

	// 队列里写着是楼中楼、在哪层楼；"我的待审核"里也是。
	res, html = e.do(admin, "GET", "/admin/review", nil, nil)
	contains(t, "审核队列", html, "楼中楼", "站长的主题", "再评论一句", "· 沙发", `href="`+threadPath+`#f2"`)
	res, html = e.do(alice, "GET", "/pending", nil, nil)
	contains(t, "我的待审核", html, "楼中楼 ·", "站长的主题", "· 沙发", "再评论一句")

	// 驳回：自己看到理由；页头有提醒。
	res, html = e.do(admin, "POST", "/admin/review/"+h2+"/reject", url.Values{"reason": {"别灌水"}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "驳回以后", html, "已驳回。")
	res, html = e.do(alice, "GET", threadPath, nil, nil)
	contains(t, "驳回了的评论", html, "cm-held-rejected", "别灌水", "未通过", ">删除<", "held-bar")

	// 楼层删了：说清楚发不出去。
	res, _ = e.do(admin, "POST", "/p/"+strconv.Itoa(p2.ID)+"/delete", url.Values{}, nil)
	expect(t, res, http.StatusSeeOther)
	res, html = e.do(admin, "POST", "/admin/review/"+h1+"/approve", url.Values{}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "楼层删了", html, "该楼层或主题已删除", "held-error")
	res, _ = e.do(admin, "POST", "/p/"+strconv.Itoa(p2.ID)+"/restore", url.Values{}, nil)
	expect(t, res, http.StatusSeeOther)

	// 通过：带着去那条评论的链接；作者的通知说的是评论，点开就是它。
	res, html = e.do(admin, "POST", "/admin/review/"+h1+"/approve", url.Values{}, hx)
	expect(t, res, http.StatusOK)
	c, err := e.svc.DB().Comment.Query().Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	at := threadPath + "?page=1&amp;c=" + strconv.Itoa(c.ID) + "#c" + strconv.Itoa(c.ID)
	contains(t, "通过以后", html, "已通过并发布", `href="`+at+`"`)
	res, html = e.do(alice, "GET", "/notifications", nil, nil)
	contains(t, "通过的通知", html, "你的评论已通过审核并发布", "新人来 评论 一句", `href="`+at+`"`)
	res, html = e.do(bob, "GET", threadPath, nil, nil)
	contains(t, "通过以后别人看得到", html, "新人来 <strong>评论</strong> 一句")

	// 删掉驳回了的那条：HTMX 什么都不回；没开 JS 时回到那层楼。
	res, html = e.do(alice, "POST", "/pending/"+h2+"/withdraw", url.Values{"next": {threadPath + "#cm" + strconv.Itoa(p2.ID)}}, nil)
	expect(t, res, http.StatusSeeOther)
	if l := res.Header.Get("Location"); l != threadPath+"#cm"+strconv.Itoa(p2.ID) {
		t.Fatalf("删掉以后去 %q", l)
	}
	// 通过了一条，够一篇了，不再审。
	res, html = e.do(alice, "POST", part, url.Values{"body": {"这回直接发"}}, hx)
	contains(t, "发够了以后", html, "这回直接发", "cm-new")
	notContains(t, "发够了以后", html, "cm-held")

	// 英文。
	res, html = e.do(admin, "GET", "/admin/review/settings", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文设置页", html, "threads, replies and comments")
}

// TestReviewReplyTarget 测审核队列里写着回的是谁、原话是什么，作者自己看到的那条写着"回复 某某"；
// 匿名主题里显示代号，版主旁边看得到是谁，作者看不到。
func TestReviewReplyTarget(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := regUser(t, e, "站长")
	alice, bob := regUser(t, e, "alice"), regUser(t, e, "bob")
	res, _ := e.do(admin, "POST", "/admin/boards", url.Values{"slug": {"hole"}, "name": {"树洞"}, "color": {"plum"}, "anonymous": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	boards, _ := e.svc.Boards(ctx)
	hx := map[string]string{"HX-Request": "true"}
	// 每个版块：站长发主题，bob 评论一楼。返回主题地址、楼中楼的地址、bob 那条评论的 ID。
	open := func(slug string) (path, part, cid string) {
		t.Helper()
		i := slices.IndexFunc(boards, func(b *ent.Board) bool { return (b.Slug == "hole") == (slug == "hole") })
		res, _ := e.do(admin, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[i].ID)}, "title": {"主题 " + slug}, "body": {"一楼写了**很多**"}}, nil)
		expect(t, res, http.StatusSeeOther)
		loc, _ := url.Parse(res.Header.Get("Location"))
		p, err := e.svc.DB().Post.Query().Order(post.ByID(entsql.OrderDesc())).First(ctx)
		if err != nil {
			t.Fatal(err)
		}
		part = "/p/" + strconv.Itoa(p.ID) + "/comments"
		res, _ = e.do(bob, "POST", part, url.Values{"body": {"bob 说 ||悄悄话|| 一句"}}, hx)
		expect(t, res, http.StatusOK)
		c, err := e.svc.DB().Comment.Query().Order(comment.ByID(entsql.OrderDesc())).First(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return loc.Path, part, strconv.Itoa(c.ID)
	}
	path, part, cid := open("open")
	holePath, holePart, holeCid := open("hole")
	res, _ = e.do(admin, "POST", "/admin/review/settings", url.Values{"mode": {"all"}, "posts": {"1"}, "days": {"0"}}, nil)
	expect(t, res, http.StatusSeeOther)
	queue := func() string {
		t.Helper()
		res, html := e.do(admin, "GET", "/admin/review", nil, nil)
		expect(t, res, http.StatusOK)
		return html
	}

	// 评论楼层：队列里是楼主和一楼的摘要；作者那边和发出来以后一样，不写回复谁。
	res, html := e.do(alice, "POST", part, url.Values{"body": {"评论楼层"}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "评论楼层", html, "评论楼层", "cm-held")
	notContains(t, "评论楼层", html[strings.Index(html, "cm-held-list"):], `class="cm-to"`)
	contains(t, "队列：评论楼层", queue(), `class="held-to"`, `<a href="/u/%E7%AB%99%E9%95%BF">站长</a>`, "一楼写了很多")
	// 回复一条评论：剧透盖住。
	res, html = e.do(alice, "POST", part, url.Values{"body": {"回复评论"}, "reply_to": {cid}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "回复评论", html[strings.Index(html, "cm-held-list"):], `class="cm-to"`, `href="/u/bob"`)
	html = queue()
	contains(t, "队列：回复评论", html, `<a href="/u/bob">bob</a>`, "bob 说")
	notContains(t, "队列：回复评论", html, "悄悄话")
	res, html = e.do(alice, "GET", "/pending", nil, nil)
	contains(t, "我的待审核", html, "· 回复 bob")
	// 楼层删了：队列里说一声，内容还看得到。
	p, err := e.svc.DB().Post.Query().Where(post.HasCommentsWith(comment.BodyContains("悄悄话"))).Order(post.ByID()).First(ctx)
	if err != nil {
		t.Fatal(err)
	}
	reply := func(body string) {
		t.Helper()
		res, _ := e.do(alice, "POST", path+"/reply", url.Values{"body": {body}, "reply_to": {"1"}}, nil)
		expect(t, res, http.StatusSeeOther)
	}
	reply("回复一楼")
	contains(t, "队列：回复一楼", queue(), "· 回复 #1", "回复一楼")
	if err := e.svc.DB().Post.UpdateOneID(p.ID).SetDeletedAt(time.Now()).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	contains(t, "队列：楼层删了", queue(), "该楼层已删除")

	// 匿名主题：代号；版主看得到后面是谁，作者看不到。
	res, html = e.do(alice, "POST", holePart, url.Values{"body": {"匿名里回复评论"}, "reply_to": {holeCid}}, hx)
	expect(t, res, http.StatusOK)
	mine := html[strings.Index(html, "cm-held-list"):]
	contains(t, "匿名：自己看", mine, `class="cm-to"`, "anon-name")
	notContains(t, "匿名：自己看", mine, "bob")
	res, html = e.do(alice, "GET", holePath, nil, nil)
	notContains(t, "匿名：主题页", html, `href="/u/bob"`)
	res, html = e.do(alice, "GET", "/pending", nil, nil)
	contains(t, "匿名：我的待审核", html, "· 回复 匿名")
	html = queue()
	at := strings.Index(html, "主题 hole")
	contains(t, "匿名：队列", html[at:], "anon-name", "badge-real", `href="/u/bob"`)
}
