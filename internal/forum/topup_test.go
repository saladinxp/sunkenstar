package forum_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/forum"
)

func TestTopup(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		admin, _ := setup(t, s)
		cat, dog := register(t, s, "阿猫"), register(t, s, "阿狗")
		had := reload(t, s, cat).Coins

		// 谁能生成、填得对不对
		_, err := s.NewTopupBatch(ctx, cat, forum.TopupInput{Amount: 100, Count: 1})
		wantErr(t, err, forum.ErrForbidden)
		for _, c := range []struct {
			field string
			in    forum.TopupInput
		}{
			{"amount", forum.TopupInput{Amount: 0, Count: 1}},
			{"amount", forum.TopupInput{Amount: forum.MaxTopupAmount + 1, Count: 1}},
			{"count", forum.TopupInput{Amount: 1, Count: 0}},
			{"count", forum.TopupInput{Amount: 1, Count: forum.MaxTopupCount + 1}},
			{"days", forum.TopupInput{Amount: 1, Count: 1, Days: -1}},
			{"name", forum.TopupInput{Amount: 1, Count: 1, Name: strings.Repeat("长", forum.MaxTopupName+1)}},
		} {
			_, err := s.NewTopupBatch(ctx, admin, c.in)
			var fe forum.FormError
			if !errors.As(err, &fe) || fe[c.field] == "" || len(fe) != 1 {
				t.Errorf("%+v：%v", c.in, err)
			}
		}
		b, err := s.NewTopupBatch(ctx, admin, forum.TopupInput{Name: " 小店  十月 ", Amount: 300, Count: forum.MaxTopupCount, Days: 30})
		if err != nil || b.Name != "小店 十月" {
			t.Fatal(b, err)
		}
		codes, err := s.TopupFresh(ctx, b.ID)
		if err != nil || len(codes) != forum.MaxTopupCount || len(codes[0]) != 19 || strings.Count(codes[0], "-") != 3 {
			t.Fatal(len(codes), codes[:min(len(codes), 2)], err)
		}

		// 插件关着时用不了
		_, err = s.Topup(ctx, cat, codes[0])
		wantErr(t, err, forum.ErrNotFound)
		if err := s.SetPlugin(ctx, admin, forum.PluginTopup, true); err != nil {
			t.Fatal(err)
		}

		// 抄得乱一点也认：小写、空格、没有横线
		messy := " " + strings.ToLower(strings.ReplaceAll(codes[0], "-", " ")) + "\n"
		n, err := s.Topup(ctx, cat, messy)
		if err != nil || n != 300 || cat.Coins != had+300 || reload(t, s, cat).Coins != had+300 {
			t.Fatal(n, cat.Coins, err)
		}
		logs, _, err := s.CoinLogs(ctx, cat.ID, 1)
		if err != nil || logs[0].Reason != coinlog.ReasonTopup || logs[0].Amount != 300 || logs[0].Note != "····"+codes[0][15:] {
			t.Fatal(logs[0], err)
		}
		_, err = s.Topup(ctx, cat, codes[0])
		wantErr(t, err, forum.ErrTopupMine)
		_, err = s.Topup(ctx, dog, codes[0])
		wantErr(t, err, forum.ErrTopupUsed)
		for _, bad := range []string{"", "ABCD", "AAAA-AAAA-AAAA-AAAA", strings.Repeat("A", 9999), "中文中文中"} {
			_, err = s.Topup(ctx, dog, bad)
			wantErr(t, err, forum.ErrTopupCode)
		}

		// 停用、重新启用、过期。已经用过的还是说用过了
		wantErr(t, s.SetTopupOff(ctx, cat, b.ID, true), forum.ErrForbidden)
		wantErr(t, s.SetTopupOff(ctx, admin, 9999, true), forum.ErrNotFound)
		if err := s.SetTopupOff(ctx, admin, b.ID, true); err != nil {
			t.Fatal(err)
		}
		_, err = s.Topup(ctx, dog, codes[1])
		wantErr(t, err, forum.ErrTopupOff)
		_, err = s.Topup(ctx, dog, codes[0])
		wantErr(t, err, forum.ErrTopupUsed)
		if err := s.SetTopupOff(ctx, admin, b.ID, false); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(30*24*time.Hour - time.Second)
		if _, err = s.Topup(ctx, dog, codes[1]); err != nil {
			t.Fatal("还没过期：", err)
		}
		clock = clock.Add(time.Second)
		_, err = s.Topup(ctx, dog, codes[2])
		wantErr(t, err, forum.ErrTopupOff)

		// 后台看得到谁用的，拿一个码也查得到
		rows, more, err := s.TopupBatches(ctx, 1)
		if err != nil || more || len(rows) != 1 || rows[0].Used != 2 || rows[0].Left() != forum.MaxTopupCount-2 || rows[0].By.ID != admin.ID {
			t.Fatalf("%+v %v %v", rows, more, err)
		}
		used, more, err := s.TopupUsed(ctx, b.ID, 1)
		if err != nil || more || len(used) != 2 || used[0].User.ID != dog.ID || used[1].User.ID != cat.ID {
			t.Fatalf("%+v %v %v", used, more, err)
		}
		use, of, err := s.FindTopup(ctx, messy)
		if err != nil || use.User.ID != cat.ID || of.ID != b.ID {
			t.Fatal(use, of, err)
		}
		if use, _, err = s.FindTopup(ctx, codes[2]); err != nil || use.User != nil || use.UsedAt != nil {
			t.Fatal(use, err)
		}
		_, _, err = s.FindTopup(ctx, "nope")
		wantErr(t, err, forum.ErrTopupCode)

		// 有人用过的一批不能删，剩下的码也都还在；没人用过的能删
		wantErr(t, s.DeleteTopupBatch(ctx, admin, b.ID), forum.ErrTopupKeep)
		if codes, err = s.TopupFresh(ctx, b.ID); err != nil || len(codes) != forum.MaxTopupCount-2 {
			t.Fatal(len(codes), err)
		}
		b2, err := s.NewTopupBatch(ctx, admin, forum.TopupInput{Amount: 5, Count: 2})
		if err != nil || b2.ExpiresAt != nil {
			t.Fatal(b2, err)
		}
		gone, _ := s.TopupFresh(ctx, b2.ID)
		wantErr(t, s.DeleteTopupBatch(ctx, cat, b2.ID), forum.ErrForbidden)
		if err := s.DeleteTopupBatch(ctx, admin, b2.ID); err != nil {
			t.Fatal(err)
		}
		wantErr(t, s.DeleteTopupBatch(ctx, admin, b2.ID), forum.ErrNotFound)
		_, err = s.Topup(ctx, dog, gone[0])
		wantErr(t, err, forum.ErrTopupCode)

		// 注销的人用过的码不能再用，后台说是注销的人
		if err := s.DeleteAccount(ctx, dog, dog.Username, "password123"); err != nil {
			t.Fatal(err)
		}
		used, _, err = s.TopupUsed(ctx, b.ID, 1)
		if err != nil || !forum.IsDeleted(used[0].User) {
			t.Fatal(used, err)
		}
		_, err = s.Topup(ctx, cat, forum.FormatTopup(used[0].Code))
		wantErr(t, err, forum.ErrTopupUsed)
	})
}

// 好多人同时输同一个码，只有一个到账；同时停用、删除也不会多给。
func TestTopupRace(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		if err := s.SetPlugin(ctx, admin, forum.PluginTopup, true); err != nil {
			t.Fatal(err)
		}
		us := make([]*ent.User, 8)
		before := 0
		for i := range us {
			us[i] = register(t, s, "会员"+string(rune('甲'+i)))
			before += reload(t, s, us[i]).Coins
		}
		b, err := s.NewTopupBatch(ctx, admin, forum.TopupInput{Amount: 100, Count: 3})
		if err != nil {
			t.Fatal(err)
		}
		codes, _ := s.TopupFresh(ctx, b.ID)
		var wg sync.WaitGroup
		var ok atomic.Int64
		for _, u := range us {
			for _, c := range codes {
				wg.Go(func() {
					me := *u
					switch _, err := s.Topup(ctx, &me, c); {
					case err == nil:
						ok.Add(1)
					case !errors.Is(err, forum.ErrTopupUsed) && !errors.Is(err, forum.ErrTopupMine) && !errors.Is(err, forum.ErrTopupCode):
						t.Error(err)
					}
				})
			}
		}
		wg.Go(func() {
			if err := s.DeleteTopupBatch(ctx, admin, b.ID); err != nil && !errors.Is(err, forum.ErrTopupKeep) {
				t.Error(err)
			}
		})
		wg.Wait()
		after := 0
		for _, u := range us {
			after += reload(t, s, u).Coins
		}
		if after-before != int(ok.Load())*100 || ok.Load() > 3 {
			t.Fatalf("到账 %d，成功 %d 次", after-before, ok.Load())
		}
	})
}

// 星砂能买以后，竞猜停了：不能发、不能再押，押过的照常开奖。
func TestTopupStopsWagers(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		admin, b := setup(t, s)
		op, cat, dog := register(t, s, "楼主"), register(t, s, "阿猫"), register(t, s, "阿狗")
		give(t, s, admin, 100, cat, dog)
		th := newWager(t, s, op, b.ID, time.Hour, "甲", "乙")
		wv, err := s.Wager(ctx, th, cat)
		if err != nil || !wv.CanBet {
			t.Fatal(wv, err)
		}
		if _, err := s.Bet(ctx, cat, th.ID, wv.Options[0].ID, 10); err != nil {
			t.Fatal(err)
		}

		// 送审的竞猜帖：停用以后放行，帖子发出去，竞猜不要了
		if _, err := s.SetReviewSettings(ctx, admin, forum.ReviewSettings{Mode: forum.ReviewAll}); err != nil {
			t.Fatal(err)
		}
		in := forum.ThreadInput{BoardID: b.ID, Title: "再猜一个", Body: "来押", Wager: &forum.WagerInput{Options: []string{"甲", "乙"}, Closes: clock.Add(48 * time.Hour).Format(wagerForm)}}
		_, err = s.CreateThreadIn(ctx, dog, in)
		h := held(t, err)

		if err := s.SetPlugin(ctx, admin, forum.PluginTopup, true); err != nil {
			t.Fatal(err)
		}
		ap, err := s.Approve(ctx, admin, h.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := s.Thread(ctx, ap.ThreadID); err != nil || got.IsWager {
			t.Fatal("放行的不该再是竞猜帖：", got, err)
		}
		in.Wager = &forum.WagerInput{Options: []string{"甲", "乙"}, Closes: clock.Add(48 * time.Hour).Format(wagerForm)}
		_, err = s.CreateThreadIn(ctx, dog, in)
		var fe forum.FormError
		if !errors.As(err, &fe) || fe["wager_options"] != "err.wager_off" {
			t.Fatal(err)
		}

		if wv, err = s.Wager(ctx, th, dog); err != nil || wv.Taking || wv.CanBet || !wv.Stopped {
			t.Fatalf("%+v %v", wv, err)
		}
		_, err = s.Bet(ctx, dog, th.ID, wv.Options[1].ID, 10)
		wantErr(t, err, forum.ErrWagerOff)

		clock = clock.Add(2 * time.Hour)
		if err := s.SettleWager(ctx, op, th.ID, wv.Options[0].ID); err != nil {
			t.Fatal(err)
		}
		if got := reload(t, s, cat).Coins; got != cat.Coins+10 {
			t.Errorf("押中的还有 %d，押之前 %d", got, cat.Coins+10)
		}

		// 关掉以后又能发
		if err := s.SetPlugin(ctx, admin, forum.PluginTopup, false); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetReviewSettings(ctx, admin, forum.ReviewSettings{Mode: forum.ReviewOff, Posts: forum.ReviewPostsDefault}); err != nil {
			t.Fatal(err)
		}
		if again := newWager(t, s, op, b.ID, time.Hour, "甲", "乙"); !again.IsWager {
			t.Error("关掉以后还是发不了竞猜帖")
		}
	})
}
