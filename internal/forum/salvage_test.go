package forum_test

import (
	"context"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/forum"
)

func TestSalvageScore(t *testing.T) {
	th := &ent.Thread{ReactionCount: 3, BookmarkCount: 2, ReplyCount: 50}
	if got := forum.SalvageScore(th); got != 3*2+2*3+forum.SalvageReplyCap {
		t.Fatalf("score=%d", got)
	}
}

func TestTodaySalvage(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
		clock := start
		s.Now = func() time.Time { return clock }

		mk := func(u *ent.User, title string) *ent.Thread {
			t.Helper()
			th, err := s.CreateThread(ctx, u, b.ID, title, "正文："+title)
			if err != nil {
				t.Fatal(err)
			}
			return th
		}
		good := mk(alice, "沉下去的好帖子")  // 收藏 2 次、回复 1 条：3*2+1 = 7 分
		better := mk(bob, "更好的帖子")    // 收藏 2 次、表态 1 个、回复 1 条：9 分
		weak := mk(alice, "没什么人看的帖子") // 回复 1 条：1 分
		mk(alice, "没人理过的帖子")          // 0 分，放宽了也不捞
		pinned := mk(admin, "置顶的帖子")
		for _, th := range []*ent.Thread{good, better, weak, pinned} {
			if _, err := s.Reply(ctx, admin, th.ID, "顶", 0); err != nil {
				t.Fatal(err)
			}
		}
		for _, th := range []*ent.Thread{good, better, pinned} {
			for _, u := range []*ent.User{admin, bob} {
				if _, err := s.SetBookmark(ctx, u, th.ID, true); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, err := s.SetBookmark(ctx, alice, pinned.ID, true); err != nil {
			t.Fatal(err)
		}
		op, _ := s.PostAt(ctx, better.ID, 1)
		if _, err := s.ToggleReaction(ctx, alice, op.ID, "👍"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetPinned(ctx, admin, pinned.ID, true); err != nil {
			t.Fatal(err)
		}

		// 刚沉下去两天，放宽了也不够：今天不捞。
		clock = start.AddDate(0, 0, forum.SalvageLooseDays-1)
		if got, err := s.TodaySalvage(ctx); err != nil || got != nil {
			t.Fatalf("还没沉下去就不该捞：%v %v", got, err)
		}

		// 正在切换服务器（写入冻结）：今天先不挑，页面照常显示；解冻以后照常挑。
		clock = start.AddDate(0, 0, forum.SalvageSunkDays+3)
		if s.Gate() == nil {
			t.Fatal("db.Open 打开的库应该有写入闸门")
		}
		if err := s.Gate().Freeze(ctx); err != nil {
			t.Fatal(err)
		}
		if got, err := s.TodaySalvage(ctx); err != nil || got != nil {
			t.Fatalf("冻结时不该捞：%v %v", got, err)
		}
		s.Gate().Thaw()

		// 沉够了：分数最高的 better 被捞起来，置顶的不算；楼主收到通知、拿到勋章。
		got, err := s.TodaySalvage(ctx)
		if err != nil || got == nil || got.Thread.ID != better.ID {
			t.Fatalf("应该捞起 better：%+v %v", got, err)
		}
		if got.SunkDays != forum.SalvageSunkDays+3 || got.Score != 9 || got.Day != "2026-03-11" {
			t.Fatalf("%+v", got)
		}
		if got.Thread.Edges.Author == nil || got.Thread.Edges.Board == nil {
			t.Fatal("要带上作者和版块")
		}
		ns, _, err := s.Notifications(ctx, bob.ID, 1)
		if err != nil || len(ns) != 2 || ns[0].Kind != notification.KindSalvage || ns[0].PostID != op.ID {
			t.Fatalf("楼主最新的一条通知应是沉星（前面还有一条回复通知）：%v %v", ns, err)
		}
		if bs, _ := s.UserBadges(ctx, bob.ID); !hasBadgeKey(bs, forum.BadgeSalvaged) {
			t.Fatal("第一次被捞起来应拿到勋章")
		}

		// 当天再问还是同一个，不会再通知一次。
		clock = clock.Add(3 * time.Hour)
		if again, _ := s.TodaySalvage(ctx); again == nil || again.Thread.ID != better.ID {
			t.Fatal("当天不再变")
		}
		if n, _ := s.UnreadCount(ctx, bob.ID); n != 2 {
			t.Fatalf("未读通知应为 2（回复和沉星各一条），得到 %d", n)
		}
		if day, _ := s.ThreadSalvage(ctx, better.ID); day != "2026-03-11" {
			t.Fatalf("day=%q", day)
		}
		if day, _ := s.ThreadSalvage(ctx, good.ID); day != "" {
			t.Fatalf("没捞过的应为空，得到 %q", day)
		}

		// 第二天：捞过的一年里不再捞，轮到 good。没有够 6 分的了，第三天放宽，轮到只有一条回复的 weak；
		// 再往后只剩置顶的和没人理过的，不捞。
		clock = clock.AddDate(0, 0, 1)
		if got, _ := s.TodaySalvage(ctx); got == nil || got.Thread.ID != good.ID {
			t.Fatalf("第二天应捞 good：%+v", got)
		}
		clock = clock.AddDate(0, 0, 1)
		if got, _ := s.TodaySalvage(ctx); got == nil || got.Thread.ID != weak.ID || got.Score != 1 {
			t.Fatalf("没有够 6 分的时候放宽，应捞 weak：%+v", got)
		}
		clock = clock.AddDate(0, 0, 1)
		if got, _ := s.TodaySalvage(ctx); got != nil {
			t.Fatalf("没人理过的帖子不捞：%+v", got)
		}
		recent, err := s.RecentSalvaged(ctx, forum.RecentSalvages)
		if err != nil || len(recent) != 3 || recent[0].Thread.ID != weak.ID || recent[1].Thread.ID != good.ID || recent[2].Thread.ID != better.ID {
			t.Fatalf("往日沉星：%v %v", recent, err)
		}

		// 有人回复以后不再算沉着；今天捞的帖子被删了，首页就不显示。
		clock = clock.AddDate(0, 0, 1)
		cand := mk(alice, "新的好帖子")
		for _, u := range []*ent.User{admin, bob} {
			s.SetBookmark(ctx, u, cand.ID, true)
		}
		s.Reply(ctx, bob, cand.ID, "好", 0)
		clock = clock.AddDate(0, 0, forum.SalvageSunkDays+1)
		if got, _ := s.TodaySalvage(ctx); got == nil || got.Thread.ID != cand.ID {
			t.Fatalf("应捞起 cand：%+v", got)
		}
		if _, err := s.DeleteThread(ctx, admin, cand.ID, ""); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.TodaySalvage(ctx); got != nil {
			t.Fatal("删掉的帖子不显示")
		}
		// 第二次被捞的人不再发勋章（alice 第一次被捞时已经拿过了），通知照样有。
		if bs, _ := s.UserBadges(ctx, alice.ID); !hasBadgeKey(bs, forum.BadgeSalvaged) {
			t.Fatal("alice 应有勋章")
		}
	})
}

func hasBadgeKey(bs []forum.EarnedBadge, key string) bool {
	for _, b := range bs {
		if b.Key == key {
			return true
		}
	}
	return false
}

// 新站、人少的站凑不够 6 分、7 天：放宽到 3 天，有人理过的、加过精华的、管理员和版主发的都算；
// 有够格的时候还是照老规矩挑，不会被刚沉下去的抢了。
func TestLooseSalvage(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		start := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
		clock := start
		s.Now, s.Loc = func() time.Time { return clock }, time.UTC
		mk := func(u *ent.User, title string) *ent.Thread {
			t.Helper()
			th, err := s.CreateThread(ctx, u, b.ID, title, "正文："+title)
			if err != nil {
				t.Fatal(err)
			}
			return th
		}
		pick := func(want *ent.Thread, why string) {
			t.Helper()
			got, err := s.TodaySalvage(ctx)
			if err != nil || (got == nil) != (want == nil) || got != nil && got.Thread.ID != want.ID {
				t.Fatalf("%s：%+v %v", why, got, err)
			}
			clock = clock.AddDate(0, 0, 1)
		}
		mk(bob, "新人发的广告，没人理")
		staff := mk(admin, "站长发的，还没人看见")
		clock = clock.Add(time.Minute)
		star := mk(alice, "加过精华的")
		if _, err := s.SetFeatured(ctx, admin, star.ID, true); err != nil {
			t.Fatal(err)
		}
		liked := mk(alice, "有一个人点过表态的")
		op, _ := s.PostAt(ctx, liked.ID, 1)
		if _, err := s.ToggleReaction(ctx, bob, op.ID, "👍"); err != nil {
			t.Fatal(err)
		}

		clock = start.AddDate(0, 0, forum.SalvageLooseDays).Add(30 * time.Second)
		pick(staff, "整三天的只有站长那个（别的晚一分钟）")
		pick(liked, "有人理过的在前")
		pick(star, "精华的也捞")
		pick(nil, "没人理的新人帖不捞")

		// 沉了 7 天又够 6 分的，在分数更高、只沉了 3 天的前面。
		good := mk(alice, "够格的")
		for _, u := range []*ent.User{admin, bob} {
			if _, err := s.SetBookmark(ctx, u, good.ID, true); err != nil {
				t.Fatal(err)
			}
		}
		clock = clock.AddDate(0, 0, 4)
		hot := mk(alice, "更热闹、刚沉下去的")
		for _, u := range []*ent.User{admin, bob, alice} {
			if _, err := s.SetBookmark(ctx, u, hot.ID, true); err != nil {
				t.Fatal(err)
			}
		}
		clock = clock.AddDate(0, 0, 4)
		pick(good, "够格的优先")
		pick(hot, "够格的没有了，再放宽")
	})
}
