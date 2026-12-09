package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/markdown"
)

// TestSpoilerNotLeaked 发一堆带剧透的内容，把会显示正文摘要的地方都走一遍：
// 剧透只能出现在盖着的那个元素里（HideSpoilers 把它们去掉以后，页面上不该再有）。
func TestSpoilerNotLeaked(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice, bob := regUser(t, e, "alice"), regUser(t, e, "bobby")
	regUser(t, e, "carol")
	a, b := mustUser(t, e, "alice"), mustUser(t, e, "bobby")
	bd := boardBySlug(t, e, "chat")
	const body = "看完了。凶手是||暗号管家||，图 ||![暗号图](/uploads/2026/12/secret.png)||\n\n:::spoiler 最后一集\n暗号结局\n\n![](/uploads/2026/12/secret.png)\n:::\n"
	th, err := e.svc.CreateThreadIn(ctx, a, forum.ThreadInput{BoardID: bd.ID, Title: "大结局讨论", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	p, err := e.svc.Reply(ctx, b, th.ID, "@alice 同意，"+body, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.AddComment(ctx, a, p.ID, "@bobby 不对，是||暗号厨师||", 0); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"alice", "carol"} { // 上今日最佳
		if _, err := e.svc.ToggleReaction(ctx, mustUser(t, e, who), p.ID, "👍"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.svc.SendMessage(ctx, a, b, "私信：||暗号私信||"); err != nil {
		t.Fatal(err)
	}

	tp := "/t/" + strconv.Itoa(th.ID)
	guest := e.client(false)
	for _, c := range []struct {
		who  string
		c    *http.Client
		path string
		want string // 这一页确实显示了那段内容
	}{
		{"游客", guest, tp, "看完了。凶手是███"},
		{"alice", alice, tp + "?quote=2", "同意，看完了。凶手是███"},
		{"游客", guest, "/", "大结局讨论"},
		{"游客", guest, "/top", "同意，看完了。凶手是███"},
		{"游客", guest, "/search?q=" + url.QueryEscape("暗号"), "███"},
		{"游客", guest, "/search?q=" + url.QueryEscape("看完了"), "███"},
		{"游客", guest, "/u/bobby", "bobby"},
		{"游客", guest, "/u/bobby?tab=replies", "同意，看完了。凶手是███"},
		{"游客", guest, "/feed.xml", "凶手是███"},
		{"游客", guest, tp + "/feed.xml", "最后一集 ███"},
		{"alice", alice, "/notifications", "同意，看完了。凶手是███"},
		{"bobby", bob, "/notifications", "不对，是███"},
		{"bobby", bob, "/messages", "私信：███"},
	} {
		res, page := e.do(c.c, "GET", c.path, nil, nil)
		if res.StatusCode != 200 {
			t.Errorf("%s 打开 %s：%d", c.who, c.path, res.StatusCode)
			continue
		}
		contains(t, c.path, page, c.want)
		page = markdown.HideSpoilers(page)
		if strings.HasPrefix(c.path, "/search?q="+url.QueryEscape("暗号")) {
			// 搜索框、标题、翻页链接里有搜的词本身
			for _, s := range []string{"管家", "结局<", "暗号图", "厨师", "secret.png"} {
				notContains(t, c.path, page, s)
			}
			continue
		}
		for _, s := range []string{"暗号", "secret.png", url.QueryEscape("暗号")} {
			notContains(t, c.who+" "+c.path, page, s)
		}
	}

	// 帖子里确实盖着：文字在 .spoiler、.spoiler-box 里，按钮、速查和读屏文字都在。
	_, page := e.do(alice, "GET", tp, nil, nil)
	contains(t, "帖子页", page, `<span class="spoiler" tabindex="0">暗号管家</span>`, `<details class="spoiler-box"><summary>最后一集</summary>`,
		`data-spoiler-insert="#reply-body"`, `data-spoiler-label="剧透，点开显示"`)
	_, page = e.do(alice, "GET", "/new", nil, nil)
	contains(t, "发帖页", page, `data-spoiler-insert="#body"`, "||剧透||")
}
