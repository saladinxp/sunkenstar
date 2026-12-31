package forum_test

import (
	"context"
	"errors"
	"testing"

	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/forum"
)

// 空字符和坏掉的 UTF-8，PostgreSQL 不收：发帖、查东西都不能因为它出错，两种数据库存下来的要一样。
func TestOddText(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		if err := s.EnsureDefaultBoards(ctx, "zh"); err != nil {
			t.Fatal(err)
		}
		u, err := s.Register(ctx, "阿猫", "cat@example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		th, err := s.CreateThread(ctx, u, 1, "标\x00题", "正\x00文\xff完")
		if err != nil {
			t.Fatalf("发帖：%v", err)
		}
		if got := s.DB().Thread.GetX(ctx, th.ID).Title; got != "标\uFFFD题" {
			t.Errorf("标题存成了 %q", got)
		}
		if got := s.DB().Post.Query().Where(post.ThreadID(th.ID)).OnlyX(ctx).Body; got != "正\uFFFD文\uFFFD完" {
			t.Errorf("正文存成了 %q", got)
		}
		for _, q := range []string{"阿猫\x00", "\xff"} {
			if _, err := s.UserByName(ctx, q); !errors.Is(err, forum.ErrNotFound) {
				t.Errorf("找 %q：%v，应为没有这个人", q, err)
			}
			if _, err := s.BoardBySlug(ctx, q); !errors.Is(err, forum.ErrNotFound) {
				t.Errorf("找版块 %q：%v，应为没有", q, err)
			}
			if _, _, _, err := s.Search(ctx, forum.SearchOptions{Query: q + "正文", Page: 1}); err != nil {
				t.Errorf("搜 %q：%v", q, err)
			}
		}
	})
}
