package forum_test

import (
	"context"
	"testing"

	"sunkenstar/internal/forum"
)

// TestUserStatsAndPeople 测个人主页的数字（主题、回帖、收到的回应）和主题的参与人数。
func TestUserStatsAndPeople(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, b := setup(t, s)
		v, err := s.Register(ctx, "visitor", "v@example.com", "password123")
		if err != nil {
			t.Fatal(err)
		}
		th, err := s.CreateThread(ctx, u, b.ID, "统计用的帖子", "1 楼")
		if err != nil {
			t.Fatal(err)
		}
		if n, err := s.ThreadPeople(ctx, th.ID); err != nil || n != 1 {
			t.Fatalf("只有楼主时参与人数 = %d, %v", n, err)
		}
		r1, err := s.Reply(ctx, v, th.ID, "沙发", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, v, th.ID, "再来一楼", 0); err != nil {
			t.Fatal(err)
		}
		mine, err := s.Reply(ctx, u, th.ID, "谢谢捧场", 0)
		if err != nil {
			t.Fatal(err)
		}
		posts, _ := s.Posts(ctx, th, 1)
		for _, id := range []int{posts[0].ID, mine.ID} {
			if _, err := s.ToggleReaction(ctx, v, id, "🍉"); err != nil {
				t.Fatal(err)
			}
		}

		want := func(name string, id int, w forum.UserStats) {
			t.Helper()
			got, err := s.UserStatsOf(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if got != w {
				t.Fatalf("%s 的数字 = %+v，应该是 %+v", name, got, w)
			}
		}
		want("楼主", u.ID, forum.UserStats{Threads: 1, Replies: 1, Reactions: 2})
		want("访客", v.ID, forum.UserStats{Threads: 0, Replies: 2, Reactions: 0})
		if n, err := s.ThreadPeople(ctx, th.ID); err != nil || n != 2 {
			t.Fatalf("参与人数 = %d, %v，应该是 2（同一个人回两次只算一个）", n, err)
		}

		// 删掉的楼层不算：回帖少一条，楼层上的回应也不算了。
		if _, _, err := s.DeletePost(ctx, v, r1.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.DeletePost(ctx, u, mine.ID, ""); err != nil {
			t.Fatal(err)
		}
		want("楼主", u.ID, forum.UserStats{Threads: 1, Replies: 0, Reactions: 1})
		want("访客", v.ID, forum.UserStats{Threads: 0, Replies: 1, Reactions: 0})
		if n, err := s.ThreadPeople(ctx, th.ID); err != nil || n != 2 {
			t.Fatalf("删帖后参与人数 = %d, %v，访客还有一楼，应该还是 2", n, err)
		}
	})
}
