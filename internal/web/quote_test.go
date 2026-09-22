package web_test

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// TestQuoteReply 测引用回复：楼层上的"引用"带着摘要，没开 JS 时 ?quote= 预填回复框，
// 引用块里的 @ 不再提醒，回帖出错重新显示时回复对象还在。
func TestQuoteReply(t *testing.T) {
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
	guest := e.client(true)

	boards, _ := e.svc.Boards(ctx)
	body := "## 先说结论\n能用。\n![图](https://img.example.com/a.png)\n@carol 你也看看\n第四行不会出现"
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"引用测试"}, "body": {body}}, nil)
	threadPath := res.Request.URL.Path
	tid := strings.TrimPrefix(threadPath, "/t/")
	quote := "> @alice [#1](" + threadPath + "#f1)\n>\n> 先说结论\n> 能用。\n> [图片]…\n\n"

	// 楼层上有"引用"，摘要放在 data-quote 里；没开 JS 时链接到 ?quote=。
	_, page := e.do(bob, "GET", threadPath, nil, nil)
	for _, s := range []string{
		`class="act act-quote"`,
		`data-quote="` + html.EscapeString(quote) + `"`,
		`href="/t/` + tid + `?page=1&amp;quote=1#reply"`,
		`href="/t/` + tid + `?page=1&amp;reply=1#reply"`,
		`<input type="hidden" name="reply_to" value="" id="reply-to">`,
	} {
		if !strings.Contains(page, s) {
			t.Fatalf("帖子页应该有 %q", s)
		}
	}
	// 游客没有回复框，也就没有"引用"；?quote= 什么都不填。
	_, page = e.do(guest, "GET", threadPath+"?quote=1", nil, nil)
	if strings.Contains(page, "act-quote") || strings.Contains(page, "&gt; @alice") {
		t.Fatal("游客不该看到引用")
	}

	// 没开 JS：?quote=1 打开时回复框里是引用，回复对象是 1 楼，提示条显示出来。
	_, page = e.do(bob, "GET", threadPath+"?page=1&quote=1", nil, nil)
	for _, s := range []string{
		`>` + html.EscapeString(quote) + `</textarea>`,
		`<input type="hidden" name="reply_to" value="1" id="reply-to">`,
		`<span id="reply-chip-text">回复 alice · 楼主</span>`,
		`href="` + threadPath + `#reply" class="linkish" id="reply-cancel"`,
	} {
		if !strings.Contains(page, s) {
			t.Fatalf("?quote=1 的页面应该有 %q", s)
		}
	}
	if strings.Contains(page, `id="reply-chip" data-tpl="回复 {name} · {floor}" hidden`) {
		t.Fatal("有回复对象时提示条不该隐藏")
	}
	// ?reply=1 只设回复对象，不填内容。
	_, page = e.do(bob, "GET", threadPath+"?reply=1", nil, nil)
	if !strings.Contains(page, `value="1" id="reply-to"`) || !strings.Contains(page, `aria-label="回复"></textarea>`) {
		t.Fatal("?reply=1 应该只设回复对象")
	}
	// 不存在的楼层当作没有回复对象。
	_, page = e.do(bob, "GET", threadPath+"?quote=9", nil, nil)
	if !strings.Contains(page, `value="" id="reply-to"`) || !strings.Contains(page, `aria-label="回复"></textarea>`) {
		t.Fatal("不存在的楼层不该预填")
	}

	// 发出去：引用块渲染成带小标题的引用，alice 收到"回复了你"，引用里的 @carol 不再提醒 carol。
	_, before := e.do(carol, "GET", "/notifications/bell", nil, nil)
	res, page = e.do(bob, "POST", threadPath+"/reply", url.Values{"body": {quote + "同意"}, "reply_to": {"1"}}, nil)
	expect(t, res, http.StatusOK)
	for _, s := range []string{
		`<blockquote>`,
		`<a class="mention" href="/u/alice">@alice</a> <a href="` + threadPath + `#f1" rel="nofollow ugc noopener">#1</a>`,
		`<a class="mention" href="/u/carol">`,
		`<a class="reply-ref" href="` + threadPath + `#f1">回复 #1</a>`,
	} {
		if !strings.Contains(page, s) {
			t.Fatalf("回帖以后应该有 %q", s)
		}
	}
	_, after := e.do(carol, "GET", "/notifications/bell", nil, nil)
	if before != after {
		t.Fatalf("引用里的 @carol 不该再提醒：%q → %q", before, after)
	}
	_, page = e.do(alice, "GET", "/notifications", nil, nil)
	if !strings.Contains(page, "<b>bob</b>") {
		t.Fatal("alice 应该收到 bob 的回复通知")
	}

	// 回帖出错（普通提交）：重新显示时写好的内容和回复对象都在。
	res, page = e.do(bob, "POST", threadPath+"/reply", url.Values{"body": {"  "}, "reply_to": {"1"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(page, `value="1" id="reply-to"`) || !strings.Contains(page, `回复 alice · 楼主</span>`) {
		t.Fatal("出错重新显示时回复对象应该还在")
	}
}
