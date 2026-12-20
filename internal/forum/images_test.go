package forum_test

import (
	"context"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/forum"
)

const (
	picA = "/uploads/2026/12/0123456789abcdef0123456789abcdef.jpg"
	picB = "/uploads/2026/12/fedcba9876543210fedcba9876543210.png"
)

func TestThreadImage(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "站长")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		check := func(what string, id int, url string, n int) *ent.Thread {
			t.Helper()
			th, err := s.DB().Thread.Get(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if th.ImageURL != url || th.ImageCount != n {
				t.Fatalf("%s：%q %d，要 %q %d", what, th.ImageURL, th.ImageCount, url, n)
			}
			return th
		}
		for _, tc := range []struct {
			what, body, url string
			n               int
		}{
			{"没有图", "只有字", "", 0},
			{"论坛自己存的优先", "![](https://x.example/a.jpg)\n\n![](" + picA + ")", picA, 2},
			{"带着域名的", "![](https://x.example/a.jpg)\n\n![](http://forum.example/bbs" + picA + ")", "http://forum.example/bbs" + picA, 2},
			{"只有外链", "![](http://x.example/a.jpg)\n\n![](https://x.example/b.jpg)", "https://x.example/b.jpg", 2},
			{"附件、别的地址不算", "![](/uploads/2026/12/0123456789abcdef0123456789abcdef.zip)\n\n![](//evil.example/a.jpg)", "", 2},
			{"剧透里的不算", "||![](" + picA + ")||\n\n:::spoiler\n![](" + picB + ")\n:::", "", 0},
		} {
			th, err := s.CreateThread(ctx, admin, boards[0].ID, tc.what, tc.body)
			if err != nil {
				t.Fatal(err)
			}
			check(tc.what, th.ID, tc.url, tc.n)
		}

		// 做好了缩略图；加一句话、多放一张不影响它，换了第一张图就清掉重做。
		th, _ := s.CreateThread(ctx, admin, boards[0].ID, "改来改去", "![]("+picA+")")
		posts, _ := s.Posts(ctx, th, 1)
		if ok, err := s.SetImageThumb(ctx, th.ID, picB, "/uploads/x"); ok || err != nil {
			t.Fatalf("图已经换了，不该记：%v %v", ok, err)
		}
		if ok, err := s.SetImageThumb(ctx, th.ID, picA, "/uploads/x"); !ok || err != nil {
			t.Fatalf("记缩略图：%v %v", ok, err)
		}
		edit := func(body string) {
			t.Helper()
			if _, err := s.EditPost(ctx, admin, posts[0].ID, "改来改去", body); err != nil {
				t.Fatal(err)
			}
		}
		edit("![](" + picA + ")\n\n又补一张 ![](" + picB + ")")
		if th := check("多放一张", th.ID, picA, 2); th.ImageThumb != "/uploads/x" {
			t.Fatalf("第一张没变，缩略图不该清掉：%q", th.ImageThumb)
		}
		edit("![](" + picB + ")")
		if th := check("换了图", th.ID, picB, 1); th.ImageThumb != "" {
			t.Fatalf("换了图，旧的缩略图该清掉：%q", th.ImageThumb)
		}
		if todo, err := s.ThumbTodo(ctx, 0, 1); err != nil || len(todo) != 1 || todo[0].ID != th.ID {
			t.Fatalf("要做的：%v %v", todo, err)
		}
		// 做不成的清掉，不再试。
		if ok, err := s.SetImageThumb(ctx, th.ID, picB, ""); !ok || err != nil {
			t.Fatalf("记做不成：%v %v", ok, err)
		}
		if th := check("做不成", th.ID, picB, 1); th.ImageTodo != forum.ImageDone {
			t.Fatalf("做不成的不该再试：%d", th.ImageTodo)
		}
		edit("不要图了")
		check("删了图", th.ID, "", 0)

		// 从别的论坛搬来的视频帖，搬的时候没标成视频帖，这里一起补；自己标过的不动。
		const bili = "https://www.bilibili.com/video/BV1xx411c7mD"
		moved, _ := s.CreateThread(ctx, admin, boards[0].ID, "搬来的视频", "看这个\n\n<"+bili+">\n\n![]("+picB+")")
		if moved.VideoURL != bili {
			t.Fatalf("视频帖：%q", moved.VideoURL)
		}
		if err := s.DB().Thread.UpdateOneID(moved.ID).SetVideoURL("").Exec(ctx); err != nil {
			t.Fatal(err)
		}

		// 升级以前的帖子一批批补上，途中改过的不动。
		if err := s.DB().Thread.Update().SetImageCount(0).SetImageURL("").SetImageTodo(forum.ImageScan).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		old := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
		if err := s.DB().Thread.Update().SetUpdatedAt(old).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		total, left := s.DB().Thread.Query().CountX(ctx), 0
		for {
			n, err := s.ScanFirstPosts(ctx, 2)
			if err != nil {
				t.Fatal(err)
			}
			if n == 0 {
				break
			}
			left += n
		}
		if left != total {
			t.Fatalf("看了 %d 个，一共 %d 个", left, total)
		}
		if n := s.DB().Thread.Query().Where(thread.ImageURL(picA), thread.ImageCount(2)).CountX(ctx); n != 1 {
			t.Fatalf("补上以后有 %d 个主题用 picA", n)
		}
		if th := check("搬来的", moved.ID, picB, 1); th.VideoURL != bili {
			t.Fatalf("搬来的视频帖没补上：%q", th.VideoURL)
		}
		if ok, err := s.SetImageThumb(ctx, moved.ID, picB, "/uploads/y"); !ok || err != nil {
			t.Fatalf("记缩略图：%v %v", ok, err)
		}
		if ok, err := s.SetVideoCover(ctx, moved.ID, bili, forum.VideoCover{Cover: "/uploads/c"}); !ok || err != nil {
			t.Fatalf("记视频封面：%v %v", ok, err)
		}
		if n := s.DB().Thread.Query().Where(thread.UpdatedAtNEQ(old)).CountX(ctx); n != 0 {
			t.Fatalf("后台补封面，%d 个主题的更新时间变了", n)
		}
		if n := s.DB().Thread.Query().Where(thread.ImageTodo(forum.ImageScan)).CountX(ctx); n != 0 {
			t.Fatalf("还剩 %d 个没看", n)
		}
	})
}
