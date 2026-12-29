package forum_test

import (
	"context"
	"testing"
	"time"

	"sunkenstar/internal/forum"
)

// Growth 数最近 30 天的新楼：以前的、删掉的不算，另外说论坛的第一层楼是哪天。
func TestGrowth(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		real := s.Now
		now := time.Now()
		if n, since, err := s.Growth(ctx); err != nil || n != 0 || !since.IsZero() {
			t.Fatalf("空的站：%d %v %v", n, since, err)
		}
		u := register(t, s, "cat")
		b, err := s.CreateBoard(ctx, "talk", "闲聊", "", "red", 1)
		if err != nil {
			t.Fatal(err)
		}
		s.Now = func() time.Time { return now.AddDate(0, 0, -40) }
		old, err := s.CreateThread(ctx, u, b.ID, "四十天前", "旧的")
		if err != nil {
			t.Fatal(err)
		}
		s.Now = real
		var last int
		for _, body := range []string{"一", "二", "三"} {
			p, err := s.Reply(ctx, u, old.ID, body, 0)
			if err != nil {
				t.Fatal(err)
			}
			last = p.ID
		}
		if _, _, err := s.DeletePost(ctx, u, last, ""); err != nil {
			t.Fatal(err)
		}
		n, since, err := s.Growth(ctx)
		if err != nil || n != 2 || since.Sub(now.AddDate(0, 0, -40)).Abs() > time.Minute {
			t.Fatalf("得到 %d 层、从 %v 开始 %v，应该是 2 层、四十天前", n, since, err)
		}
	})
}
