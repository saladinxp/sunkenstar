package forum_test

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// TestUserStatsAndPeople 测个人主页的数字（主题、回帖、收到的回应）和主题的参与人数。
func TestUserStatsAndPeople(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, b := setup(t, s)
		v, err := s.Register(ctx, "visitor", "v@example.com", "password123", "")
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
			got, err := s.UserStatsOf(ctx, id, id)
			if err != nil {
				t.Fatal(err)
			}
			if got != w {
				t.Fatalf("%s 的数字 = %+v，应该是 %+v", name, got, w)
			}
		}
		want("楼主", u.ID, forum.UserStats{Threads: 1, Replies: 1, Reactions: 2})
		want("访客", v.ID, forum.UserStats{Threads: 0, Replies: 2, Reactions: 0})
		// 个人主页"回复"标签：最新的在前，不含自己开的 1 楼，带着主题。
		replies := func(id int) []string {
			t.Helper()
			ps, more, err := s.UserReplies(ctx, id, 1, id)
			if err != nil || more {
				t.Fatalf("UserReplies: more=%v err=%v", more, err)
			}
			var out []string
			for _, p := range ps {
				if p.Edges.Thread == nil || p.Edges.Thread.Edges.Board == nil {
					t.Fatal("回复要带着主题和版块")
				}
				out = append(out, p.Body)
			}
			return out
		}
		if got := replies(v.ID); len(got) != 2 || got[0] != "再来一楼" || got[1] != "沙发" {
			t.Fatalf("访客的回复 = %q", got)
		}
		if got := replies(u.ID); len(got) != 1 || got[0] != "谢谢捧场" {
			t.Fatalf("楼主的回复 = %q，不应该有自己开的 1 楼", got)
		}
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
		if got := replies(v.ID); len(got) != 1 || got[0] != "再来一楼" {
			t.Fatalf("删掉的楼层不应该出现在回复里：%q", got)
		}
		if n, err := s.ThreadPeople(ctx, th.ID); err != nil || n != 2 {
			t.Fatalf("删帖后参与人数 = %d, %v，访客还有一楼，应该还是 2", n, err)
		}
	})
}

// 接口查一个人发过的：主题和回帖混着，新的在前；匿名的谁查都不给，删掉的、移走留下的空位、楼中楼不算。
func TestUserPosts(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { now = now.Add(time.Minute); return now }
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		admin, b := setup(t, s)
		bob := register(t, s, "bob")
		hole, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Anonymous: true})
		must(err)
		mine, err := s.CreateThread(ctx, bob, b.ID, "bob 的主题", "一")
		must(err)
		theirs, err := s.CreateThread(ctx, admin, b.ID, "别人的主题", "别人的")
		must(err)
		reply := func(u *ent.User, th *ent.Thread, body string) *ent.Post {
			t.Helper()
			p, err := s.Reply(ctx, u, th.ID, body, 0)
			must(err)
			return p
		}
		reply(bob, theirs, "二")
		moved := reply(bob, mine, "三")
		reply(admin, mine, "别人回的")
		gone := reply(bob, theirs, "删掉的")
		_, _, err = s.DeletePost(ctx, admin, gone.ID, "")
		must(err)
		dead, err := s.CreateThread(ctx, bob, b.ID, "删掉的主题", "删掉的")
		must(err)
		reply(bob, dead, "删掉的主题里的")
		_, err = s.DeleteThread(ctx, admin, dead.ID, "")
		must(err)
		_, err = s.AddComment(ctx, bob, moved.ID, "楼中楼", 0)
		must(err)
		for _, u := range []*ent.User{bob, admin} {
			th, err := s.CreateThread(ctx, u, hole.ID, "匿名的主题", "匿名的")
			must(err)
			reply(bob, th, "匿名的")
			reply(admin, th, "匿名的")
		}
		// 三楼移去新主题，原来那里留着一个空位，只能算一次。
		_, _, err = s.MovePosts(ctx, admin, mine.ID, forum.MoveInput{Floors: []int{moved.Floor}, Title: "拆出来的", BoardID: b.ID})
		must(err)

		check := func(who *ent.User, viewer int, only string, page int, want ...string) {
			t.Helper()
			ps, n, err := s.UserPosts(ctx, forum.UserPostsOptions{UserID: who.ID, Viewer: viewer, Only: only, Page: page})
			must(err)
			got := []string{}
			for _, p := range ps {
				if p.Edges.Author == nil || p.Edges.Author.ID != who.ID {
					t.Errorf("要带着作者：%+v", p)
				}
				got = append(got, p.Body)
			}
			if !slices.Equal(got, want) || page <= 1 && n != len(want) {
				t.Errorf("%s（%d 看，%q，第 %d 页）：%q，一共 %d，应为 %q", who.Username, viewer, only, page, got, n, want)
			}
		}
		for _, viewer := range []int{0, bob.ID, admin.ID} {
			check(bob, viewer, "", 0, "三", "二", "一")
			check(bob, viewer, forum.OnlyThreads, 1, "三", "一") // 拆出来的那层成了新主题的 1 楼
			check(bob, viewer, forum.OnlyReplies, 1, "二")
			check(admin, viewer, "", 1, "别人回的", "别人的")
			check(bob, viewer, "", 2)
		}

		// 分页：不漏也不重，总数每页都对。
		seen := map[int]bool{}
		for i := range forum.UserPostsPerPage + 2 {
			reply(bob, theirs, "第"+strconv.Itoa(i))
		}
		for page, size := range map[int]int{1: forum.UserPostsPerPage, 2: 5, 3: 0, 1 << 30: 0} {
			ps, n, err := s.UserPosts(ctx, forum.UserPostsOptions{UserID: bob.ID, Page: page})
			must(err)
			if len(ps) != size || n != forum.UserPostsPerPage+5 {
				t.Errorf("第 %d 页：%d 条，一共 %d", page, len(ps), n)
			}
			for _, p := range ps {
				if seen[p.ID] {
					t.Errorf("重复了：%d", p.ID)
				}
				seen[p.ID] = true
			}
		}
	})
}
