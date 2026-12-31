package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// 勋章：个人主页的勋章标签和资料卡上的一排、楼层头部的小勋章（新回复也带着）、英文界面。
func TestBadgePages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-2"}}, nil)
	guest := e.client(true)
	boards, _ := e.svc.Boards(ctx)
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"开张"}, "body": {"一楼"}}, nil)
	threadPath := res.Request.URL.Path

	// 游客看 alice 的勋章标签：元老和开荒拿到了（开荒能点去那层楼），话痨有进度，隐藏勋章是问号。
	res, html := e.do(guest, "GET", "/u/alice?tab=badges", nil, nil)
	expect(t, res, http.StatusOK)
	for _, s := range []string{
		`<a href="/u/alice?tab=badges" class="on" aria-current="page">`,
		"已获得 2 枚，共 17 枚",
		`<svg class="md md-gold" width="52"`,
		"元老", "开荒", `href="` + threadPath + `#f1">查看该楼层</a>`,
		`<progress value="0" max="100">`, "回帖满 100 条",
		"？？？", "隐藏勋章：达成隐藏条件后即可获得。",
		"2 人获得", "暂无人获得",
	} {
		if !strings.Contains(html, s) {
			t.Fatalf("勋章标签应该有 %q", s)
		}
	}
	if strings.Contains(html, "大成功") {
		t.Fatal("没拿到的隐藏勋章不该露出名字")
	}
	// 其他标签：资料卡底下是一排勋章，金的在前。
	_, html = e.do(guest, "GET", "/u/alice", nil, nil)
	if !strings.Contains(html, `<a class="profile-badges" href="/u/alice?tab=badges">`) || !strings.Contains(html, `<span class="pb-one" title="元老">`) {
		t.Fatal("资料卡底下应有勋章")
	}
	if i, j := strings.Index(html, `title="元老"`), strings.Index(html, `title="开荒"`); i < 0 || j < 0 || i > j {
		t.Fatal("资料卡上金勋章应排在铜勋章前面")
	}

	// 帖子页：楼层头部只放银和金（元老），点了去勋章墙。
	_, html = e.do(guest, "GET", threadPath, nil, nil)
	if !strings.Contains(html, `<a class="post-badges" href="/u/alice?tab=badges" title="元老"`) {
		t.Fatal("楼层头部应有小勋章")
	}
	if strings.Contains(html, `title="开荒"`) {
		t.Fatal("铜勋章不放在楼层头部")
	}
	// HTMX 回帖：返回的新楼层也带着小勋章。
	id := strings.TrimPrefix(threadPath, "/t/")
	_, html = e.do(bob, "POST", threadPath+"/reply", url.Values{"body": {"沙发"}, "page": {"1"}}, map[string]string{"HX-Request": "true"})
	if !strings.Contains(html, `<a class="post-badges" href="/u/bob?tab=badges" title="元老"`) {
		t.Fatalf("新回复的楼层头部也要有小勋章（主题 %s）", id)
	}

	// 英文界面
	_, html = e.do(guest, "GET", "/u/bob?tab=badges", nil, map[string]string{"Accept-Language": "en"})
	for _, s := range []string{"Badges", "2 of 17 earned", "Pioneer", "First in line", "Posted the first reply on someone else&#39;s thread."} {
		if !strings.Contains(html, s) {
			t.Fatalf("英文勋章标签应该有 %q", s)
		}
	}
}
