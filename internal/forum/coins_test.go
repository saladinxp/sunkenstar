package forum_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func coinsOf(t *testing.T, s *forum.Service, name string) *ent.User {
	t.Helper()
	u, err := s.UserByName(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestCoinRules(t *testing.T) {
	if forum.DefaultPoints.CheckinCoins(1) != 5 || forum.DefaultPoints.CheckinCoins(6) != 5 || forum.DefaultPoints.CheckinCoins(7) != 25 || forum.DefaultPoints.CheckinCoins(14) != 25 {
		t.Fatal("签到：每天 5，连续满 7 天的倍数那天另给 20")
	}
	if forum.DefaultPoints.LevelCoins(1) != 0 || forum.DefaultPoints.LevelCoins(2) != 20 || forum.DefaultPoints.LevelCoins(12) != 120 {
		t.Fatal("升到第 N 级给 N×10，Lv1 没有")
	}
	for _, f := range forum.Frames {
		if f.Price < 0 || (f.Price == 0 && f.Badge == "" && !f.LevelGift()) {
			t.Fatalf("头像框 %s：不要勋章、也不是升级送的，必须标价", f.Key)
		}
		if f.MinLevel > forum.MaxLevel {
			t.Fatalf("头像框 %s：没有 Lv%d", f.Key, f.MinLevel)
		}
	}
}

func TestCoinsEarn(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 3, 2, 10, 0, 0, 0, time.Local)
		s.Now = func() time.Time { return clock }
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")

		// 签到 5 星砂，经验 5（还是 Lv1）。
		res, err := s.Checkin(ctx, alice)
		if err != nil || res.Coins != 5 || res.Balance != 5 || alice.Coins != 5 {
			t.Fatalf("res=%+v coins=%d err=%v", res, alice.Coins, err)
		}
		// 发 3 个主题（各 5 经验）到 20 经验，升到 Lv2，得 20 星砂。
		var threads []*ent.Thread
		for i := range 3 {
			th, err := s.CreateThread(ctx, alice, b.ID, "主题"+string(rune('A'+i)), "正文")
			if err != nil {
				t.Fatal(err)
			}
			threads = append(threads, th)
		}
		a := coinsOf(t, s, "alice")
		if a.Exp != 20 || a.Coins != 25 || a.CoinLevel != 2 {
			t.Fatalf("exp=%d coins=%d coin_level=%d", a.Exp, a.Coins, a.CoinLevel)
		}
		// 删掉一个主题掉回 Lv1，恢复以后升回来不再给。
		if _, err := s.DeleteThread(ctx, alice, threads[2].ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RestoreThread(ctx, admin, threads[2].ID); err != nil {
			t.Fatal(err)
		}
		a = coinsOf(t, s, "alice")
		if a.Exp != 20 || a.Coins != 25 {
			t.Fatalf("掉级再升回来不该重复发：exp=%d coins=%d", a.Exp, a.Coins)
		}

		// 连续签到 7 天：第 7 天 25；7 天的经验 5+6+…+10+10=55，升到 Lv2 得 20。
		got := 0
		for d := range 7 {
			clock = time.Date(2026, 3, 2+d, 10, 0, 0, 0, time.Local)
			res, err := s.Checkin(ctx, bob)
			if err != nil {
				t.Fatal(err)
			}
			got += res.Coins
			if d == 6 && res.Coins != 25 {
				t.Fatalf("第 7 天 %d", res.Coins)
			}
		}
		bb := coinsOf(t, s, "bob")
		if got != 5*7+20+20 || bb.Coins != got || bb.CoinLevel != 2 {
			t.Fatalf("got=%d coins=%d level=%d", got, bb.Coins, bb.CoinLevel)
		}

		// 流水：最新的在前，每条记着当时的余额，加起来等于余额。
		logs, more, err := s.CoinLogs(ctx, bob.ID, 1)
		if err != nil || more || len(logs) != 9 {
			t.Fatalf("logs=%d more=%v err=%v", len(logs), more, err)
		}
		if logs[0].Balance != bb.Coins {
			t.Fatalf("最新一条的余额 %d，用户表 %d", logs[0].Balance, bb.Coins)
		}
		sum := 0
		reasons := map[coinlog.Reason]int{}
		for i := len(logs) - 1; i >= 0; i-- {
			sum += logs[i].Amount
			if logs[i].Balance != sum {
				t.Fatalf("第 %d 条余额 %d，应该 %d", i, logs[i].Balance, sum)
			}
			reasons[logs[i].Reason]++
		}
		if reasons[coinlog.ReasonCheckin] != 7 || reasons[coinlog.ReasonStreak] != 1 || reasons[coinlog.ReasonLevel] != 1 {
			t.Fatalf("reasons=%v", reasons)
		}
	})
}

func TestTips(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")
		th, err := s.CreateThread(ctx, bob, b.ID, "bob 的主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		reply, err := s.Reply(ctx, bob, th.ID, "bob 的回帖", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AdjustCoins(ctx, admin, alice.ID, 1000, "测试"); err != nil {
			t.Fatal(err)
		}
		alice = coinsOf(t, s, "alice")

		if _, err := s.Tip(ctx, nil, reply.ID, 5); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("游客：%v", err)
		}
		if _, err := s.Tip(ctx, alice, reply.ID, 3); err == nil {
			t.Fatal("只能选给定的数额")
		}
		if _, err := s.Tip(ctx, bob, reply.ID, 5); !errors.Is(err, forum.ErrTipSelf) {
			t.Fatalf("不能给自己：%v", err)
		}
		if _, err := s.Tip(ctx, carol, reply.ID, 5); !errors.Is(err, forum.ErrCoins) {
			t.Fatalf("没有星砂：%v", err)
		}
		if _, err := s.Tip(ctx, alice, 99999, 5); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("没有这层楼：%v", err)
		}

		p, err := s.Tip(ctx, alice, reply.ID, 5)
		if err != nil || p.TipTotal != 5 || p.TipCount != 1 || alice.Coins != 995 {
			t.Fatalf("p=%+v coins=%d err=%v", p, alice.Coins, err)
		}
		if bb := coinsOf(t, s, "bob"); bb.Coins != 5 {
			t.Fatalf("bob 收到 %d", bb.Coins)
		}
		ns, _, err := s.Notifications(ctx, bob.ID, 1)
		if err != nil || len(ns) != 1 || ns[0].Kind != notification.KindTip || ns[0].ActorID != alice.ID {
			t.Fatalf("ns=%v err=%v", ns, err)
		}

		// 今天最多打赏出去 200：5+50+50+50=155，再 50 就超了，那一笔不扣也不记。
		for range 3 {
			if _, err := s.Tip(ctx, alice, reply.ID, 50); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.Tip(ctx, alice, reply.ID, 50); !errors.Is(err, forum.ErrTipCap) {
			t.Fatalf("超过上限：%v", err)
		}
		if a := coinsOf(t, s, "alice"); a.Coins != 1000-155 {
			t.Fatalf("超上限的那笔不该扣：%d", a.Coins)
		}
		if n, _ := s.TippedToday(ctx, alice.ID); n != 155 {
			t.Fatalf("今天打赏了 %d", n)
		}

		// carol 也打赏一次，通知合成一条、换成最近的人。
		if _, err := s.AdjustCoins(ctx, admin, carol.ID, 20, ""); err != nil {
			t.Fatal(err)
		}
		carol = coinsOf(t, s, "carol")
		if _, err := s.Tip(ctx, carol, reply.ID, 10); err != nil {
			t.Fatal(err)
		}
		ns, _, _ = s.Notifications(ctx, bob.ID, 1)
		unread, _ := s.UnreadCount(ctx, bob.ID)
		if len(ns) != 1 || ns[0].ActorID != carol.ID || unread != 1 {
			t.Fatalf("ns=%v unread=%d", ns, unread)
		}

		// 打赏人：多的在前。
		tp, err := s.PostTippers(ctx, []int{reply.ID}, 8)
		if err != nil || len(tp[reply.ID]) != 2 || tp[reply.ID][0].User.ID != alice.ID || tp[reply.ID][0].Amount != 155 || tp[reply.ID][1].Amount != 10 {
			t.Fatalf("tp=%v err=%v", tp, err)
		}

		// 删掉的楼层不能打赏。
		if _, _, err := s.DeletePost(ctx, bob, reply.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Tip(ctx, carol, reply.ID, 5); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("删掉的楼层：%v", err)
		}

		// 被禁言的人不能打赏。
		if _, _, err := s.Restrict(ctx, admin, carol.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d", Reason: "测试"}); err != nil {
			t.Fatal(err)
		}
		carol = coinsOf(t, s, "carol")
		ops, _ := s.Posts(ctx, th, 1)
		if _, err := s.Tip(ctx, carol, ops[0].ID, 5); !errors.Is(err, forum.ErrMuted) {
			t.Fatalf("禁言：%v", err)
		}
	})
}

func TestAdjustCoinsAndFrames(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		alice := register(t, s, "alice")

		if _, err := s.AdjustCoins(ctx, alice, alice.ID, 100, ""); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("只有管理员能调：%v", err)
		}
		_, err := s.AdjustCoins(ctx, admin, alice.ID, 0, "")
		formErr(t, err, "coins", "err.coins_amount")

		// 没有星砂买不了。
		if err := s.BuyFrame(ctx, alice, "foam"); !errors.Is(err, forum.ErrCoins) {
			t.Fatalf("没钱：%v", err)
		}
		if err := s.BuyFrame(ctx, alice, "nope"); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("没有这个头像框：%v", err)
		}
		u, err := s.AdjustCoins(ctx, admin, alice.ID, 500, "活动奖励")
		if err != nil || u.Coins != 500 {
			t.Fatalf("u=%v err=%v", u, err)
		}
		alice = coinsOf(t, s, "alice")
		if err := s.BuyFrame(ctx, alice, "foam"); err != nil {
			t.Fatal(err)
		}
		if alice.Coins != 440 || alice.Frame != "foam" {
			t.Fatalf("coins=%d frame=%q", alice.Coins, alice.Frame)
		}
		if a := coinsOf(t, s, "alice"); a.Coins != 440 || forum.WornFrame(a) != "foam" {
			t.Fatalf("库里 coins=%d frame=%q", a.Coins, a.Frame)
		}
		if err := s.BuyFrame(ctx, alice, "foam"); !errors.Is(err, forum.ErrFrameOwned) {
			t.Fatalf("已经有了：%v", err)
		}
		if err := s.BuyFrame(ctx, alice, "firefly"); !errors.Is(err, forum.ErrFrameLocked) {
			t.Fatalf("要 Lv3：%v", err)
		}
		if err := s.BuyFrame(ctx, alice, "sunken"); !errors.Is(err, forum.ErrFrameLocked) {
			t.Fatalf("要勋章：%v", err)
		}
		if a := coinsOf(t, s, "alice"); a.Coins != 440 {
			t.Fatalf("没买成不该扣：%d", a.Coins)
		}
		// 摘下来，再戴上；没有的戴不上。
		if err := s.WearFrame(ctx, alice, ""); err != nil || alice.Frame != "" {
			t.Fatalf("摘下：%v %q", err, alice.Frame)
		}
		if err := s.WearFrame(ctx, alice, "coral"); !errors.Is(err, forum.ErrNoFrame) {
			t.Fatalf("没有 coral：%v", err)
		}
		if err := s.WearFrame(ctx, alice, "foam"); err != nil || alice.Frame != "foam" {
			t.Fatalf("戴上：%v", err)
		}
		owned, _ := s.OwnedFrames(ctx, alice.ID)
		if len(owned) != 1 || !owned["foam"] {
			t.Fatalf("owned=%v", owned)
		}

		// 扣到 0 为止，写管理日志。
		u, err = s.AdjustCoins(ctx, admin, alice.ID, -99999, "清零")
		if err != nil || u.Coins != 0 {
			t.Fatalf("u=%v err=%v", u, err)
		}
		logs, _, _ := s.ModLogs(ctx, 1, 10)
		if len(logs) != 2 || logs[0].Detail != "440 → 0：清零" {
			t.Fatalf("logs=%v", logs)
		}
		cl, _, _ := s.CoinLogs(ctx, alice.ID, 1)
		if cl[0].Amount != -440 || cl[0].Reason != coinlog.ReasonAdmin || cl[0].Note != "清零" || cl[0].OtherID == nil || *cl[0].OtherID != admin.ID {
			t.Fatalf("cl=%+v", cl[0])
		}
	})
}

// 同一个人同时点很多次打赏：余额不会扣成负数，也不会超过每天的上限，流水和楼层上的数对得上。
func TestTipsConcurrent(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		th, err := s.CreateThread(ctx, bob, b.ID, "主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		ps, _ := s.Posts(ctx, th, 1)
		pid := ps[0].ID
		if _, err := s.AdjustCoins(ctx, admin, alice.ID, 120, ""); err != nil {
			t.Fatal(err)
		}
		alice = coinsOf(t, s, "alice")

		const n = 8
		errs := make(chan error, n)
		for range n {
			go func() {
				u := *alice
				_, err := s.Tip(ctx, &u, pid, 50)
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
		// 120 只够打赏两次 50。
		a := coinsOf(t, s, "alice")
		if ok != 2 || a.Coins != 20 {
			t.Fatalf("成功 %d 次，余额 %d", ok, a.Coins)
		}
		ps, _ = s.Posts(ctx, th, 1)
		if ps[0].TipTotal != 100 || ps[0].TipCount != 2 {
			t.Fatalf("楼层上 %d/%d", ps[0].TipTotal, ps[0].TipCount)
		}
		if bb := coinsOf(t, s, "bob"); bb.Coins != 100 {
			t.Fatalf("bob %d", bb.Coins)
		}

		// 钱够、但每天最多 200：同时点 8 次 50，只能成 4 次（前面已经打赏了 100，再成 2 次）。
		if _, err := s.AdjustCoins(ctx, admin, alice.ID, 1000, ""); err != nil {
			t.Fatal(err)
		}
		alice = coinsOf(t, s, "alice")
		for range n {
			go func() {
				u := *alice
				_, err := s.Tip(ctx, &u, pid, 50)
				errs <- err
			}()
		}
		ok = 0
		for range n {
			err := <-errs
			switch {
			case err == nil:
				ok++
			case errors.Is(err, forum.ErrTipCap):
			default:
				t.Errorf("意外的错误：%v", err)
			}
		}
		if day, _ := s.TippedToday(ctx, alice.ID); ok != 2 || day != 200 {
			t.Fatalf("成功 %d 次，今天打赏 %d", ok, day)
		}
	})
}

// TestCoinsMoreLevels：以前满级（Lv12）就停在那里的人，经验早就超过了。升级以后等级直接到位，
// 下次涨经验时把后来加的几级的星砂补上，只补一次。
func TestCoinsMoreLevels(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 3, 2, 10, 0, 0, 0, time.Local)
		s.Now = func() time.Time { return clock }
		setup(t, s)
		u := register(t, s, "alice")
		u, err := s.DB().User.UpdateOne(u).SetExp(10000).SetCoinLevel(12).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if l := forum.UserLevel(u); l.N != 14 || l.Tier() != 5 {
			t.Fatalf("10000 经验应该是 Lv14：%+v", l)
		}
		res, err := s.Checkin(ctx, u)
		if want := forum.CoinCheckin + forum.DefaultPoints.LevelCoins(13) + forum.DefaultPoints.LevelCoins(14); err != nil || res.Coins != want || res.LevelUp {
			t.Fatalf("应该补上 Lv13、Lv14 的星砂，一共 %d：%+v %v", want, res, err)
		}
		clock = clock.AddDate(0, 0, 1)
		if res, err = s.Checkin(ctx, u); err != nil || res.Coins != forum.CoinCheckin {
			t.Fatalf("只补一次：%+v %v", res, err)
		}
	})
}

// TestGiftFrames：到了 Lv15 和满级各送一个头像框，不花星砂；没到的领不了；领过的不再提醒；掉级了也还能戴。
func TestGiftFrames(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		setup(t, s)
		u := register(t, s, "alice")
		gifts := func(exp int) string {
			t.Helper()
			var err error
			if u, err = s.DB().User.UpdateOne(u).SetExp(exp).Save(ctx); err != nil {
				t.Fatal(err)
			}
			fs, err := s.GiftFrames(ctx, u)
			if err != nil {
				t.Fatal(err)
			}
			var keys []string
			for _, f := range fs {
				keys = append(keys, f.Key)
			}
			return strings.Join(keys, " ")
		}
		if got := gifts(forum.LevelMin(15) - 1); got != "" {
			t.Fatalf("Lv14 还没有：%q", got)
		}
		if err := s.BuyFrame(ctx, u, "supernova"); !errors.Is(err, forum.ErrFrameLocked) {
			t.Fatalf("Lv14 领不了：%v", err)
		}
		if got := gifts(forum.LevelMin(15)); got != "supernova" {
			t.Fatalf("Lv15 送超新星：%q", got)
		}
		if err := s.BuyFrame(ctx, u, "supernova"); err != nil || u.Frame != "supernova" || u.Coins != 0 {
			t.Fatalf("免费领，领了就戴上：%v %q %d", err, u.Frame, u.Coins)
		}
		if err := s.BuyFrame(ctx, u, "everstar"); !errors.Is(err, forum.ErrFrameLocked) {
			t.Fatalf("没满级领不了不落星：%v", err)
		}
		if got := gifts(forum.LevelMin(15)); got != "" {
			t.Fatalf("领过的不再提醒：%q", got)
		}
		if got := gifts(forum.LevelMin(forum.MaxLevel)); got != "everstar" {
			t.Fatalf("满级送不落星：%q", got)
		}
		if err := s.BuyFrame(ctx, u, "everstar"); err != nil {
			t.Fatal(err)
		}
		gifts(0)
		if err := s.WearFrame(ctx, u, "supernova"); err != nil {
			t.Fatalf("掉级了，领到的还能戴：%v", err)
		}
	})
}
