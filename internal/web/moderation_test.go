package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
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

	// 编辑 1 楼：标题和内容一起改，页面上显示"已编辑"。内容为空时留在编辑页。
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
	if res.Request.URL.Path != threadPath || !strings.Contains(html, "改过的标题") || !strings.Contains(html, "<strong>正文</strong>") || !strings.Contains(html, "已编辑") {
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

	// 任命 bob 当版主：只有管理员能任免；bob 的导航栏出现管理日志，能看日志，alice 不能。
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
	if !strings.Contains(html, `href="/admin/log"`) {
		t.Fatal("版主的导航栏应该有管理日志")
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
