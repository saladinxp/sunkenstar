package forum_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/wager"
	"sunkenstar/internal/forum"
)

const wagerForm = "2006-01-02T15:04"

// newWager 发一个竞猜帖，封盘时间是 closes 以后。
func newWager(t *testing.T, s *forum.Service, u *ent.User, boardID int, closes time.Duration, opts ...string) *ent.Thread {
	t.Helper()
	loc := s.Loc
	if loc == nil {
		loc = time.Local
	}
	th, err := s.CreateThreadIn(context.Background(), u, forum.ThreadInput{
		BoardID: boardID, Title: "谁会赢", Body: "来押",
		Wager: &forum.WagerInput{Options: opts, Closes: s.Now().In(loc).Add(closes).Format(wagerForm)},
	})
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func give(t *testing.T, s *forum.Service, admin *ent.User, amount int, us ...*ent.User) {
	t.Helper()
	for _, u := range us {
		if _, err := s.AdjustCoins(context.Background(), admin, u.ID, amount, ""); err != nil {
			t.Fatal(err)
		}
		u.Coins += amount
	}
}

func notifKind(t *testing.T, s *forum.Service, u *ent.User) notification.Kind {
	t.Helper()
	ns, _, err := s.Notifications(context.Background(), u.ID, 1)
	if err != nil || len(ns) == 0 {
		t.Fatalf("%s 没有通知：%v", u.Username, err)
	}
	return ns[0].Kind
}

func TestWagerCreate(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		s.Loc = time.FixedZone("UTC+8", 8*3600)
		host, b := setup(t, s)
		at := func(d time.Duration) string { return clock.In(s.Loc).Add(d).Format(wagerForm) }

		cases := []struct {
			in    forum.WagerInput
			field string
			key   string
		}{
			{forum.WagerInput{Options: []string{"一个"}, Closes: at(time.Hour)}, "wager_options", "err.wager_options"},
			{forum.WagerInput{Options: []string{"甲", "甲"}, Closes: at(time.Hour)}, "wager_options", "err.poll_duplicate"},
			{forum.WagerInput{Options: []string{"甲", "乙"}, Closes: ""}, "wager_closes", "err.wager_closes"},
			{forum.WagerInput{Options: []string{"甲", "乙"}, Closes: at(5 * time.Minute)}, "wager_closes", "err.wager_closes_range"},
			{forum.WagerInput{Options: []string{"甲", "乙"}, Closes: at(91 * 24 * time.Hour)}, "wager_closes", "err.wager_closes_range"},
		}
		for _, c := range cases {
			in := c.in
			_, err := s.CreateThreadIn(ctx, host, forum.ThreadInput{BoardID: b.ID, Title: "竞猜", Body: "正文", Wager: &in})
			formErr(t, err, c.field, c.key)
		}
		// 投票和竞猜只能选一个。
		_, err := s.CreateThreadIn(ctx, host, forum.ThreadInput{
			BoardID: b.ID, Title: "竞猜", Body: "正文",
			Poll:  &forum.PollInput{Options: []string{"甲", "乙"}, MaxChoices: 1},
			Wager: &forum.WagerInput{Options: []string{"甲", "乙"}, Closes: at(time.Hour)},
		})
		formErr(t, err, "wager_options", "err.wager_and_poll")

		// 封盘时间按站点时区解释：填的 20:00 是 UTC+8 的 20:00。
		th, err := s.CreateThreadIn(ctx, host, forum.ThreadInput{
			BoardID: b.ID, Title: "今晚谁赢", Body: "正文",
			Wager: &forum.WagerInput{Question: "  今晚  谁赢 ", Options: []string{" 主队 ", "", "客队"}, Closes: "2026-06-01T23:30"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if !th.IsWager || th.IsPoll {
			t.Fatal("应该是竞猜帖")
		}
		v, err := s.Wager(ctx, th, nil)
		if err != nil || v == nil {
			t.Fatal(err)
		}
		if v.Wager.Question != "今晚 谁赢" || len(v.Options) != 2 || v.Options[0].Text != "主队" || v.Options[1].Text != "客队" {
			t.Fatalf("问题和选项：%q %+v", v.Wager.Question, v.Options)
		}
		if want := time.Date(2026, 6, 1, 15, 30, 0, 0, time.UTC); !v.Wager.ClosesAt.Equal(want) {
			t.Fatalf("封盘时间 %v，应为 %v", v.Wager.ClosesAt, want)
		}
		if !v.Taking || v.CanBet || v.Owner {
			t.Fatal("游客：还在收注，但不能押")
		}
		if s.WagerCloseDefault() != "2026-06-02T20:00" {
			t.Fatalf("默认封盘时间：%s", s.WagerCloseDefault())
		}
		// 普通帖子不是竞猜帖。
		plain, _ := s.CreateThread(ctx, host, b.ID, "普通", "正文")
		if v, err := s.Wager(ctx, plain, host); v != nil || err != nil {
			t.Fatal("普通帖子没有竞猜")
		}
	})
}

func TestWagerBetAndSettle(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		s.Loc = time.UTC
		admin, b := setup(t, s)
		host := register(t, s, "host")
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")
		dave := register(t, s, "dave")
		give(t, s, admin, 300, alice, bob, carol)
		give(t, s, admin, 100, dave, admin)
		th := newWager(t, s, host, b.ID, 24*time.Hour, "甲", "乙", "丙")
		v, _ := s.Wager(ctx, th, host)
		a, bb, c := v.Options[0].ID, v.Options[1].ID, v.Options[2].ID
		if !v.Owner || !v.CanClose || v.CanSettle || !v.CanVoid || v.CanBet {
			t.Fatalf("楼主：能封盘、作废，还不能开奖，不能押：%+v", v)
		}

		// 楼主不能押；超过上限、余额不够、选项不对、押了别的选项。
		_, err := s.Bet(ctx, host, th.ID, a, 10)
		wantErr(t, err, forum.ErrWagerOwner)
		if _, err := s.Bet(ctx, alice, th.ID, a, 100); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Bet(ctx, bob, th.ID, bb, 50); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Bet(ctx, carol, th.ID, bb, 150); err != nil {
			t.Fatal(err)
		}
		bet, err := s.Bet(ctx, alice, th.ID, a, 50) // 加注
		if err != nil || bet.Amount != 150 || alice.Coins != 150 {
			t.Fatalf("加注以后一共 %v，余额 %d：%v", bet, alice.Coins, err)
		}
		_, err = s.Bet(ctx, alice, th.ID, bb, 10)
		wantErr(t, err, forum.ErrWagerSide)
		_, err = s.Bet(ctx, alice, th.ID, a, 351)
		formErr(t, err, "wager", "err.wager_amount") // 一共会到 501
		_, err = s.Bet(ctx, dave, th.ID, a, 501)
		formErr(t, err, "wager", "err.wager_amount")
		_, err = s.Bet(ctx, dave, th.ID, a, 0)
		formErr(t, err, "wager", "err.wager_amount")
		_, err = s.Bet(ctx, dave, th.ID, c, 101)
		wantErr(t, err, forum.ErrCoins)
		_, err = s.Bet(ctx, dave, th.ID, 999999, 1)
		formErr(t, err, "wager", "err.wager_pick")
		if _, err := s.Bet(ctx, admin, th.ID, c, 10); err != nil {
			t.Fatal(err)
		}

		v, _ = s.Wager(ctx, th, alice)
		if v.Wager.Pool != 360 || v.Wager.Bettors != 4 || v.Options[0].Pool != 150 || v.Options[1].Pool != 200 || v.Options[1].Bettors != 2 || v.Options[2].Pool != 10 {
			t.Fatalf("彩池：%d/%d 选项 %d %d(%d人) %d", v.Wager.Pool, v.Wager.Bettors, v.Options[0].Pool, v.Options[1].Pool, v.Options[1].Bettors, v.Options[2].Pool)
		}
		if v.Mine == nil || v.Mine.Amount != 150 || v.MaxBet != 150 || !v.CanBet {
			t.Fatalf("alice：押了 150，还能押 min(350, 余额 150)：%+v", v)
		}
		if o := v.Odds(v.Options[1]); o != 1.8 {
			t.Fatalf("乙的赔率 360/200 = 1.8，得到 %v", o)
		}

		// 还没封盘不能开奖；别人不能封盘。
		wantErr(t, s.SettleWager(ctx, host, th.ID, bb), forum.ErrWagerOpen)
		wantErr(t, s.CloseWager(ctx, alice, th.ID), forum.ErrForbidden)
		wantErr(t, s.CloseWager(ctx, admin, th.ID), forum.ErrWagerBettor) // 管理员押过
		if v, _ := s.Wager(ctx, th, admin); v.CanClose || v.CanVoid || !v.Owner {
			t.Fatalf("押过的管理员不能封盘、作废：%+v", v)
		}
		if err := s.CloseWager(ctx, host, th.ID); err != nil {
			t.Fatal(err)
		}
		_, err = s.Bet(ctx, dave, th.ID, a, 1)
		wantErr(t, err, forum.ErrWagerClosed)
		// 押过的人（管理员）不能开奖、不能作废；别人不能开奖。
		wantErr(t, s.SettleWager(ctx, admin, th.ID, bb), forum.ErrWagerBettor)
		wantErr(t, s.VoidWager(ctx, admin, th.ID), forum.ErrWagerBettor)
		wantErr(t, s.SettleWager(ctx, alice, th.ID, bb), forum.ErrForbidden)
		formErr(t, s.SettleWager(ctx, host, th.ID, 999999), "wager_win", "err.wager_pick")
		v, _ = s.Wager(ctx, th, host)
		if v.CanClose || !v.CanSettle || v.Taking {
			t.Fatal("封盘以后楼主能开奖")
		}

		// 开奖：乙。彩池 360，押乙的 200：bob 50 → 90，carol 150 → 270。
		if err := s.SettleWager(ctx, host, th.ID, bb); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]int{"alice": 150, "bob": 340, "carol": 420, "dave": 100, "tester": 90} {
			if got := coinsOf(t, s, name).Coins; got != want {
				t.Fatalf("%s 余额 %d，应为 %d", name, got, want)
			}
		}
		wantErr(t, s.SettleWager(ctx, host, th.ID, a), forum.ErrWagerDone)
		wantErr(t, s.VoidWager(ctx, host, th.ID), forum.ErrWagerDone)
		v, _ = s.Wager(ctx, th, carol)
		if !v.Settled() || v.Winner == nil || v.Winner.ID != bb || v.Mine.Payout != 270 || v.CanSettle || v.CanVoid {
			t.Fatalf("开奖以后：%+v", v)
		}
		if notifKind(t, s, bob) != notification.KindWagerWin || notifKind(t, s, alice) != notification.KindWagerLose {
			t.Fatal("押中和没押中的人收到不同的通知")
		}
		if n, _ := s.UnreadCount(ctx, host.ID); n != 0 {
			t.Fatal("楼主没押，不收开奖通知")
		}
		logs, _, _ := s.CoinLogs(ctx, carol.ID, 1)
		if logs[0].Reason != coinlog.ReasonBetWin || logs[0].Amount != 270 || logs[0].Note != "乙" || logs[1].Reason != coinlog.ReasonBet || logs[1].Note != "乙" {
			t.Fatalf("carol 的流水：%+v", logs[:2])
		}
	})
}

func TestWagerRefunds(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		s.Loc = time.UTC
		admin, b := setup(t, s)
		host := register(t, s, "host")
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		give(t, s, admin, 100, alice, bob)

		// 没人押中：开奖以后全部退回。
		th := newWager(t, s, host, b.ID, time.Hour, "甲", "乙", "丙")
		v, _ := s.Wager(ctx, th, nil)
		if _, err := s.Bet(ctx, alice, th.ID, v.Options[0].ID, 20); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Bet(ctx, bob, th.ID, v.Options[0].ID, 30); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(2 * time.Hour)
		if err := s.SettleWager(ctx, host, th.ID, v.Options[2].ID); err != nil {
			t.Fatal(err)
		}
		if coinsOf(t, s, "alice").Coins != 100 || coinsOf(t, s, "bob").Coins != 100 {
			t.Fatal("没人押中时全部退回")
		}
		if notifKind(t, s, alice) != notification.KindWagerRefund {
			t.Fatal("没人押中：退回的通知")
		}
		v, _ = s.Wager(ctx, th, alice)
		if !v.Settled() || v.Mine.Payout != 20 {
			t.Fatalf("还是算开过奖，押的退回：%+v", v.Mine)
		}

		// 作废：版主作废别人的竞猜写管理日志；楼主作废自己的不写。
		th2 := newWager(t, s, host, b.ID, time.Hour, "甲", "乙")
		v, _ = s.Wager(ctx, th2, nil)
		if _, err := s.Bet(ctx, alice, th2.ID, v.Options[1].ID, 10); err != nil {
			t.Fatal(err)
		}
		mod := register(t, s, "mod")
		if _, err := s.SetRole(ctx, admin, mod.ID, user.RoleModerator); err != nil {
			t.Fatal(err)
		}
		mod = coinsOf(t, s, "mod")
		if err := s.VoidWager(ctx, mod, th2.ID); err != nil {
			t.Fatal(err)
		}
		if coinsOf(t, s, "alice").Coins != 100 {
			t.Fatal("作废以后退回")
		}
		v, _ = s.Wager(ctx, th2, alice)
		if !v.Void() || v.Winner != nil {
			t.Fatal("应该作废了")
		}
		logs, _, _ := s.ModLogs(ctx, 1, 10)
		if logs[0].Action != modlog.ActionWagerVoid || *logs[0].ThreadID != th2.ID {
			t.Fatalf("版主作废应写管理日志：%v", logs[0].Action)
		}

		// 有别人押着星砂的主题，楼主自己不能删；版主删了，押的马上退回去。
		th4 := newWager(t, s, host, b.ID, time.Hour, "甲", "乙")
		v, _ = s.Wager(ctx, th4, nil)
		if _, err := s.Bet(ctx, alice, th4.ID, v.Options[0].ID, 30); err != nil {
			t.Fatal(err)
		}
		_, err := s.DeleteThread(ctx, host, th4.ID, "")
		wantErr(t, err, forum.ErrHasBets)
		if _, err := s.DeleteThread(ctx, mod, th4.ID, "违规"); err != nil {
			t.Fatal(err)
		}
		if coinsOf(t, s, "alice").Coins != 100 {
			t.Fatal("版主删了主题，押的要马上退回")
		}
		if th4, err = s.RestoreThread(ctx, mod, th4.ID); err != nil {
			t.Fatal(err)
		}
		if v, _ = s.Wager(ctx, th4, alice); !v.Void() {
			t.Fatal("恢复了主题，竞猜还是作废的")
		}
		// 作废以后没有别人的回复，楼主就能删了。
		if _, err := s.DeleteThread(ctx, host, th4.ID, ""); err != nil {
			t.Fatal(err)
		}

		// 删掉的主题不能押；封盘以后 14 天没人开奖，自动作废（AI 藏起来的、以前的版本里删掉的也算）。
		th3 := newWager(t, s, host, b.ID, time.Hour, "甲", "乙")
		v, _ = s.Wager(ctx, th3, nil)
		if _, err := s.Bet(ctx, bob, th3.ID, v.Options[0].ID, 40); err != nil {
			t.Fatal(err)
		}
		s.DB().Thread.UpdateOneID(th3.ID).SetDeletedAt(clock).ExecX(ctx)
		_, err = s.Bet(ctx, alice, th3.ID, v.Options[0].ID, 1)
		wantErr(t, err, forum.ErrNotFound)
		wantErr(t, s.SettleWager(ctx, host, th3.ID, v.Options[0].ID), forum.ErrNotFound)
		clock = clock.Add(forum.WagerVoidAfter)
		if n, err := s.VoidStaleWagers(ctx); err != nil || n != 0 {
			t.Fatalf("封盘才 14 天差一小时，不作废：%d %v", n, err)
		}
		clock = clock.Add(2 * time.Hour)
		if n, err := s.VoidStaleWagers(ctx); err != nil || n != 1 {
			t.Fatalf("应作废 1 个，得到 %d %v", n, err)
		}
		if n, _ := s.VoidStaleWagers(ctx); n != 0 {
			t.Fatal("作废过的不再作废")
		}
		if coinsOf(t, s, "bob").Coins != 100 {
			t.Fatal("自动作废退回")
		}
		ns, _, _ := s.Notifications(ctx, bob.ID, 1)
		_ = ns // 主题删了，通知不显示，但星砂照样退回
		w, err := s.DB().Wager.Query().Where(wager.ThreadID(th3.ID)).Only(ctx)
		if err != nil || w.Status != wager.StatusVoid || w.SettledBy != nil {
			t.Fatalf("自动作废没有作废的人：%+v %v", w, err)
		}
	})
}

// 同一个人同时押很多次：余额只够押两次的，只成两次；彩池、人数都对。
func TestWagerConcurrent(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		host := register(t, s, "host")
		alice := register(t, s, "alice")
		give(t, s, admin, 120, alice)
		th := newWager(t, s, host, b.ID, time.Hour, "甲", "乙")
		v, _ := s.Wager(ctx, th, nil)
		const n = 8
		errs := make(chan error, n)
		for range n {
			go func() {
				u := *alice
				_, err := s.Bet(ctx, &u, th.ID, v.Options[0].ID, 50)
				errs <- err
			}()
		}
		ok := 0
		for range n {
			err := <-errs
			switch {
			case err == nil:
				ok++
			case errors.Is(err, forum.ErrCoins):
			default:
				t.Errorf("意外的错误：%v", err)
			}
		}
		v, _ = s.Wager(ctx, th, alice)
		if ok != 2 || coinsOf(t, s, "alice").Coins != 20 || v.Wager.Pool != 100 || v.Wager.Bettors != 1 || v.Options[0].Bettors != 1 || v.Mine.Amount != 100 {
			t.Fatalf("成功 %d 次，彩池 %d，人数 %d，押了 %d", ok, v.Wager.Pool, v.Wager.Bettors, v.Mine.Amount)
		}
	})
}
