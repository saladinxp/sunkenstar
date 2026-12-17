package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent/report"
)

func TestEditDeleteModerate(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-3"}}, nil)

	boards, _ := e.svc.Boards(ctx)
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"alice 的主题"}, "body": {"alice 的正文"}}, nil)
	threadPath := res.Request.URL.Path
	e.do(bob, "POST", threadPath+"/reply", url.Values{"body": {"bob 的回复"}}, nil)
	id, _ := strconv.Atoi(strings.TrimPrefix(threadPath, "/t/"))
	th, _ := e.svc.Thread(ctx, id)
	posts, _ := e.svc.Posts(ctx, th, 1)
	op, reply := posts[0], posts[1]
	opPath, replyPath := "/p/"+strconv.Itoa(op.ID), "/p/"+strconv.Itoa(reply.ID)

	// alice 只看得到自己 1 楼的编辑、删除按钮。
	_, html := e.do(alice, "GET", threadPath, nil, nil)
	if !strings.Contains(html, opPath+"/edit") || strings.Contains(html, replyPath+"/edit") || strings.Contains(html, "mod-bar") {
		t.Fatal("alice 看到的按钮不对")
	}
	res, _ = e.do(alice, "GET", replyPath+"/edit", nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(alice, "POST", replyPath+"/delete", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)

	// 编辑 1 楼：标题和内容一起改。刚发的帖子自己改算改错字，不显示"已编辑"。内容为空时留在编辑页。
	res, html = e.do(alice, "GET", opPath+"/edit", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `name="title"`) || !strings.Contains(html, "alice 的正文") {
		t.Fatal("编辑页没有标题框或原内容")
	}
	res, html = e.do(alice, "POST", opPath+"/edit", url.Values{"title": {"改过的标题"}, "body": {"  "}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "改过的标题") {
		t.Fatal("出错时应保留已填的标题")
	}
	res, html = e.do(alice, "POST", opPath+"/edit", url.Values{"title": {"改过的标题"}, "body": {"改过的**正文**"}}, nil)
	expect(t, res, 200)
	if res.Request.URL.Path != threadPath || !strings.Contains(html, "改过的标题") || !strings.Contains(html, "<strong>正文</strong>") || strings.Contains(html, "post-edited") {
		t.Fatalf("编辑后页面不对：%s", res.Request.URL.Path)
	}

	// 有别人的回复时，作者不能删整个主题。
	res, html = e.do(alice, "POST", opPath+"/delete", url.Values{}, nil)
	expect(t, res, http.StatusConflict)
	if !strings.Contains(html, "已经有别人回复了") {
		t.Fatal("没有说明为什么不能删")
	}

	// bob 删自己的回复：别人只看到提示，管理员还能看到原文和恢复按钮。
	res, _ = e.do(bob, "POST", replyPath+"/delete", url.Values{}, nil)
	expect(t, res, 200)
	_, html = e.do(alice, "GET", threadPath, nil, nil)
	if !strings.Contains(html, "这一楼已被作者删除") || strings.Contains(html, "bob 的回复") {
		t.Fatal("删除的楼层还显示着内容")
	}
	_, html = e.do(admin, "GET", threadPath, nil, nil)
	if !strings.Contains(html, "bob 的回复") || !strings.Contains(html, replyPath+"/restore") || !strings.Contains(html, "bob 删除") {
		t.Fatal("管理员应该能看到原文、谁删的和恢复按钮")
	}
	res, _ = e.do(admin, "POST", replyPath+"/restore", url.Values{}, nil)
	expect(t, res, 200)
	if _, html = e.do(alice, "GET", threadPath, nil, nil); !strings.Contains(html, "bob 的回复") {
		t.Fatal("恢复后应该重新显示")
	}

	// 版务：普通用户不能用；管理员置顶、锁定。锁定后作者不能编辑、普通用户不能回复。
	res, _ = e.do(alice, "POST", threadPath+"/mod", url.Values{"action": {"pin"}}, nil)
	expect(t, res, http.StatusForbidden)
	for _, a := range []string{"pin", "lock"} {
		res, _ = e.do(admin, "POST", threadPath+"/mod", url.Values{"action": {a}}, nil)
		expect(t, res, 200)
	}
	res, _ = e.do(admin, "POST", threadPath+"/mod", url.Values{"action": {"explode"}}, nil)
	expect(t, res, http.StatusBadRequest)
	_, html = e.do(admin, "GET", threadPath, nil, nil)
	if !strings.Contains(html, "取消置顶") || !strings.Contains(html, "解锁") {
		t.Fatal("置顶、锁定后按钮应该变成取消置顶、解锁")
	}
	_, html = e.do(alice, "GET", threadPath, nil, nil)
	if strings.Contains(html, opPath+"/edit") || !strings.Contains(html, "已锁定") {
		t.Fatal("锁定后作者不该再看到编辑按钮")
	}
	res, html = e.do(alice, "POST", opPath+"/edit", url.Values{"title": {"再改"}, "body": {"再改"}}, nil)
	expect(t, res, http.StatusForbidden)
	if !strings.Contains(html, "不能再编辑") {
		t.Fatal("没有说明锁定")
	}
	res, _ = e.do(bob, "POST", threadPath+"/reply", url.Values{"body": {"锁了还回"}}, nil)
	expect(t, res, http.StatusForbidden)

	// 任命 bob 当版主：只有管理员能任免；bob 的导航栏出现版务入口，能看日志，alice 不能。
	res, _ = e.do(alice, "POST", "/u/bob/role", url.Values{"role": {"moderator"}}, nil)
	expect(t, res, http.StatusForbidden)
	_, html = e.do(admin, "GET", "/u/bob", nil, nil)
	if !strings.Contains(html, `action="/u/bob/role"`) {
		t.Fatal("管理员在别人的主页上应该能改身份")
	}
	res, _ = e.do(admin, "POST", "/u/bob/role", url.Values{"role": {"moderator"}}, nil)
	expect(t, res, 200)
	res, _ = e.do(admin, "POST", "/u/bob/role", url.Values{"role": {"god"}}, nil)
	expect(t, res, http.StatusBadRequest)
	_, html = e.do(bob, "GET", "/", nil, nil)
	if !strings.Contains(html, `href="/admin/reports"`) {
		t.Fatal("版主的导航栏应该有版务入口")
	}
	res, html = e.do(bob, "GET", "/admin/log", nil, nil)
	expect(t, res, 200)
	for _, want := range []string{"置顶主题", "锁定主题", "修改身份", "member → moderator", "恢复楼层"} {
		if !strings.Contains(html, want) {
			t.Errorf("管理日志里缺少 %q", want)
		}
	}
	res, _ = e.do(alice, "GET", "/admin/log", nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(bob, "GET", "/admin", nil, nil)
	expect(t, res, http.StatusForbidden)

	// 版主删主题（写原因）：普通用户看不到了，版主看到提示，能恢复。
	res, _ = e.do(bob, "POST", opPath+"/delete", url.Values{"reason": {"重复的主题"}}, nil)
	expect(t, res, 200)
	res, _ = e.do(alice, "GET", threadPath, nil, nil)
	expect(t, res, http.StatusNotFound)
	_, html = e.do(alice, "GET", "/", nil, nil)
	if strings.Contains(html, "改过的标题") {
		t.Fatal("删掉的主题还在列表里")
	}
	res, html = e.do(bob, "GET", threadPath, nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, "这个主题已删除") || !strings.Contains(html, "恢复主题") {
		t.Fatal("版主看已删除的主题应该有提示和恢复按钮")
	}
	res, _ = e.do(bob, "POST", threadPath+"/mod", url.Values{"action": {"restore"}}, nil)
	expect(t, res, 200)
	res, _ = e.do(alice, "GET", threadPath, nil, nil)
	expect(t, res, 200)

	// 管理页显示最近的管理日志，包括删除原因。
	_, html = e.do(admin, "GET", "/admin", nil, nil)
	for _, want := range []string{"管理日志", "删除主题", "重复的主题", "恢复主题"} {
		if !strings.Contains(html, want) {
			t.Errorf("管理页缺少 %q", want)
		}
	}
}

func TestAuthorDeletesThread(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	boards, _ := e.svc.Boards(ctx)
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"发错了"}, "body": {"没人回复"}}, nil)
	threadPath := res.Request.URL.Path
	id, _ := strconv.Atoi(strings.TrimPrefix(threadPath, "/t/"))
	th, _ := e.svc.Thread(ctx, id)
	posts, _ := e.svc.Posts(ctx, th, 1)

	// 没人回复时作者能删，删完回到版块页；管理日志里不记作者自己的操作。
	res, _ = e.do(alice, "POST", "/p/"+strconv.Itoa(posts[0].ID)+"/delete", url.Values{}, nil)
	expect(t, res, 200)
	if res.Request.URL.Path != "/b/"+boards[0].Slug {
		t.Fatalf("删除主题后应回到版块页，实际 %s", res.Request.URL.Path)
	}
	res, _ = e.do(alice, "GET", threadPath, nil, nil)
	expect(t, res, http.StatusNotFound)
	if logs, _, _ := e.svc.ModLogs(ctx, 1, 10); len(logs) != 0 {
		t.Fatalf("作者自己删除不该写管理日志：%d", len(logs))
	}
}

func TestReportsAndBans(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-3"}}, nil)
	carol := e.client(true)
	e.do(carol, "POST", "/register", url.Values{"username": {"carol"}, "email": {"carol@example.com"}, "password": {"password-4"}}, nil)

	boards, _ := e.svc.Boards(ctx)
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"alice 的主题"}, "body": {"alice 的正文"}}, nil)
	threadPath := res.Request.URL.Path
	e.do(bob, "POST", threadPath+"/reply", url.Values{"body": {"快来买广告"}}, nil)
	id, _ := strconv.Atoi(strings.TrimPrefix(threadPath, "/t/"))
	th, _ := e.svc.Thread(ctx, id)
	posts, _ := e.svc.Posts(ctx, th, 1)
	op, spam := posts[0], posts[1]
	spamReport := "/p/" + strconv.Itoa(spam.ID) + "/report"

	// alice 能举报 bob 的楼层，不能举报自己的；管理员不显示举报。
	_, html := e.do(alice, "GET", threadPath, nil, nil)
	if !strings.Contains(html, spamReport) || strings.Contains(html, "/p/"+strconv.Itoa(op.ID)+"/report") {
		t.Fatal("alice 看到的举报按钮不对")
	}
	_, html = e.do(admin, "GET", threadPath, nil, nil)
	if strings.Contains(html, spamReport) {
		t.Fatal("管理员不应该有举报按钮")
	}

	// HTMX 举报：成功换成"已举报"；选"其他"不写说明，换成带错误、展开的菜单。
	hx := map[string]string{"HX-Request": "true"}
	res, html = e.do(alice, "POST", spamReport, url.Values{"reason": {"spam"}, "note": {"广告"}}, hx)
	expect(t, res, 200)
	if !strings.Contains(html, "已举报，谢谢") {
		t.Fatalf("举报后的片段不对：%s", html)
	}
	_, html = e.do(alice, "GET", threadPath, nil, nil)
	if strings.Contains(html, spamReport) || !strings.Contains(html, "已举报") {
		t.Fatal("举报过的楼层应该显示已举报")
	}
	res, html = e.do(carol, "POST", spamReport, url.Values{"reason": {"other"}}, hx)
	expect(t, res, 200)
	if !strings.Contains(html, "选了“其他”") || !strings.Contains(html, "open") {
		t.Fatalf("出错的片段不对：%s", html)
	}
	// 普通表单提交：回到那层楼。
	res, _ = e.do(carol, "POST", spamReport, url.Values{"reason": {"spam"}}, nil)
	expect(t, res, 200)
	if res.Request.URL.Path != threadPath {
		t.Fatalf("举报后应该回到帖子，实际 %s", res.Request.URL.Path)
	}
	res, _ = e.do(bob, "POST", spamReport, url.Values{"reason": {"spam"}}, nil)
	expect(t, res, http.StatusForbidden)

	// 管理员：导航上有数字，管理页有提示，队列里能看到。
	_, html = e.do(admin, "GET", "/", nil, nil)
	if !strings.Contains(html, `class="nav-count"`) {
		t.Fatal("导航栏应该显示待处理举报数")
	}
	_, html = e.do(admin, "GET", "/admin", nil, nil)
	if _, card, ok := strings.Cut(html, `>举报</span>`); !ok || !strings.HasPrefix(strings.TrimSpace(card), "<b>1</b>") {
		t.Fatal("管理页应该提示有举报")
	}
	res, html = e.do(admin, "GET", "/admin/reports", nil, nil)
	expect(t, res, 200)
	for _, want := range []string{"快来买广告", "广告或刷屏", "×2", "alice", "carol", `value="举报：广告或刷屏"`, "/u/bob#ban"} {
		if !strings.Contains(html, want) {
			t.Errorf("举报队列里缺少 %q", want)
		}
	}
	res, _ = e.do(alice, "GET", "/admin/reports", nil, nil)
	expect(t, res, http.StatusForbidden)

	// 在队列里删除：回到队列，举报清空。
	res, html = e.do(admin, "POST", "/p/"+strconv.Itoa(spam.ID)+"/delete", url.Values{"reason": {"举报：广告或刷屏"}, "next": {"/admin/reports"}}, nil)
	expect(t, res, 200)
	if res.Request.URL.Path != "/admin/reports" || !strings.Contains(html, "没有待处理的举报") {
		t.Fatalf("删除后应该回到空队列，实际 %s", res.Request.URL.Path)
	}

	// 忽略：写进管理日志。
	res, _ = e.do(bob, "POST", threadPath+"/reply", url.Values{"body": {"正常的回复"}}, nil)
	expect(t, res, 200)
	posts, _ = e.svc.Posts(ctx, th, 1)
	fine := posts[2]
	e.do(alice, "POST", "/p/"+strconv.Itoa(fine.ID)+"/report", url.Values{"reason": {"abuse"}}, nil)
	res, html = e.do(admin, "POST", "/admin/reports/"+strconv.Itoa(fine.ID)+"/dismiss", url.Values{}, nil)
	expect(t, res, 200)
	if !strings.Contains(html, "没有待处理的举报") {
		t.Fatal("忽略后队列应该空了")
	}
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	if !strings.Contains(html, "忽略举报") || !strings.Contains(html, "1 条举报") {
		t.Fatal("管理日志里应该有忽略举报")
	}

	// 禁言：普通成员不能处罚别人；bob 被禁言后看到提示，不能回帖、发帖。
	res, _ = e.do(alice, "POST", "/u/bob/restrict", url.Values{"kind": {"mute"}, "duration": {"1d"}}, nil)
	expect(t, res, http.StatusForbidden)
	_, html = e.do(admin, "GET", "/u/bob", nil, nil)
	if !strings.Contains(html, `action="/u/bob/restrict"`) || !strings.Contains(html, "没有处罚") {
		t.Fatal("管理员在 bob 的主页上应该有处罚面板")
	}
	res, html = e.do(admin, "POST", "/u/bob/restrict", url.Values{"kind": {"mute"}, "duration": {"1d"}, "reason": {"刷屏"}}, nil)
	expect(t, res, 200)
	if res.Request.URL.Path != "/u/bob" || !strings.Contains(html, "刷屏") || !strings.Contains(html, `action="/u/bob/unrestrict"`) {
		t.Fatal("禁言后主页上应该显示处罚和解除按钮")
	}
	res, _ = e.do(admin, "POST", "/u/bob/restrict", url.Values{"kind": {"mute"}, "duration": {"2h"}}, nil)
	expect(t, res, http.StatusBadRequest)
	_, html = e.do(bob, "GET", threadPath, nil, nil)
	if !strings.Contains(html, "你已被禁言") || strings.Contains(html, `id="reply-body"`) || strings.Contains(html, `href="/new"`) {
		t.Fatal("被禁言的人应该看到提示，没有回复框和发帖按钮")
	}
	res, _ = e.do(bob, "POST", threadPath+"/reply", url.Values{"body": {"我偏要说"}}, nil)
	expect(t, res, http.StatusForbidden)
	res, html = e.do(bob, "GET", "/new", nil, nil)
	expect(t, res, http.StatusForbidden)
	if !strings.Contains(html, "你被禁言了") {
		t.Fatal("发帖页应该说明被禁言了")
	}

	// 封禁名单，解除后回到名单。
	res, html = e.do(admin, "GET", "/admin/bans", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, "bob") || !strings.Contains(html, "刷屏") || !strings.Contains(html, "/u/bob/unrestrict") {
		t.Fatal("封禁名单里应该有 bob")
	}
	res, html = e.do(admin, "POST", "/u/bob/unrestrict", url.Values{"next": {"/admin/bans"}}, nil)
	expect(t, res, 200)
	if res.Request.URL.Path != "/admin/bans" || !strings.Contains(html, "没有被禁言或封禁的人") {
		t.Fatal("解除后名单应该空了")
	}

	// 版主不能处罚管理员。
	e.do(admin, "POST", "/u/carol/role", url.Values{"role": {"moderator"}}, nil)
	res, _ = e.do(carol, "POST", "/u/"+url.PathEscape("站长")+"/restrict", url.Values{"kind": {"ban"}, "duration": {"forever"}}, nil)
	expect(t, res, http.StatusForbidden)

	// 封禁：bob 立刻掉线，登录时看到封禁原因。
	res, _ = e.do(carol, "POST", "/u/bob/restrict", url.Values{"kind": {"ban"}, "duration": {"forever"}, "reason": {"屡教不改"}, "purge": {"1"}}, nil)
	expect(t, res, 200)
	if p, _, _ := e.svc.PostWithThread(ctx, fine.ID); p.DeletedAt == nil {
		t.Fatal("封禁时勾选了清理，bob 最近的回复应该被删掉")
	}
	_, html = e.do(bob, "GET", "/", nil, nil)
	if strings.Contains(html, `class="nav-user"`) {
		t.Fatal("被封禁的人应该掉线")
	}
	res, html = e.do(bob, "POST", "/login", url.Values{"login": {"bob"}, "password": {"password-3"}}, nil)
	expect(t, res, http.StatusForbidden)
	if !strings.Contains(html, "这个账号已被封禁") || !strings.Contains(html, "屡教不改") {
		t.Fatal("登录页应该说明封禁原因")
	}
	_, html = e.do(carol, "GET", "/admin/log", nil, nil)
	for _, want := range []string{"禁言", "1 天 · 刷屏", "解除处罚", "封禁", "永久 · 屡教不改", "清理帖子"} {
		if !strings.Contains(html, want) {
			t.Errorf("管理日志里缺少 %q", want)
		}
	}
}

// TestReportsPager：举报多了能翻页，在后面的页上忽略以后还回到那一页。
func TestReportsPager(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for _, n := range []string{"阿猫", "alice", "bob"} {
		e.do(e.client(false), "POST", "/register", url.Values{"username": {n}, "email": {n + "@example.com"}, "password": {"password-" + n}}, nil)
	}
	admin := e.client(false)
	res, _ := e.do(admin, "POST", "/login", url.Values{"login": {"阿猫"}, "password": {"password-阿猫"}}, nil)
	expect(t, res, http.StatusSeeOther)
	alice, _ := e.svc.UserByName(ctx, "alice")
	bob, _ := e.svc.UserByName(ctx, "bob")
	boards, _ := e.svc.Boards(ctx)
	th, err := e.svc.CreateThread(ctx, alice, boards[0].ID, "一个主题", "一楼")
	if err != nil {
		t.Fatal(err)
	}
	first := 0
	for i := range 31 {
		p, err := e.svc.Reply(ctx, bob, th.ID, "第"+strconv.Itoa(i)+"条广告", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.svc.Report(ctx, alice, p.ID, report.ReasonSpam, ""); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = p.ID
		}
	}
	_, html := e.do(admin, "GET", "/admin/reports", nil, nil)
	contains(t, "第 1 页", html, "第 1 / 2 页，一共 31 层楼等着处理", `href="/admin/reports?page=2"`, "第30条广告")
	missing(t, "第 1 页", html, "第0条广告", `name="page"`)
	_, html = e.do(admin, "GET", "/admin/reports?page=2", nil, nil)
	contains(t, "第 2 页", html, "第0条广告", `<input type="hidden" name="page" value="2">`, `name="next" value="/admin/reports?page=2"`)
	res, _ = e.do(admin, "POST", "/admin/reports/"+strconv.Itoa(first)+"/dismiss", url.Values{"page": {"2"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/admin/reports?page=2" {
		t.Fatalf("忽略以后去了 %s", loc)
	}
	// 第 2 页已经空了：给第 1 页，不再有翻页。
	_, html = e.do(admin, "GET", "/admin/reports?page=2", nil, nil)
	contains(t, "只剩一页", html, "第30条广告", "第1条广告")
	missing(t, "只剩一页", html, `class="pager"`)
}
