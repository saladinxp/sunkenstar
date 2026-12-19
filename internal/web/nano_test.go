package web_test

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// 纳米风格的主题卡片：没有封面的配一颗星球，写着版块、作者、几个数字；有人回的写最后回复是谁。
// 刚发的、还没人回的标 NEW；置顶、锁定的标出来，锁定不会盖掉置顶。
func TestNanoCards(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.client(true), e.client(true) // 第一个注册的是管理员
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-2"}}, nil)
	chat := boardBySlug(t, e, "chat")
	post := func(title string) string {
		res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(chat.ID)}, "title": {title}, "body": {"正文"}}, nil)
		expect(t, res, 200)
		return res.Request.URL.Path
	}
	quiet, busy := post("还没人回"), post("有人回了")
	res, _ := e.do(bob, "POST", busy+"/reply", url.Values{"body": {"来了"}}, nil)
	expect(t, res, 200)

	guest := e.client(true)
	_, page := e.do(guest, "GET", "/skin/nano?next=/", nil, nil)
	contains(t, "首页", page, `class="n-top"`, `<dl class="n-stats">`, `class="n-dir-title"`, `<ol class="n-cards">`)
	card := func(path string) string {
		t.Helper()
		for _, li := range strings.Split(page, "<li class=\"n-card")[1:] {
			li, _, _ = strings.Cut(li, "</li>")
			if strings.Contains(li, `href="`+path+`"`) {
				return li
			}
		}
		t.Fatalf("没有 %s 的卡片", path)
		return ""
	}
	id, _ := strconv.Atoi(strings.TrimPrefix(busy, "/t/"))
	c := card(busy)
	contains(t, "有人回的卡片", c, `class="n-orb orb-`+strconv.Itoa(id%5)+`"`, `<a class="n-board" href="/b/chat">`+chat.Name+`</a>`, `<a class="n-who" href="/u/alice">alice</a>`, `<p class="n-card-foot">`, `<a class="n-who" href="/u/bob">bob</a>`)
	lacksText(t, "有人回的卡片", c, "n-box", "n-pin", "v-thumb")
	c = card(quiet)
	contains(t, "没人回的卡片", c, `>NEW</span>`)
	lacksText(t, "没人回的卡片", c, "n-card-foot")

	_, page = e.do(guest, "GET", "/b/chat", nil, nil)
	lacksText(t, "版块页的卡片", card(busy), "n-board")
	lacksText(t, "版块页", page, `class="n-top"`, "发新帖</a>")

	// 又置顶又锁定：两样都写着
	for _, act := range []string{"pin", "lock"} {
		res, _ = e.do(alice, "POST", quiet+"/mod", url.Values{"action": {act}}, nil)
		expect(t, res, 200)
	}
	_, page = e.do(guest, "GET", "/", nil, nil)
	contains(t, "置顶又锁定的卡片", card(quiet), ` pinned">`, `<span class="n-pin">置顶</span>`, `class="tag tag-lock"`)
	lacksText(t, "置顶又锁定的卡片", card(quiet), "NEW")

	// 英文界面不把 LISTENING 写两遍
	_, page = e.do(guest, "GET", "/", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文首页", page, "SIGNAL · LISTENING")
	lacksText(t, "英文首页", page, `class="chip-zh"`)
}
