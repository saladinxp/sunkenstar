package web_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// 读屏和键盘用得上的几处：标题还是标题、有新消息念得出来、对话能用键盘滚动、看样子的地方按 Tab 走不进去。
func TestReadersAndKeyboard(t *testing.T) {
	e := newEnv(t)
	admin, bob := e.signup(t, "alice"), e.signup(t, "bob")

	heading := regexp.MustCompile(`<h[1-6][^>]* role=`)
	for _, path := range []string{"/admin", "/admin/mail", "/admin/ai", "/admin/picreview", "/admin/captcha", "/admin/review", "/admin/welcome", "/settings", "/messages"} {
		res, page := e.do(admin, "GET", path, nil, nil)
		expect(t, res, http.StatusOK)
		if h := heading.FindString(page); h != "" {
			t.Errorf("%s 的标题改了 role，读屏不当它是标题：%s", path, h)
		}
	}

	// 样子里有链接，也不让按 Tab 走进去
	res, page := e.do(admin, "GET", "/admin/welcome", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "欢迎私信的样子", page, `<aside class="sx-see" aria-hidden="true" inert>`)

	res, _ = e.do(admin, "POST", "/messages/bob", url.Values{"body": {"在吗"}}, nil)
	expect(t, res, http.StatusOK)
	_, page = e.do(bob, "GET", "/messages", nil, nil)
	contains(t, "有新消息", page, `<span class="sr-only">有新消息</span>`)
	_, page = e.do(bob, "GET", "/messages/alice", nil, nil)
	contains(t, "对话", page, `data-dm-scroll tabindex="0" role="region" aria-label="和 alice 的私信"`)
}

// 搜到只有表情的楼层时，摘要写表情的代码，不留一个没有字的链接。
func TestSearchEmojiOnly(t *testing.T) {
	e := newEnv(t)
	admin := e.signup(t, "alice")
	boards, _ := e.svc.Boards(t.Context())
	au, _ := e.svc.UserByName(t.Context(), "alice")
	th, err := e.svc.CreateThread(t.Context(), au, boards[0].ID, "今天的天气", "晴")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Reply(t.Context(), au, th.ID, ":starry:", 0); err != nil {
		t.Fatal(err)
	}
	res, page := e.do(admin, "GET", "/search?q=starry", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "只有表情的楼层", page, ":<mark>starry</mark>:")
	if regexp.MustCompile(`<a class="search-excerpt"[^>]*>\s*</a>`).MatchString(page) || !strings.Contains(page, "search-excerpt") {
		t.Error("摘要的链接里没有字")
	}
}
