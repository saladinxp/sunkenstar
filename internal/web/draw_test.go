package web_test

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// 掷骰子：发帖时由服务器掷，帖子里显示点数；发帖框有骰子菜单；编辑时骰子行不能改。
func TestDicePosts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	boards, _ := e.svc.Boards(ctx)
	board := strconv.Itoa(boards[0].ID)

	_, html := e.do(alice, "GET", "/new", nil, nil)
	if !strings.Contains(html, `<details class="dice-menu act-menu" data-dice-menu hidden>`) || !strings.Contains(html, `data-dice-insert="#body" data-dice="/roll 2d6"`) {
		t.Fatal("发帖页应有骰子菜单")
	}
	res, html := e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"跑团开局"}, "body": {"先攻\n/roll 2d6+1"}}, nil)
	expect(t, res, 200)
	threadPath := res.Request.URL.Path
	if !strings.Contains(html, `<div class="dice" data-dice="2d6+1">`) || strings.Count(html, `<span class="die">`) != 2 {
		t.Fatal("帖子里应有掷好的骰子")
	}
	if !strings.Contains(html, `data-dice-insert="#reply-body"`) {
		t.Fatal("回复框应有骰子菜单")
	}
	// 写法不对：回复框带着错误。
	res, html = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"/roll 1d1"}}, nil)
	expect(t, res, 422)
	if !strings.Contains(html, "骰子格式有误") {
		t.Fatal("骰子写法不对时应提示")
	}
	// 编辑时改了骰子：编辑页带着错误；编辑页没有骰子菜单（加了也不让发）。
	id, _ := strconv.Atoi(strings.TrimPrefix(threadPath, "/t/"))
	th, _ := e.svc.Thread(ctx, id)
	op, _ := e.svc.PostAt(ctx, th.ID, 1)
	editPath := "/p/" + strconv.Itoa(op.ID) + "/edit"
	_, html = e.do(alice, "GET", editPath, nil, nil)
	if strings.Contains(html, "data-dice-menu") {
		t.Fatal("编辑页不该有骰子菜单")
	}
	res, html = e.do(alice, "POST", editPath, url.Values{"title": {"跑团开局"}, "body": {"先攻\n/roll 2d6+2"}}, nil)
	expect(t, res, 422)
	if !strings.Contains(html, "骰子掷出后结果不可更改") {
		t.Fatal("改骰子时应提示不能改")
	}
	res, html = e.do(alice, "POST", editPath, url.Values{"title": {"跑团开局"}, "body": {"先攻，大的先手\n/roll 2d6+1"}}, nil)
	expect(t, res, 200)
	if !strings.Contains(html, "大的先手") || !strings.Contains(html, `data-dice="2d6+1"`) {
		t.Fatal("骰子行不动时可以编辑")
	}
}

// 抽楼层：楼主和版主才能抽；抽完 1 楼下面显示结果，被抽中的楼层有标记，被抽中的人收到通知。
func TestDraws(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"admin"}, "email": {"admin@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-1"}}, nil)
	carol := e.client(true)
	e.do(carol, "POST", "/register", url.Values{"username": {"carol"}, "email": {"carol@example.com"}, "password": {"password-1"}}, nil)
	boards, _ := e.svc.Boards(ctx)
	board := strconv.Itoa(boards[0].ID)

	res, html := e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"回复抽两位送书"}, "body": {"周五抽"}}, nil)
	expect(t, res, 200)
	threadPath := res.Request.URL.Path
	drawPath := threadPath + "/draw"
	if strings.Contains(html, "act-draw") {
		t.Fatal("没有回复时不放抽楼")
	}
	e.do(bob, "POST", threadPath+"/reply", url.Values{"body": {"我要"}}, nil)
	e.do(carol, "POST", threadPath+"/reply", url.Values{"body": {"我也要"}}, nil)
	e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"楼主自己顶一下"}}, nil)

	_, html = e.do(alice, "GET", threadPath, nil, nil)
	if !strings.Contains(html, `<a href="`+drawPath+`" class="act act-draw">抽楼</a>`) {
		t.Fatal("楼主的 1 楼应有抽楼")
	}
	_, html = e.do(bob, "GET", threadPath, nil, nil)
	if strings.Contains(html, "act-draw") {
		t.Fatal("别人不该看到抽楼")
	}
	// 别人打不开抽楼页，没登录的去登录。
	res, _ = e.do(bob, "GET", drawPath, nil, nil)
	expect(t, res, 403)
	res, _ = e.do(e.client(false), "GET", drawPath, nil, nil)
	if loc := res.Header.Get("Location"); !strings.HasPrefix(loc, "/login?next=") {
		t.Fatalf("没登录应去登录，到了 %q", loc)
	}
	res, _ = e.do(bob, "POST", drawPath, url.Values{"count": {"1"}}, nil)
	expect(t, res, 403)

	// 楼主打开：默认每人一次、不算楼主。
	res, html = e.do(alice, "GET", drawPath, nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `name="one_per_user" value="1" checked`) || !strings.Contains(html, `name="skip_author" value="1" checked`) || !strings.Contains(html, "留空则截止到当前最新的 4 楼") {
		t.Fatal("抽楼页的默认值不对")
	}
	// 填错了：回到页面，带着错误和填过的。
	res, html = e.do(alice, "POST", drawPath, url.Values{"count": {"0"}, "one_per_user": {"1"}}, nil)
	expect(t, res, 422)
	if !strings.Contains(html, "抽取层数须在 1 到 50 之间") || strings.Contains(html, `name="skip_author" value="1" checked`) {
		t.Fatal("抽的数不对时应提示，没勾的不能又勾上")
	}
	res, html = e.do(alice, "POST", drawPath, url.Values{"count": {"1"}, "max_floor": {"abc"}}, nil)
	expect(t, res, 422)
	if !strings.Contains(html, "截止楼层至少是 2 楼") {
		t.Fatal("截止楼层填错时应提示")
	}

	// 抽两位：bob 和 carol 都中。
	res, html = e.do(alice, "POST", drawPath, url.Values{"count": {"2"}, "one_per_user": {"1"}, "skip_author": {"1"}}, nil)
	expect(t, res, 200)
	if res.Request.URL.Path != threadPath {
		t.Fatalf("抽完应回到帖子，到了 %s", res.Request.URL.Path)
	}
	for _, want := range []string{
		`<section class="draws" id="draws" aria-labelledby="draws-h">`,
		"抽楼结果",
		"从 2–4 楼的 2 人中抽取了 2 位",
		`<span class="draw-flag">不计楼主</span>`,
		`>再次抽取</a>`,
		`<span class="dw-name">bob</span>`,
		`<span class="dw-name">carol</span>`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("帖子页应有 %s", want)
		}
	}
	if strings.Count(html, `class="badge badge-win"`) != 2 {
		t.Fatal("被抽中的两层应有标记")
	}
	// bob 看：自己那个标着"你"，没有再抽一次。
	_, html = e.do(bob, "GET", threadPath, nil, nil)
	if !strings.Contains(html, `class="dw dw-me"`) || !strings.Contains(html, `<span class="dw-you">你</span>`) || strings.Contains(html, "再次抽取") {
		t.Fatal("bob 看到的抽楼结果不对")
	}
	_, html = e.do(bob, "GET", "/notifications", nil, nil)
	if !strings.Contains(html, "抽楼时抽中了你") {
		t.Fatal("bob 应收到抽中的通知")
	}

	// 版主也能抽，算上楼主；抽过两次时标出第几次，抽楼页列出抽过的。
	res, _ = e.do(admin, "POST", drawPath, url.Values{"count": {"1"}, "max_floor": {"3"}}, nil)
	expect(t, res, 200)
	_, html = e.do(alice, "GET", threadPath, nil, nil)
	if !strings.Contains(html, "第 1 次") || !strings.Contains(html, "第 2 次") || !strings.Contains(html, "从 2–3 楼的 2 层中抽取了 1 层") {
		t.Fatal("抽了两次时应都列出来")
	}
	_, html = e.do(alice, "GET", drawPath, nil, nil)
	if !strings.Contains(html, "抽楼记录") || !strings.Contains(html, "第 2 次") {
		t.Fatal("抽楼页应列出抽过的")
	}
}
