package forum_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"sunkenstar/internal/forum"
)

// 本周热议：最近 7 天发的、有人回过的主题，回复多的在前，最多 5 个；删了的和太早的不算。
func TestHotThreads(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, b := setup(t, s)

		hot, err := s.HotThreads(ctx)
		if err != nil || len(hot) != 0 {
			t.Fatalf("没有帖子时应该是空的：%v %v", hot, err)
		}

		// 8 天前发的帖子回复再多也不算本周。
		now := time.Now().UTC()
		s.Now = func() time.Time { return now.Add(-8 * 24 * time.Hour) }
		old, err := s.CreateThread(ctx, u, b.ID, "上周的老帖", "很久以前")
		if err != nil {
			t.Fatal(err)
		}
		s.Now = func() time.Time { return now }
		for range 9 {
			if _, err := s.Reply(ctx, u, old.ID, "顶", 0); err != nil {
				t.Fatal(err)
			}
		}

		// 本周的 7 个帖子：回复数 0、1、2、3、4、5、5，最后两个一样多时后回的在前。
		ids := make([]int, 7)
		for i, n := range []int{0, 1, 2, 3, 4, 5, 5} {
			th, err := s.CreateThread(ctx, u, b.ID, "本周的帖子", "正文")
			if err != nil {
				t.Fatal(err)
			}
			ids[i] = th.ID
			for range n {
				s.Now = func() time.Time { return now.Add(time.Duration(i) * time.Minute) }
				if _, err := s.Reply(ctx, u, th.ID, "回一下", 0); err != nil {
					t.Fatal(err)
				}
			}
		}
		s.Now = func() time.Time { return now.Add(time.Hour) }

		got := func() []int {
			t.Helper()
			hot, err := s.HotThreads(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var out []int
			for _, th := range hot {
				out = append(out, th.ID)
			}
			return out
		}
		want := []int{ids[6], ids[5], ids[4], ids[3], ids[2]}
		if g := got(); !slices.Equal(g, want) {
			t.Fatalf("本周热议 = %v，应该是 %v", g, want)
		}

		// 删了的帖子不算，后面的补上来；没人回的一直不算。
		if _, err := s.DeleteThread(ctx, u, ids[6], ""); err != nil {
			t.Fatal(err)
		}
		want = []int{ids[5], ids[4], ids[3], ids[2], ids[1]}
		if g := got(); !slices.Equal(g, want) {
			t.Fatalf("删帖以后本周热议 = %v，应该是 %v", g, want)
		}
	})
}
