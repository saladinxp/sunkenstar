package forum_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/forum"
)

// notes 返回 uid 的通知：楼层 ID → 类型。
func notes(t *testing.T, s *forum.Service, uid int) map[int]notification.Kind {
	t.Helper()
	ns, _, err := s.Notifications(context.Background(), uid, 1)
	if err != nil {
		t.Fatal(err)
	}
	out := map[int]notification.Kind{}
	for _, n := range ns {
		out[n.PostID] = n.Kind
	}
	return out
}

func floor1(t *testing.T, s *forum.Service, th *ent.Thread) *ent.Post {
	t.Helper()
	p, err := s.PostAt(context.Background(), th.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWatch(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		_, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")
		dave := register(t, s, "dave")
		th, err := s.CreateThread(ctx, alice, b.ID, "关注的帖子", "大家来聊")
		if err != nil {
			t.Fatal(err)
		}

		if err := s.SetWatch(ctx, nil, th.ID, true); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("游客不能关注：%v", err)
		}
		if err := s.SetWatch(ctx, bob, th.ID+100, true); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("没有的主题：%v", err)
		}
		for _, u := range []*ent.User{bob, bob, carol, dave} { // 重复关注不出错
			if err := s.SetWatch(ctx, u, th.ID, true); err != nil {
				t.Fatal(err)
			}
		}
		if on, _ := s.Watching(ctx, bob.ID, th.ID); !on {
			t.Fatal("bob 关注了")
		}
		if on, _ := s.Watching(ctx, 0, th.ID); on {
			t.Fatal("游客没有关注")
		}

		// dave 回帖：bob、carol 收到 watch，楼主是 thread_reply，dave 自己不收。
		p2, err := s.Reply(ctx, dave, th.ID, "第一条回复", 0)
		if err != nil {
			t.Fatal(err)
		}
		if k := notes(t, s, bob.ID)[p2.ID]; k != notification.KindWatch {
			t.Fatalf("bob 收到关注的主题的新回复：%q", k)
		}
		if k := notes(t, s, carol.ID)[p2.ID]; k != notification.KindWatch {
			t.Fatalf("carol：%q", k)
		}
		if k := notes(t, s, alice.ID)[p2.ID]; k != notification.KindThreadReply {
			t.Fatalf("楼主还是回复主题：%q", k)
		}
		if len(notes(t, s, dave.ID)) != 0 {
			t.Fatal("自己回帖不通知自己")
		}

		// 再回一条：bob 那条还没看，不再发新的。
		p3, err := s.Reply(ctx, carol, th.ID, "第二条回复", 0)
		if err != nil {
			t.Fatal(err)
		}
		if ns := notes(t, s, bob.ID); len(ns) != 1 || ns[p2.ID] != notification.KindWatch {
			t.Fatalf("一个主题同时只有一条没读的：%v", ns)
		}
		if k := notes(t, s, dave.ID)[p3.ID]; k != notification.KindWatch {
			t.Fatalf("dave 也关注了，他没有没读的：%q", k)
		}

		// bob 看过以后，有新回复再发。被 @ 的时候是 @。
		if _, err := s.MarkPostsRead(ctx, bob.ID, []int{p2.ID}); err != nil {
			t.Fatal(err)
		}
		p4, err := s.Reply(ctx, dave, th.ID, "第三条", 0)
		if err != nil {
			t.Fatal(err)
		}
		if k := notes(t, s, bob.ID)[p4.ID]; k != notification.KindWatch {
			t.Fatalf("看过以后再发：%q", k)
		}
		if _, err := s.MarkPostsRead(ctx, bob.ID, []int{p4.ID}); err != nil {
			t.Fatal(err)
		}
		p5, err := s.Reply(ctx, dave, th.ID, "@bob 你看", 0)
		if err != nil {
			t.Fatal(err)
		}
		if k := notes(t, s, bob.ID)[p5.ID]; k != notification.KindMention {
			t.Fatalf("@ 比关注要紧：%q", k)
		}

		// 那条没读的楼层被删了：不挡着新的。
		if _, err := s.MarkPostsRead(ctx, bob.ID, []int{p5.ID}); err != nil {
			t.Fatal(err)
		}
		p6, err := s.Reply(ctx, carol, th.ID, "会被删的", 0)
		if err != nil {
			t.Fatal(err)
		}
		admin, _ := s.UserByName(ctx, "tester")
		if _, _, err := s.DeletePost(ctx, admin, p6.ID, "test"); err != nil {
			t.Fatal(err)
		}
		p7, err := s.Reply(ctx, carol, th.ID, "删了以后", 0)
		if err != nil {
			t.Fatal(err)
		}
		if k := notes(t, s, bob.ID)[p7.ID]; k != notification.KindWatch {
			t.Fatalf("删掉的那条不算没读：%q", k)
		}

		// 个人主页的关注列表和数字。
		ws, more, err := s.UserWatches(ctx, bob.ID, 1)
		if err != nil || more || len(ws) != 1 || ws[0].Edges.Thread == nil || ws[0].Edges.Thread.ID != th.ID {
			t.Fatalf("关注列表 %v %v %v", ws, more, err)
		}
		if n, _ := s.WatchCountOf(ctx, bob.ID); n != 1 {
			t.Fatalf("关注数 %d", n)
		}

		// 取消以后不再收。
		if err := s.SetWatch(ctx, bob, th.ID, false); err != nil {
			t.Fatal(err)
		}
		if _, err := s.MarkAllRead(ctx, bob.ID); err != nil {
			t.Fatal(err)
		}
		p8, err := s.Reply(ctx, carol, th.ID, "取消以后", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := notes(t, s, bob.ID)[p8.ID]; ok {
			t.Fatal("取消关注以后不收")
		}
		if n, _ := s.WatchCountOf(ctx, bob.ID); n != 0 {
			t.Fatalf("关注数 %d", n)
		}
	})
}

func TestFollow(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		_, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")
		hole, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Color: "plum", Anonymous: true})
		if err != nil {
			t.Fatal(err)
		}

		if err := s.SetFollow(ctx, alice, alice, true); !errors.Is(err, forum.ErrFollowSelf) {
			t.Fatalf("不能关注自己：%v", err)
		}
		if err := s.SetFollow(ctx, nil, alice, true); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("游客：%v", err)
		}
		for _, u := range []*ent.User{bob, bob, carol} {
			if err := s.SetFollow(ctx, u, alice, true); err != nil {
				t.Fatal(err)
			}
		}
		if on, _ := s.IsFollowing(ctx, bob.ID, alice.ID); !on {
			t.Fatal("bob 关注了 alice")
		}
		if following, followers, err := s.FollowCounts(ctx, alice.ID); err != nil || following != 0 || followers != 2 {
			t.Fatalf("alice 关注 %d 粉丝 %d %v", following, followers, err)
		}
		if err := s.SetFollow(ctx, alice, bob, true); err != nil {
			t.Fatal(err)
		}

		// alice 发新主题：粉丝收到；被 @ 的粉丝收到 @。
		th, err := s.CreateThread(ctx, alice, b.ID, "新主题", "@carol 来看")
		if err != nil {
			t.Fatal(err)
		}
		p1 := floor1(t, s, th)
		if k := notes(t, s, bob.ID)[p1.ID]; k != notification.KindFollowThread {
			t.Fatalf("粉丝收到新主题：%q", k)
		}
		if k := notes(t, s, carol.ID)[p1.ID]; k != notification.KindMention {
			t.Fatalf("@ 比关注要紧：%q", k)
		}
		// 回帖不算新主题。
		if _, err := s.Reply(ctx, alice, th.ID, "自己顶一下", 0); err != nil {
			t.Fatal(err)
		}
		if n := len(notes(t, s, bob.ID)); n != 1 {
			t.Fatalf("回帖不通知粉丝：%d", n)
		}
		// 匿名主题不通知粉丝。
		anon, err := s.CreateThread(ctx, alice, hole.ID, "匿名的", "谁也不知道")
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := notes(t, s, bob.ID)[floor1(t, s, anon).ID]; ok {
			t.Fatal("匿名主题不通知粉丝")
		}

		// 名单。
		us, more, err := s.FollowList(ctx, alice.ID, true, 1)
		if err != nil || more || len(us) != 2 || us[0].ID != carol.ID || us[1].ID != bob.ID {
			t.Fatalf("粉丝名单（最近的在前）%v %v %v", us, more, err)
		}
		us, _, err = s.FollowList(ctx, bob.ID, false, 1)
		if err != nil || len(us) != 1 || us[0].ID != alice.ID {
			t.Fatalf("关注名单 %v %v", us, err)
		}

		// 首页"关注"：关注的人的主题（不含匿名的）加上关注的主题。
		other, err := s.CreateThread(ctx, carol, b.ID, "carol 的帖子", "随便聊")
		if err != nil {
			t.Fatal(err)
		}
		watched, err := s.CreateThread(ctx, carol, hole.ID, "carol 的匿名帖", "关注它")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetWatch(ctx, bob, watched.ID, true); err != nil {
			t.Fatal(err)
		}
		ids := func(o forum.ListOptions) []int {
			t.Helper()
			ts, _, err := s.ListThreads(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			var out []int
			for _, x := range ts {
				out = append(out, x.ID)
			}
			slices.Sort(out)
			return out
		}
		if got := ids(forum.ListOptions{Sort: forum.SortFollow, Viewer: bob.ID}); !slices.Equal(got, []int{th.ID, watched.ID}) {
			t.Fatalf("关注列表 %v，要 %v", got, []int{th.ID, watched.ID})
		}
		if got := ids(forum.ListOptions{Sort: forum.SortFollow, Viewer: bob.ID, BoardID: b.ID}); !slices.Equal(got, []int{th.ID}) {
			t.Fatalf("版块里的关注列表 %v", got)
		}
		_ = other

		// 取消关注。
		if err := s.SetFollow(ctx, bob, alice, false); err != nil {
			t.Fatal(err)
		}
		if _, followers, _ := s.FollowCounts(ctx, alice.ID); followers != 1 {
			t.Fatalf("取消以后粉丝 %d", followers)
		}
	})
}

func TestBlock(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")
		hole, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Color: "plum", Anonymous: true})
		if err != nil {
			t.Fatal(err)
		}
		th, err := s.CreateThread(ctx, alice, b.ID, "alice 的帖子", "内容")
		if err != nil {
			t.Fatal(err)
		}
		bobThread, err := s.CreateThread(ctx, bob, b.ID, "bob 的帖子", "内容")
		if err != nil {
			t.Fatal(err)
		}
		bobAnon, err := s.CreateThread(ctx, bob, hole.ID, "bob 的匿名帖", "内容")
		if err != nil {
			t.Fatal(err)
		}
		aliceAnon, err := s.CreateThread(ctx, alice, hole.ID, "alice 的匿名帖", "内容")
		if err != nil {
			t.Fatal(err)
		}
		// 屏蔽之前：互相关注，bob 回了 alice 的帖子，也在匿名帖里回了。
		if err := s.SetFollow(ctx, bob, alice, true); err != nil {
			t.Fatal(err)
		}
		if err := s.SetFollow(ctx, alice, bob, true); err != nil {
			t.Fatal(err)
		}
		before, err := s.Reply(ctx, bob, th.ID, "屏蔽之前的回复", 0)
		if err != nil {
			t.Fatal(err)
		}
		beforeAnon, err := s.Reply(ctx, bob, aliceAnon.ID, "匿名帖里的回复", 0)
		if err != nil {
			t.Fatal(err)
		}
		if ns := notes(t, s, alice.ID); len(ns) != 2 {
			t.Fatalf("屏蔽前的通知 %v", ns)
		}

		var events []forum.Event
		s.Events = func(e forum.Event) { events = append(events, e) }

		if err := s.SetBlock(ctx, alice, alice, true); !errors.Is(err, forum.ErrBlockSelf) {
			t.Fatalf("不能屏蔽自己：%v", err)
		}
		if err := s.SetBlock(ctx, alice, admin, true); !errors.Is(err, forum.ErrBlockStaff) {
			t.Fatalf("不能屏蔽管理员：%v", err)
		}
		if err := s.SetBlock(ctx, alice, bob, true); err != nil {
			t.Fatal(err)
		}
		if err := s.SetBlock(ctx, alice, bob, true); err != nil { // 重复屏蔽不出错
			t.Fatal(err)
		}
		if on, _ := s.IsBlocking(ctx, alice.ID, bob.ID); !on {
			t.Fatal("alice 屏蔽了 bob")
		}
		if ids, _ := s.BlockedIDs(ctx, alice.ID); !slices.Equal(ids, []int{bob.ID}) {
			t.Fatalf("屏蔽名单 %v", ids)
		}
		if bl, err := s.BlockList(ctx, alice.ID); err != nil || len(bl) != 1 || bl[0].Edges.Blocked.ID != bob.ID {
			t.Fatalf("屏蔽名单 %v %v", bl, err)
		}
		// 互相取消关注；bob 之前的通知删掉，匿名帖里的留着；铃铛刷新。
		if f, _ := s.IsFollowing(ctx, bob.ID, alice.ID); f {
			t.Fatal("bob 不再关注 alice")
		}
		if f, _ := s.IsFollowing(ctx, alice.ID, bob.ID); f {
			t.Fatal("alice 不再关注 bob")
		}
		ns := notes(t, s, alice.ID)
		if _, ok := ns[before.ID]; ok || ns[beforeAnon.ID] != notification.KindThreadReply {
			t.Fatalf("屏蔽以后的通知 %v", ns)
		}
		if len(events) != 1 || events[0].Kind != forum.EventNotify || !slices.Equal(events[0].Users, []int{alice.ID}) {
			t.Fatalf("屏蔽时铃铛刷新：%+v", events)
		}
		if err := s.SetFollow(ctx, bob, alice, true); !errors.Is(err, forum.ErrBlockedBy) {
			t.Fatalf("被屏蔽的人不能关注：%v", err)
		}
		if err := s.SetFollow(ctx, alice, bob, true); !errors.Is(err, forum.ErrBlocked) {
			t.Fatalf("屏蔽了对方不能关注：%v", err)
		}

		// bob 回帖、@、楼中楼、打赏：alice 都收不到；carol 照常。
		p1 := floor1(t, s, th)
		r1, err := s.Reply(ctx, bob, th.ID, "@alice 回你", 1)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddComment(ctx, bob, p1.ID, "评论 @alice", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AdjustCoins(ctx, admin, bob.ID, 100, "测试"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Tip(ctx, bob, p1.ID, 5); err != nil {
			t.Fatal(err)
		}
		ns = notes(t, s, alice.ID)
		if _, ok := ns[r1.ID]; ok {
			t.Fatalf("屏蔽的人回帖不通知：%v", ns)
		}
		if _, ok := ns[p1.ID]; ok {
			t.Fatalf("屏蔽的人的楼中楼、打赏不通知：%v", ns)
		}
		r2, err := s.Reply(ctx, carol, th.ID, "carol 的回复", 0)
		if err != nil {
			t.Fatal(err)
		}
		if k := notes(t, s, alice.ID)[r2.ID]; k != notification.KindThreadReply {
			t.Fatalf("别人照常：%q", k)
		}
		// 匿名帖里不起作用。
		r3, err := s.Reply(ctx, bob, aliceAnon.ID, "匿名帖里再回", 0)
		if err != nil {
			t.Fatal(err)
		}
		if k := notes(t, s, alice.ID)[r3.ID]; k != notification.KindThreadReply {
			t.Fatalf("匿名帖里照常通知：%q", k)
		}
		// 反过来不受影响：alice 回 bob，bob 收得到。
		r4, err := s.Reply(ctx, alice, bobThread.ID, "alice 回 bob", 0)
		if err != nil {
			t.Fatal(err)
		}
		if k := notes(t, s, bob.ID)[r4.ID]; k != notification.KindThreadReply {
			t.Fatalf("屏蔽只挡一个方向：%q", k)
		}

		// 列表里藏起来，匿名的不藏。
		ts, _, err := s.ListThreads(ctx, forum.ListOptions{Sort: forum.SortNew, Hide: []int{bob.ID}})
		if err != nil {
			t.Fatal(err)
		}
		var got []int
		for _, x := range ts {
			got = append(got, x.ID)
		}
		if slices.Contains(got, bobThread.ID) || !slices.Contains(got, bobAnon.ID) || !slices.Contains(got, th.ID) {
			t.Fatalf("列表 %v（bob 的普通帖 %d 藏起来，匿名帖 %d 留着）", got, bobThread.ID, bobAnon.ID)
		}

		// 私信：两边都不能发。
		if _, _, err := s.SendMessage(ctx, bob, alice, "你好"); !errors.Is(err, forum.ErrBlockedBy) {
			t.Fatalf("被屏蔽的人发私信：%v", err)
		}
		if _, _, err := s.SendMessage(ctx, alice, bob, "你好"); !errors.Is(err, forum.ErrBlocked) {
			t.Fatalf("屏蔽了对方发私信：%v", err)
		}

		// 取消屏蔽：都恢复。
		if err := s.SetBlock(ctx, alice, bob, false); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.SendMessage(ctx, bob, alice, "又能说话了"); err != nil {
			t.Fatal(err)
		}
		if err := s.SetFollow(ctx, bob, alice, true); err != nil {
			t.Fatal(err)
		}
		r5, err := s.Reply(ctx, bob, th.ID, "取消屏蔽以后", 0)
		if err != nil {
			t.Fatal(err)
		}
		if k := notes(t, s, alice.ID)[r5.ID]; k != notification.KindThreadReply {
			t.Fatalf("取消屏蔽以后照常：%q", k)
		}
	})
}
