package web_test

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent/board"
)

func TestRandomThreadJump(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	guest := e.client(false)
	regUser(t, e, "站长")
	alice := regUser(t, e, "alice")

	// 一个主题都没有时回首页。
	res, _ := e.do(guest, "GET", "/random", nil, nil)
	expect(t, res, http.StatusSeeOther)
	if to := res.Header.Get("Location"); to != "/" {
		t.Fatalf("没有主题时跳到了 %q", to)
	}

	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	open, err := e.svc.CreateThread(ctx, mustUser(t, e, "站长"), boards[0].ID, "匿名帖、限制访问的版块、含回复可见内容的帖子、剧透中的图片", "正文")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.CreateThread(ctx, mustUser(t, e, "站长"), boards[1].ID, "只有管理能看", "正文"); err != nil {
		t.Fatal(err)
	}
	if err := e.db.Board.UpdateOneID(boards[1].ID).SetViewAccess(board.ViewAccessStaff).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	want := "/t/" + strconv.Itoa(open.ID)
	for _, c := range []*http.Client{guest, alice} {
		for range 20 {
			res, _ := e.do(c, "GET", "/random", nil, nil)
			expect(t, res, http.StatusSeeOther)
			if to := res.Header.Get("Location"); to != want || res.Header.Get("Cache-Control") != "no-store" {
				t.Fatalf("跳到了 %q（应该是 %q），缓存 %q", to, want, res.Header.Get("Cache-Control"))
			}
		}
	}

	e.wear(guest, "muse") // 按钮在缪斯的首屏上
	if _, page := e.do(guest, "GET", "/", nil, nil); !strings.Contains(page, `href="/random" rel="nofollow"`) {
		t.Fatal("首页的“随便逛逛”应该指向 /random")
	}
	if _, body := e.do(guest, "GET", "/robots.txt", nil, nil); !strings.Contains(body, "Disallow: /random\n") {
		t.Fatal("robots.txt 应该不让抓 /random")
	}
}
