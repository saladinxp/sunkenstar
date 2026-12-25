package forum_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// slowErrOf 是被慢速模式挡下来时说的话（键和要等多久），没挡时是空的。
func slowErrOf(t *testing.T, err error) string {
	t.Helper()
	var fe forum.FormError
	if err == nil {
		return ""
	}
	if !errors.As(err, &fe) || !strings.HasPrefix(fe["body"], "err.slow_") {
		t.Fatalf("应该是慢速模式的错误：%v", err)
	}
	return strings.ReplaceAll(strings.TrimPrefix(fe["body"], "err.slow_"), "\x1f", " ")
}

func TestSlowMode(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		now := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
		s.Now, s.Loc = func() time.Time { return now }, time.UTC
		pass := func(d time.Duration) { now = now.Add(d) }
		th, err := s.CreateThread(ctx, alice, b.ID, "豆腐脑甜的咸的", "来吵")
		if err != nil {
			t.Fatal(err)
		}
		other, err := s.CreateThread(ctx, alice, b.ID, "别的帖子", "如题")
		if err != nil {
			t.Fatal(err)
		}
		reply := func(u *ent.User) string {
			_, err := s.Reply(ctx, u, th.ID, "咸的", 0)
			return slowErrOf(t, err)
		}
		set := func(min int, until time.Time) {
			t.Helper()
			if _, err := s.SetSlow(ctx, admin, th.ID, min, until); err != nil {
				t.Fatal(err)
			}
		}

		// 没开时随便回；普通人开不了。
		if reply(bob) != "" || reply(bob) != "" {
			t.Fatal("没开慢速模式，不该拦")
		}
		_, err = s.SetSlow(ctx, alice, th.ID, 10, time.Time{})
		wantErr(t, err, forum.ErrForbidden)
		for _, n := range []int{-1, forum.MaxSlow + 1} {
			if _, err := s.SetSlow(ctx, admin, th.ID, n, time.Time{}); err == nil {
				t.Fatalf("%d 分钟不该让设", n)
			}
		}
		if _, err := s.SetSlow(ctx, admin, th.ID, 10, now.Add(-time.Hour)); err == nil {
			t.Fatal("开到过去的时间不该让设")
		}

		// 开了：从最后一条算起，刚才那条也算。楼主没回过帖（1 楼不算），能回；版主不受限制；别的帖子不管。
		set(10, time.Time{})
		if got := reply(bob); got != "min 10" {
			t.Fatalf("刚回过，还要等 10 分钟：%q", got)
		}
		if got := reply(alice); got != "" {
			t.Fatalf("楼主还没回过帖，不该拦：%q", got)
		}
		if reply(admin) != "" || reply(admin) != "" {
			t.Fatal("版主不受限制")
		}
		if _, err := s.Reply(ctx, bob, other.ID, "别的帖子", 0); err != nil {
			t.Fatal(err)
		}
		pass(8*time.Minute + 30*time.Second)
		if got := reply(bob); got != "sec 90" {
			t.Fatalf("还要等 90 秒：%q", got)
		}
		pass(90 * time.Second)
		if got := reply(bob); got != "" {
			t.Fatalf("到时间了：%q", got)
		}

		// 楼中楼也算一条，两边一起算；删掉的还是算。
		pass(10 * time.Minute)
		posts := postsOf(t, s, th.ID)
		cm, err := s.AddComment(ctx, bob, posts[0].ID, "咸的", 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := reply(bob); got != "min 10" {
			t.Fatalf("发过楼中楼，还要等：%q", got)
		}
		_, err = s.AddComment(ctx, bob, posts[0].ID, "就是咸的", 0)
		if got := slowErrOf(t, err); got != "min 10" {
			t.Fatalf("楼中楼也要等：%q", got)
		}
		if _, err := s.DeleteComment(ctx, bob, cm.ID); err != nil {
			t.Fatal(err)
		}
		if got := reply(bob); got != "min 10" {
			t.Fatalf("删了再发也要等：%q", got)
		}

		// 页面上说的和真的拦的一样。
		cur := func() *ent.Thread {
			got, err := s.ThreadFor(ctx, th.ID, bob)
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		if p, err := s.PaceOf(ctx, bob, cur()); err != nil || p.Gap != 10*time.Minute || p.Left != 10*time.Minute || !p.Until.IsZero() {
			t.Fatalf("%+v %v", p, err)
		}
		if p, _ := s.PaceOf(ctx, admin, cur()); p.Gap == 0 || p.Left != 0 {
			t.Fatalf("版主不用等：%+v", p)
		}
		if p, _ := s.PaceOf(ctx, nil, cur()); p.Gap == 0 || p.Left != 0 {
			t.Fatalf("没登录：%+v", p)
		}

		// 改长了马上按新的算；要等很久时说几个小时。
		set(720, now.Add(24*time.Hour))
		pass(time.Minute)
		if got := reply(bob); got != "hour 12" {
			t.Fatalf("还要等 12 个小时：%q", got)
		}
		// 一样的再存一次，不多记日志。
		n := len(logs(t, s))
		set(720, now.Add(24*time.Hour-time.Minute))
		if len(logs(t, s)) != n {
			t.Fatal("没改东西，不该记日志")
		}
		if l := logs(t, s)[0]; l.Action != modlog.ActionThreadSlow || *l.ThreadID != th.ID || l.Detail != "720 2026-12-02 04:20" {
			t.Fatalf("%+v", l)
		}
		// 过了定好的时间自己就关了。
		pass(24 * time.Hour)
		if reply(bob) != "" || reply(bob) != "" || forum.SlowGap(cur(), now) != 0 {
			t.Fatal("过了时间应该关了")
		}
		set(0, time.Time{})
		if len(logs(t, s)) != n {
			t.Fatal("本来就关了，不该记日志")
		}
		set(1, time.Time{})
		set(0, time.Time{})
		if l := logs(t, s)[0]; l.Action != modlog.ActionThreadSlowOff || reply(bob) != "" {
			t.Fatalf("%+v", l)
		}
	})
}

// TestSlowModeRace 一个人同时交好几条，只过一条。
func TestSlowModeRace(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		bob := register(t, s, "bob")
		th, err := s.CreateThread(ctx, admin, b.ID, "慢慢说", "如题")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetSlow(ctx, admin, th.ID, 5, time.Time{}); err != nil {
			t.Fatal(err)
		}
		first := postsOf(t, s, th.ID)[0].ID
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Go(func() {
				if i%2 == 0 {
					_, errs[i] = s.Reply(ctx, bob, th.ID, "抢着说", 0)
				} else {
					_, errs[i] = s.AddComment(ctx, bob, first, "抢着说", 0)
				}
			})
		}
		wg.Wait()
		ok := 0
		for _, err := range errs {
			if slowErrOf(t, err) == "" {
				ok++
			}
		}
		if ok != 1 {
			t.Fatalf("过了 %d 条，应该只有 1 条", ok)
		}
	})
}

// TestSlowModeHeld 等审核的也算一条；通过的时候不再拦。
func TestSlowModeHeld(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		bob := register(t, s, "bob")
		now := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		th, err := s.CreateThread(ctx, admin, b.ID, "慢慢说", "如题")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetSlow(ctx, admin, th.ID, 10, time.Time{}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetReviewSettings(ctx, admin, forum.ReviewSettings{Mode: forum.ReviewAll}); err != nil {
			t.Fatal(err)
		}
		var held *forum.HeldError
		if _, err := s.Reply(ctx, bob, th.ID, "第一条", 0); !errors.As(err, &held) {
			t.Fatalf("应该压下来：%v", err)
		}
		_, err = s.Reply(ctx, bob, th.ID, "第二条", 0)
		if got := slowErrOf(t, err); got != "min 10" {
			t.Fatalf("等审核的也算：%q", got)
		}
		_, err = s.AddComment(ctx, bob, postsOf(t, s, th.ID)[0].ID, "楼中楼", 0)
		if got := slowErrOf(t, err); got != "min 10" {
			t.Fatalf("楼中楼一样：%q", got)
		}
		now = now.Add(11 * time.Minute)
		var second *forum.HeldError
		if _, err := s.Reply(ctx, bob, th.ID, "第二条", 0); !errors.As(err, &second) {
			t.Fatalf("到时间了，应该压下来：%v", err)
		}
		for _, h := range []*forum.HeldError{held, second} {
			if _, err := s.Approve(ctx, admin, h.Item.ID); err != nil {
				t.Fatalf("通过时不该拦：%v", err)
			}
		}
	})
}

func TestTimedLock(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob, mod := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "mod")
		if _, err := s.SetRole(ctx, admin, mod.ID, user.RoleModerator); err != nil {
			t.Fatal(err)
		}
		mod, _ = s.UserByName(ctx, "mod")
		now := time.Date(2026, 12, 1, 4, 0, 20, 0, time.UTC)
		s.Now, s.Loc = func() time.Time { return now }, time.FixedZone("", 8*3600)
		mk := func(title string) *ent.Thread {
			t.Helper()
			th, err := s.CreateThread(ctx, alice, b.ID, title, "如题")
			if err != nil {
				t.Fatal(err)
			}
			return th
		}
		turn := func(want int) {
			t.Helper()
			if n, err := s.TurnLocks(ctx); err != nil || n != want {
				t.Fatalf("动了 %d 个，应该是 %d 个：%v", n, want, err)
			}
		}
		th := mk("活动报名")
		before := threadNow(t, s, th.ID).UpdatedAt

		_, err := s.LockAt(ctx, alice, th.ID, now.Add(time.Hour))
		wantErr(t, err, forum.ErrForbidden)
		for _, at := range []time.Time{{}, now, now.Add(30 * time.Second), now.Add(-time.Hour), now.AddDate(2, 0, 0)} {
			if _, err := s.LockAt(ctx, mod, th.ID, at); err == nil {
				t.Fatalf("%v 不该让定", at)
			}
		}
		if _, err := s.LockAt(ctx, mod, th.ID, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if l := logs(t, s)[0]; l.Action != modlog.ActionThreadTimer || l.ActorID != mod.ID || l.Detail != "lock 2026-12-01 13:00" {
			t.Fatalf("%+v", l)
		}
		// 时间收成整分钟，没到不动。
		now = now.Add(59 * time.Minute)
		turn(0)
		if _, err := s.Reply(ctx, bob, th.ID, "赶上了", 0); err != nil {
			t.Fatal(err)
		}
		now = time.Date(2026, 12, 1, 5, 0, 0, 0, time.UTC)
		turn(1)
		turn(0)
		got := threadNow(t, s, th.ID)
		if !got.Locked || got.TurnAt != nil || got.TurnBy != nil || got.UpdatedAt.Before(before) {
			t.Fatalf("应该锁上了：%+v", got)
		}
		_, err = s.Reply(ctx, bob, th.ID, "来晚了", 0)
		wantErr(t, err, forum.ErrLocked)
		if l := logs(t, s)[0]; l.Action != modlog.ActionThreadAutoLock || l.ActorID != mod.ID || *l.ThreadID != th.ID {
			t.Fatalf("%+v", l)
		}
		if _, err := s.LockAt(ctx, mod, th.ID, now.Add(time.Hour)); err == nil {
			t.Fatal("已经锁着的不能再定锁上的时间")
		}

		// 现在就锁，到时候解开。
		hot := mk("吵起来了")
		if _, err := s.LockUntil(ctx, admin, hot.ID, now.Add(3*time.Hour)); err != nil {
			t.Fatal(err)
		}
		_, err = s.Reply(ctx, bob, hot.ID, "再说一句", 0)
		wantErr(t, err, forum.ErrLocked)
		now = now.Add(3 * time.Hour)
		turn(1)
		if _, err := s.Reply(ctx, bob, hot.ID, "冷静了", 0); err != nil {
			t.Fatal(err)
		}
		if l := logs(t, s)[0]; l.Action != modlog.ActionThreadAutoUnlock {
			t.Fatalf("%+v", l)
		}

		// 自己动手锁了又解开，定好的时间作废；取消了也不动；一样的再定一次不多记日志。
		a, c := mk("自己动手"), mk("取消了")
		for _, id := range []int{a.ID, c.ID} {
			if _, err := s.LockAt(ctx, admin, id, now.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
		n := len(logs(t, s))
		if _, err := s.LockAt(ctx, mod, c.ID, now.Add(time.Hour)); err != nil || len(logs(t, s)) != n {
			t.Fatalf("没改东西，不该记日志：%v", err)
		}
		for _, on := range []bool{true, false} {
			if _, err := s.SetLocked(ctx, admin, a.ID, on); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.ClearTurn(ctx, admin, c.ID); err != nil {
			t.Fatal(err)
		}
		if l := logs(t, s)[0]; l.Action != modlog.ActionThreadTimerOff {
			t.Fatalf("%+v", l)
		}
		// 删掉的先不动，恢复以后补上。
		gone := mk("删掉的")
		if _, err := s.LockAt(ctx, admin, gone.ID, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteThread(ctx, admin, gone.ID, ""); err != nil {
			t.Fatal(err)
		}
		now = now.Add(2 * time.Hour)
		turn(0)
		if threadNow(t, s, a.ID).Locked || threadNow(t, s, c.ID).Locked {
			t.Fatal("作废了、取消了的不该锁")
		}
		if _, err := s.RestoreThread(ctx, admin, gone.ID); err != nil {
			t.Fatal(err)
		}
		turn(1)
		if !threadNow(t, s, gone.ID).Locked {
			t.Fatal("恢复以后应该锁上")
		}
	})
}
