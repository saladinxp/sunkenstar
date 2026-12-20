package forum_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// badgeKeys 是 u 拿到的勋章代号（按勋章墙的顺序）。
func badgeKeys(t *testing.T, s *forum.Service, u *ent.User) []string {
	t.Helper()
	bs, err := s.UserBadges(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range bs {
		out = append(out, b.Key)
	}
	return out
}

// 勋章：注册、发帖、投票帖、沙发、骰子、夜猫子、签到、抽楼各自发对了，不重复发，铃铛算上没看过的。
func TestBadges(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		s.Loc = time.UTC
		clock := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }

		op := register(t, s, "阿猫")
		dog := register(t, s, "小狗子")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		if got := badgeKeys(t, s, op); !slices.Equal(got, []string{forum.BadgePioneer}) {
			t.Fatalf("注册就是元老：%v", got)
		}

		th, err := s.CreateThread(ctx, op, boards[0].ID, "第一帖", "一楼")
		if err != nil {
			t.Fatal(err)
		}
		// 楼主自己抢 2 楼不算沙发。
		if _, err := s.Reply(ctx, op, th.ID, "自己顶", 0); err != nil {
			t.Fatal(err)
		}
		if got := badgeKeys(t, s, op); !slices.Equal(got, []string{forum.BadgePioneer, forum.BadgeFirstThread}) {
			t.Fatalf("开荒：%v", got)
		}
		th2, _ := s.CreateThread(ctx, op, boards[0].ID, "第二帖", "一楼")
		f2, err := s.Reply(ctx, dog, th2.ID, "沙发", 0)
		if err != nil {
			t.Fatal(err)
		}
		bs, _ := s.UserBadges(ctx, dog.ID)
		if len(bs) != 2 || bs[1].Key != forum.BadgeSofa || bs[1].ThreadID != th2.ID || bs[1].Floor != f2.Floor {
			t.Fatalf("沙发要记在哪层楼：%+v", bs)
		}

		// 投票帖
		if _, err := s.CreatePollThread(ctx, dog, boards[0].ID, "投个票", "选一个",
			&forum.PollInput{Options: []string{"甲", "乙"}, MaxChoices: 1}); err != nil {
			t.Fatal(err)
		}
		// 骰子：20 面全掷最大是大成功，全掷 1 是大失败；6 面的不算。
		s.Rand = func(n int) int { return n - 1 }
		if _, err := s.Reply(ctx, dog, th.ID, "/roll 1d6", 0); err != nil {
			t.Fatal(err)
		}
		if got := badgeKeys(t, s, dog); slices.Contains(got, forum.BadgeCrit) {
			t.Fatalf("6 面骰不算大成功：%v", got)
		}
		if _, err := s.Reply(ctx, dog, th.ID, "/roll 2d20", 0); err != nil {
			t.Fatal(err)
		}
		s.Rand = func(int) int { return 0 }
		if _, err := s.Reply(ctx, op, th.ID, "/roll d100", 0); err != nil {
			t.Fatal(err)
		}
		s.Rand = nil
		// 凌晨 3 点发帖
		clock = time.Date(2026, 5, 2, 3, 0, 0, 0, time.UTC)
		if _, err := s.Reply(ctx, op, th.ID, "睡不着", 0); err != nil {
			t.Fatal(err)
		}
		want := []string{forum.BadgePioneer, forum.BadgeFirstThread, forum.BadgeSofa, forum.BadgePollster, forum.BadgeCrit}
		if got := badgeKeys(t, s, dog); !slices.Equal(got, want) {
			t.Fatalf("小狗子：%v", got)
		}
		want = []string{forum.BadgePioneer, forum.BadgeFirstThread, forum.BadgeFumble, forum.BadgeNightOwl}
		if got := badgeKeys(t, s, op); !slices.Equal(got, want) {
			t.Fatalf("阿猫：%v", got)
		}

		// 连续签到 7 天
		for i := range 7 {
			clock = time.Date(2026, 6, 1+i, 9, 0, 0, 0, time.UTC)
			if _, err := s.Checkin(ctx, dog); err != nil {
				t.Fatal(err)
			}
			if has := slices.Contains(badgeKeys(t, s, dog), forum.BadgeStreak7); has != (i == 6) {
				t.Fatalf("第 %d 天：%v", i+1, badgeKeys(t, s, dog))
			}
		}
		prog, err := s.BadgeProgress(ctx, dog.ID, dog.ID)
		if err != nil || prog[forum.BadgeStreak30] != 7 || prog[forum.BadgeChatterbox] != 3 {
			t.Fatalf("进度：%v %v", prog, err)
		}

		// 抽楼抽中小狗子
		clock = clock.Add(time.Hour)
		if _, err := s.Draw(ctx, op, th2.ID, forum.DrawInput{Count: 1}); err != nil {
			t.Fatal(err)
		}
		bs, _ = s.UserBadges(ctx, dog.ID)
		if i := slices.IndexFunc(bs, func(b forum.EarnedBadge) bool { return b.Key == forum.BadgeLucky }); i < 0 || bs[i].Floor != f2.Floor {
			t.Fatalf("欧皇要记在被抽中的楼：%+v", bs)
		}

		// 铃铛：未读通知加没看过的勋章。
		unread, _ := s.UnreadCount(ctx, dog.ID)
		bell, err := s.BellCount(ctx, dog.ID)
		if err != nil || bell != unread+7 {
			t.Fatalf("铃铛 %d，未读通知 %d：%v", bell, unread, err)
		}
		recent, _ := s.RecentBadges(ctx, dog.ID, 3)
		if len(recent) != 3 || recent[0].Key != forum.BadgeLucky {
			t.Fatalf("最近的勋章，最新的在前：%+v", recent)
		}
		if n, err := s.MarkBadgesSeen(ctx, dog.ID); err != nil || n != 7 {
			t.Fatalf("标了 %d 枚：%v", n, err)
		}
		if n, _ := s.UnseenBadges(ctx, dog.ID); n != 0 {
			t.Fatalf("看过以后还剩 %d 枚", n)
		}
		// 看过了，一周以后就不在通知页上了。
		clock = clock.Add(forum.BadgeRecent + time.Hour)
		if recent, _ := s.RecentBadges(ctx, dog.ID, 6); len(recent) != 0 {
			t.Fatalf("过期的新勋章：%+v", recent)
		}

		// 楼层头部只放银和金，金的在前。
		icons, err := s.BadgeIcons(ctx, []int{op.ID, dog.ID, op.ID}, 3)
		if err != nil {
			t.Fatal(err)
		}
		keys := func(bs []forum.Badge) (out []string) {
			for _, b := range bs {
				out = append(out, b.Key)
			}
			return
		}
		if got := keys(icons[dog.ID]); !slices.Equal(got, []string{forum.BadgePioneer, forum.BadgeCrit, forum.BadgeLucky}) {
			t.Fatalf("小狗子的小勋章：%v", got)
		}
		if got := keys(icons[op.ID]); !slices.Equal(got, []string{forum.BadgePioneer, forum.BadgeFumble}) {
			t.Fatalf("阿猫的小勋章：%v", got)
		}
		holders, _ := s.BadgeHolders(ctx)
		if holders[forum.BadgePioneer] != 2 || holders[forum.BadgeSofa] != 1 || holders[forum.BadgeStreak30] != 0 {
			t.Fatalf("拿到的人数：%v", holders)
		}
	})
}

// 攒数量的勋章：回帖 100 条是话痨，盖到 100 楼是整百楼，主题 100 条回复楼主拿热帖制造机，
// 收到别人 100 个回应是人缘好（自己点的不算）。
func TestBadgeGoals(t *testing.T) {
	if testing.Short() {
		t.Skip("要发几百条")
	}
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		s.Loc = time.UTC
		op := register(t, s, "阿猫")
		dog := register(t, s, "小狗子")
		fan := register(t, s, "吃瓜群众")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		th, _ := s.CreateThread(ctx, op, boards[0].ID, "盖楼", "一楼")
		var posts []*ent.Post
		for i := range forum.ChatterboxReplies {
			p, err := s.Reply(ctx, dog, th.ID, "盖", 0)
			if err != nil {
				t.Fatal(err)
			}
			posts = append(posts, p)
			got := badgeKeys(t, s, dog)
			if slices.Contains(got, forum.BadgeChatterbox) != (i == forum.ChatterboxReplies-1) {
				t.Fatalf("第 %d 条回帖：%v", i+1, got)
			}
			if slices.Contains(got, forum.BadgeRoundFloor) != (p.Floor >= 100) {
				t.Fatalf("%d 楼：%v", p.Floor, got)
			}
		}
		if !slices.Contains(badgeKeys(t, s, op), forum.BadgeHotMaker) {
			t.Fatalf("100 条回复的楼主：%v", badgeKeys(t, s, op))
		}
		bs, _ := s.UserBadges(ctx, op.ID)
		for _, b := range bs {
			if b.Key == forum.BadgeHotMaker && (b.ThreadID != th.ID || b.Floor != 1) {
				t.Fatalf("热帖制造机挂在 1 楼：%+v", b)
			}
		}

		// 小狗子自己点的不算，吃瓜群众和阿猫点满 100 个。
		for _, k := range forum.ReactionKinds {
			if _, err := s.ToggleReaction(ctx, dog, posts[0].ID, k.Emoji); err != nil {
				t.Fatal(err)
			}
		}
		n := 0
		for _, p := range posts[:10] {
			for _, who := range []*ent.User{fan, op} {
				for _, k := range forum.ReactionKinds {
					if _, err := s.ToggleReaction(ctx, who, p.ID, k.Emoji); err != nil {
						t.Fatal(err)
					}
					n++
					if has := slices.Contains(badgeKeys(t, s, dog), forum.BadgePopular); has != (n >= forum.PopularReactions) {
						t.Fatalf("第 %d 个回应：%v", n, badgeKeys(t, s, dog))
					}
				}
			}
		}
	})
}

// 升级以后补发勋章：按老数据补上（夜猫子不补），已经有的不重复，只做一次。
func TestBackfillBadges(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		s.Loc = time.UTC
		clock := time.Date(2026, 5, 1, 3, 0, 0, 0, time.UTC) // 凌晨发的帖也不补夜猫子
		s.Now = func() time.Time { return clock }
		admin := register(t, s, "站长")
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		th, _ := s.CreatePollThread(ctx, alice, boards[0].ID, "老投票", "一楼",
			&forum.PollInput{Options: []string{"甲", "乙"}, MaxChoices: 1})
		s.Rand = func(n int) int { return n - 1 }
		s.Reply(ctx, bob, th.ID, "/roll 1d20", 0)
		s.Rand = nil
		gone, _ := s.CreateThread(ctx, bob, boards[0].ID, "被删的主题", "一楼")
		s.DeleteThread(ctx, admin, gone.ID, "")
		for i := range 7 {
			clock = time.Date(2026, 6, 1+i, 9, 0, 0, 0, time.UTC)
			if _, err := s.Checkin(ctx, admin); err != nil {
				t.Fatal(err)
			}
		}
		s.Draw(ctx, alice, th.ID, forum.DrawInput{Count: 1})

		// 假装这些是升级之前做的：清掉勋章，只留 alice 的元老（已经有的不重复发）。
		if _, err := s.DB().UserBadge.Delete().Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.DB().UserBadge.Create().SetUserID(alice.ID).SetBadge(forum.BadgePioneer).Exec(ctx); err != nil {
			t.Fatal(err)
		}

		n, err := s.BackfillBadges(ctx)
		// 站长：元老、一周全勤；alice：开荒、民意调查员；bob：元老、沙发、大成功、欧皇（被删的主题不算开荒）。
		if err != nil || n != 8 {
			t.Fatalf("补发了 %d 枚：%v", n, err)
		}
		checks := map[*ent.User][]string{
			admin: {forum.BadgePioneer, forum.BadgeStreak7},
			alice: {forum.BadgePioneer, forum.BadgeFirstThread, forum.BadgePollster},
			bob:   {forum.BadgePioneer, forum.BadgeSofa, forum.BadgeLucky, forum.BadgeCrit},
		}
		for u, want := range checks {
			if got := badgeKeys(t, s, u); !slices.Equal(got, want) {
				t.Fatalf("%s：%v，应该是 %v", u.Username, got, want)
			}
		}
		if n, _ := s.UnseenBadges(ctx, bob.ID); n != 4 {
			t.Fatalf("补发的算没看过：%d", n)
		}
		if n, err := s.BackfillBadges(ctx); err != nil || n != 0 {
			t.Fatalf("第二次：%d %v", n, err)
		}
	})
}
