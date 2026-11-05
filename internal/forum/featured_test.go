package forum_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/forum"
)

// featuredIDs 是"精华"标签里的主题（boardID 为 0 是全站），按页面上的顺序。
func featuredIDs(t *testing.T, s *forum.Service, boardID int) []int {
	t.Helper()
	ts, _, err := s.ListThreads(context.Background(), forum.ListOptions{BoardID: boardID, Sort: forum.SortFeatured})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int, len(ts))
	for i, th := range ts {
		ids[i] = th.ID
	}
	return ids
}

func balance(t *testing.T, s *forum.Service, u *ent.User) int {
	t.Helper()
	return reload(t, s, u).Coins
}

// TestSetFeatured 测加精和取消：谁能加（全站版主、管理员、本版的版块版主）、加精不改 updated_at、
// 楼主的通知、星砂和"妙笔"勋章只在第一次被别人加精时发、取消不收回、自己加精自己不发奖励、
// 管理日志、删掉的主题不能加精但能取消、匿名主题不发勋章、"精华"列表的筛选和排序。
func TestSetFeatured(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		admin, b := setup(t, s)
		boards, _ := s.Boards(ctx)
		b2 := boards[1]
		alice, bob, carol := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")
		if _, err := s.SetBoardMod(ctx, admin, b.ID, carol, true); err != nil {
			t.Fatal(err)
		}
		carol = reload(t, s, carol)
		th, err := s.CreateThread(ctx, alice, b.ID, "好帖子", "一楼")
		if err != nil {
			t.Fatal(err)
		}
		other, _ := s.CreateThread(ctx, alice, b2.ID, "别的版块", "一楼")
		before := th.UpdatedAt
		coins0 := balance(t, s, alice)

		// 普通成员、游客、别的版块的版块版主都不行。
		_, err = s.SetFeatured(ctx, bob, th.ID, true)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.SetFeatured(ctx, nil, th.ID, true)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.SetFeatured(ctx, carol, other.ID, true)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.SetFeatured(ctx, admin, th.ID+1000, true)
		wantErr(t, err, forum.ErrNotFound)

		// 本版的版块版主加精。
		clock = clock.Add(time.Hour)
		got, err := s.SetFeatured(ctx, carol, th.ID, true)
		if err != nil {
			t.Fatal(err)
		}
		if got.FeaturedAt == nil || !got.FeaturedAt.Equal(clock) || got.FeaturedBy == nil || *got.FeaturedBy != carol.ID {
			t.Fatalf("加精以后：%v %v", got.FeaturedAt, got.FeaturedBy)
		}
		if !got.UpdatedAt.Equal(before) {
			t.Fatalf("加精不算内容更新：%v → %v", before, got.UpdatedAt)
		}
		if c := balance(t, s, alice); c != coins0+forum.CoinFeatured {
			t.Fatalf("楼主的星砂：%d → %d", coins0, c)
		}
		op := floor1(t, s, th)
		n, err := s.DB().Notification.Query().
			Where(notification.UserID(alice.ID), notification.PostID(op.ID), notification.KindEQ(notification.KindFeatured), notification.ActorID(carol.ID), notification.ReadAtIsNil()).
			Count(ctx)
		if err != nil || n != 1 {
			t.Fatalf("加精通知：%d %v", n, err)
		}
		if bs, _ := s.UserBadges(ctx, alice.ID); !hasBadgeKey(bs, forum.BadgeFeatured) {
			t.Fatal("楼主应该拿到妙笔")
		}
		if l := logs(t, s)[0]; l.Action != modlog.ActionThreadFeature || l.ActorID != carol.ID || l.ThreadID == nil || *l.ThreadID != th.ID {
			t.Fatalf("管理日志：%+v", l)
		}

		// 重复加精什么都不做。
		nLogs := len(logs(t, s))
		if _, err := s.SetFeatured(ctx, admin, th.ID, true); err != nil {
			t.Fatal(err)
		}
		if len(logs(t, s)) != nLogs || balance(t, s, alice) != coins0+forum.CoinFeatured {
			t.Fatal("重复加精不该再记日志、再发星砂")
		}

		// 精华列表：版块和全站都有它，热门里照样在。
		if ids := featuredIDs(t, s, b.ID); !slices.Equal(ids, []int{th.ID}) {
			t.Fatalf("版块的精华：%v", ids)
		}
		if ids := featuredIDs(t, s, b2.ID); len(ids) != 0 {
			t.Fatalf("别的版块没有精华：%v", ids)
		}

		// 取消：日志有，星砂和勋章不收回；再加精也不再发星砂。
		if got, err = s.SetFeatured(ctx, admin, th.ID, false); err != nil || got.FeaturedAt != nil || got.FeaturedBy != nil {
			t.Fatalf("取消精华：%v %v", got, err)
		}
		if l := logs(t, s)[0]; l.Action != modlog.ActionThreadUnfeature || l.ActorID != admin.ID {
			t.Fatalf("取消的日志：%+v", l)
		}
		if ids := featuredIDs(t, s, 0); len(ids) != 0 {
			t.Fatalf("取消以后精华列表：%v", ids)
		}
		if _, err := s.SetFeatured(ctx, admin, th.ID, true); err != nil {
			t.Fatal(err)
		}
		if c := balance(t, s, alice); c != coins0+forum.CoinFeatured {
			t.Fatalf("来回加精刷出了星砂：%d", c)
		}
		if n, _ := s.DB().CoinLog.Query().Where(coinlog.UserID(alice.ID), coinlog.ReasonEQ(coinlog.ReasonFeatured)).Count(ctx); n != 1 {
			t.Fatalf("加精的星砂流水：%d 条", n)
		}

		// 自己加精自己：不发星砂、勋章，也不通知。
		mine, _ := s.CreateThread(ctx, carol, b.ID, "版主自己的帖子", "一楼")
		cc := balance(t, s, carol)
		clock = clock.Add(time.Hour)
		if _, err := s.SetFeatured(ctx, carol, mine.ID, true); err != nil {
			t.Fatal(err)
		}
		if balance(t, s, carol) != cc {
			t.Fatal("自己加精自己不发星砂")
		}
		if bs, _ := s.UserBadges(ctx, carol.ID); hasBadgeKey(bs, forum.BadgeFeatured) {
			t.Fatal("自己加精自己不发勋章")
		}
		if n, _ := s.DB().Notification.Query().Where(notification.UserID(carol.ID), notification.KindEQ(notification.KindFeatured)).Count(ctx); n != 0 {
			t.Fatal("自己加精自己不通知")
		}

		// 排序按加精的时间，新的在前；置顶不往前排。th 是第二次加精（clock 更早），mine 更晚。
		if _, err := s.SetPinned(ctx, admin, th.ID, true); err != nil {
			t.Fatal(err)
		}
		if ids := featuredIDs(t, s, 0); !slices.Equal(ids, []int{mine.ID, th.ID}) {
			t.Fatalf("精华的顺序：%v", ids)
		}

		// 删掉的主题不能加精，加过精的删掉以后还能取消，也不在精华列表里。
		gone, _ := s.CreateThread(ctx, bob, b.ID, "要删的", "一楼")
		if _, err := s.DeleteThread(ctx, admin, gone.ID, ""); err != nil {
			t.Fatal(err)
		}
		_, err = s.SetFeatured(ctx, admin, gone.ID, true)
		wantErr(t, err, forum.ErrNotFound)
		if _, err := s.DeleteThread(ctx, admin, mine.ID, ""); err != nil {
			t.Fatal(err)
		}
		if ids := featuredIDs(t, s, 0); !slices.Equal(ids, []int{th.ID}) {
			t.Fatalf("删掉的不在精华里：%v", ids)
		}
		if got, err := s.SetFeatured(ctx, admin, mine.ID, false); err != nil || got.FeaturedAt != nil {
			t.Fatalf("删掉的主题取消精华：%v", err)
		}

		// 匿名主题：星砂照发，勋章不发。
		hole, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Color: "plum", Anonymous: true})
		if err != nil {
			t.Fatal(err)
		}
		secret, _ := s.CreateThread(ctx, bob, hole.ID, "悄悄话", "一楼")
		bc := balance(t, s, bob)
		if _, err := s.SetFeatured(ctx, admin, secret.ID, true); err != nil {
			t.Fatal(err)
		}
		if balance(t, s, bob) != bc+forum.CoinFeatured {
			t.Fatal("匿名主题加精照样给星砂")
		}
		if bs, _ := s.UserBadges(ctx, bob.ID); hasBadgeKey(bs, forum.BadgeFeatured) {
			t.Fatal("匿名主题加精不发勋章")
		}
	})
}

// TestFeaturedTipKeepsNotice 测打赏不会盖掉楼主还没看的加精通知（和抽楼、沉星一样）。
func TestFeaturedTipKeepsNotice(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		th, _ := s.CreateThread(ctx, alice, b.ID, "好帖子", "一楼")
		if _, err := s.SetFeatured(ctx, admin, th.ID, true); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AdjustCoins(ctx, admin, bob.ID, 100, "测试"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Tip(ctx, reload(t, s, bob), floor1(t, s, th).ID, 5); err != nil {
			t.Fatal(err)
		}
		n, err := s.DB().Notification.Query().
			Where(notification.UserID(alice.ID), notification.KindEQ(notification.KindFeatured)).
			Count(ctx)
		if err != nil || n != 1 {
			t.Fatalf("加精通知被打赏盖掉了：%d %v", n, err)
		}
	})
}

// TestBackfillFeaturedBadge 测老数据补发"妙笔"：别人加精的、导进来的（不知道谁加的）补，自己加精自己的不补。
func TestBackfillFeaturedBadge(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob, carol := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")
		at := s.Now()
		for _, c := range []struct {
			u  *ent.User
			by *int
		}{{alice, nil}, {bob, &bob.ID}, {carol, &admin.ID}} {
			th, err := s.CreateThread(ctx, c.u, b.ID, c.u.Username+" 的帖子", "一楼")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.DB().Thread.UpdateOneID(th.ID).SetFeaturedAt(at).SetNillableFeaturedBy(c.by).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.DB().UserBadge.Delete().Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := s.BackfillBadges(ctx); err != nil {
			t.Fatal(err)
		}
		for u, want := range map[*ent.User]bool{alice: true, bob: false, carol: true} {
			bs, _ := s.UserBadges(ctx, u.ID)
			if hasBadgeKey(bs, forum.BadgeFeatured) != want {
				t.Fatalf("%s 的妙笔：应为 %v", u.Username, want)
			}
		}
	})
}
