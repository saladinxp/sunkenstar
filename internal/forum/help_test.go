package forum_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// ask 发一个求助帖，挂 bounty 星砂。
func ask(t *testing.T, s *forum.Service, u *ent.User, boardID, bounty int) *ent.Thread {
	t.Helper()
	th, err := s.CreateThreadIn(context.Background(), reload(t, s, u), forum.ThreadInput{
		BoardID: boardID, Title: "求一部老电影", Body: "黑白的，结尾在火车站", Help: &forum.HelpInput{Bounty: bounty},
	})
	if err != nil {
		t.Fatal(err)
	}
	return getThread(t, s, th.ID)
}

func getThread(t *testing.T, s *forum.Service, id int) *ent.Thread {
	t.Helper()
	th, err := s.Thread(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func say(t *testing.T, s *forum.Service, u *ent.User, th *ent.Thread, body string) *ent.Post {
	t.Helper()
	p, err := s.Reply(context.Background(), reload(t, s, u), th.ID, body, 0)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// bountySums 核对账：每个人的余额是流水的和；从楼主那里扣下的悬赏，要么发了、退了，要么还挂在主题上。
func bountySums(t *testing.T, s *forum.Service) {
	t.Helper()
	ctx := context.Background()
	held := 0
	for _, u := range s.DB().User.Query().AllX(ctx) {
		sum := 0
		for _, l := range s.DB().CoinLog.Query().Where(coinlog.UserID(u.ID)).AllX(ctx) {
			sum += l.Amount
			switch l.Reason {
			case coinlog.ReasonBounty, coinlog.ReasonBountyIn, coinlog.ReasonBountyRefund:
				held -= l.Amount
			}
		}
		if sum != u.Coins {
			t.Fatalf("%s 的余额 %d 和流水的和 %d 不一样", u.Username, u.Coins, sum)
		}
	}
	for _, th := range s.DB().Thread.Query().Where(thread.Help(forum.HelpOpen)).AllX(ctx) {
		held -= th.Bounty
	}
	if held != 0 {
		t.Fatalf("悬赏的账对不上，差 %d", held)
	}
}

// bountyNet 是一个人的星砂里和悬赏有关的那部分（升级送的不算）。
func bountyNet(t *testing.T, s *forum.Service, u *ent.User) int {
	t.Helper()
	n := 0
	for _, l := range s.DB().CoinLog.Query().Where(coinlog.UserID(u.ID)).AllX(context.Background()) {
		switch l.Reason {
		case coinlog.ReasonBounty, coinlog.ReasonBountyIn, coinlog.ReasonBountyRefund:
			n += l.Amount
		}
	}
	return n
}

func TestHelpAccept(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		op, bob, eve := register(t, s, "op"), register(t, s, "bob"), register(t, s, "eve")
		give(t, s, admin, 100, op)

		create := func(n int) error {
			_, err := s.CreateThreadIn(ctx, reload(t, s, op), forum.ThreadInput{BoardID: b.ID, Title: "标题", Body: "正文", Help: &forum.HelpInput{Bounty: n}})
			return err
		}
		formErr(t, create(-1), "bounty", "err.bounty")
		formErr(t, create(forum.BountyMax+1), "bounty", "err.bounty")
		formErr(t, create(101), "bounty", "err.bounty_poor")

		th := ask(t, s, op, b.ID, 60)
		if th.Help != forum.HelpOpen || th.Bounty != 60 || th.BountyUntil == nil || bountyNet(t, s, op) != -60 {
			t.Fatalf("发出来：%d %d %v，余额 %d", th.Help, th.Bounty, th.BountyUntil, balance(t, s, op))
		}
		bountySums(t, s)

		first := say(t, s, bob, th, "《雁南飞》")
		second := say(t, s, eve, th, "《火车站》？")
		mine := say(t, s, op, th, "好像是第一个")

		// 只有楼主和版主能采纳，1 楼不能采纳。
		_, _, err := s.AcceptAnswer(ctx, bob, first.ID)
		wantErr(t, err, forum.ErrForbidden)
		_, _, err = s.AcceptAnswer(ctx, op, firstPostID(t, s, th))
		wantErr(t, err, forum.ErrForbidden)
		// 有别人回过了：楼主不能把悬赏拿回去，不管是结束求助还是采纳自己。
		wantErr(t, s.CloseHelp(ctx, op, th.ID), forum.ErrBountyHeld)
		_, _, err = s.AcceptAnswer(ctx, op, mine.ID)
		wantErr(t, err, forum.ErrBountyHeld)
		v, err := s.Help(ctx, th, reload(t, s, op))
		if err != nil || !v.CanAccept || !v.Stuck || v.CanClose || v.CanSelf || !v.Mine || v.RaiseMax != balance(t, s, op) {
			t.Fatalf("楼主看到的：%+v %v", v, err)
		}
		if v, err = s.Help(ctx, th, eve); err != nil || v.CanAccept || v.CanClose || v.CanReopen || v.RaiseMax != 0 {
			t.Fatalf("别人看到的：%+v %v", v, err)
		}

		p, got, err := s.AcceptAnswer(ctx, op, first.ID)
		if err != nil || p.ID != first.ID || got.Help != forum.HelpSolved {
			t.Fatalf("采纳：%v %v", got, err)
		}
		th = getThread(t, s, th.ID)
		if th.Bounty != 60 || th.BountyUntil != nil || th.AnswerID == nil || *th.AnswerID != first.ID || *th.HelpBy != op.ID {
			t.Fatalf("采纳以后的主题：%+v", th)
		}
		if bountyNet(t, s, bob) != 60 || bountyNet(t, s, op) != -60 || notifKind(t, s, bob) != notification.KindAccepted {
			t.Fatalf("采纳以后 bob %d，op %d", balance(t, s, bob), balance(t, s, op))
		}
		l := s.DB().CoinLog.Query().Where(coinlog.UserID(bob.ID), coinlog.ReasonEQ(coinlog.ReasonBountyIn)).OnlyX(ctx)
		if *l.PostID != first.ID || *l.OtherID != op.ID {
			t.Fatalf("流水：%+v", l)
		}
		bountySums(t, s)
		if v, err = s.Help(ctx, th, nil); err != nil || !v.IsSolved() || v.Answer == nil || v.Answer.Edges.Author.ID != bob.ID || v.ByMod {
			t.Fatalf("游客看到的：%+v %v", v, err)
		}

		// 不能再采纳一次，不能结束，不能加悬赏。
		_, _, err = s.AcceptAnswer(ctx, op, second.ID)
		wantErr(t, err, forum.ErrHelpDone)
		wantErr(t, s.CloseHelp(ctx, op, th.ID), forum.ErrHelpDone)
		wantErr(t, s.AddBounty(ctx, reload(t, s, op), th.ID, 5), forum.ErrHelpDone)
		wantErr(t, s.DropHelp(ctx, op, th.ID), forum.ErrHelpDone)

		// 被采纳的回复作者自己不能删，版主能删；删了以后不显示答案。
		_, _, err = s.DeletePost(ctx, bob, first.ID, "")
		wantErr(t, err, forum.ErrAnswerKept)
		if forum.CanDelete(bob, th, first) || !forum.CanEdit(bob, th, first) || !forum.CanDelete(admin, th, first) || !forum.CanDelete(eve, th, second) {
			t.Fatal("CanDelete 不对")
		}
		if _, _, err = s.DeletePost(ctx, admin, first.ID, "违规"); err != nil {
			t.Fatal(err)
		}
		if v, err = s.Help(ctx, th, op); err != nil || v.Answer != nil || !v.IsSolved() || !v.CanReopen {
			t.Fatalf("答案删了以后：%+v %v", v, err)
		}

		// 重新打开：悬赏不收回，可以再加、再采纳别人。
		wantErr(t, s.OpenHelp(ctx, eve, th.ID), forum.ErrForbidden)
		if err = s.OpenHelp(ctx, op, th.ID); err != nil {
			t.Fatal(err)
		}
		if th = getThread(t, s, th.ID); th.Help != forum.HelpOpen || th.Bounty != 0 || th.AnswerID != nil {
			t.Fatalf("重新打开以后：%+v", th)
		}
		if err = s.AddBounty(ctx, reload(t, s, op), th.ID, 30); err != nil {
			t.Fatal(err)
		}
		if _, _, err = s.AcceptAnswer(ctx, op, second.ID); err != nil {
			t.Fatal(err)
		}
		if bountyNet(t, s, eve) != 30 || bountyNet(t, s, op) != -90 {
			t.Fatalf("第二次采纳：eve %d，op %d", balance(t, s, eve), balance(t, s, op))
		}
		bountySums(t, s)
	})
}

func TestHelpClose(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		op, bob := register(t, s, "op"), register(t, s, "bob")
		give(t, s, admin, 200, op)

		// 没有别人回过：楼主自己写下解决办法，标为已解决，悬赏退回来。
		th := ask(t, s, op, b.ID, 50)
		say(t, s, op, th, "再补充一下")
		p, err := s.ReplySolve(ctx, op, th.ID, "自己找到了：《雁南飞》", 0)
		if err != nil {
			t.Fatal(err)
		}
		if th = getThread(t, s, th.ID); th.Help != forum.HelpSolved || *th.AnswerID != p.ID || th.Bounty != 0 || bountyNet(t, s, op) != 0 {
			t.Fatalf("自己解决：%+v，余额 %d", th, balance(t, s, op))
		}
		if n, _ := s.UnreadCount(ctx, op.ID); n != 0 {
			t.Fatalf("自己做的不用通知自己：%d", n)
		}
		if n := len(logs(t, s)); n != 1 { // 只有 give 那一条
			t.Fatalf("楼主自己做的不写管理日志：%d", n)
		}

		// 没有回复时能结束；结束了能改回普通帖子。
		th = ask(t, s, op, b.ID, 50)
		wantErr(t, s.DropHelp(ctx, op, th.ID), forum.ErrHelpDone) // 挂着悬赏
		wantErr(t, s.CloseHelp(ctx, bob, th.ID), forum.ErrForbidden)
		if err := s.CloseHelp(ctx, op, th.ID); err != nil {
			t.Fatal(err)
		}
		if th = getThread(t, s, th.ID); th.Help != forum.HelpClosed || th.Bounty != 0 || bountyNet(t, s, op) != 0 {
			t.Fatalf("结束：%+v", th)
		}
		if err := s.DropHelp(ctx, op, th.ID); err != nil {
			t.Fatal(err)
		}
		if th = getThread(t, s, th.ID); th.Help != 0 {
			t.Fatal("没有改回普通帖子")
		}
		if v, err := s.Help(ctx, th, op); v != nil || err != nil {
			t.Fatal("普通帖子没有求助情况")
		}
		wantErr(t, s.CloseHelp(ctx, op, th.ID), forum.ErrHelpDone)
		if _, err := s.ReplySolve(ctx, op, th.ID, "普通帖子里勾了也只是回帖", 0); err != nil {
			t.Fatal(err)
		}
		if th = getThread(t, s, th.ID); th.Help != 0 || th.ReplyCount != 1 {
			t.Fatalf("普通帖子：%+v", th)
		}

		// 版主来答：回一层同时标为已解决，悬赏退给楼主，楼主收到"已解决"。
		th = ask(t, s, op, b.ID, 50)
		say(t, s, bob, th, "同求")
		if _, err := s.ReplySolve(ctx, bob, th.ID, "不是楼主也不是版主，勾了没用", 0); err != nil {
			t.Fatal(err)
		}
		if th = getThread(t, s, th.ID); th.Help != forum.HelpOpen {
			t.Fatal("别人不能标")
		}
		if p, err = s.ReplySolve(ctx, admin, th.ID, "补好了", 0); err != nil {
			t.Fatal(err)
		}
		th = getThread(t, s, th.ID)
		if th.Help != forum.HelpSolved || *th.AnswerID != p.ID || th.Bounty != 0 || bountyNet(t, s, op) != 0 || bountyNet(t, s, admin) != 0 {
			t.Fatalf("版主补上：%+v", th)
		}
		if notifKind(t, s, op) != notification.KindSolved || logs(t, s)[0].Action != modlog.ActionHelpAccept {
			t.Fatal("楼主没收到通知，或者没写管理日志")
		}
		if v, _ := s.Help(ctx, th, bob); !v.ByMod {
			t.Fatal("要看得出是版主标的")
		}

		// 版主替楼主采纳别人的：悬赏给答的人。版主结束别人的求助：退给楼主，通知他。
		th = ask(t, s, op, b.ID, 50)
		ans := say(t, s, bob, th, "答案")
		if _, _, err := s.AcceptAnswer(ctx, admin, ans.ID); err != nil {
			t.Fatal(err)
		}
		if bountyNet(t, s, bob) != 50 || bountyNet(t, s, op) != -50 || notifKind(t, s, bob) != notification.KindAccepted || notifKind(t, s, op) != notification.KindSolved {
			t.Fatalf("版主替采纳：bob %d op %d", balance(t, s, bob), balance(t, s, op))
		}
		th = ask(t, s, op, b.ID, 50)
		say(t, s, bob, th, "找不到")
		if err := s.CloseHelp(ctx, admin, th.ID); err != nil {
			t.Fatal(err)
		}
		if bountyNet(t, s, op) != -50 || notifKind(t, s, op) != notification.KindHelpClosed || logs(t, s)[0].Action != modlog.ActionHelpClose {
			t.Fatal("版主结束求助不对")
		}
		bountySums(t, s)

		// 普通帖子标成求助；锁了以后楼主不能动，但还能采纳。
		plain, err := s.CreateThread(ctx, op, b.ID, "忘了勾求助", "正文")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.OpenHelp(ctx, op, plain.ID); err != nil {
			t.Fatal(err)
		}
		ans = say(t, s, bob, plain, "答案")
		if _, err := s.SetLocked(ctx, admin, plain.ID, true); err != nil {
			t.Fatal(err)
		}
		wantErr(t, s.DropHelp(ctx, op, plain.ID), forum.ErrLocked)
		wantErr(t, s.AddBounty(ctx, reload(t, s, op), plain.ID, 5), forum.ErrLocked)
		if _, _, err := s.AcceptAnswer(ctx, op, ans.ID); err != nil {
			t.Fatal(err)
		}
		wantErr(t, s.OpenHelp(ctx, op, plain.ID), forum.ErrLocked)
		if err := s.OpenHelp(ctx, admin, plain.ID); err != nil || logs(t, s)[0].Action != modlog.ActionHelpOpen {
			t.Fatal(err)
		}
		if err := s.DropHelp(ctx, admin, plain.ID); err != nil || logs(t, s)[0].Action != modlog.ActionHelpDrop {
			t.Fatal(err)
		}
	})
}

func TestHelpBounty(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		admin, b := setup(t, s)
		op, bob := register(t, s, "op"), register(t, s, "bob")
		give(t, s, admin, 600, op)

		th := ask(t, s, op, b.ID, 0)
		if th.BountyUntil != nil {
			t.Fatal("没挂悬赏不该有到期时间")
		}
		add := func(u *ent.User, n int) error { return s.AddBounty(ctx, reload(t, s, u), th.ID, n) }
		formErr(t, add(op, 0), "bounty", "err.bounty")
		formErr(t, add(op, forum.BountyMax+1), "bounty", "err.bounty")
		wantErr(t, add(bob, 5), forum.ErrForbidden)
		wantErr(t, add(admin, 5), forum.ErrForbidden) // 版主不能花楼主的星砂
		if err := add(op, 300); err != nil {
			t.Fatal(err)
		}
		clock = clock.AddDate(0, 0, 20)
		if err := add(op, 200); err != nil {
			t.Fatal(err)
		}
		formErr(t, add(op, 1), "bounty", "err.bounty") // 一共最多 500
		say(t, s, bob, th, "帮顶")

		// 到期时间从最后一次加悬赏算；到期退回，帖子还是等着解决。
		clock = clock.AddDate(0, 0, 29)
		if n, err := s.ExpireBounties(ctx); n != 0 || err != nil {
			t.Fatalf("还没到期：%d %v", n, err)
		}
		clock = clock.AddDate(0, 0, 2)
		if n, err := s.ExpireBounties(ctx); n != 1 || err != nil {
			t.Fatalf("到期：%d %v", n, err)
		}
		if th = getThread(t, s, th.ID); th.Help != forum.HelpOpen || th.Bounty != 0 || th.BountyUntil != nil || balance(t, s, op) != 600 || notifKind(t, s, op) != notification.KindBountyBack {
			t.Fatalf("到期以后：%+v，余额 %d", th, balance(t, s, op))
		}
		if n, err := s.ExpireBounties(ctx); n != 0 || err != nil {
			t.Fatalf("不能退两次：%d %v", n, err)
		}

		// 主题被删：退给楼主；恢复以后还是等着解决，没有悬赏。
		th = ask(t, s, op, b.ID, 100)
		if _, err := s.DeleteThread(ctx, admin, th.ID, ""); err != nil {
			t.Fatal(err)
		}
		if balance(t, s, op) != 600 {
			t.Fatalf("删主题没退悬赏：%d", balance(t, s, op))
		}
		wantErr(t, s.CloseHelp(ctx, op, th.ID), forum.ErrNotFound)
		if _, err := s.RestoreThread(ctx, admin, th.ID); err != nil {
			t.Fatal(err)
		}
		if th = getThread(t, s, th.ID); th.Help != forum.HelpOpen || th.Bounty != 0 {
			t.Fatalf("恢复以后：%+v", th)
		}
		bountySums(t, s)

		// 答的人注销了，悬赏给不出去；楼主注销了，版主还能替他采纳；没人采纳，到期就没了。
		th = ask(t, s, op, b.ID, 100)
		gone := register(t, s, "gone")
		p := say(t, s, gone, th, "答案")
		if err := s.DeleteAccount(ctx, gone, "gone", "password123"); err != nil {
			t.Fatal(err)
		}
		_, _, err := s.AcceptAnswer(ctx, op, p.ID)
		wantErr(t, err, forum.ErrAnswerGone)
		p = say(t, s, bob, th, "同样的答案")
		th2 := ask(t, s, op, b.ID, 100)
		if err := s.DeleteAccount(ctx, reload(t, s, op), "op", "password123"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.AcceptAnswer(ctx, admin, p.ID); err != nil {
			t.Fatal(err)
		}
		clock = clock.AddDate(0, 0, 31)
		if n, err := s.ExpireBounties(ctx); n != 1 || err != nil {
			t.Fatalf("注销的人的悬赏到期：%d %v", n, err)
		}
		if th2 = getThread(t, s, th2.ID); balance(t, s, bob) != 100 || th2.Bounty != 0 || s.DB().User.GetX(ctx, op.ID).Coins != 0 ||
			s.DB().Notification.Query().Where(notification.UserID(op.ID)).CountX(ctx) != 0 {
			t.Fatal("注销以后的悬赏不对")
		}
	})
}

// 到期退悬赏时一个主题出错，别的照样退；下一次再试出错的那个。
func TestExpireBountiesSkipsBroken(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		admin, b := setup(t, s)
		op := register(t, s, "op")
		if _, err := s.AdjustCoins(ctx, admin, op.ID, 300, ""); err != nil {
			t.Fatal(err)
		}
		op = reload(t, s, op)
		first, second := ask(t, s, op, b.ID, 100), ask(t, s, reload(t, s, op), b.ID, 50)
		broken := true
		s.DB().Thread.Use(func(next ent.Mutator) ent.Mutator {
			return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
				if id, ok := m.(*ent.ThreadMutation).ID(); ok && id == first.ID && broken {
					return nil, errors.New("这个主题写不进去")
				}
				return next.Mutate(ctx, m)
			})
		})
		clock = clock.AddDate(0, 0, 31)
		n, err := s.ExpireBounties(ctx)
		if n != 1 || err == nil || !strings.Contains(err.Error(), "这个主题写不进去") {
			t.Fatalf("应退掉没出错的那个：%d %v", n, err)
		}
		if getThread(t, s, first.ID).Bounty != 100 || getThread(t, s, second.ID).Bounty != 0 || balance(t, s, op) != 200 {
			t.Fatalf("出错的不动，另一个退了：余额 %d", balance(t, s, op))
		}
		broken = false
		if n, err := s.ExpireBounties(ctx); n != 1 || err != nil || balance(t, s, op) != 300 {
			t.Fatalf("下一次：%d %v，余额 %d", n, err, balance(t, s, op))
		}
	})
}

func TestHelpBoard(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, chat := setup(t, s)
		op := register(t, s, "op")
		wish, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: "wish", Name: "求片", Help: true})
		if err != nil || !wish.Help {
			t.Fatal(err)
		}
		has := func(boardID, viewer int) bool {
			t.Helper()
			with, err := s.HelpBoards(ctx)
			if err != nil {
				t.Fatal(err)
			}
			ok, err := s.SeesHelp(ctx, with, boardID, viewer)
			if err != nil {
				t.Fatal(err)
			}
			return ok
		}
		list := func(boardID, viewer int) []int {
			t.Helper()
			ts, _, err := s.ListThreads(ctx, forum.ListOptions{BoardID: boardID, Sort: forum.SortHelp, Viewer: viewer})
			if err != nil {
				t.Fatal(err)
			}
			ids := []int{}
			for _, t := range ts {
				ids = append(ids, t.ID)
			}
			return ids
		}
		if has(0, 0) {
			t.Fatal("还没有求助帖")
		}
		// 求助版里不勾也是求助帖，楼主不能改成普通帖子，版主能（发在里面的公告）。
		a, err := s.CreateThread(ctx, op, wish.ID, "求《雁南飞》", "谢谢")
		if err != nil {
			t.Fatal(err)
		}
		wantErr(t, s.DropHelp(ctx, op, a.ID), forum.ErrHelpBoard)
		note, err := s.CreateThread(ctx, admin, wish.ID, "求片须知", "先搜索")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DropHelp(ctx, admin, note.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetPinned(ctx, admin, note.ID, true); err != nil {
			t.Fatal(err)
		}
		c := ask(t, s, op, chat.ID, 0)
		if _, err := s.CreateThread(ctx, op, chat.ID, "闲聊", "闲聊"); err != nil {
			t.Fatal(err)
		}
		if got := list(0, 0); !slices.Equal(got, []int{c.ID, a.ID}) {
			t.Fatalf("待解决：%v，应该是 %v", got, []int{c.ID, a.ID})
		}
		if got := list(wish.ID, 0); !slices.Equal(got, []int{a.ID}) || !has(wish.ID, 0) {
			t.Fatalf("求助版的待解决：%v", got)
		}
		// 看不到这个版块的人，列表里没有，标签页也不出现。
		if _, err := s.UpdateBoard(ctx, wish.ID, forum.BoardInput{Name: "求片", Help: true, View: board.ViewAccessStaff}); err != nil {
			t.Fatal(err)
		}
		if got := list(0, op.ID); !slices.Equal(got, []int{c.ID}) || has(wish.ID, op.ID) || !has(wish.ID, admin.ID) {
			t.Fatalf("藏起来以后：%v", got)
		}
		_, _, err = s.AcceptAnswer(ctx, op, firstPostID(t, s, a))
		wantErr(t, err, forum.ErrNotFound)
		wantErr(t, s.CloseHelp(ctx, op, a.ID), forum.ErrNotFound)
		// 处理完一个少一个。
		if err := s.CloseHelp(ctx, op, c.ID); err != nil {
			t.Fatal(err)
		}
		if len(list(0, op.ID)) != 0 || has(0, op.ID) {
			t.Fatal("都处理完了")
		}
	})
}

// "已解决"：刚解决的在前，和最后回复、置顶没有关系；看不到的版块不列，标签页也只算看得到的。
func TestHelpSolvedList(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, chat := setup(t, s)
		op, bob := register(t, s, "op"), register(t, s, "bob")
		clock := time.Now().UTC().Truncate(time.Second)
		s.Now = func() time.Time { return clock }
		wish, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: "wish", Name: "求片", Help: true})
		if err != nil {
			t.Fatal(err)
		}
		list := func(sort forum.Sort, boardID, viewer int) []int {
			t.Helper()
			ts, _, err := s.ListThreads(ctx, forum.ListOptions{BoardID: boardID, Sort: sort, Viewer: viewer})
			if err != nil {
				t.Fatal(err)
			}
			ids := []int{}
			for _, th := range ts {
				ids = append(ids, th.ID)
			}
			return ids
		}
		same := func(name string, got, want []int) {
			t.Helper()
			if !slices.Equal(got, want) {
				t.Fatalf("%s：%v，应该是 %v", name, got, want)
			}
		}
		var th []*ent.Thread
		var answer []*ent.Post
		for i := range 4 {
			clock = clock.Add(time.Minute)
			th = append(th, ask(t, s, op, []int{chat.ID, chat.ID, wish.ID, chat.ID}[i], 0))
			clock = clock.Add(time.Minute)
			answer = append(answer, say(t, s, bob, th[i], "答案"))
		}
		same("都还没解决", list(forum.SortSolved, 0, 0), []int{})
		for _, i := range []int{1, 2, 0} { // 按这个顺序解决
			clock = clock.Add(time.Minute)
			if _, _, err := s.AcceptAnswer(ctx, op, answer[i].ID); err != nil {
				t.Fatal(err)
			}
		}
		// 解决以后又有人回、被置顶，先后都不变。
		clock = clock.Add(time.Minute)
		say(t, s, bob, th[1], "不客气")
		if _, err := s.SetPinned(ctx, admin, th[1].ID, true); err != nil {
			t.Fatal(err)
		}
		same("全站已解决", list(forum.SortSolved, 0, 0), []int{th[0].ID, th[2].ID, th[1].ID})
		same("版块已解决", list(forum.SortSolved, chat.ID, 0), []int{th[0].ID, th[1].ID})
		same("待解决", list(forum.SortHelp, 0, 0), []int{th[3].ID})

		// 只剩解决了的，"求助"标签页也在；藏起来的版块不算。
		if err := s.CloseHelp(ctx, op, th[3].ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateBoard(ctx, wish.ID, forum.BoardInput{Name: "求片", Help: true, View: board.ViewAccessStaff}); err != nil {
			t.Fatal(err)
		}
		same("看不到求片版", list(forum.SortSolved, 0, bob.ID), []int{th[0].ID, th[1].ID})
		with, err := s.HelpBoards(ctx)
		slices.Sort(with)
		if err != nil || !slices.Equal(with, []int{chat.ID, wish.ID}) {
			t.Fatalf("有求助帖的版块：%v %v", with, err)
		}
		for _, c := range []struct {
			board, viewer int
			want          bool
		}{{0, bob.ID, true}, {chat.ID, 0, true}, {wish.ID, bob.ID, false}, {wish.ID, admin.ID, true}} {
			if ok, err := s.SeesHelp(ctx, with, c.board, c.viewer); err != nil || ok != c.want {
				t.Fatalf("%+v：%v %v", c, ok, err)
			}
		}
		// 重新打开的回到"待解决"；删掉的都不列。
		if err := s.OpenHelp(ctx, op, th[0].ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteThread(ctx, admin, th[1].ID, ""); err != nil {
			t.Fatal(err)
		}
		same("只剩求片版的", list(forum.SortSolved, 0, admin.ID), []int{th[2].ID})
		same("重新打开的", list(forum.SortHelp, 0, 0), []int{th[0].ID})
	})
}

// 先审后发：压下来时不扣星砂，通过了才扣；这时星砂不够了，有多少挂多少，不让版主卡住。
func TestHelpHeld(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		op := register(t, s, "op")
		give(t, s, admin, 80, op)
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewAll})
		_, err := s.CreateThreadIn(ctx, reload(t, s, op), forum.ThreadInput{BoardID: b.ID, Title: "求片", Body: "谢谢", Help: &forum.HelpInput{Bounty: 80}})
		h := held(t, err)
		if in := forum.HeldHelp(h); in == nil || in.Bounty != 80 || balance(t, s, op) != 80 {
			t.Fatalf("待审：%+v，余额 %d", in, balance(t, s, op))
		}
		give(t, s, admin, -50, op)
		ap, err := s.Approve(ctx, admin, h.ID)
		if err != nil {
			t.Fatal(err)
		}
		th := getThread(t, s, ap.ThreadID)
		if th.Help != forum.HelpOpen || th.Bounty != 30 || balance(t, s, op) != 0 {
			t.Fatalf("通过以后：%d %d，余额 %d", th.Help, th.Bounty, balance(t, s, op))
		}
		bountySums(t, s)
		note := func(threadID int) *ent.Notification {
			t.Helper()
			n, err := s.DB().Notification.Query().
				Where(notification.UserID(op.ID), notification.KindEQ(notification.KindApproved), notification.PostID(firstPostID(t, s, getThread(t, s, threadID)))).
				Only(ctx)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		// 少挂了要告诉作者，也告诉通过的版主。
		if n := note(th.ID); n.BountyWant != 80 || n.BountyGot != 30 || ap.BountyWant != 80 || ap.BountyGot != 30 {
			t.Fatalf("少挂了没说：%d %d，%+v", n.BountyWant, n.BountyGot, ap)
		}
		// 回帖勾的"标为已解决"也留着，通过时才标。
		_, err = s.ReplySolve(ctx, op, th.ID, "自己找到了", 0)
		if h = held(t, err); !forum.HeldSolve(h) || getThread(t, s, th.ID).Help != forum.HelpOpen {
			t.Fatal("待审的回帖")
		}
		if _, err := s.Approve(ctx, admin, h.ID); err != nil {
			t.Fatal(err)
		}
		if th = getThread(t, s, th.ID); th.Help != forum.HelpSolved || balance(t, s, op) != 30 {
			t.Fatalf("通过回帖以后：%d，余额 %d", th.Help, balance(t, s, op))
		}
		// 一点星砂都没有了，也能通过。
		_, err = s.CreateThreadIn(ctx, reload(t, s, op), forum.ThreadInput{BoardID: b.ID, Title: "再求一部", Body: "谢谢", Help: &forum.HelpInput{Bounty: 30}})
		h = held(t, err)
		give(t, s, admin, -30, op)
		if ap, err = s.Approve(ctx, admin, h.ID); err != nil {
			t.Fatal(err)
		}
		if th = getThread(t, s, ap.ThreadID); th.Help != forum.HelpOpen || th.Bounty != 0 || th.BountyUntil != nil {
			t.Fatalf("没有星砂：%+v", th)
		}
		if n := note(th.ID); n.BountyWant != 30 || n.BountyGot != 0 || ap.BountyWant != 30 || ap.BountyGot != 0 {
			t.Fatalf("没挂上没说：%d %d，%+v", n.BountyWant, n.BountyGot, ap)
		}
		// 够的时候、没填悬赏的，都不用说。
		give(t, s, admin, 20, op)
		for _, amount := range []int{20, 0} {
			_, err = s.CreateThreadIn(ctx, reload(t, s, op), forum.ThreadInput{BoardID: b.ID, Title: "够的", Body: "谢谢", Help: &forum.HelpInput{Bounty: amount}})
			if ap, err = s.Approve(ctx, admin, held(t, err).ID); err != nil {
				t.Fatal(err)
			}
			if n := note(ap.ThreadID); getThread(t, s, ap.ThreadID).Bounty != amount || n.BountyWant != 0 || n.BountyGot != 0 || ap.BountyWant != 0 {
				t.Fatalf("够的时候不用说：%d %d，%+v", n.BountyWant, n.BountyGot, ap)
			}
		}
	})
}

// 几个人同时采纳、结束、加悬赏、回帖、删帖、到期：悬赏只走一次，账要对得上，也不会互相卡住。
func TestConcurrentHelp(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		op, mod := register(t, s, "op"), register(t, s, "mod")
		if _, err := s.SetRole(ctx, admin, mod.ID, user.RoleModerator); err != nil {
			t.Fatal(err)
		}
		mod = reload(t, s, mod)
		us := []*ent.User{}
		for i := range 4 {
			us = append(us, register(t, s, fmt.Sprintf("user%d", i)))
		}
		give(t, s, admin, 3000, op)
		give(t, s, admin, 100, us...)
		give(t, s, admin, 100, mod)
		op = reload(t, s, op)
		allow := []error{forum.ErrHelpDone, forum.ErrBountyHeld, forum.ErrNotFound, forum.ErrTipCap}
		for round := range 6 {
			th := ask(t, s, op, b.ID, 100)
			var ps []*ent.Post
			for _, u := range us {
				ps = append(ps, say(t, s, u, th, "答案"))
			}
			fns := []func() error{
				func() error { return s.CloseHelp(ctx, mod, th.ID) },
				func() error { return s.AddBounty(ctx, op, th.ID, 10) },
				func() error { _, err := s.ReplySolve(ctx, mod, th.ID, "我来", 0); return err },
				func() error { _, err := s.Tip(ctx, op, ps[0].ID, 1); return err },
				func() error { _, err := s.Tip(ctx, reload(t, s, mod), firstPostID(t, s, th), 1); return err },
			}
			for _, p := range ps {
				fns = append(fns, func() error { _, _, err := s.AcceptAnswer(ctx, op, p.ID); return err })
			}
			if round%2 == 1 {
				fns = append(fns, func() error { _, err := s.DeleteThread(ctx, admin, th.ID, ""); return err })
			}
			noErrs(t, together(fns...), allow...)
			bountySums(t, s)
			if n := s.DB().CoinLog.Query().Where(coinlog.ReasonIn(coinlog.ReasonBountyIn, coinlog.ReasonBountyRefund)).CountX(ctx); n > round+1 {
				t.Fatalf("第 %d 轮：悬赏一共发、退了 %d 次", round+1, n)
			}
		}
	})
}
