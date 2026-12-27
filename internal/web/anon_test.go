package web_test

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// 匿名版块：后台建版块、改版块；发帖页的提示；帖子页、列表、搜索、通知、个人主页、钱包上，
// 游客和别人只看到代号，本人看到"我"，管理员看到"实为 xx"；引用不带 @；英文界面。
func TestAnonymousBoardPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := e.client(true) // 第一个注册的是管理员
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-2"}}, nil)
	carol := e.client(true)
	e.do(carol, "POST", "/register", url.Values{"username": {"carol"}, "email": {"carol@example.com"}, "password": {"password-3"}}, nil)
	guest := e.client(true)
	en := map[string]string{"Accept-Language": "en"}

	// 后台建一个匿名版块：表格里有"匿名"标和"修改"链接。
	res, page := e.do(alice, "POST", "/admin/boards", url.Values{"slug": {"hole"}, "name": {"树洞"}, "color": {"plum"}, "anonymous": {"1"}}, nil)
	expect(t, res, http.StatusOK)
	hole := boardBySlug(t, e, "hole")
	if !hole.Anonymous {
		t.Fatal("应该建成匿名版块")
	}
	editPath := "/admin/boards/" + strconv.Itoa(hole.ID)
	contains(t, "后台版块表", page, `<span class="um-tag ">匿名</span>`, `href="`+editPath+`"`)
	_, page = e.do(alice, "GET", "/admin/boards/new", nil, nil)
	contains(t, "新建版块", page, `name="anonymous" value="1"`)

	// 修改版块：只有管理员能打开；名字空着重新显示；保存后回到版块列表。
	res, _ = e.do(bob, "GET", editPath, nil, nil)
	if res.StatusCode != http.StatusForbidden && res.StatusCode != http.StatusNotFound {
		t.Fatalf("普通用户打开修改版块：%d", res.StatusCode)
	}
	res, _ = e.do(alice, "GET", "/admin/boards/9999", nil, nil)
	expect(t, res, http.StatusNotFound)
	res, page = e.do(alice, "GET", editPath, nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "修改版块页", page, "修改版块：树洞", `name="anonymous" value="1" checked`, `<option value="plum" selected>`, "已经发出去的帖子保持原样")
	res, page = e.do(alice, "POST", editPath, url.Values{"name": {" "}, "color": {"plum"}, "anonymous": {"1"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "名字空着", page, `<p class="field-err">`, `name="anonymous" value="1" checked`)
	noFollow := e.client(false)
	e.do(noFollow, "POST", "/login", url.Values{"login": {"alice"}, "password": {"password-1"}}, nil)
	res, _ = e.do(noFollow, "POST", editPath, url.Values{"name": {"树洞"}, "description": {"说点不方便署名的"}, "color": {"plum"}, "position": {"9"}, "anonymous": {"1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/admin/boards" {
		t.Fatalf("保存后跳到 %q", loc)
	}
	if hole = boardBySlug(t, e, "hole"); hole.Description != "说点不方便署名的" || hole.Position != 9 || !hole.Anonymous {
		t.Fatalf("改完：%+v", hole)
	}

	// 发帖页：匿名版块后面注明"匿名"，带着提示（选别的版块时藏起来）。
	_, page = e.do(bob, "GET", "/new?board=hole", nil, nil)
	contains(t, "发帖页", page, `data-anon>树洞（匿名）</option>`, `<p class="anon-note" data-anon-note>`)
	other := ""
	if bs, _ := e.svc.Boards(ctx); len(bs) > 1 {
		for _, b := range bs {
			if !b.Anonymous {
				other = b.Slug
			}
		}
	}
	_, page = e.do(bob, "GET", "/new?board="+other, nil, nil)
	contains(t, "发帖页（别的版块）", page, `<p class="anon-note" data-anon-note hidden>`)

	// bob 在树洞发帖，carol 回帖、评论、引用。
	res, _ = e.do(bob, "POST", "/new", url.Values{"board": {strconv.Itoa(hole.ID)}, "title": {"其实我不会游泳"}, "body": {"住在海边二十年"}}, nil)
	expect(t, res, http.StatusOK)
	threadPath := res.Request.URL.Path
	tid := mustAtoi(t, strings.TrimPrefix(threadPath, "/t/"))
	th, _ := e.svc.Thread(ctx, tid)
	if !th.Anonymous {
		t.Fatal("树洞里的帖子应该是匿名的")
	}
	ub, uc := mustUser(t, e, "bob"), mustUser(t, e, "carol")
	posts, _ := e.svc.Posts(ctx, th, 1)
	reply, err := e.svc.Reply(ctx, uc, tid, "我也不会，一起学吧", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AddComment(ctx, uc, posts[0].ID, "一起学吧", 0); err != nil {
		t.Fatal(err)
	}
	aliases, _ := e.svc.ThreadAliases(ctx, tid)
	opName := anonName(tid, aliases[ub.ID])
	carolName := anonName(tid, aliases[uc.ID])
	if opName == carolName {
		t.Fatalf("两个人的代号一样：%s", opName)
	}

	// 游客看帖子页：只有代号，看不到 bob 和 carol，也没有个人主页链接、等级和勋章。
	_, page = e.do(guest, "GET", threadPath, nil, nil)
	contains(t, "游客看匿名帖", page, opName, carolName, `class="post-author anon-name"`, "av-anon")
	for _, leak := range []string{"bob", "carol", "/u/", "badge-real", "badge-me", ">Lv", "post-badges"} {
		if strings.Contains(page, leak) {
			t.Errorf("游客看匿名帖不该有 %q", leak)
		}
	}
	// 本人看到自己的代号旁边有"我"，回复框上写着他叫什么；回复、引用用的也是代号，引用不带 @。
	// 管理员看到"实为 xx"，链到个人主页。
	_, page = e.do(bob, "GET", threadPath, nil, nil)
	quote := forum.QuoteTextAnon(carolName, 2, threadPath+"#f2", "我也不会，一起学吧", forum.QuoteLabels{})
	contains(t, "本人看匿名帖", page, `class="badge badge-me"`, "你在这个帖子里是 "+opName,
		`data-reply-name="`+carolName+`"`, `data-quote="`+html.EscapeString(quote)+`"`, `data-cm-name="`+carolName+`"`)
	if strings.Contains(page, "carol") || strings.Contains(quote, "@") {
		t.Error("本人看匿名帖露出了 carol，或者引用带了 @")
	}
	if strings.Contains(page, "实为") {
		t.Error("本人不该看到别人是谁")
	}
	_, page = e.do(alice, "GET", threadPath, nil, nil)
	contains(t, "管理员看匿名帖", page, `href="/u/bob" title="只有版主和管理员看得到代号后面是谁">实为 bob</a>`, `>实为 carol</a>`, "这是匿名帖，回复后你会得到一个代号")

	// 列表、版块页、搜索：代号和"匿名"标，没有真名。
	for _, path := range []string{"/", "/b/hole", "/search?q=" + url.QueryEscape("游泳")} {
		_, page = e.do(guest, "GET", path, nil, nil)
		contains(t, path, page, opName, `class="tag tag-anon"`)
		if strings.Contains(page, "/u/bob") || strings.Contains(page, ">bob<") {
			t.Errorf("%s 露出了 bob", path)
		}
	}
	// 四种风格的列表各有各的行，作者和最后回复的人都不能露出真名。
	for _, skin := range []string{"nano", "clean", "tide", "muse"} {
		_, page = e.do(guest, "GET", "/skin/"+skin+"?next=/", nil, nil)
		contains(t, skin+" 的列表", page, `data-skin="`+skin+`"`, opName, carolName, `class="tag tag-anon"`)
		lacksText(t, skin+" 的列表", page, "/u/bob", ">bob<", "/u/carol", ">carol<")
	}
	_, page = e.do(guest, "GET", "/b/hole", nil, nil)
	contains(t, "匿名版块页", page, `<p class="board-anon">`)

	// 通知：carol 回了 bob 的帖子还 @ 了他，bob 的通知里是 carol 的代号。
	_, page = e.do(bob, "GET", "/notifications", nil, nil)
	contains(t, "bob 的通知", page, `<b class="anon-name">`+carolName+`</b>`)
	if strings.Contains(page, "carol") {
		t.Error("通知里露出了 carol")
	}

	// 个人主页：别人看不到 bob 的匿名主题，也不算进主题数；bob 自己看得到，带着"匿名"标。
	_, page = e.do(guest, "GET", "/u/bob", nil, nil)
	if strings.Contains(page, "其实我不会游泳") {
		t.Error("游客在 bob 的主页上看到了匿名主题")
	}
	_, page = e.do(carol, "GET", "/u/carol?tab=replies", nil, nil)
	contains(t, "carol 自己的回复", page, "其实我不会游泳", `class="tag tag-anon"`)
	_, page = e.do(bob, "GET", "/u/carol?tab=replies", nil, nil)
	if strings.Contains(page, "其实我不会游泳") {
		t.Error("bob 在 carol 的主页上看到了匿名回复")
	}

	// 打赏：alice 给 carol 的匿名楼层打赏，carol 收到的通知和钱包流水里是"匿名路人"（alice 没在帖子里说过话）。
	ua := mustUser(t, e, "alice")
	if _, err := e.svc.AdjustCoins(ctx, ua, ua.ID, 100, "测试"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Tip(ctx, ua, reply.ID, 5); err != nil {
		t.Fatal(err)
	}
	_, page = e.do(carol, "GET", "/notifications", nil, nil)
	contains(t, "carol 的打赏通知", page, `<b class="anon-name">匿名路人</b>`)
	_, page = e.do(carol, "GET", "/wallet", nil, nil)
	contains(t, "carol 的钱包", page, "匿名路人")
	if strings.Contains(page, "alice") {
		t.Error("钱包流水里露出了 alice")
	}
	_, page = e.do(bob, "GET", threadPath, nil, nil)
	contains(t, "打赏的人", page, `<span class="tip-anon" title="匿名路人">`)

	// 英文界面：代号也是英文的。
	_, page = e.do(guest, "GET", threadPath, nil, en)
	contains(t, "英文匿名帖", page, "Anonymous ")
	if strings.Contains(page, "匿名") {
		t.Error("英文界面里还有中文代号")
	}

	// 版块改回普通：老帖子还是匿名，新帖子署名。
	res, _ = e.do(noFollow, "POST", editPath, url.Values{"name": {"树洞"}, "color": {"plum"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, page = e.do(guest, "GET", threadPath, nil, nil)
	contains(t, "改回普通以后的老帖子", page, opName)
	if strings.Contains(page, "/u/bob") {
		t.Error("改回普通以后老帖子露出了 bob")
	}
}

func boardBySlug(t *testing.T, e *env, slug string) *ent.Board {
	t.Helper()
	bs, err := e.svc.Boards(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bs {
		if b.Slug == slug {
			return b
		}
	}
	t.Fatalf("没有版块 %s", slug)
	return nil
}

// anonName 是中文界面里主题 tid 的 no 号代号（和 views 里一样算）。
func anonName(tid, no int) string {
	zh := []string{"海獭", "水母", "章鱼", "海马", "海龟", "灯笼鱼", "鹦鹉螺", "海星", "寄居蟹", "海豚", "鲸鱼", "海葵", "珊瑚", "虎鲸", "蝠鲼", "小丑鱼", "河豚", "海兔", "海参", "磷虾", "乌贼", "鮟鱇", "旗鱼", "海鳗", "海象", "海豹", "企鹅", "信天翁", "海鸥", "海胆", "海蛇", "鲨鱼"}
	c, round := forum.AliasCreature(tid, no)
	if round > 0 {
		return "匿名" + zh[c] + " " + strconv.Itoa(round+1)
	}
	return "匿名" + zh[c]
}
