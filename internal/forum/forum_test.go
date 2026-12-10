package forum_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/changelog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// forEachDB 在 SQLite 上跑测试；设置了 SUNKENSTAR_TEST_PG_DSN 时也在 PostgreSQL 上跑一遍。
// PostgreSQL 的测试库会被清空，请用专门的测试库。
func forEachDB(t *testing.T, fn func(t *testing.T, s *forum.Service)) {
	t.Run("sqlite", func(t *testing.T) {
		client, err := db.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { client.Close() })
		if err := db.Migrate(context.Background(), client); err != nil {
			t.Fatal(err)
		}
		fn(t, forum.New(client, "sqlite"))
	})
	dsn := os.Getenv("SUNKENSTAR_TEST_PG_DSN")
	if dsn == "" {
		return
	}
	t.Run("postgres", func(t *testing.T) {
		client, err := db.Open("postgres", dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { client.Close() })
		ctx := context.Background()
		if _, err := client.ExecContext(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(ctx, client); err != nil {
			t.Fatal(err)
		}
		s := forum.New(client, "postgres")
		if ok, err := s.EnsureSearchIndex(ctx, nil); !ok || err != nil {
			t.Fatalf("建搜索索引：%v %v", ok, err)
		}
		fn(t, s)
	})
}

func formErr(t *testing.T, err error, field, key string) {
	t.Helper()
	var fe forum.FormError
	if !errors.As(err, &fe) || fe[field] != key {
		t.Fatalf("want FormError %s=%s, got %v", field, key, err)
	}
}

func TestUsersAndSessions(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		first, err := s.Register(ctx, "阿猫", "Cat@Example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		if first.Role != user.RoleAdmin || first.Email != "cat@example.com" {
			t.Fatalf("first user should be admin with lowercased email, got %v %v", first.Role, first.Email)
		}
		second, err := s.Register(ctx, "Dog", "dog@example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		if second.Role != user.RoleMember {
			t.Fatal("second user should be member")
		}

		_, err = s.Register(ctx, "dog", "other@example.com", "password123", "")
		formErr(t, err, "username", "err.username_taken")
		_, err = s.Register(ctx, "x", "bad", "short", "")
		formErr(t, err, "username", "err.username_invalid")
		formErr(t, err, "email", "err.email_invalid")
		formErr(t, err, "password", "err.password_short")
		// 20 个汉字是允许的最大长度（60 字节）。
		if _, err := s.Register(ctx, "一二三四五六七八九十一二三四五六七八九十", "long@example.com", "password123", ""); err != nil {
			t.Fatalf("20 汉字的用户名应该可以注册：%v", err)
		}

		if _, err := s.Authenticate(ctx, "DOG", "password123"); err != nil {
			t.Fatalf("login by username: %v", err)
		}
		if _, err := s.Authenticate(ctx, "cat@example.com", "password123"); err != nil {
			t.Fatalf("login by email: %v", err)
		}
		_, err = s.Authenticate(ctx, "dog", "wrong-password")
		formErr(t, err, "login", "err.login_failed")
		_, err = s.Authenticate(ctx, "nobody", "password123")
		formErr(t, err, "login", "err.login_failed")

		// 导入的旧哈希（这里是 Discuz 的 md5 加盐）：密码错不动它，密码对了登录并换成 argon2id。
		legacy := auth.DiscuzHash("4dd419ae72eaeb121cd03c4160d714bf", "a1B2c3")
		s.DB().User.UpdateOneID(second.ID).SetPasswordHash(legacy).ExecX(ctx)
		_, err = s.Authenticate(ctx, "dog", "旧密码 pass2")
		formErr(t, err, "login", "err.login_failed")
		if h := s.DB().User.GetX(ctx, second.ID).PasswordHash; h != legacy {
			t.Fatalf("密码错了不该改哈希：%s", h)
		}
		if _, err := s.Authenticate(ctx, "dog", "旧密码 pass1"); err != nil {
			t.Fatalf("旧哈希登录：%v", err)
		}
		if h := s.DB().User.GetX(ctx, second.ID).PasswordHash; auth.NeedsRehash(h) {
			t.Fatalf("登录以后应该换成 argon2id：%s", h)
		}
		if _, err := s.Authenticate(ctx, "dog", "旧密码 pass1"); err != nil {
			t.Fatalf("换了哈希以后再登录：%v", err)
		}

		token, _, err := s.CreateSession(ctx, second.ID, "203.0.113.9", "test")
		if err != nil {
			t.Fatal(err)
		}
		u, err := s.UserBySession(ctx, token)
		if err != nil || u == nil || u.ID != second.ID {
			t.Fatalf("session lookup failed: %v %v", u, err)
		}
		if err := s.DeleteSession(ctx, token); err != nil {
			t.Fatal(err)
		}
		if u, _ := s.UserBySession(ctx, token); u != nil {
			t.Fatal("session should be gone after logout")
		}
	})
}

func setup(t *testing.T, s *forum.Service) (*ent.User, *ent.Board) {
	t.Helper()
	ctx := context.Background()
	u, err := s.Register(ctx, "tester", "t@example.com", "password123", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
		t.Fatal(err)
	}
	boards, err := s.Boards(ctx)
	if err != nil || len(boards) == 0 {
		t.Fatalf("default boards missing: %v", err)
	}
	return u, boards[0]
}

func TestThreadsRepliesAndFloors(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, b := setup(t, s)

		_, err := s.CreateThread(ctx, u, b.ID, "x", "")
		formErr(t, err, "title", "err.title_length")
		formErr(t, err, "body", "err.body_empty")

		th, err := s.CreateThread(ctx, u, b.ID, "  周末  看什么  ", "推荐几部？")
		if err != nil {
			t.Fatal(err)
		}
		if th.Title != "周末 看什么" {
			t.Fatalf("title whitespace should collapse, got %q", th.Title)
		}
		if b2, _ := s.BoardBySlug(ctx, b.Slug); b2.ThreadCount != 1 {
			t.Fatalf("board thread_count = %d, want 1", b2.ThreadCount)
		}

		// 并发回帖：楼层号必须唯一且连续。
		const n = 20
		var wg sync.WaitGroup
		errs := make(chan error, n)
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := s.Reply(ctx, u, th.ID, "前排", 0)
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("concurrent reply: %v", err)
			}
		}
		th, _ = s.Thread(ctx, th.ID)
		if th.ReplyCount != n {
			t.Fatalf("reply_count = %d, want %d", th.ReplyCount, n)
		}
		var floors []int
		for page := 1; page <= forum.Pages(th); page++ {
			posts, err := s.Posts(ctx, th, page)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range posts {
				floors = append(floors, p.Floor)
			}
		}
		sort.Ints(floors)
		for i, f := range floors {
			if f != i+1 {
				t.Fatalf("floors not contiguous: %v", floors)
			}
		}

		// 回复指定楼层。
		p, err := s.Reply(ctx, u, th.ID, "同意 2 楼", 2)
		if err != nil {
			t.Fatal(err)
		}
		if p.ReplyToFloor == nil || *p.ReplyToFloor != 2 {
			t.Fatal("reply_to_floor not saved")
		}

		// 锁定后普通用户不能回复（版主和管理员可以，见 moderation_test.go）。
		if err := s.DB().Thread.UpdateOneID(th.ID).SetLocked(true).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		member, err := s.Register(ctx, "member", "member@example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, member, th.ID, "还能回吗", 0); !errors.Is(err, forum.ErrLocked) {
			t.Fatalf("want ErrLocked, got %v", err)
		}

		// 每次写操作都应该有变更日志。
		n2, err := s.DB().ChangeLog.Query().Where(changelog.Entity(ent.TypePost), changelog.OpEQ(changelog.OpCreate)).Count(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n2 != n+2 { // 1 楼 + n 条并发回复 + 1 条指定楼层的回复
			t.Fatalf("post create change logs = %d, want %d", n2, n+2)
		}
	})
}

func TestReactionsAndHot(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, b := setup(t, s)
		th, err := s.CreateThread(ctx, u, b.ID, "吃瓜帖", "瓜来了")
		if err != nil {
			t.Fatal(err)
		}
		posts, _ := s.Posts(ctx, th, 1)
		op := posts[0]

		if _, err := s.ToggleReaction(ctx, u, op.ID, "🍉"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ToggleReaction(ctx, u, op.ID, "🦄"); err == nil {
			t.Fatal("unknown emoji should be rejected")
		}
		sum, err := s.ReactionSummary(ctx, []int{op.ID}, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(sum[op.ID]) != 1 || sum[op.ID][0].Count != 1 || !sum[op.ID][0].Mine {
			t.Fatalf("unexpected summary: %+v", sum[op.ID])
		}
		th2, _ := s.Thread(ctx, th.ID)
		if th2.ReactionCount != 1 {
			t.Fatalf("reaction_count = %d", th2.ReactionCount)
		}

		// 再点一次是取消。
		if _, err := s.ToggleReaction(ctx, u, op.ID, "🍉"); err != nil {
			t.Fatal(err)
		}
		sum, _ = s.ReactionSummary(ctx, []int{op.ID}, u.ID)
		if len(sum[op.ID]) != 0 {
			t.Fatalf("reaction should be removed: %+v", sum[op.ID])
		}

		// 老帖子的热度应该低于新帖。
		s.Now = func() time.Time { return time.Now().Add(-48 * time.Hour) }
		old, err := s.CreateThread(ctx, u, b.ID, "两天前的帖子", "旧闻")
		if err != nil {
			t.Fatal(err)
		}
		s.Now = time.Now
		// 正在切换服务器（写入冻结）时先不算，不当成出错；解冻以后照常。
		if err := s.Gate().Freeze(ctx); err != nil {
			t.Fatal(err)
		}
		if n, err := s.RecomputeHot(ctx); n != 0 || err != nil {
			t.Fatalf("冻结时：%d %v", n, err)
		}
		s.Gate().Thaw()
		if n, err := s.RecomputeHot(ctx); n == 0 || err != nil {
			t.Fatalf("%d %v", n, err)
		}
		// 刚算过，变化不到 1% 的不再写。
		if n, err := s.RecomputeHot(ctx); n != 0 || err != nil {
			t.Fatalf("刚算过又写了 %d 个：%v", n, err)
		}
		list, _, err := s.ListThreads(ctx, forum.ListOptions{Sort: forum.SortHot})
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 2 || list[0].ID != th.ID || list[1].ID != old.ID {
			t.Fatalf("hot order wrong")
		}
		list, _, _ = s.ListThreads(ctx, forum.ListOptions{Sort: forum.SortNew})
		if list[0].ID != th.ID {
			t.Fatal("new order wrong")
		}
	})
}

// TestRecomputeHotBatches：比一批多的主题也都算到，刚删掉的和两周没人回的不算。
func TestRecomputeHotBatches(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u := register(t, s, "阿猫")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		now := time.Now()
		s.Now = func() time.Time { return now }
		const n = 2*forum.HotBatch + 7
		add := func(count int, at time.Time, deleted bool) {
			t.Helper()
			for from := 0; from < count; from += 100 {
				var cs []*ent.ThreadCreate
				for i := from; i < min(from+100, count); i++ {
					c := s.DB().Thread.Create().SetTitle(fmt.Sprint("主题", i)).SetBoardID(boards[0].ID).SetAuthorID(u.ID).
						SetCreatedAt(at).SetLastPostAt(at).SetReplyCount(i % 50).SetHotScore(12345)
					if deleted {
						c.SetDeletedAt(at)
					}
					cs = append(cs, c)
				}
				if err := s.DB().Thread.CreateBulk(cs...).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
		}
		add(n, now.Add(-3*time.Hour), false)
		add(3, now.Add(-15*24*time.Hour), false)
		add(3, now.Add(-3*time.Hour), true)
		if got, err := s.RecomputeHot(ctx); got != n || err != nil {
			t.Fatalf("应该写 %d 个，写了 %d 个：%v", n, got, err)
		}
		ts, err := s.DB().Thread.Query().All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		left := 0
		for _, th := range ts {
			switch want := forum.HotScore(th.ReplyCount, 0, th.CreatedAt, now); {
			case th.HotScore == 12345:
				left++
			case th.HotScore != want:
				t.Fatalf("主题 %d 的热度是 %v，应该是 %v", th.ID, th.HotScore, want)
			}
		}
		if left != 6 {
			t.Fatalf("没算的有 %d 个，应该是 6 个", left)
		}
	})
}

func TestHotScore(t *testing.T) {
	now := time.Now()
	fresh := forum.HotScore(0, 0, now, now)
	popular := forum.HotScore(50, 20, now.Add(-24*time.Hour), now)
	stale := forum.HotScore(50, 20, now.Add(-24*7*time.Hour), now)
	if !(popular > fresh && popular > stale) {
		t.Fatalf("fresh=%v popular=%v stale=%v", fresh, popular, stale)
	}
	// 6 小时前、12 条回复的热闹帖子，应该排在 36 分钟前只有 1 条回复的帖子前面。
	busy := forum.HotScore(12, 11, now.Add(-6*time.Hour), now)
	quiet := forum.HotScore(1, 3, now.Add(-36*time.Minute), now)
	if busy <= quiet {
		t.Fatalf("busy=%v quiet=%v", busy, quiet)
	}
}
