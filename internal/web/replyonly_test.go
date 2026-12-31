package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/forum"
)

func hideBoard(t *testing.T, e *env, b *ent.Board, on bool) {
	t.Helper()
	if _, err := e.svc.UpdateBoard(context.Background(), b.ID, forum.BoardInput{Name: b.Name, Color: b.Color, Position: b.Position, ReplyToView: on}); err != nil {
		t.Fatal(err)
	}
}

// TestReplyOnlyNotLeaked 发带回复可见的内容，把会显示正文的地方都走一遍：没回过帖的人，页面源码里哪儿都不能有。
func TestReplyOnlyNotLeaked(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	regUser(t, e, "admin")
	alice, bob, carol := regUser(t, e, "alice"), regUser(t, e, "bobby"), regUser(t, e, "carol")
	a, b := mustUser(t, e, "alice"), mustUser(t, e, "bobby")
	bd := boardBySlug(t, e, "chat")
	hideBoard(t, e, bd, true)
	const body = "合集在这。\n\n:::hide 下载地址\n[暗号链接](https://pan.example.com/secret) 提取码||暗号||\n\n![暗号图](/uploads/2026/12/secret.png)\n:::\n"
	th, err := e.svc.CreateThreadIn(ctx, a, forum.ThreadInput{BoardID: bd.ID, Title: "资源帖", Body: body, Help: &forum.HelpInput{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetFollow(ctx, mustUser(t, e, "carol"), a, true); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Reply(ctx, b, th.ID, "谢谢楼主", 0); err != nil {
		t.Fatal(err)
	}
	p3, err := e.svc.Reply(ctx, a, th.ID, "@carol 补档。\n\n"+body, 2) // 楼主后面的楼层里也有，carol 收到通知
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.AcceptAnswer(ctx, a, p3.ID); err != nil { // 采纳的摘要、问答的结构化数据
		t.Fatal(err)
	}
	for _, who := range []string{"bobby", "carol"} { // 上今日最佳
		if _, err := e.svc.ToggleReaction(ctx, mustUser(t, e, who), p3.ID, "👍"); err != nil {
			t.Fatal(err)
		}
	}

	tp := "/t/" + strconv.Itoa(th.ID)
	guest := e.client(false)
	hx := map[string]string{"HX-Request": "true"}
	leaks := []string{"暗号", "secret", url.QueryEscape("暗号")}
	for _, c := range []struct {
		who  string
		c    *http.Client
		path string
		head map[string]string
		want string // 这一页确实显示了那段内容的外面
	}{
		{"游客", guest, tp, nil, "登录并回帖后，即可查看这段内容"},
		{"carol", carol, tp, nil, "回帖后才能查看这段内容"},
		{"carol", carol, tp + "?by=1", nil, "回帖后才能查看这段内容"},
		{"carol", carol, tp + "?quote=3", nil, "下载地址 ███"},
		{"carol", carol, tp + "/new?after=1&page=1", hx, "回帖后才能查看这段内容"},
		{"carol", carol, tp + "/new?after=1&page=1&by=1", hx, "回帖后才能查看这段内容"},
		{"carol", carol, "/notifications", nil, "下载地址 ███"},
		{"carol", carol, "/?sort=follow", nil, "资源帖"},
		{"游客", guest, "/", nil, "资源帖"},
		{"游客", guest, "/b/chat", nil, "资源帖"},
		{"游客", guest, "/top", nil, "下载地址 ███"},
		{"游客", guest, "/search?q=" + url.QueryEscape("合集"), nil, "下载地址 ███"},
		{"游客", guest, "/u/alice?tab=replies", nil, "下载地址 ███"},
		{"游客", guest, "/feed.xml", nil, "下载地址 ███"},
		{"游客", guest, tp + "/feed.xml", nil, "下载地址 ███"},
		// 回过帖的人看得到帖子里的，可摘要里照样盖着：引用出去就等于公开了
		{"bobby", bob, "/top", nil, "下载地址 ███"},
		{"bobby", bob, "/notifications", nil, "下载地址 ███"},
	} {
		res, page := e.do(c.c, "GET", c.path, nil, c.head)
		if res.StatusCode != 200 {
			t.Errorf("%s 打开 %s：%d", c.who, c.path, res.StatusCode)
			continue
		}
		contains(t, c.who+" "+c.path, page, c.want)
		notContains(t, c.who+" "+c.path, page, leaks...)
	}
	for _, skin := range []string{"clean", "muse", "tide", "nano"} {
		for who, c := range map[string]*http.Client{"游客": guest, "carol": carol} {
			e.do(c, "GET", "/skin/"+skin, nil, nil)
			_, page := e.do(c, "GET", tp, nil, nil)
			contains(t, skin+" "+who, page, `class="ro-lock"`, "下载地址")
			notContains(t, skin+" "+who, page, leaks...)
		}
	}
	// 猜不出来：搜里面有的和没有的，看到的一样
	for _, q := range []string{"secret", "secreu"} {
		_, page := e.do(carol, "GET", "/search?q="+q, nil, nil)
		contains(t, "搜 "+q, page, "未找到")
		notContains(t, "搜 "+q, page, "资源帖")
	}

	// 看得到的人：圈着、标着"回复可见"，里面的链接、图片、剧透照常。引用按钮带的摘要还是盖着的。
	for who, c := range map[string]*http.Client{"楼主": alice, "回帖后才能查看这段内容": bob} {
		_, page := e.do(c, "GET", tp, nil, nil)
		contains(t, who, page, `<section class="reply-only ro-open"><header><span class="ro-tag">回复可见</span>下载地址</header>`, "https://pan.example.com/secret", `<span class="spoiler" tabindex="0">暗号</span>`)
		notContains(t, who, page, `class="ro-lock"`)
		for _, q := range strings.Split(page, `data-quote="`)[1:] {
			q, _, _ = strings.Cut(q, `"`)
			notContains(t, who+"的引用按钮", q, leaks...)
		}
	}
	// 别人的编辑历史、源码看不到
	for _, path := range []string{"/p/" + strconv.Itoa(p3.ID) + "/history", "/p/" + strconv.Itoa(p3.ID) + "/edit"} {
		if res, page := e.do(bob, "GET", path, nil, nil); res.StatusCode == 200 {
			t.Errorf("%s 不该让别人看\n%s", path, page)
		}
	}

	// 版块关掉：谁都看得到，就是普通的一段；摘要里照旧盖着。
	hideBoard(t, e, bd, false)
	_, page := e.do(guest, "GET", tp, nil, nil)
	contains(t, "关掉以后", page, "https://pan.example.com/secret", `<section class="reply-only"><header>下载地址</header>`)
	notContains(t, "关掉以后", page, "ro-lock", "ro-open", "回复可见")
	_, page = e.do(guest, "GET", "/feed.xml", nil, nil)
	notContains(t, "关掉以后的订阅", page, leaks...)
}

// TestReplyOnlyFlow 走一遍：后台打开、发帖页的按钮、预览、报错、回帖以后就地打开、没开 JS 的、锁了以后。
func TestReplyOnlyFlow(t *testing.T) {
	e := newEnv(t)
	admin := regUser(t, e, "admin")
	alice, bob, carol := regUser(t, e, "alice"), regUser(t, e, "bobby"), regUser(t, e, "carol")
	bd := boardBySlug(t, e, "chat")
	id := strconv.Itoa(bd.ID)
	hx := map[string]string{"HX-Request": "true"}
	const body = "合集。\n\n:::hide\n提取码 zx81\n:::"

	// 没开的时候：没有按钮，写了发不出去，写的东西留着。
	_, page := e.do(alice, "GET", "/new", nil, nil)
	notContains(t, "没开时的发帖页", page, "data-hide-tool", ":::hide")
	res, page := e.do(alice, "POST", "/new", url.Values{"board": {id}, "title": {"资源"}, "body": {body}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没开时发帖", page, "这个版块不能使用回复可见", "提取码 zx81")

	// 后台打开，列表里有标记，再打开表单是勾着的。
	res, _ = e.do(admin, "POST", "/admin/boards/"+id, url.Values{"name": {bd.Name}, "color": {bd.Color}, "position": {"10"}, "reply_to_view": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(admin, "GET", "/admin/boards/"+id, nil, nil)
	contains(t, "版块表单", page, `name="reply_to_view" value="1" checked`)
	_, page = e.do(admin, "GET", "/admin/boards", nil, nil)
	contains(t, "版块列表", page, `<span class="um-tag ">回复可见</span>`)

	_, page = e.do(alice, "GET", "/new?board=chat", nil, nil)
	contains(t, "发帖页", page, `data-word="hide"`, `data-hide>`, ":::hide<br>")
	res, page = e.do(alice, "POST", "/preview", url.Values{"body": {body}}, nil)
	expect(t, res, http.StatusOK)
	contains(t, "预览", page, "回复可见", "提取码 zx81")
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {id}, "title": {"资源"}, "body": {body}}, nil)
	expect(t, res, http.StatusSeeOther)
	tp := threadOf(res)

	// 按钮只给楼主；别人写了报错。
	_, page = e.do(alice, "GET", tp, nil, nil)
	contains(t, "楼主的回复框", page, `data-spoiler-insert="#reply-body" data-block data-word="hide"`)
	_, page = e.do(bob, "GET", tp, nil, nil)
	contains(t, "没回过的人", page, `data-go-reply`, "前往回帖")
	notContains(t, "没回过的人", page, `data-word="hide"`, "zx81")
	res, page = e.do(bob, "POST", tp+"/reply", url.Values{"body": {body}, "page": {"1"}}, hx)
	contains(t, "别人写回复可见", page, "只有楼主可以使用回复可见")
	if res.Header.Get("HX-Retarget") != "#reply-error" {
		t.Errorf("报错该放在回复框下面：%v", res.Header)
	}

	// 回帖：新楼层追加上去，1 楼就地打开，说一声。第二次回帖就是平常的样子。
	res, page = e.do(bob, "POST", tp+"/reply", url.Values{"body": {"谢谢"}, "page": {"1"}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "第一次回帖", page, `id="f2"`, `hx-swap-oob="true"`, "提取码 zx81", `id="reply-opened"`, `href="#f1"`)
	notContains(t, "第一次回帖", page, "我的回帖在")
	_, page = e.do(bob, "POST", tp+"/reply", url.Values{"body": {"再顶一下"}, "page": {"1"}}, hx)
	contains(t, "第二次回帖", page, `id="f3"`)
	notContains(t, "第二次回帖", page, `id="reply-opened"`, `class="post-body" id="`, "zx81")

	// 没开 JS：回到 1 楼去看。
	res, _ = e.do(carol, "POST", tp+"/reply", url.Values{"body": {"求"}, "page": {"1"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != tp+"#f1" {
		t.Errorf("没开 JS 时回帖：%d %q", res.StatusCode, res.Header.Get("Location"))
	}
	_, page = e.do(carol, "GET", tp, nil, nil)
	contains(t, "回过以后", page, "提取码 zx81")

}

// TestReplyOnlyLater 接着走后面的情况：帖子长了在别的页回帖、锁了以后、先审后发。单独一个测试，免得碰上发帖的限流。
func TestReplyOnlyLater(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := regUser(t, e, "admin")
	alice, bob, dave := regUser(t, e, "alice"), regUser(t, e, "bobby"), regUser(t, e, "dave1")
	bd := boardBySlug(t, e, "chat")
	hideBoard(t, e, bd, true)
	id := strconv.Itoa(bd.ID)
	hx := map[string]string{"HX-Request": "true"}
	const body = "合集。\n\n:::hide\n提取码 zx81\n:::"
	th, err := e.svc.CreateThread(ctx, mustUser(t, e, "alice"), bd.ID, "资源", body)
	if err != nil {
		t.Fatal(err)
	}
	tid := th.ID
	tp := "/t/" + strconv.Itoa(tid)

	// 帖子长了，在第 1 页回帖：新楼层在第 2 页，1 楼就地打开，说明自己的回帖在哪。在没有这种内容的页回帖，照常跳过去。
	for range forum.PostsPerPage {
		if _, err := e.svc.Reply(ctx, mustUser(t, e, "bobby"), tid, "顶", 0); err != nil {
			t.Fatal(err)
		}
	}
	res, page := e.do(dave, "POST", tp+"/reply", url.Values{"body": {"查看"}, "page": {"1"}}, hx)
	expect(t, res, http.StatusOK)
	contains(t, "在第 1 页回帖", page, "提取码 zx81", "我的回帖在", tp+"?page=2#f32")
	notContains(t, "在第 1 页回帖", page, `id="f32"`)
	if res.Header.Get("HX-Redirect") != "" {
		t.Errorf("不用跳走：%v", res.Header)
	}
	eve := regUser(t, e, "evelyn")
	res, _ = e.do(eve, "POST", tp+"/reply", url.Values{"body": {"查看"}, "page": {"3"}}, hx)
	if got := res.Header.Get("HX-Redirect"); got != tp+"?page=2#f33" {
		t.Errorf("在别的页回帖：%q", got)
	}

	// 锁了：没回过的说清楚看不到了，不叫他去回帖。
	if _, err := e.svc.SetLocked(ctx, mustUser(t, e, "admin"), tid, true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*http.Client{regUser(t, e, "frank"), e.client(false)} {
		_, page = e.do(c, "GET", tp, nil, nil)
		contains(t, "锁了以后", page, "主题已锁定，不能再回复")
		notContains(t, "锁了以后", page, "zx81", "data-go-reply")
	}

	if _, err := e.svc.SetLocked(ctx, mustUser(t, e, "admin"), tid, false); err != nil {
		t.Fatal(err)
	}
	// 只有版主能回的版块：不叫人登录去回帖。
	in := forum.BoardInput{Name: bd.Name, Color: bd.Color, Position: bd.Position, ReplyToView: true, Reply: board.ReplyAccessStaff}
	if _, err := e.svc.UpdateBoard(ctx, bd.ID, in); err != nil {
		t.Fatal(err)
	}
	_, page = e.do(e.client(false), "GET", tp, nil, nil)
	contains(t, "只有版主能回", page, "回帖后才能查看这段内容")
	notContains(t, "只有版主能回", page, "zx81", "登录并回帖后")
	hideBoard(t, e, bd, true)

	// 先审后发：自己看得到自己写的，标着回复可见；回帖在等审核时说还在等。
	setMode := url.Values{"mode": {"all"}}
	res, _ = e.do(admin, "POST", "/admin/review/settings", setMode, nil)
	expect(t, res, http.StatusSeeOther)
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {id}, "title": {"资源二"}, "body": {body}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(admin, "GET", "/admin/review", nil, nil)
	contains(t, "审核队列", page, `class="ro-tag"`, "提取码 zx81")
	t2, err := e.svc.CreateThread(ctx, mustUser(t, e, "admin"), bd.ID, "资源三", body)
	if err != nil {
		t.Fatal(err)
	}
	t2p := "/t/" + strconv.Itoa(t2.ID)
	res, page = e.do(bob, "POST", t2p+"/reply", url.Values{"body": {"求"}, "page": {"1"}}, hx)
	expect(t, res, http.StatusOK)
	notContains(t, "压下来的回帖", page, "zx81")
	_, page = e.do(bob, "GET", t2p, nil, nil)
	contains(t, "在等审核", page, "你的回帖正在等待审核，通过后即可查看这段内容")
	notContains(t, "在等审核", page, "zx81", "data-go-reply")
	_, page = e.do(bob, "GET", t2p, nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文", page, "Your reply is waiting for review")
}

// TestReplyOnlyVideo 视频帖的视频放在标题下面，回帖以后就地换上的 1 楼不能再带一份。
func TestReplyOnlyVideo(t *testing.T) {
	e := newEnv(t)
	regUser(t, e, "admin")
	regUser(t, e, "alice")
	bob := regUser(t, e, "bobby")
	bd := boardBySlug(t, e, "chat")
	hideBoard(t, e, bd, true)
	th, err := e.svc.CreateThread(context.Background(), mustUser(t, e, "alice"), bd.ID, "看片", "https://www.bilibili.com/video/BV1GJ411x7h7\n\n:::hide 彩蛋\n提取码 zx81\n:::")
	if err != nil {
		t.Fatal(err)
	}
	tp := "/t/" + strconv.Itoa(th.ID)
	_, page := e.do(bob, "GET", tp, nil, nil)
	contains(t, "回帖以前", page, "BV1GJ411x7h7", "ro-lock")
	notContains(t, "回帖以前", page, "zx81")
	res, page := e.do(bob, "POST", tp+"/reply", url.Values{"body": {"已全部显示"}, "page": {"1"}}, map[string]string{"HX-Request": "true"})
	expect(t, res, http.StatusOK)
	contains(t, "回帖以后", page, `hx-swap-oob="true"`, "zx81")
	notContains(t, "回帖以后", page, "BV1GJ411x7h7")
}
