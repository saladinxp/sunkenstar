package forum_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/changelog"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/upload"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// 这里的测试看几个请求同时做同一件事时，数字对不对。SQLite 的写事务一个一个来，本来就不会错；
// PostgreSQL 上"先查再改"的地方要先锁住那一行（见 locks.go），设置了 SUNKENSTAR_TEST_PG_DSN 才测得到。

// together 让 fns 同时开始，等全部做完，返回各自的错误。
func together(fns ...func() error) []error {
	errs := make([]error, len(fns))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, fn := range fns {
		wg.Go(func() {
			<-start
			errs[i] = fn()
		})
	}
	close(start)
	wg.Wait()
	return errs
}

// times 是同一个动作做 n 遍。
func times(n int, fn func(i int) error) []func() error {
	fns := make([]func() error, n)
	for i := range fns {
		fns[i] = func() error { return fn(i) }
	}
	return fns
}

func noErrs(t *testing.T, errs []error, allow ...error) {
	t.Helper()
next:
	for _, err := range errs {
		if err == nil {
			continue
		}
		for _, a := range allow {
			if errors.Is(err, a) {
				continue next
			}
		}
		t.Fatalf("不该出错：%v", err)
	}
}

// expSum 是一个人经验流水的和，要和用户表上的经验一样。
func expSum(t *testing.T, s *forum.Service, uid int) int {
	t.Helper()
	sum := 0
	for _, l := range s.DB().ExpLog.Query().Where(explog.UserID(uid)).AllX(context.Background()) {
		sum += l.Amount
	}
	if e := expOf(t, s, uid); e != sum {
		t.Fatalf("用户表上的经验 %d 和流水的和 %d 不一样", e, sum)
	}
	return sum
}

// checkBoardCounts 核对每个版块的主题数。
func checkBoardCounts(t *testing.T, s *forum.Service) {
	t.Helper()
	ctx := context.Background()
	for _, b := range s.DB().Board.Query().AllX(ctx) {
		n := s.DB().Thread.Query().Where(thread.BoardID(b.ID), thread.DeletedAtIsNil()).CountX(ctx)
		if n != b.ThreadCount {
			t.Fatalf("版块 %s 记着 %d 个主题，实际 %d 个", b.Slug, b.ThreadCount, n)
		}
	}
}

func TestConcurrentModeration(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		b2, err := s.CreateBoard(ctx, "other", "别处", "", "melon", 2)
		if err != nil {
			t.Fatal(err)
		}
		author := register(t, s, "author")
		const rounds = 8
		var ths []*ent.Thread
		for i := range rounds {
			th, err := s.CreateThread(ctx, author, b.ID, fmt.Sprintf("主题 %d", i), "正文")
			if err != nil {
				t.Fatal(err)
			}
			ths = append(ths, th)
		}
		exp, coins := expSum(t, s, author.ID), reload(t, s, author).Coins
		for _, th := range ths {
			noErrs(t, together(times(4, func(int) error { _, err := s.SetFeatured(ctx, admin, th.ID, true); return err })...))
		}
		if got := reload(t, s, author).Coins; got != coins+rounds*forum.CoinFeatured {
			t.Fatalf("同时加精：星砂从 %d 变成 %d，应该只加 %d", coins, got, rounds*forum.CoinFeatured)
		}
		if n := s.DB().CoinLog.Query().Where(coinlog.ReasonEQ(coinlog.ReasonFeatured)).CountX(ctx); n != rounds {
			t.Fatalf("加精奖励发了 %d 次，应该是 %d 次", n, rounds)
		}
		if n := s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionThreadFeature)).CountX(ctx); n != rounds {
			t.Fatalf("加精记了 %d 条日志，应该是 %d 条", n, rounds)
		}
		for _, th := range ths {
			noErrs(t, together(times(4, func(int) error { _, err := s.DeleteThread(ctx, admin, th.ID, ""); return err })...))
		}
		checkBoardCounts(t, s)
		if got := expSum(t, s, author.ID); got != exp-rounds*forum.ExpThread {
			t.Fatalf("同时删主题：经验从 %d 变成 %d", exp, got)
		}
		for _, th := range ths {
			noErrs(t, together(times(4, func(int) error { _, err := s.RestoreThread(ctx, admin, th.ID); return err })...))
		}
		checkBoardCounts(t, s)
		if got := expSum(t, s, author.ID); got != exp {
			t.Fatalf("同时恢复主题：经验是 %d，应该回到 %d", got, exp)
		}
		// 一边移走一边移回来、一边删，都不能把数弄错，也不能互相卡死。
		for i, th := range ths {
			other := ths[(i+1)%len(ths)]
			noErrs(t, together(
				func() error { _, err := s.MoveThread(ctx, admin, th.ID, b2.ID); return err },
				func() error { _, err := s.MoveThread(ctx, admin, th.ID, b2.ID); return err },
				func() error { _, err := s.MoveThread(ctx, admin, other.ID, b.ID); return err },
				func() error { _, err := s.DeleteThread(ctx, admin, other.ID, ""); return err },
				func() error { _, err := s.CreateThread(ctx, author, b.ID, "同时发的主题", "正文"); return err },
			))
		}
		checkBoardCounts(t, s)
		expSum(t, s, author.ID)
	})
}

func TestConcurrentPosts(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		author := register(t, s, "author")
		th, err := s.CreateThread(ctx, admin, b.ID, "主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		// 同时发很多条，经验也不能超过每天的上限。
		var mu sync.Mutex
		var ids []int
		noErrs(t, together(times(40, func(i int) error {
			p, err := s.Reply(ctx, author, th.ID, fmt.Sprintf("回复 %d", i), 0)
			if err == nil {
				mu.Lock()
				ids = append(ids, p.ID)
				mu.Unlock()
			}
			return err
		})...))
		if got := expSum(t, s, author.ID); got != forum.ExpDailyPostCap {
			t.Fatalf("同时回帖得了 %d 点经验，上限是 %d", got, forum.ExpDailyPostCap)
		}
		slices.Sort(ids)
		for _, id := range ids[:6] {
			noErrs(t, together(times(4, func(int) error { _, _, err := s.DeletePost(ctx, admin, id, ""); return err })...))
		}
		after := expSum(t, s, author.ID)
		if live := s.DB().Post.Query().Where(post.AuthorID(author.ID), post.DeletedAtIsNil()).CountX(ctx); live != 34 {
			t.Fatalf("还剩 %d 层", live)
		}
		for _, id := range ids[:6] {
			noErrs(t, together(times(4, func(int) error { _, _, err := s.RestorePost(ctx, admin, id); return err })...))
		}
		if got := expSum(t, s, author.ID); got != forum.ExpDailyPostCap || after >= got {
			t.Fatalf("同时删再同时恢复：经验 %d → %d，应该回到 %d", after, got, forum.ExpDailyPostCap)
		}
		// 楼中楼同时删几次，经验只扣一次，日志只记一条。
		commenter := register(t, s, "commenter")
		for range 6 {
			c, err := s.AddComment(ctx, commenter, ids[0], "楼中楼", 0)
			if err != nil {
				t.Fatal(err)
			}
			noErrs(t, together(times(4, func(int) error { _, err := s.DeleteComment(ctx, admin, c.ID); return err })...), forum.ErrNotFound)
		}
		if got := expSum(t, s, commenter.ID); got != 0 {
			t.Fatalf("楼中楼都删了，经验还有 %d", got)
		}
		if n := s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionCommentDelete)).CountX(ctx); n != 6 {
			t.Fatalf("删楼中楼记了 %d 条日志", n)
		}
	})
}

func TestConcurrentCounters(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		var us []*ent.User
		for i := range 10 {
			us = append(us, register(t, s, fmt.Sprintf("reader%d", i)))
		}
		for range 4 {
			th, err := s.CreateThread(ctx, admin, b.ID, "主题", "正文")
			if err != nil {
				t.Fatal(err)
			}
			op := firstPostID(t, s, th)
			noErrs(t, together(times(len(us), func(i int) error { _, err := s.SetBookmark(ctx, us[i], th.ID, true); return err })...))
			noErrs(t, together(times(len(us), func(i int) error { _, err := s.ToggleReaction(ctx, us[i], op, "👍"); return err })...))
			got := s.DB().Thread.GetX(ctx, th.ID)
			if got.BookmarkCount != len(us) || got.ReactionCount != len(us) {
				t.Fatalf("%d 个人同时收藏、点赞，记成了收藏 %d、表态 %d", len(us), got.BookmarkCount, got.ReactionCount)
			}
			// 同一个人连点：点一下取消一下，不能报错。
			noErrs(t, together(times(4, func(int) error { _, err := s.ToggleReaction(ctx, us[0], op, "👍"); return err })...))
			if n := s.DB().Thread.GetX(ctx, th.ID).ReactionCount; n != len(us) {
				t.Fatalf("连点四下以后表态数是 %d", n)
			}
			// 抽楼次数的上限。
			if _, err := s.Reply(ctx, us[0], th.ID, "抽我", 0); err != nil {
				t.Fatal(err)
			}
			together(times(forum.MaxDraws+4, func(int) error { _, err := s.Draw(ctx, admin, th.ID, forum.DrawInput{Count: 1}); return err })...)
			if ds, err := s.Draws(ctx, th.ID); err != nil || len(ds) != forum.MaxDraws {
				t.Fatalf("同时抽楼抽了 %d 次，上限是 %d：%v", len(ds), forum.MaxDraws, err)
			}
		}
	})
}

func TestConcurrentCoins(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		x, y := register(t, s, "xx"), register(t, s, "yy")
		give(t, s, admin, 500, x, y)
		tx, err := s.CreateThread(ctx, x, b.ID, "甲的主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		ty, err := s.CreateThread(ctx, y, b.ID, "乙的主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		px, py := firstPostID(t, s, tx), firstPostID(t, s, ty)
		total := reload(t, s, x).Coins + reload(t, s, y).Coins
		// 互相打赏：加锁的先后不一样会互相卡住。
		for range 10 {
			noErrs(t, together(
				func() error { _, err := s.Tip(ctx, reload(t, s, x), py, 5); return err },
				func() error { _, err := s.Tip(ctx, reload(t, s, y), px, 5); return err },
				func() error { _, err := s.Tip(ctx, reload(t, s, x), py, 5); return err },
				func() error { _, err := s.Tip(ctx, reload(t, s, y), px, 5); return err },
			))
		}
		if got := reload(t, s, x).Coins + reload(t, s, y).Coins; got != total {
			t.Fatalf("互相打赏以后一共 %d 星砂，原来是 %d", got, total)
		}
		// 管理员扣光的同时本人在花：扣到 0 为止，不报错。
		for range 6 {
			s.DB().User.UpdateOneID(x.ID).SetCoins(50).ExecX(ctx)
			noErrs(t, together(
				func() error { _, err := s.AdjustCoins(ctx, admin, x.ID, -100, "收回"); return err },
				func() error { _, err := s.Tip(ctx, reload(t, s, x), py, 1); return err },
				func() error { _, err := s.AdjustCoins(ctx, admin, x.ID, -100, "收回"); return err },
			), forum.ErrCoins, forum.ErrTipCap)
			if c := reload(t, s, x).Coins; c != 0 {
				t.Fatalf("扣光以后还剩 %d", c)
			}
		}
	})
}

// 两个竞猜的人一样、下注的先后相反，同时开奖：发星砂时加锁的先后要一样，不然互相卡住。
func TestConcurrentSettle(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		var us []*ent.User
		for i := range 6 {
			us = append(us, register(t, s, fmt.Sprintf("bettor%d", i)))
		}
		give(t, s, admin, 1000, us...)
		now := s.Now()
		for range 5 {
			s.Now = func() time.Time { return now }
			w1, w2 := newWager(t, s, admin, b.ID, time.Hour, "甲", "乙"), newWager(t, s, admin, b.ID, time.Hour, "甲", "乙")
			o1, o2 := wagerOptions(t, s, w1), wagerOptions(t, s, w2)
			for i := range us {
				if _, err := s.Bet(ctx, reload(t, s, us[i]), w1.ID, o1[i%2], 10); err != nil {
					t.Fatal(err)
				}
				j := len(us) - 1 - i
				if _, err := s.Bet(ctx, reload(t, s, us[j]), w2.ID, o2[j%2], 10); err != nil {
					t.Fatal(err)
				}
			}
			s.Now = func() time.Time { return now.Add(2 * time.Hour) }
			noErrs(t, together(
				func() error { return s.SettleWager(ctx, admin, w1.ID, o1[0]) },
				func() error { return s.SettleWager(ctx, admin, w2.ID, o2[0]) },
			))
		}
	})
}

func wagerOptions(t *testing.T, s *forum.Service, th *ent.Thread) []int {
	t.Helper()
	v, err := s.Wager(context.Background(), th, nil)
	if err != nil || v == nil {
		t.Fatalf("没有竞猜：%v", err)
	}
	var ids []int
	for _, o := range v.Options {
		ids = append(ids, o.ID)
	}
	return ids
}

func TestConcurrentFirstUser(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		noErrs(t, together(times(6, func(i int) error {
			_, err := s.Register(ctx, fmt.Sprintf("user%d", i), fmt.Sprintf("u%d@example.com", i), "password123", "")
			return err
		})...))
		if n := s.DB().User.Query().Where(user.RoleEQ(user.RoleAdmin)).CountX(ctx); n != 1 {
			t.Fatalf("同时注册以后有 %d 个管理员，应该只有第一个", n)
		}
	})
}

func TestConcurrentAdmins(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		admins := func() []*ent.User {
			return s.DB().User.Query().Where(user.RoleEQ(user.RoleAdmin), user.DeletedAtIsNil()).AllX(ctx)
		}
		for i := range 4 {
			other := register(t, s, fmt.Sprintf("second%d", i))
			if _, err := s.SetRole(ctx, admin, other.ID, user.RoleAdmin); err != nil {
				t.Fatal(err)
			}
			// 两个管理员同时把对方降成成员：后一个这时已经不是管理员了，不能成功。
			x, y := reload(t, s, admin), reload(t, s, other)
			noErrs(t, together(
				func() error { _, err := s.SetRole(ctx, x, y.ID, user.RoleMember); return err },
				func() error { _, err := s.SetRole(ctx, y, x.ID, user.RoleMember); return err },
			), forum.ErrForbidden)
			left := admins()
			if len(left) != 1 {
				t.Fatalf("互相降级以后剩 %d 个管理员", len(left))
			}
			admin = left[0]
			// 最后两个管理员同时注销，要留下一个。
			third := register(t, s, fmt.Sprintf("third%d", i))
			if _, err := s.SetRole(ctx, admin, third.ID, user.RoleAdmin); err != nil {
				t.Fatal(err)
			}
			x, y = reload(t, s, admin), reload(t, s, third)
			errs := together(
				func() error { return s.DeleteAccount(ctx, x, x.Username, "password123") },
				func() error { return s.DeleteAccount(ctx, y, y.Username, "password123") },
			)
			if left = admins(); len(left) != 1 {
				t.Fatalf("同时注销以后剩 %d 个管理员：%v", len(left), errs)
			}
			admin = left[0]
		}
	})
}

func TestConcurrentLimits(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		u := register(t, s, "member")

		together(times(forum.MaxPasskeys+8, func(i int) error {
			_, err := s.AddPasskey(ctx, u, fmt.Sprintf("cred-%d", i), "钥匙", []byte("{}"))
			return err
		})...)
		if pks, err := s.Passkeys(ctx, u.ID); err != nil || len(pks) != forum.MaxPasskeys {
			t.Fatalf("同时加 Passkey 加了 %d 个，上限是 %d：%v", len(pks), forum.MaxPasskeys, err)
		}

		errs := together(times(forum.UploadsPerDay+8, func(i int) error {
			_, err := s.RecordUpload(ctx, u, forum.UploadInfo{Key: fmt.Sprintf("2026/12/%032x.png", i), Hash: fmt.Sprintf("%032x", i), URL: "/uploads/x", Size: 1})
			return err
		})...)
		noErrs(t, errs, forum.ErrUploadQuota)
		if n := s.DB().Upload.Query().CountX(ctx); n != forum.UploadsPerDay {
			t.Fatalf("同时传图传了 %d 张，上限是 %d", n, forum.UploadsPerDay)
		}
		if _, err := s.RecordUpload(ctx, admin, forum.UploadInfo{Key: "k", Hash: "h", URL: "/uploads/y", Size: 1}); err != nil {
			t.Fatalf("管理员不限张数：%v", err)
		}
		// 用令牌传的，管理员也有上限。
		up := func(i int) error {
			_, err := s.RecordUpload(ctx, admin, forum.UploadInfo{Key: fmt.Sprintf("2026/12/%032x.png", i), Hash: fmt.Sprintf("%032x", i), URL: "/uploads/x", Size: 1, Token: 3})
			return err
		}
		for i := range forum.APIUploadsPerDay - 8 {
			if err := up(i); err != nil {
				t.Fatal(err)
			}
		}
		noErrs(t, together(times(20, up)...), forum.ErrUploadQuota)
		if n := s.DB().Upload.Query().Where(upload.TokenID(3)).CountX(ctx); n != forum.APIUploadsPerDay {
			t.Fatalf("同时用令牌传图传了 %d 张，上限是 %d", n, forum.APIUploadsPerDay)
		}

		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewAll})
		together(times(forum.MaxHeldPerUser+6, func(i int) error {
			_, err := s.CreateThread(ctx, u, b.ID, fmt.Sprintf("待审 %d", i), "正文")
			return err
		})...)
		if n, _, err := s.HeldCounts(ctx, u); err != nil || n != forum.MaxHeldPerUser {
			t.Fatalf("同时发帖压下来 %d 条，上限是 %d：%v", n, forum.MaxHeldPerUser, err)
		}

		var us []*ent.User
		for i := range forum.MaxBoardMods + 4 {
			us = append(us, s.DB().User.Create().SetUsername(fmt.Sprintf("m%d", i)).SetUsernameKey(fmt.Sprintf("m%d", i)).
				SetEmail(fmt.Sprintf("m%d@example.com", i)).SetPasswordHash("").SaveX(ctx))
		}
		noErrs(t, together(times(len(us), func(i int) error { _, err := s.SetBoardMod(ctx, admin, b.ID, us[i], true); return err })...), forum.ErrBoardModLimit)
		mods, err := s.BoardMods(ctx, b.ID)
		if err != nil || len(mods) != forum.MaxBoardMods {
			t.Fatalf("同时加版主加了 %d 个，上限是 %d：%v", len(mods), forum.MaxBoardMods, err)
		}
		// 同时把一个人设成几个版块的版主，一个都不能丢。
		var bs []*ent.Board
		for i := range 5 {
			nb, err := s.CreateBoard(ctx, fmt.Sprintf("extra%d", i), "版块", "", "melon", 10+i)
			if err != nil {
				t.Fatal(err)
			}
			bs = append(bs, nb)
		}
		noErrs(t, together(times(len(bs), func(i int) error { _, err := s.SetBoardMod(ctx, admin, bs[i].ID, u, true); return err })...))
		if ids := forum.ModBoardIDs(reload(t, s, u)); len(ids) != len(bs) {
			t.Fatalf("同时设了 %d 个版块，只剩 %v", len(bs), ids)
		}
	})
}

func TestConcurrentMessages(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		u := register(t, s, "member")
		if _, _, err := s.SendMessage(ctx, admin, u, "你好"); err != nil {
			t.Fatal(err)
		}
		for range 6 {
			noErrs(t, together(times(4, func(i int) error {
				from, to := admin, u
				if i%2 == 1 {
					from, to = u, admin
				}
				_, _, err := s.SendMessage(ctx, from, to, strings.Repeat("在", i+1))
				return err
			})...), forum.ErrDMTooFast)
			cs, last, _, err := s.Inbox(ctx, u.ID, 1)
			if err != nil || len(cs) != 1 {
				t.Fatal(cs, err)
			}
			ids := s.DB().Message.Query().IDsX(ctx)
			if top := slices.Max(ids); cs[0].LastMessageID != top || last[cs[0].ID].ID != top || cs[0].MessageCount != len(ids) {
				t.Fatalf("对话记着最后一条是 %d、一共 %d 条，实际是 %d、%d 条", cs[0].LastMessageID, cs[0].MessageCount, top, len(ids))
			}
		}
	})
}

// 一边关注、发私信，对方一边屏蔽他：屏蔽以后不能还留着关注，也不能又收到新的私信。
func TestConcurrentBlock(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		_, _ = setup(t, s)
		a, b := register(t, s, "alice"), register(t, s, "bobby")
		for i := range 12 {
			noErrs(t, together(
				func() error { return s.SetFollow(ctx, a, b, true) },
				func() error { return s.SetBlock(ctx, b, a, true) },
				func() error { return s.SetFollow(ctx, b, a, true) },
			), forum.ErrBlocked, forum.ErrBlockedBy)
			if n := s.DB().Follow.Query().CountX(ctx); n != 0 {
				t.Fatalf("第 %d 次：屏蔽以后还有 %d 条关注", i, n)
			}
			if err := s.SetBlock(ctx, b, a, false); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// 投票、下注、往表情包里加图时加锁，不该往变更日志里多写一条什么也没改的记录。
func TestLockLeavesNoLog(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		pack, err := s.CreateEmojiPack(ctx, admin, forum.EmojiPackInput{Name: "猫猫"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddEmoji(ctx, admin, pack.ID, forum.EmojiInput{Code: "cat", Image: "/uploads/a.png", Width: 1, Height: 1}); err != nil {
			t.Fatal(err)
		}
		n := s.DB().ChangeLog.Query().Where(changelog.Entity("EmojiPack"), changelog.OpEQ(changelog.OpUpdate)).CountX(ctx)
		if n != 0 {
			t.Errorf("表情包没改过，变更日志里却有 %d 条", n)
		}
		if _, err := s.AddEmoji(ctx, admin, pack.ID+100, forum.EmojiInput{Code: "cat", Image: "/uploads/a.png"}); !errors.Is(err, forum.ErrNotFound) {
			t.Errorf("没有的表情包：%v", err)
		}
	})
}

// 一个版主删帖，另一个版主同时封禁他并清理：不能互相卡住，数字也要对。
func TestConcurrentPurge(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		b2, err := s.CreateBoard(ctx, "other", "别处", "", "melon", 2)
		if err != nil {
			t.Fatal(err)
		}
		for i := range 5 {
			x, y := register(t, s, fmt.Sprintf("spam%da", i)), register(t, s, fmt.Sprintf("spam%db", i))
			var ids []int
			for j := range 4 {
				bid := b.ID
				if j%2 == 1 {
					bid = b2.ID
				}
				for _, u := range []*ent.User{x, y} {
					th, err := s.CreateThread(ctx, u, bid, "广告", "加我")
					if err != nil {
						t.Fatal(err)
					}
					ids = append(ids, th.ID)
				}
			}
			ban := func(u *ent.User) func() error {
				return func() error {
					_, _, err := s.Restrict(ctx, admin, u.ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "forever", Purge: true})
					return err
				}
			}
			fns := []func() error{ban(x), ban(y)}
			for _, id := range slices.Backward(ids) {
				fns = append(fns, func() error { _, err := s.DeleteThread(ctx, admin, id, ""); return err })
			}
			noErrs(t, together(fns...))
			checkBoardCounts(t, s)
			for _, u := range []*ent.User{x, y} {
				if got := expSum(t, s, u.ID); got != 0 {
					t.Fatalf("帖子都清理了，经验还有 %d", got)
				}
			}
		}
	})
}
