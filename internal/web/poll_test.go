package web_test

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// 投票帖：发帖时附带投票，帖子页 1 楼下面是投票卡；投票、改投、结束都能用 HTMX，也能不用。
func TestPolls(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"admin"}, "email": {"admin@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-1"}}, nil)
	boards, _ := e.svc.Boards(ctx)
	board := strconv.Itoa(boards[0].ID)
	hx := map[string]string{"HX-Request": "true"}

	// 发帖页有折起来的"加个投票"。
	_, html := e.do(alice, "GET", "/new", nil, nil)
	if !strings.Contains(html, `<details class="poll-compose">`) || !strings.Contains(html, `name="poll_options"`) {
		t.Fatal("发帖页应有加个投票")
	}
	// 只有一个选项：回到发帖页，投票展开着，填过的还在。
	res, html := e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"吃什么"}, "body": {"投一下"}, "poll_options": {"火锅"}, "poll_max": {"1"}, "poll_days": {"0"}}, nil)
	expect(t, res, 422)
	if !strings.Contains(html, `<details class="poll-compose" open>`) || !strings.Contains(html, "投票须有 2 到 20 个选项") || !strings.Contains(html, ">火锅</textarea>") {
		t.Fatal("投票出错时应展开、带着错误和填过的内容")
	}

	// 多选（最多两项）、三天后结束。
	res, html = e.do(alice, "POST", "/new", url.Values{
		"board": {board}, "title": {"周五团建吃什么"}, "body": {"大家投一下"},
		"poll_question": {""}, "poll_options": {"火锅\n烧烤\n日料"}, "poll_max": {"2"}, "poll_days": {"3"},
	}, nil)
	expect(t, res, 200)
	threadPath := res.Request.URL.Path
	id, _ := strconv.Atoi(strings.TrimPrefix(threadPath, "/t/"))
	if !strings.Contains(html, `<section class="poll" id="poll" aria-labelledby="poll-q">`) || !strings.Contains(html, `<h2 class="poll-q" id="poll-q">周五团建吃什么</h2>`) {
		t.Fatal("帖子页应有投票卡，没写问题时用标题")
	}
	if !strings.Contains(html, "多选，最多 2 项") || !strings.Contains(html, "还剩 3 天") || !strings.Contains(html, "0 人参与") {
		t.Fatal("投票卡的说明不对")
	}
	if strings.Count(html, `type="checkbox" name="o"`) != 3 || !strings.Contains(html, "结束投票") {
		t.Fatal("楼主看到的应是多选表单和结束按钮")
	}
	th, _ := e.svc.Thread(ctx, id)
	pv, _ := e.svc.Poll(ctx, th, nil)
	opt := func(i int) string { return strconv.Itoa(pv.Options[i].ID) }

	// 列表里有"投票"标记。
	_, html = e.do(bob, "GET", "/", nil, nil)
	if !strings.Contains(html, `<span class="tag tag-poll" title="投票帖">`) {
		t.Fatal("列表里应标出投票帖")
	}
	// 没登录：只列出选项，提示登录后投票，看不到结果。
	_, html = e.do(e.client(false), "GET", threadPath, nil, nil)
	if !strings.Contains(html, "poll-opts-plain") || !strings.Contains(html, `>登录后投票</a>`) || strings.Contains(html, "poll-results") || strings.Contains(html, `name="o"`) {
		t.Fatal("没登录时的投票卡不对")
	}
	// bob 没投：表单，提示投了才能看结果，没有结束按钮。
	_, html = e.do(bob, "GET", threadPath, nil, nil)
	if !strings.Contains(html, "投票后才能查看结果") || strings.Contains(html, "结束投票") || strings.Contains(html, "poll-results") {
		t.Fatal("bob 的投票卡不对")
	}

	// 多选超过上限：HTMX 时卡片带着错误；不用 HTMX 时是错误页。
	res, html = e.do(bob, "POST", "/t/"+strconv.Itoa(id)+"/poll", url.Values{"o": {opt(0), opt(1), opt(2)}}, hx)
	expect(t, res, 200)
	if !strings.HasPrefix(html, `<section class="poll" id="poll"`) || !strings.Contains(html, "选择的项数不正确") {
		t.Fatalf("HTMX 出错：%s", html)
	}
	res, _ = e.do(bob, "POST", "/t/"+strconv.Itoa(id)+"/poll", url.Values{"o": {opt(0), opt(1), opt(2)}}, nil)
	expect(t, res, 422)

	// 不用 HTMX 投票：回到帖子，看到结果。
	res, html = e.do(bob, "POST", "/t/"+strconv.Itoa(id)+"/poll", url.Values{"o": {opt(0), opt(2)}}, nil)
	expect(t, res, 200)
	if res.Request.URL.Path != threadPath {
		t.Fatalf("投票后到了 %s", res.Request.URL)
	}
	if !strings.Contains(html, `<ol class="poll-results">`) || strings.Count(html, "我的选择") != 2 || !strings.Contains(html, "1 人参与") || !strings.Contains(html, "你已投票，结束前可以改投") {
		t.Fatal("投票后应看到结果")
	}
	if !strings.Contains(html, `<progress class="pr-bar" value="1" max="1" aria-hidden="true"></progress>`) || !strings.Contains(html, "<b>100%</b><span>1 票</span>") {
		t.Fatal("结果条不对")
	}
	// 改投：没开 JS 时 ?revote=1；HTMX 时取卡片。表单里勾着原来的选择。
	_, html = e.do(bob, "GET", threadPath+"?revote=1", nil, nil)
	if strings.Count(html, `name="o" value="`) != 3 || strings.Count(html, " checked>") != 2 || !strings.Contains(html, ">取消</a>") {
		t.Fatal("改投应显示勾着原来选择的表单")
	}
	res, html = e.do(bob, "GET", "/t/"+strconv.Itoa(id)+"/poll?revote=1", nil, hx)
	expect(t, res, 200)
	if !strings.HasPrefix(html, `<section class="poll" id="poll"`) || !strings.Contains(html, `type="submit">改投</button>`) {
		t.Fatalf("HTMX 改投卡片：%s", html)
	}
	res, html = e.do(bob, "POST", "/t/"+strconv.Itoa(id)+"/poll", url.Values{"o": {opt(1)}}, hx)
	expect(t, res, 200)
	if strings.Count(html, "我的选择") != 1 || !strings.Contains(html, "1 人参与") {
		t.Fatalf("改投以后：%s", html)
	}

	// 别人不能结束；楼主结束以后谁都能看结果、不能再投。
	res, _ = e.do(bob, "POST", "/t/"+strconv.Itoa(id)+"/poll/close", url.Values{}, nil)
	expect(t, res, 403)
	res, html = e.do(alice, "POST", "/t/"+strconv.Itoa(id)+"/poll/close", url.Values{}, hx)
	expect(t, res, 200)
	if !strings.Contains(html, `<section class="poll poll-closed" id="poll"`) || !strings.Contains(html, "已结束") || strings.Contains(html, "结束投票") {
		t.Fatalf("结束以后：%s", html)
	}
	_, html = e.do(e.client(false), "GET", threadPath, nil, nil)
	if !strings.Contains(html, "poll-results") || strings.Contains(html, "登录后投票") {
		t.Fatal("结束以后没登录也能看结果")
	}
	res, _ = e.do(admin, "POST", "/t/"+strconv.Itoa(id)+"/poll", url.Values{"o": {opt(0)}}, nil)
	expect(t, res, 200) // 刚好结束了：回到帖子，不算出错
	if th, _ = e.svc.Thread(ctx, id); th != nil {
		if pv, _ = e.svc.Poll(ctx, th, nil); pv.Poll.Voters != 1 {
			t.Fatalf("结束以后还能投：%d", pv.Poll.Voters)
		}
	}

	// 普通帖子没有投票卡，投票地址不存在。
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"普通帖子"}, "body": {"没有投票"}}, nil)
	plainPath := res.Request.URL.Path
	_, html = e.do(alice, "GET", plainPath, nil, nil)
	if strings.Contains(html, `id="poll"`) {
		t.Fatal("普通帖子不该有投票卡")
	}
	res, _ = e.do(alice, "POST", plainPath+"/poll", url.Values{"o": {"1"}}, nil)
	expect(t, res, 404)

	// 单选、不投也能看结果。
	res, html = e.do(alice, "POST", "/new", url.Values{
		"board": {board}, "title": {"猫还是狗"}, "body": {"选一个"},
		"poll_question": {"你更喜欢？"}, "poll_options": {"猫\n狗"}, "poll_max": {"1"}, "poll_days": {"0"}, "poll_show": {"1"},
	}, nil)
	expect(t, res, 200)
	_, html = e.do(bob, "GET", res.Request.URL.Path, nil, nil)
	if !strings.Contains(html, `<h2 class="poll-q" id="poll-q">你更喜欢？</h2>`) || strings.Count(html, `type="radio" name="o"`) != 2 || !strings.Contains(html, ">单选<") || strings.Contains(html, "还剩") || strings.Count(html, `<span class="po-num">0% · 0 票</span>`) != 2 {
		t.Fatal("单选投票卡不对")
	}
}
