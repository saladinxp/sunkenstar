package forum_test

import (
	"context"
	"errors"
	"testing"

	"sunkenstar/internal/forum"
)

func TestBookmarks(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		t1, err := s.CreateThread(ctx, admin, b.ID, "第一个主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		t2, err := s.CreateThread(ctx, admin, b.ID, "第二个主题", "正文")
		if err != nil {
			t.Fatal(err)
		}

		if _, err := s.SetBookmark(ctx, nil, t1.ID, true); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("游客不能收藏：%v", err)
		}
		if _, err := s.SetBookmark(ctx, alice, 99999, true); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("没有这个主题：%v", err)
		}

		// 收藏是幂等的：连收两次还是 1。
		for range 2 {
			n, err := s.SetBookmark(ctx, alice, t1.ID, true)
			if err != nil || n != 1 {
				t.Fatalf("n=%d err=%v", n, err)
			}
		}
		if n, _ := s.SetBookmark(ctx, bob, t1.ID, true); n != 2 {
			t.Fatalf("两个人收藏，n=%d", n)
		}
		if n, _ := s.SetBookmark(ctx, alice, t2.ID, true); n != 1 {
			t.Fatalf("n=%d", n)
		}
		if b, _ := s.BookmarkOf(ctx, alice.ID, t1.ID); b == nil {
			t.Fatal("alice 收藏了 t1")
		}
		if b, _ := s.BookmarkOf(ctx, 0, t1.ID); b != nil {
			t.Fatal("游客没有收藏")
		}
		th, _ := s.Thread(ctx, t1.ID)
		if th.BookmarkCount != 2 {
			t.Fatalf("收藏数 %d", th.BookmarkCount)
		}

		// 最近收藏的在前。
		bs, more, err := s.UserBookmarks(ctx, alice.ID, 1)
		if err != nil || more || len(bs) != 2 || bs[0].ThreadID != t2.ID || bs[1].ThreadID != t1.ID {
			t.Fatalf("bs=%v more=%v err=%v", bs, more, err)
		}
		if bs[0].Edges.Thread == nil || bs[0].Edges.Thread.Edges.Board == nil || bs[0].Edges.Thread.Edges.Author == nil {
			t.Fatal("要带上主题、版块和作者")
		}

		// 取消也是幂等的，收藏数不会变成负数。
		for range 2 {
			n, err := s.SetBookmark(ctx, bob, t1.ID, false)
			if err != nil || n != 1 {
				t.Fatalf("n=%d err=%v", n, err)
			}
		}

		// 删掉的主题：列表里不显示，不能再收藏，但能取消；恢复以后又回来。
		if _, err := s.DeleteThread(ctx, admin, t1.ID, ""); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.BookmarkCountOf(ctx, alice.ID); n != 1 {
			t.Fatalf("删掉的主题不算，n=%d", n)
		}
		if bs, _, _ := s.UserBookmarks(ctx, alice.ID, 1); len(bs) != 1 || bs[0].ThreadID != t2.ID {
			t.Fatalf("bs=%v", bs)
		}
		if _, err := s.SetBookmark(ctx, bob, t1.ID, true); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("删掉的主题不能收藏：%v", err)
		}
		if _, err := s.RestoreThread(ctx, admin, t1.ID); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.BookmarkCountOf(ctx, alice.ID); n != 2 {
			t.Fatalf("恢复以后又回来，n=%d", n)
		}
		if n, err := s.SetBookmark(ctx, alice, t1.ID, false); err != nil || n != 0 {
			t.Fatalf("n=%d err=%v", n, err)
		}
	})
}
