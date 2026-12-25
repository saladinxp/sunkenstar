package forum_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// held 断言 err 是"压下来等审核了"，返回压下来的那一条。
func held(t *testing.T, err error) *ent.HeldPost {
	t.Helper()
	var he *forum.HeldError
	if !errors.As(err, &he) || !errors.Is(err, forum.ErrHeld) {
		t.Fatalf("应该压下来等审核，得到 %v", err)
	}
	return he.Item
}

func setReview(t *testing.T, s *forum.Service, admin *ent.User, r forum.ReviewSettings) {
	t.Helper()
	if _, err := s.SetReviewSettings(context.Background(), admin, r); err != nil {
		t.Fatal(err)
	}
}

// TestReviewSettings 测设置：默认关闭、只有管理员能改、填得不对的错误、存进去读出来一样、改回默认不占一行。
func TestReviewSettings(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		alice := register(t, s, "alice")
		r, err := s.ReviewSettings(ctx)
		if err != nil || r != (forum.ReviewSettings{Mode: forum.ReviewOff, Posts: forum.ReviewPostsDefault}) || r.On() {
			t.Fatalf("默认设置 %+v %v", r, err)
		}
		if _, err := s.SetReviewSettings(ctx, alice, forum.ReviewSettings{Mode: forum.ReviewAll}); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通成员改设置 %v", err)
		}
		bad := []struct {
			in    forum.ReviewSettings
			field string
			key   string
		}{
			{forum.ReviewSettings{Mode: "sometimes"}, "mode", "err.review_mode"},
			{forum.ReviewSettings{Mode: forum.ReviewNew, Posts: -1}, "posts", "err.review_posts"},
			{forum.ReviewSettings{Mode: forum.ReviewNew, Posts: forum.MaxReviewPosts + 1}, "posts", "err.review_posts"},
			{forum.ReviewSettings{Mode: forum.ReviewNew, Days: forum.MaxReviewDays + 1}, "days", "err.review_days"},
			{forum.ReviewSettings{Mode: forum.ReviewNew}, "posts", "err.review_new_empty"},
		}
		for _, c := range bad {
			_, err := s.SetReviewSettings(ctx, admin, c.in)
			var fe forum.FormError
			if !errors.As(err, &fe) || fe[c.field] != c.key {
				t.Errorf("%+v: %v", c.in, err)
			}
		}
		// 关闭时篇数天数都是 0 也行（用不上）。
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewOff, Flagged: true})
		want := forum.ReviewSettings{Mode: forum.ReviewNew, Posts: 5, Days: 3, Flagged: true}
		setReview(t, s, admin, want)
		if r, _ := s.ReviewSettings(ctx); r != want || !r.On() {
			t.Fatalf("存进去 %+v 读出来 %+v", want, r)
		}
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewOff, Posts: forum.ReviewPostsDefault})
		if n, _ := s.DB().Setting.Query().Where(setting.KeyNotIn("links.cards", "pics")).Count(ctx); n != 0 { // 链接卡片、星图这两行是新装的站自带的
			t.Fatalf("改回默认以后还有 %d 行设置", n)
		}
	})
}

// TestReviewHold 测什么时候压下来：关闭时不压；只审新人时看篇数、天数；管理员、全站版主、本版的版块版主不压；
// 字数、禁止词、主题不在、锁了这些错误照常报，不压；一个人最多压几条；压下来以后什么都没发出去。
func TestReviewHold(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		admin, b := setup(t, s)
		boards, _ := s.Boards(ctx)
		b2 := boards[1]
		alice, bob, carol, gm := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol"), register(t, s, "gm")
		if _, err := s.SetRole(ctx, admin, gm.ID, user.RoleModerator); err != nil {
			t.Fatal(err)
		}
		gm = reload(t, s, gm)
		if _, err := s.SetBoardMod(ctx, admin, b.ID, carol, true); err != nil {
			t.Fatal(err)
		}
		carol = reload(t, s, carol)
		th, err := s.CreateThread(ctx, alice, b.ID, "老帖子", "一楼")
		if err != nil {
			t.Fatal(err)
		}

		// 关闭时谁都直接发。
		if _, err := s.Reply(ctx, bob, th.ID, "关闭时直接发", 0); err != nil {
			t.Fatal(err)
		}

		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewNew, Posts: 3})
		// alice 发过 1 篇、bob 发过 1 篇，都还不够 3 篇。
		boardBefore, _ := s.DB().Board.Get(ctx, b.ID)
		threadsBefore, _ := s.DB().Thread.Query().Count(ctx)
		_, err = s.CreatePollThread(ctx, bob, b.ID, "  新人  的帖子 ", "正文", &forum.PollInput{Options: []string{"甲", "乙"}, MaxChoices: 1})
		h := held(t, err)
		if h.Kind != heldpost.KindThread || h.AuthorID != bob.ID || h.BoardID != b.ID || h.ThreadID != nil ||
			h.Title != "新人 的帖子" || h.Body != "正文" || h.Status != heldpost.StatusPending {
			t.Fatalf("压下来的主题 %+v", h)
		}
		if p := forum.HeldPoll(h); p == nil || !slices.Equal(p.Options, []string{"甲", "乙"}) {
			t.Fatalf("投票没存下来 %+v", p)
		}
		boardAfter, _ := s.DB().Board.Get(ctx, b.ID)
		threadsAfter, _ := s.DB().Thread.Query().Count(ctx)
		if boardAfter.ThreadCount != boardBefore.ThreadCount || threadsAfter != threadsBefore {
			t.Fatal("压下来的主题不该发出去")
		}
		_, err = s.Reply(ctx, bob, th.ID, "新人的回帖", 1)
		h = held(t, err)
		if h.Kind != heldpost.KindReply || h.ThreadID == nil || *h.ThreadID != th.ID || h.BoardID != b.ID || forum.HeldReplyTo(h) != 1 {
			t.Fatalf("压下来的回帖 %+v", h)
		}
		if got, _ := s.DB().Thread.Get(ctx, th.ID); got.ReplyCount != 1 {
			t.Fatalf("压下来的回帖不该算楼层，reply_count=%d", got.ReplyCount)
		}

		// 错误照常报，不压下来。
		var fe forum.FormError
		if _, err := s.Reply(ctx, bob, th.ID, "", 0); !errors.As(err, &fe) {
			t.Fatalf("空回帖 %v", err)
		}
		if _, err := s.Reply(ctx, bob, 99999, "没有这个主题", 0); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("回不存在的主题 %v", err)
		}
		if _, err := s.CreateThread(ctx, bob, 99999, "没有这个版块", "正文"); !errors.As(err, &fe) || fe["board"] == "" {
			t.Fatalf("发到不存在的版块 %v", err)
		}
		locked, _ := s.CreateThread(ctx, admin, b.ID, "锁了的", "一楼")
		if _, err := s.SetLocked(ctx, admin, locked.ID, true); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, bob, locked.ID, "锁了也想回", 0); !errors.Is(err, forum.ErrLocked) {
			t.Fatalf("回锁了的主题 %v", err)
		}
		if _, err := s.SetWordRules(ctx, admin, forum.WordRules{Block: []string{"代开发票"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, bob, th.ID, "代开发票", 0); !errors.As(err, &fe) || fe["body"] == "" {
			t.Fatalf("禁止词 %v", err)
		}

		// 管理员、全站版主不压；版块版主在自己的版块不压，在别的版块照样压。
		if _, err := s.Reply(ctx, admin, th.ID, "管理员", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, gm, th.ID, "全站版主", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, carol, th.ID, "版块版主在自己的版块", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateThread(ctx, carol, b.ID, "版块版主发主题", "一楼"); err != nil {
			t.Fatal(err)
		}
		_, err = s.CreateThread(ctx, carol, b2.ID, "版块版主在别的版块", "一楼")
		held(t, err)

		// 一个人最多压 MaxHeldPerUser 条。
		for i := 2; i < forum.MaxHeldPerUser; i++ {
			_, err := s.Reply(ctx, bob, th.ID, "再来一条", 0)
			held(t, err)
		}
		if _, err := s.Reply(ctx, bob, th.ID, "太多了", 0); !errors.As(err, &fe) || fe["body"] != "err.held_many" {
			t.Fatalf("超过上限 %v", err)
		}

		// 只看天数：注册不满 7 天的压，满了就不压。
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewNew, Days: 7})
		dave := register(t, s, "dave")
		_, err = s.CreateThread(ctx, dave, b.ID, "第一天", "正文")
		held(t, err)
		clock = clock.Add(7 * 24 * time.Hour)
		if _, err := s.CreateThread(ctx, dave, b.ID, "第八天", "正文"); err != nil {
			t.Fatalf("满 7 天以后 %v", err)
		}

		// 都审：发过多少都压。
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewAll})
		_, err = s.Reply(ctx, alice, th.ID, "老人也要审", 0)
		held(t, err)
	})
}

// TestReviewQueue 测谁看得到哪些：全站版主看全部；版块版主只看自己版块的（回帖跟着主题现在的版块走）；普通成员没有队列。
func TestReviewQueue(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		boards, _ := s.Boards(ctx)
		b2 := boards[1]
		alice, bob, carol := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")
		if _, err := s.SetBoardMod(ctx, admin, b.ID, carol, true); err != nil {
			t.Fatal(err)
		}
		carol = reload(t, s, carol)
		th, _ := s.CreateThread(ctx, admin, b.ID, "版块一的主题", "一楼")
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewAll})
		_, err := s.CreateThread(ctx, bob, b.ID, "发到版块一", "正文")
		h1 := held(t, err)
		_, err = s.CreateThread(ctx, bob, b2.ID, "发到版块二", "正文")
		h2 := held(t, err)
		_, err = s.Reply(ctx, alice, th.ID, "回版块一的主题", 0)
		h3 := held(t, err)

		count := func(u *ent.User) int {
			t.Helper()
			n, err := s.HeldCount(ctx, u)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		ids := func(u *ent.User) []int {
			t.Helper()
			hs, _, err := s.HeldQueue(ctx, u, 1)
			if err != nil {
				t.Fatal(err)
			}
			var out []int
			for _, h := range hs {
				out = append(out, h.ID)
			}
			return out
		}
		if count(admin) != 3 || !slices.Equal(ids(admin), []int{h1.ID, h2.ID, h3.ID}) {
			t.Fatalf("管理员看到 %v", ids(admin))
		}
		if count(carol) != 2 || !slices.Equal(ids(carol), []int{h1.ID, h3.ID}) {
			t.Fatalf("版块版主看到 %v", ids(carol))
		}
		if count(bob) != 0 {
			t.Fatal("普通成员不该有队列")
		}
		if _, _, err := s.HeldQueue(ctx, bob, 1); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通成员看队列 %v", err)
		}
		if _, err := s.HeldItem(ctx, carol, h2.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("版块版主看别的版块的 %v", err)
		}
		if _, err := s.Approve(ctx, carol, h2.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("版块版主通过别的版块的 %v", err)
		}
		if _, err := s.Reject(ctx, carol, h2.ID, ""); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("版块版主驳回别的版块的 %v", err)
		}
		// 主题移到版块二以后，那条回帖也跟着走。
		if _, err := s.MoveThread(ctx, admin, th.ID, b2.ID); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ids(carol), []int{h1.ID}) {
			t.Fatalf("移走主题以后版块版主看到 %v", ids(carol))
		}

		// 作者自己的：数字、主题里的。
		pending, unseen, err := s.HeldCounts(ctx, bob)
		if err != nil || pending != 2 || unseen != 0 {
			t.Fatalf("bob 的数字 %d %d %v", pending, unseen, err)
		}
		in, _ := s.HeldIn(ctx, alice, th.ID)
		if len(in) != 1 || in[0].ID != h3.ID {
			t.Fatalf("alice 在主题里的 %v", in)
		}
		if in, _ := s.HeldIn(ctx, bob, th.ID); len(in) != 0 {
			t.Fatal("别人的不该给 bob 看")
		}
	})
}

// TestReviewApprove 测通过：照常发出去（楼层、回复哪一楼、投票、通知楼主）、这一行删掉、作者收到通知、写管理日志、
// 命中标记词的不再自动举报；作者被禁言了、主题锁了的发不出去，这一条还在；处理过的不能再处理；发够了篇数就不再审。
func TestReviewApprove(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob, carol := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")
		if _, err := s.SetBoardMod(ctx, admin, b.ID, carol, true); err != nil {
			t.Fatal(err)
		}
		carol = reload(t, s, carol)
		th, _ := s.CreateThread(ctx, alice, b.ID, "alice 的主题", "一楼")
		if _, err := s.Reply(ctx, alice, th.ID, "二楼", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetWordRules(ctx, admin, forum.WordRules{Flag: []string{"加微信"}}); err != nil {
			t.Fatal(err)
		}
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewNew, Posts: 2})

		_, err := s.CreatePollThread(ctx, bob, b.ID, "bob 的投票", "加微信聊", &forum.PollInput{Options: []string{"甲", "乙"}, MaxChoices: 1})
		ht := held(t, err)
		if !slices.Equal(forum.HeldFlagged(ht), []string{"加微信"}) {
			t.Fatalf("标记词 %v", forum.HeldFlagged(ht))
		}
		_, err = s.Reply(ctx, bob, th.ID, "回复二楼", 2)
		hr := held(t, err)
		if n, _ := s.DB().Report.Query().Count(ctx); n != 0 {
			t.Fatal("压下来的帖子不该自动举报")
		}

		// 版块版主通过主题。
		res, err := s.Approve(ctx, carol, ht.ID)
		if err != nil {
			t.Fatal(err)
		}
		nt, err := s.DB().Thread.Query().Where(thread.ID(res.ThreadID)).WithPoll().Only(ctx)
		if err != nil || res.Floor != 1 || nt.Title != "bob 的投票" || nt.AuthorID != bob.ID || !nt.IsPoll || nt.Edges.Poll == nil {
			t.Fatalf("通过的主题 %+v %+v %v", res, nt, err)
		}
		op, _ := s.PostAt(ctx, nt.ID, 1)
		if op.Body != "加微信聊" {
			t.Fatalf("1 楼 %q", op.Body)
		}
		if n, _ := s.DB().Report.Query().Where(report.PostID(op.ID)).Count(ctx); n != 0 {
			t.Fatal("版主看过的帖子不该再自动举报")
		}
		if n, _ := s.DB().HeldPost.Query().Where(heldpost.ID(ht.ID)).Count(ctx); n != 0 {
			t.Fatal("通过以后这一行该删掉")
		}
		n, err := s.DB().Notification.Query().
			Where(notification.UserID(bob.ID), notification.PostID(op.ID), notification.KindEQ(notification.KindApproved), notification.ActorID(carol.ID)).
			Count(ctx)
		if err != nil || n != 1 {
			t.Fatalf("bob 该收到一条通过的通知 %d %v", n, err)
		}
		logs, _, _ := s.ModLogs(ctx, 1, 10)
		if logs[0].Action != modlog.ActionReviewApprove || logs[0].ActorID != carol.ID || *logs[0].ThreadID != nt.ID ||
			*logs[0].Floor != 1 || *logs[0].TargetUserID != bob.ID || logs[0].Subject != "bob 的投票" {
			t.Fatalf("管理日志 %+v", logs[0])
		}
		// 第二次点：已经没有这一条了。
		if _, err := s.Approve(ctx, carol, ht.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("再通过一次 %v", err)
		}

		// 主题锁了，回帖发不出去，这一条还在；解锁以后再通过。
		if _, err := s.SetLocked(ctx, admin, th.ID, true); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Approve(ctx, admin, hr.ID); !errors.Is(err, forum.ErrLocked) {
			t.Fatalf("锁了的主题 %v", err)
		}
		// 作者被禁言了也发不出去。
		if _, err := s.SetLocked(ctx, admin, th.ID, false); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Restrict(ctx, admin, bob.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Approve(ctx, admin, hr.ID); !errors.Is(err, forum.ErrMuted) {
			t.Fatalf("禁言了 %v", err)
		}
		if _, err := s.Unrestrict(ctx, admin, bob.ID); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.DB().HeldPost.Query().Where(heldpost.ID(hr.ID), heldpost.StatusEQ(heldpost.StatusPending)).Count(ctx); n != 1 {
			t.Fatal("发不出去的那条该还在")
		}
		res, err = s.Approve(ctx, admin, hr.ID)
		if err != nil {
			t.Fatal(err)
		}
		if res.ThreadID != th.ID || res.Floor != 3 {
			t.Fatalf("通过的回帖在 %+v", res)
		}
		p3, _ := s.PostAt(ctx, th.ID, 3)
		if p3.AuthorID != bob.ID || p3.Body != "回复二楼" || p3.ReplyToFloor == nil || *p3.ReplyToFloor != 2 {
			t.Fatalf("三楼 %+v", p3)
		}
		// 楼主 alice 照常收到回复通知。
		if n, _ := s.DB().Notification.Query().Where(notification.UserID(alice.ID), notification.PostID(p3.ID)).Count(ctx); n != 1 {
			t.Fatal("楼主该收到回复通知")
		}
		// bob 已经发过 2 篇，不再审。
		if _, err := s.Reply(ctx, bob, th.ID, "不用审了", 0); err != nil {
			t.Fatalf("发够了以后 %v", err)
		}
	})
}

// TestReviewReject 测驳回、作者看到驳回、撤回，以及清理、注销、清理发言时一起删掉。
func TestReviewReject(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		admin, b := setup(t, s)
		bob, eve := register(t, s, "bob"), register(t, s, "eve")
		th, _ := s.CreateThread(ctx, admin, b.ID, "管理员的主题", "一楼")
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewAll})
		_, err := s.CreateThread(ctx, bob, b.ID, "广告", "便宜卖")
		h1 := held(t, err)
		_, err = s.Reply(ctx, bob, th.ID, "回帖等审核", 0)
		h2 := held(t, err)

		long := make([]rune, 201)
		for i := range long {
			long[i] = '长'
		}
		var fe forum.FormError
		if _, err := s.Reject(ctx, admin, h1.ID, string(long)); !errors.As(err, &fe) || fe["reason"] != "err.reason_long" {
			t.Fatalf("理由太长 %v", err)
		}
		if _, err := s.Reject(ctx, bob, h1.ID, ""); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("普通成员驳回 %v", err)
		}
		h, err := s.Reject(ctx, admin, h1.ID, "  像  广告 ")
		if err != nil || h.Status != heldpost.StatusRejected || h.Reason != "像 广告" || h.HandledBy == nil || *h.HandledBy != admin.ID {
			t.Fatalf("驳回 %+v %v", h, err)
		}
		if _, err := s.Reject(ctx, admin, h1.ID, ""); !errors.Is(err, forum.ErrReviewDone) {
			t.Fatalf("再驳回一次 %v", err)
		}
		if _, err := s.Approve(ctx, admin, h1.ID); !errors.Is(err, forum.ErrReviewDone) {
			t.Fatalf("通过驳回了的 %v", err)
		}
		logs, _, _ := s.ModLogs(ctx, 1, 10)
		if logs[0].Action != modlog.ActionReviewReject || logs[0].Subject != "广告" || logs[0].Detail != "像 广告 · 便宜卖" ||
			logs[0].ThreadID != nil || *logs[0].TargetUserID != bob.ID {
			t.Fatalf("驳回主题的日志 %+v", logs[0])
		}
		if _, err := s.Reject(ctx, admin, h2.ID, ""); err != nil {
			t.Fatal(err)
		}
		logs, _, _ = s.ModLogs(ctx, 1, 10)
		if logs[0].Subject != "管理员的主题" || *logs[0].ThreadID != th.ID || logs[0].Detail != "回帖等审核" {
			t.Fatalf("驳回回帖的日志 %+v", logs[0])
		}
		if n, _ := s.HeldCount(ctx, admin); n != 0 {
			t.Fatal("驳回了的不在队列里")
		}

		// bob 看到两条驳回，看过以后不再提醒。
		pending, unseen, _ := s.HeldCounts(ctx, bob)
		if pending != 0 || unseen != 2 {
			t.Fatalf("bob 的数字 %d %d", pending, unseen)
		}
		if err := s.MarkHeldSeen(ctx, bob); err != nil {
			t.Fatal(err)
		}
		if _, unseen, _ := s.HeldCounts(ctx, bob); unseen != 0 {
			t.Fatal("看过以后还提醒")
		}
		mine, _ := s.HeldBy(ctx, bob)
		if len(mine) != 2 || mine[0].ID != h2.ID || mine[0].Edges.Thread == nil {
			t.Fatalf("bob 的列表 %v", mine)
		}

		// 撤回：别人的不行，自己的可以。
		if err := s.Withdraw(ctx, eve, h2.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("撤回别人的 %v", err)
		}
		if err := s.Withdraw(ctx, bob, h2.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.Withdraw(ctx, bob, h2.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("撤回第二次 %v", err)
		}

		// 清理：驳回满 30 天的删掉，还在等的不动。
		_, err = s.Reply(ctx, bob, th.ID, "还在等", 0)
		h3 := held(t, err)
		clock = clock.Add(forum.HeldKeep - time.Hour)
		if n, err := s.CleanupHeld(ctx); err != nil || n != 0 {
			t.Fatalf("没到时间就清理了 %d %v", n, err)
		}
		clock = clock.Add(2 * time.Hour)
		if n, err := s.CleanupHeld(ctx); err != nil || n != 1 {
			t.Fatalf("清理 %d %v", n, err)
		}
		if ids, _ := s.DB().HeldPost.Query().IDs(ctx); !slices.Equal(ids, []int{h3.ID}) {
			t.Fatalf("清理以后剩下 %v", ids)
		}

		// 清理发言时还在等的一起删掉，算在数里。
		_, purged, err := s.Restrict(ctx, admin, bob.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d", Purge: true})
		if err != nil || purged != 1 {
			t.Fatalf("清理发言 %d %v", purged, err)
		}
		if n, _ := s.DB().HeldPost.Query().Count(ctx); n != 0 {
			t.Fatal("清理发言以后还有待审核")
		}

		// 注销时一起删掉。
		_, err = s.CreateThread(ctx, eve, b.ID, "eve 的帖子", "正文")
		held(t, err)
		if err := s.DeleteAccount(ctx, eve, "eve", "password123"); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.DB().HeldPost.Query().Count(ctx); n != 0 {
			t.Fatal("注销以后还有待审核")
		}
	})
}

// TestReviewFlagged 测"命中标记词的先审"：只打开这一项时，命中的压下来（不自动举报），没命中的照常发；
// 不打开时命中的照常发出去、自动举报。
func TestReviewFlagged(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		bob := register(t, s, "bob")
		th, _ := s.CreateThread(ctx, admin, b.ID, "主题", "一楼")
		if _, err := s.SetWordRules(ctx, admin, forum.WordRules{Flag: []string{"加微信"}}); err != nil {
			t.Fatal(err)
		}
		p, err := s.Reply(ctx, bob, th.ID, "加微信", 0)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := s.DB().Report.Query().Where(report.PostID(p.ID), report.ReporterIDIsNil()).Count(ctx); n != 1 {
			t.Fatal("没打开时该自动举报")
		}
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewOff, Flagged: true})
		_, err = s.Reply(ctx, bob, th.ID, "还是加微信", 0)
		h := held(t, err)
		if h.Flagged != "加微信" {
			t.Fatalf("标记词 %q", h.Flagged)
		}
		if _, err := s.Reply(ctx, bob, th.ID, "正常说话", 0); err != nil {
			t.Fatalf("没命中的 %v", err)
		}
		if n, _ := s.DB().Report.Query().Count(ctx); n != 1 {
			t.Fatal("压下来的不该再自动举报")
		}
		if n, _ := s.DB().Post.Query().Where(post.AuthorID(bob.ID)).Count(ctx); n != 2 {
			t.Fatalf("bob 发出去的楼层 %d", n)
		}
	})
}

// TestReviewComment 测楼中楼的先审后发：和主题、回帖一起排队，通过以后照常发出去、通知作者和楼层的作者，
// 发不出去时这一条还在；通过的楼中楼也算进"发过几篇"；等审核的算进每天的上限；不当成回帖给看回复可见。
func TestReviewComment(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob, carol := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")
		boards, err := s.Boards(ctx)
		if err != nil || len(boards) < 2 {
			t.Fatalf("要两个版块：%v %v", boards, err)
		}
		if _, err := s.SetBoardMod(ctx, admin, b.ID, carol, true); err != nil {
			t.Fatal(err)
		}
		carol = reload(t, s, carol)
		th, _ := s.CreateThread(ctx, alice, b.ID, "alice 的主题", "一楼")
		p2, err := s.Reply(ctx, alice, th.ID, "二楼", 0)
		if err != nil {
			t.Fatal(err)
		}
		first, err := s.AddComment(ctx, alice, p2.ID, "第一条评论", 0)
		if err != nil {
			t.Fatal(err)
		}
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewNew, Posts: 2})

		// 过不去的不压下来：空的、楼层不在、锁了的主题。
		_, err = s.AddComment(ctx, bob, p2.ID, "  ", 0)
		if fe := (forum.FormError{}); !errors.As(err, &fe) || fe["body"] != "err.body_empty" {
			t.Fatalf("空的评论 %v", err)
		}
		if _, err := s.AddComment(ctx, bob, p2.ID+1000, "没有这层楼", 0); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("没有的楼层 %v", err)
		}
		if _, err := s.SetLocked(ctx, admin, th.ID, true); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddComment(ctx, bob, p2.ID, "锁了", 0); !errors.Is(err, forum.ErrLocked) {
			t.Fatalf("锁了的主题 %v", err)
		}
		if _, err := s.SetLocked(ctx, admin, th.ID, false); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.DB().HeldPost.Query().Count(ctx); n != 0 {
			t.Fatalf("过不去的不该压下来，有 %d 条", n)
		}

		// 版主不审；新人压下来，别人看不到。
		if _, err := s.AddComment(ctx, carol, p2.ID, "版主说一句", 0); err != nil {
			t.Fatalf("版块版主 %v", err)
		}
		_, err = s.AddComment(ctx, bob, p2.ID, "回复 **alice** 一句", first.ID)
		h := held(t, err)
		if h.Kind != heldpost.KindComment || h.ThreadID == nil || *h.ThreadID != th.ID || h.BoardID != b.ID ||
			forum.HeldPostID(h) != p2.ID || forum.HeldFloor(h) != 2 || forum.HeldReplyTo(h) != 0 {
			t.Fatalf("压下来的 %+v", h)
		}
		if html, err := s.HeldHTML(ctx, h); err != nil || html != "回复 <strong>alice</strong> 一句" {
			t.Fatalf("预览 %q %v", html, err)
		}
		if _, total, _, _ := s.Comments(ctx, p2.ID, 1); total != 2 {
			t.Fatalf("等审核的不该出现在楼里，有 %d 条", total)
		}
		if n, _ := s.DB().Notification.Query().Where(notification.UserID(alice.ID), notification.ActorID(bob.ID)).Count(ctx); n != 0 {
			t.Fatal("还没发出去就通知了 alice")
		}
		if hs, err := s.HeldIn(ctx, bob, th.ID); err != nil || len(hs) != 1 || hs[0].ID != h.ID {
			t.Fatalf("自己看得到的 %v %v", hs, err)
		}

		// 队列：管得了这个版块的版主看得到；主题移走以后就不归他了。
		if n, err := s.HeldCount(ctx, carol); err != nil || n != 1 {
			t.Fatalf("carol 的队列 %d %v", n, err)
		}
		if _, err := s.MoveThread(ctx, admin, th.ID, boards[1].ID); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.HeldCount(ctx, carol); n != 0 {
			t.Fatal("主题移走了，carol 不该还看得到")
		}
		if _, err := s.Approve(ctx, carol, h.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("管不了的通过 %v", err)
		}
		if _, err := s.MoveThread(ctx, admin, th.ID, b.ID); err != nil {
			t.Fatal(err)
		}

		// 发不出去：主题锁了，这一条还在。
		if _, err := s.SetLocked(ctx, admin, th.ID, true); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Approve(ctx, carol, h.ID); !errors.Is(err, forum.ErrLocked) {
			t.Fatalf("锁了 %v", err)
		}
		if _, err := s.SetLocked(ctx, admin, th.ID, false); err != nil {
			t.Fatal(err)
		}

		res, err := s.Approve(ctx, carol, h.ID)
		if err != nil {
			t.Fatal(err)
		}
		c, err := s.Comment(ctx, res.CommentID)
		if err != nil || res.ThreadID != th.ID || res.Floor != 2 || c.PostID != p2.ID || c.AuthorID != bob.ID ||
			c.Body != "回复 **alice** 一句" || c.ReplyToUserID == nil || *c.ReplyToUserID != alice.ID {
			t.Fatalf("通过以后 %+v %+v %v", res, c, err)
		}
		if n, _ := s.DB().HeldPost.Query().Count(ctx); n != 0 {
			t.Fatal("通过以后这一行该删掉")
		}
		note := func(u *ent.User) *ent.Notification {
			t.Helper()
			n, err := s.DB().Notification.Query().Where(notification.UserID(u.ID), notification.PostID(p2.ID)).Only(ctx)
			if err != nil {
				t.Fatalf("%s 的通知 %v", u.Username, err)
			}
			return n
		}
		if n := note(bob); n.Kind != notification.KindApproved || n.ActorID != carol.ID || n.CommentID == nil || *n.CommentID != c.ID {
			t.Fatalf("bob 的通知 %+v", n)
		}
		if n := note(alice); n.Kind != notification.KindCommentReply || n.ActorID != bob.ID || *n.CommentID != c.ID {
			t.Fatalf("alice 的通知 %+v", n)
		}
		logs, _, _ := s.ModLogs(ctx, 1, 1)
		if logs[0].Action != modlog.ActionReviewApprove || logs[0].ActorID != carol.ID || *logs[0].ThreadID != th.ID ||
			*logs[0].Floor != 2 || *logs[0].TargetUserID != bob.ID {
			t.Fatalf("管理日志 %+v", logs[0])
		}
		if _, err := s.Approve(ctx, carol, h.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("再通过一次 %v", err)
		}

		// 第二条通过以后，bob 的通知更新成最新的一条、重新算未读；两条都是楼中楼，也够 2 篇了，不再审。
		if _, err := s.DB().Notification.UpdateOneID(note(bob).ID).SetReadAt(s.Now()).Save(ctx); err != nil {
			t.Fatal(err)
		}
		_, err = s.AddComment(ctx, bob, p2.ID, "再来一句", 0)
		res, err = s.Approve(ctx, carol, held(t, err).ID)
		if err != nil {
			t.Fatal(err)
		}
		if n := note(bob); *n.CommentID != res.CommentID || n.ReadAt != nil {
			t.Fatalf("第二条以后的通知 %+v", n)
		}
		if n, err := s.AuthorPosts(ctx, []int{bob.ID, alice.ID}); err != nil || n[bob.ID] != 2 || n[alice.ID] != 3 {
			t.Fatalf("发过几篇 %v %v", n, err)
		}
		if _, err := s.AddComment(ctx, bob, p2.ID, "不用审了", 0); err != nil {
			t.Fatalf("发够了以后 %v", err)
		}

		// 楼层删了：通过不了，可以驳回，日志里记着是哪层楼。
		dave := register(t, s, "dave")
		_, err = s.AddComment(ctx, dave, p2.ID, "买东西加我", 0)
		h = held(t, err)
		if _, _, err := s.DeletePost(ctx, admin, p2.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Approve(ctx, admin, h.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("楼层删了 %v", err)
		}
		if _, err := s.Reject(ctx, admin, h.ID, "广告"); err != nil {
			t.Fatal(err)
		}
		logs, _, _ = s.ModLogs(ctx, 1, 1)
		if logs[0].Action != modlog.ActionReviewReject || *logs[0].Floor != 2 || logs[0].Detail != "广告 · 买东西加我" {
			t.Fatalf("驳回的日志 %+v", logs[0])
		}
	})
}

// TestHeldTargets 测审核队列里"回的是谁"：评论、评论里点了回复、写着回复哪一楼的回帖；回复的评论删了按评论楼层算。
func TestHeldTargets(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob, carol, dave := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol"), register(t, s, "dave")
		th, _ := s.CreateThread(ctx, alice, b.ID, "alice 的主题", "一楼")
		p2, err := s.Reply(ctx, carol, th.ID, "二楼", 0)
		if err != nil {
			t.Fatal(err)
		}
		c1, err := s.AddComment(ctx, alice, p2.ID, "第一条评论", 0)
		if err != nil {
			t.Fatal(err)
		}
		c2, err := s.AddComment(ctx, alice, p2.ID, "第二条评论", 0)
		if err != nil {
			t.Fatal(err)
		}
		// 别的楼里的评论：填了别的楼的 ID 时不算回复它（发出来也不算）。
		p1, err := s.DB().Post.Query().Where(post.ThreadID(th.ID), post.Floor(1)).Only(ctx)
		if err != nil {
			t.Fatal(err)
		}
		other, err := s.AddComment(ctx, alice, p1.ID, "一楼的评论", 0)
		if err != nil {
			t.Fatal(err)
		}
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewAll})
		_, err = s.CreateThread(ctx, bob, b.ID, "新主题", "正文")
		hThread := held(t, err)
		_, err = s.Reply(ctx, bob, th.ID, "普通回帖", 0)
		hReply := held(t, err)
		_, err = s.Reply(ctx, bob, th.ID, "回二楼", 2)
		hFloor := held(t, err)
		// 一个人同时等着的有上限，换一个人接着来。
		_, err = s.AddComment(ctx, dave, p2.ID, "评论二楼", 0)
		hPost := held(t, err)
		_, err = s.AddComment(ctx, dave, p2.ID, "回第一条", c1.ID)
		hC1 := held(t, err)
		_, err = s.AddComment(ctx, dave, p2.ID, "回第二条", c2.ID)
		hC2 := held(t, err)
		_, err = s.AddComment(ctx, dave, p2.ID, "串楼", other.ID)
		hOther := held(t, err)
		if _, err := s.DeleteComment(ctx, alice, c2.ID); err != nil {
			t.Fatal(err)
		}
		hs, _, err := s.HeldQueue(ctx, admin, 1)
		if err != nil || len(hs) != 7 {
			t.Fatalf("队列 %d %v", len(hs), err)
		}
		to, err := s.HeldTargets(ctx, hs)
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range []*ent.HeldPost{hThread, hReply} {
			if _, ok := to[h.ID]; ok {
				t.Errorf("%s 不该有回复的人", h.Body)
			}
		}
		for _, c := range []struct {
			h  *ent.HeldPost
			by *ent.User
			to int
		}{{hFloor, carol, 0}, {hPost, carol, 0}, {hC1, alice, c1.ID}, {hC2, carol, 0}, {hOther, carol, 0}} {
			got, ok := to[c.h.ID]
			if !ok || got.Author == nil || got.Author.ID != c.by.ID || got.Post.ID != p2.ID || got.Gone() {
				t.Errorf("%s 回的是 %+v", c.h.Body, got)
				continue
			}
			if (got.To == nil) != (c.to == 0) || got.To != nil && got.To.ID != c.to {
				t.Errorf("%s 回的评论 %+v", c.h.Body, got.To)
			}
		}
		if _, _, err := s.DeletePost(ctx, admin, p2.ID, ""); err != nil {
			t.Fatal(err)
		}
		if to, err = s.HeldTargets(ctx, []*ent.HeldPost{hC1}); err != nil || !to[hC1.ID].Gone() {
			t.Fatalf("楼层删了 %+v %v", to, err)
		}
		if to, err := s.HeldTargets(ctx, []*ent.HeldPost{hThread}); err != nil || len(to) != 0 {
			t.Fatalf("只有新主题 %v %v", to, err)
		}
	})
}

// TestReviewCommentRules 测命中标记词的楼中楼先审、等审核的楼中楼算进每天的回帖数，以及它不算回过帖。
func TestReviewCommentRules(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		if _, err := s.DB().Board.UpdateOneID(b.ID).SetReplyToView(true).Save(ctx); err != nil {
			t.Fatal(err)
		}
		th, err := s.CreateThread(ctx, alice, b.ID, "回复可见", "看不到吧\n\n:::hide\n藏着的\n:::")
		if err != nil {
			t.Fatal(err)
		}
		op, _ := s.PostAt(ctx, th.ID, 1)
		if _, err := s.SetWordRules(ctx, admin, forum.WordRules{Flag: []string{"加微信"}}); err != nil {
			t.Fatal(err)
		}
		// 没开的时候，楼中楼里的标记词不起作用。
		if _, err := s.AddComment(ctx, bob, op.ID, "加微信聊", 0); err != nil {
			t.Fatal(err)
		}
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewOff, Flagged: true})
		if _, err := s.AddComment(ctx, bob, op.ID, "普通的一句", 0); err != nil {
			t.Fatalf("没命中的 %v", err)
		}
		_, err = s.AddComment(ctx, bob, op.ID, "还是加微信吧", 0)
		if h := held(t, err); !slices.Equal(forum.HeldFlagged(h), []string{"加微信"}) {
			t.Fatalf("标记词 %v", forum.HeldFlagged(h))
		}
		if n, _ := s.DB().Report.Query().Count(ctx); n != 0 {
			t.Fatal("楼中楼不该自动举报")
		}
		// 等审核的楼中楼不是回帖：看不到回复可见，也不说"还在等审核"。
		full, err := s.ThreadFor(ctx, th.ID, bob)
		if err != nil {
			t.Fatal(err)
		}
		if sees, waiting, err := s.SeesReplyOnly(ctx, bob, full); err != nil || sees || waiting {
			t.Fatalf("回复可见 %v %v %v", sees, waiting, err)
		}
		// 每天的回帖数：两条发出去的加上等审核的一条，到了 3 条就不让再发。
		if err := s.SetPostRules(ctx, admin, forum.PostRulesInput{Replies: 3}); err != nil {
			t.Fatal(err)
		}
		_, err = s.AddComment(ctx, bob, op.ID, "第四条", 0)
		if fe := (forum.FormError{}); !errors.As(err, &fe) || fe["body"] == "" {
			t.Fatalf("到了上限还能发：%v", err)
		}
	})
}
