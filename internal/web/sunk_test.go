package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 今日沉星：首页今日看点里的沉星卡、帖子页的小标、楼主的通知、排行榜页的往日沉星。
func TestSunkPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := e.client(true) // 第一个注册的是管理员
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-2"}}, nil)
	guest := e.client(true)
	boards, _ := e.svc.Boards(ctx)
	board := strconv.Itoa(boards[0].ID)

	// 还没有捞起过帖子：排行榜页有往日沉星的说明，列表是空的；首页没有今日看点。
	_, html := e.do(guest, "GET", "/top", nil, nil)
	if !strings.Contains(html, `id="sunk"`) || !strings.Contains(html, "还没有捞起过帖子") {
		t.Fatal("排行榜页应有往日沉星的说明")
	}
	_, html = e.do(guest, "GET", "/", nil, nil)
	if strings.Contains(html, "today-sunk") {
		t.Fatal("没有够格的帖子时不显示沉星")
	}

	res, _ := e.do(bob, "POST", "/new", url.Values{"board": {board}, "title": {"一篇沉下去的好帖子"}, "body": {"写了很久"}}, nil)
	expect(t, res, http.StatusOK)
	path := res.Request.URL.Path
	id := mustAtoi(t, strings.TrimPrefix(path, "/t/"))
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"昨天捞过的帖子"}, "body": {"正文"}}, nil)
	old := mustAtoi(t, strings.TrimPrefix(res.Request.URL.Path, "/t/"))
	hx := map[string]string{"HX-Request": "true"}
	e.do(alice, "POST", path+"/bookmark", url.Values{"on": {"1"}}, hx)
	e.do(bob, "POST", path+"/bookmark", url.Values{"on": {"1"}}, hx)
	// 让它沉下去：最后一次回复改到 12 天前；另一个帖子记成昨天捞过。
	ago := time.Now().Add(-12 * 24 * time.Hour)
	if err := e.db.Thread.UpdateOneID(id).SetLastPostAt(ago).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	yesterday := time.Now().In(e.svc.Loc).AddDate(0, 0, -1).Format(time.DateOnly)
	if err := e.db.Salvage.Create().SetDay(yesterday).SetThreadID(old).SetScore(8).SetSunkDays(30).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	e.web.ForgetCaches()

	_, html = e.do(guest, "GET", "/", nil, nil)
	for _, s := range []string{"today-sunk", "今日沉星", "一篇沉下去的好帖子", "<b>12</b>天", "沉在水底", "捞起来看看", `href="/top#sunk"`} {
		if !strings.Contains(html, s) {
			t.Fatalf("首页沉星卡应有 %q", s)
		}
	}
	_, html = e.do(guest, "GET", path, nil, nil)
	if !strings.Contains(html, "sunk-chip") || !strings.Contains(html, "捞起的沉星") {
		t.Fatal("帖子页标题旁应有沉星小标")
	}
	_, html = e.do(bob, "GET", "/notifications", nil, nil)
	if !strings.Contains(html, "notif-sunk") || !strings.Contains(html, "把你沉下去的帖子捞上了首页") || !strings.Contains(html, "重见天日") {
		t.Fatal("楼主应收到沉星通知和勋章")
	}
	_, html = e.do(guest, "GET", "/top", nil, nil)
	if !strings.Contains(html, "昨天捞过的帖子") || !strings.Contains(html, "沉了 30 天") || strings.Contains(html, "还没有捞起过帖子") {
		t.Fatal("排行榜页应列出往日沉星（不含今天）")
	}
	if strings.Contains(html, "一篇沉下去的好帖子") {
		t.Fatal("今天的沉星不算往日")
	}

	// 英文界面。
	_, html = e.do(guest, "GET", "/", nil, map[string]string{"Accept-Language": "en"})
	if !strings.Contains(html, "Sunken star") || !strings.Contains(html, "Bring it up") {
		t.Fatal("英文首页应有沉星卡")
	}
}
