package forum_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/footprint"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

type sameWorld struct {
	t    *testing.T
	s    *forum.Service
	now  time.Time
	must func(error)
}

func newSameWorld(t *testing.T, s *forum.Service) *sameWorld {
	w := &sameWorld{t: t, s: s, now: time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)}
	s.Now = func() time.Time { return w.now }
	w.must = func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func (w *sameWorld) step(u *ent.User, browser, ip string) {
	w.t.Helper()
	w.must(w.s.Step(context.Background(), u.ID, browser, ip))
}

// 记脚印：同一个人同一天只有一行；换人、换网络、换天才加；IP 不存原文；内网地址不算；关掉以后不记，记过的也删掉。
func TestSameSteps(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		w := newSameWorld(t, s)
		admin, _ := setup(t, s)
		a, b := register(t, s, "alice"), register(t, s, "bob")
		count := func() int { return s.DB().Footprint.Query().CountX(ctx) }
		w.step(a, "b1", "203.0.113.5")
		w.now = w.now.Add(20 * time.Minute)
		w.step(a, "b1", "203.0.113.5")
		if n := count(); n != 1 {
			t.Fatalf("同一天同一个人记了 %d 行", n)
		}
		f := s.DB().Footprint.Query().OnlyX(ctx)
		if !f.LastAt.Equal(w.now) || len(f.IP) != 32 || len(f.Browser) != 32 || f.Browser == "b1" {
			t.Errorf("脚印 %+v", f)
		}
		w.step(a, "b1", "2001:db8:1:2:aaaa::1") // 换了网络
		w.step(a, "b1", "2001:db8:1:2:bbbb::9") // 同一个 /64
		if n := count(); n != 2 {
			t.Errorf("IPv6 没按前 64 位算：%d 行", n)
		}
		w.step(b, "b1", "2001:db8:1:2::1") // 换了人
		w.now = w.now.Add(24 * time.Hour)
		w.step(b, "b1", "2001:db8:1:2::1") // 换了天
		w.step(b, "", "2001:db8:1:2::1")   // 没有编号的不记
		if n := count(); n != 4 {
			t.Errorf("一共 %d 行，应该是 4", n)
		}
		for i, ip := range []string{"127.0.0.1", "10.0.0.3", "192.168.1.2", "fe80::1", "", "x"} {
			w.step(a, fmt.Sprint("in", i), ip)
		}
		if n := s.DB().Footprint.Query().Where(footprint.IP("")).CountX(ctx); n != 6 {
			t.Errorf("内网地址存了：%d", n)
		}

		w.now = w.now.AddDate(0, 0, forum.SameDays) // 头一天的过期了
		if n, err := s.CleanupSame(ctx); err != nil || n != 3 {
			t.Errorf("清理了 %d %v", n, err)
		}

		wantErr(t, s.SetSameSet(ctx, a, forum.SameSet{}), forum.ErrForbidden)
		w.must(s.SetSameSet(ctx, admin, forum.SameSet{Users: true}))
		if set, _ := s.SameSet(ctx); set.On || set.Users || count() != 0 {
			t.Errorf("关掉以后 %+v，还有 %d 行", set, count())
		}
		w.step(a, "b1", "203.0.113.5")
		if count() != 0 {
			t.Error("关掉了还记")
		}
		w.must(s.SetSameSet(ctx, admin, forum.SameDefault))
		w.step(a, "b1", "203.0.113.5")
		if count() != 1 {
			t.Error("重新打开以后没记")
		}
	})
}

// 普通用户查：谁能查谁、像不像、次数、版主的结论。
func TestAskSame(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		w := newSameWorld(t, s)
		admin, board := setup(t, s)
		me, a, b, c, d := register(t, s, "me"), register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol"), register(t, s, "dave")
		mod := register(t, s, "modo")
		w.must(s.DB().User.UpdateOneID(mod.ID).SetRole(user.RoleModerator).Exec(ctx))
		mod = reload(t, s, mod)

		ask := func(x, y string) *forum.SameAnswer {
			t.Helper()
			r, err := s.AskSame(ctx, me, x, y)
			w.must(err)
			return r
		}
		fails := func(x, y, field, key string) {
			t.Helper()
			_, err := s.AskSame(ctx, me, x, y)
			formErr(t, err, field, key)
		}
		_, err := s.AskSame(ctx, nil, "alice", "bob")
		wantErr(t, err, forum.ErrLogin)
		fails("", "bob", "a", "err.same_name")
		fails("alice", "nobody", "b", "err.same_missing")
		fails("alice", "ALICE", "b", "err.same_twice")
		fails("me", "alice", "a", "err.same_self")
		fails("alice", "modo", "b", "err.same_staff")
		fails("alice", "tester", "b", "err.same_staff")
		fails("alice", "bob", "form", "err.same_stranger")
		if n, err := s.ChecksLeft(ctx, me.ID); err != nil || n != forum.SameChecks {
			t.Errorf("没查成的不算次数：还剩 %d %v", n, err)
		}

		// 匿名主题里的不能当理由。
		anon := setAccess(t, s, board, forum.BoardInput{})
		w.must(s.DB().Board.UpdateOneID(anon.ID).SetAnonymous(true).Exec(ctx))
		th, err := s.CreateThread(ctx, a, board.ID, "匿名的", "x")
		w.must(err)
		_, err = s.Reply(ctx, b, th.ID, "y", 0)
		w.must(err)
		fails("alice", "bob", "form", "err.same_stranger")
		w.must(s.DB().Board.UpdateOneID(anon.ID).SetAnonymous(false).Exec(ctx))

		th, err = s.CreateThread(ctx, a, board.ID, "出显卡", "先付款")
		w.must(err)
		p, err := s.Reply(ctx, c, th.ID, "靠谱", 0)
		w.must(err)
		_, err = s.AddComment(ctx, b, p.ID, "我也买过", 0)
		w.must(err)
		if r := ask("alice", "bob"); r.Level != forum.SameNone || r.No || r.Sure || r.Left != forum.SameChecks-1 {
			t.Errorf("什么都没记过：%+v", r)
		}

		// 同一个浏览器：很像。
		w.step(a, "home", "203.0.113.5")
		w.now = w.now.Add(20 * time.Minute)
		w.step(b, "home", "203.0.113.5")
		if r := ask("bob", "alice"); r.Level != forum.SameLikely || r.Left != forum.SameChecks-1 { // 同一对不另外算
			t.Errorf("同一个浏览器：%+v", r)
		}
		// 三天用同一个网络、人不多：有点像。
		for i := range 3 {
			w.now = w.now.Add(24 * time.Hour)
			w.step(a, "phone-a", "198.51.100.7")
			w.step(c, "phone-c", "198.51.100.7")
			if i == 1 {
				if r := ask("alice", "carol"); r.Level != forum.SameNone {
					t.Errorf("才两天：%+v", r)
				}
			}
		}
		if r := ask("alice", "carol"); r.Level != forum.SameMaybe {
			t.Errorf("三天用同一个网络：%+v", r)
		}
		// 那个网络上人多了就不算。
		for i := range forum.NetMax {
			w.step(register(t, s, fmt.Sprint("net", i)), fmt.Sprint("n", i), "198.51.100.7")
		}
		if r := ask("alice", "carol"); r.Level != forum.SameNone {
			t.Errorf("网络上人多：%+v", r)
		}
		// 公用电脑上的不算。
		for i := range forum.SharedMax {
			w.step(register(t, s, fmt.Sprint("pub", i)), "cafe", "203.0.113.200")
		}
		w.step(a, "cafe", "203.0.113.200")
		w.step(d, "cafe", "203.0.113.200")
		_, err = s.Reply(ctx, d, th.ID, "路过", 0)
		w.must(err)
		if r := ask("alice", "dave"); r.Level != forum.SameNone {
			t.Errorf("公用电脑：%+v", r)
		}

		// 版主的结论。
		wantErr(t, s.DecideSame(ctx, me, "alice", "bob", forum.SameNo, false), forum.ErrForbidden)
		wantErr(t, s.DecideSame(ctx, mod, "alice", "tester", forum.SameNo, false), forum.ErrForbidden)
		w.must(s.DecideSame(ctx, mod, "bob", "alice", forum.SameNo, true))
		if r := ask("alice", "bob"); r.Level != forum.SameNone || !r.No || r.Sure {
			t.Errorf("版主说不是：%+v", r)
		}
		w.must(s.DecideSame(ctx, mod, "alice", "dave", forum.SameYes, true))
		if r := ask("alice", "dave"); r.Level != forum.SameLikely || !r.Sure {
			t.Errorf("版主说是：%+v", r)
		}
		tags, err := s.SameTags(ctx, []int{d.ID, b.ID})
		if err != nil || len(tags[d.ID]) != 1 || tags[d.ID][0].ID != a.ID || len(tags[b.ID]) != 0 {
			t.Errorf("标 %v %v", tags, err)
		}
		w.must(s.DecideSame(ctx, admin, "alice", "dave", forum.SameYes, false)) // 不公开了
		if r := ask("alice", "dave"); r.Level != forum.SameLikely || r.Sure {
			t.Errorf("不公开：%+v", r)
		}
		if tags, _ := s.SameTags(ctx, []int{d.ID}); len(tags) != 0 {
			t.Errorf("不公开的还标着 %v", tags)
		}
		w.must(s.DecideSame(ctx, admin, "alice", "dave", forum.SameUndo, false))
		w.must(s.DecideSame(ctx, admin, "alice", "bob", forum.SameUndo, false))
		w.must(s.DecideSame(ctx, admin, "alice", "bob", forum.SameUndo, false)) // 已经收回了
		if r := ask("alice", "bob"); r.Level != forum.SameLikely || r.No {
			t.Errorf("收回结论：%+v", r)
		}
		if n := s.DB().ModLog.Query().Where(modlog.TargetUserID(a.ID)).CountX(ctx); n != 5 {
			t.Errorf("日志 %d 条", n)
		}

		// 两个都给自己发过私信的也能查；自己发过去、对方没回的不行，只有一个发过的也不行（不然能拿他和全站的人挨个比）。
		e1, e2 := register(t, s, "erin"), register(t, s, "frank")
		fails("erin", "frank", "form", "err.same_stranger")
		_, _, err = s.SendMessage(ctx, me, e1, "在吗")
		w.must(err)
		fails("erin", "frank", "form", "err.same_stranger")
		_, _, err = s.SendMessage(ctx, e1, me, "显卡还有，先付款")
		w.must(err)
		fails("erin", "frank", "form", "err.same_stranger")
		_, _, err = s.SendMessage(ctx, me, e2, "在吗")
		w.must(err)
		_, _, err = s.SendMessage(ctx, e2, me, "他人很靠谱")
		w.must(err)
		w.step(e1, "ef", "203.0.113.77")
		w.step(e2, "ef", "203.0.113.77")
		if r := ask("erin", "frank"); r.Level != forum.SameLikely {
			t.Errorf("私信过的：%+v", r)
		}

		// 一个给自己发过私信、一个在交易版块里说过话，也算都有来往。
		g := register(t, s, "grace")
		shop := setAccess(t, s, board, forum.BoardInput{})
		_, err = s.Reply(ctx, g, th.ID, "收显卡", 0)
		w.must(err)
		fails("erin", "grace", "form", "err.same_stranger")
		w.must(s.DB().Board.UpdateOneID(shop.ID).SetTrade(true).Exec(ctx))
		if r := ask("erin", "grace"); r.Level != forum.SameNone {
			t.Errorf("一个私信、一个交易版块：%+v", r)
		}
		w.must(s.DB().Board.UpdateOneID(shop.ID).SetTrade(false).Exec(ctx))

		// 查满了。
		for _, u := range s.DB().User.Query().Where(user.Or(user.UsernameHasPrefix("pub"), user.UsernameIn("net0", "erin"))).AllX(ctx) {
			_, err = s.Reply(ctx, u, th.ID, "路过", 0)
			w.must(err)
		}
		for i := 0; ; i++ {
			left, err := s.ChecksLeft(ctx, me.ID)
			w.must(err)
			if left == 0 {
				break
			}
			ask("erin", fmt.Sprint("pub", i))
		}
		if r := ask("alice", "bob"); r.Left != 0 { // 查过的还能再看
			t.Errorf("查满以后再看：%+v", r)
		}
		_, err = s.AskSame(ctx, me, "erin", "net0")
		wantErr(t, err, forum.ErrSameLimit)
		w.now = w.now.Add(24 * time.Hour)
		if r := ask("erin", "net0"); r.Left != forum.SameChecks-1 {
			t.Errorf("第二天：%+v", r)
		}

		w.must(s.SetSameSet(ctx, admin, forum.SameSet{On: true}))
		_, err = s.AskSame(ctx, me, "alice", "bob")
		wantErr(t, err, forum.ErrSameOff)
		if _, err := s.SameEvidence(ctx, mod, "alice", "bob"); err != nil {
			t.Errorf("只关普通用户的，版主还能查：%v", err)
		}
	})
}

// 帖子里有没有托，版主看凭什么说像。
func TestShillsAndEvidence(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		w := newSameWorld(t, s)
		admin, board := setup(t, s)
		me, a, b, c := register(t, s, "me"), register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")
		th, err := s.CreateThread(ctx, a, board.ID, "出显卡", "先付款")
		w.must(err)
		get := func() *ent.Thread {
			t.Helper()
			x, err := s.ThreadFor(ctx, th.ID, me)
			w.must(err)
			return x
		}
		if s.CanAskShills(ctx, me, get()) {
			t.Error("还没人回过")
		}
		_, err = s.Reply(ctx, c, th.ID, "有图吗", 0)
		w.must(err)
		p, err := s.Reply(ctx, b, th.ID, "买过，靠谱", 0)
		w.must(err)
		_, err = s.AddComment(ctx, b, p.ID, "当天发货", 0)
		w.must(err)
		for who, want := range map[*ent.User]bool{me: true, a: false, nil: false, b: true} {
			if s.CanAskShills(ctx, who, get()) != want {
				t.Errorf("能不能查不对：%v", who)
			}
		}
		r, err := s.AskShills(ctx, me, get())
		if err != nil || len(r.List) != 0 || r.Left != forum.SameChecks-1 {
			t.Errorf("什么都没记过：%+v %v", r, err)
		}
		w.step(a, "home", "203.0.113.5")
		w.now = w.now.Add(20 * time.Minute)
		w.step(b, "home", "203.0.113.5")
		w.now = w.now.Add(2 * time.Minute)
		w.step(a, "home", "203.0.113.5")
		r, err = s.AskShills(ctx, me, get())
		if err != nil || len(r.List) != 1 || r.List[0].User.ID != b.ID || r.List[0].Times != 2 || r.List[0].Floor != 3 || r.List[0].Level != forum.SameLikely || r.Left != forum.SameChecks-1 {
			t.Errorf("有托：%+v %v", r, err)
		}

		_, err = s.SameEvidence(ctx, me, "alice", "bob")
		wantErr(t, err, forum.ErrForbidden)
		e, err := s.SameEvidence(ctx, admin, "bob", "alice")
		w.must(err)
		if e.Level != forum.SameLikely || e.Browsers != 1 || e.Switches != 2 || e.Fastest != 2*time.Minute || e.Shared != 2 || e.Public || e.Talks != 1 || len(e.Threads) != 1 || e.NetDays != 1 {
			t.Errorf("凭什么：%+v", e)
		}
		ms, err := s.MatesOf(ctx, admin, reload(t, s, a))
		if err != nil || len(ms) != 1 || ms[0].User.ID != b.ID {
			t.Errorf("还有别的号：%+v %v", ms, err)
		}
		_, err = s.MatesOf(ctx, me, a)
		wantErr(t, err, forum.ErrForbidden)

		// 注销了的不再出现。
		w.must(s.DeleteAccount(ctx, b, "bob", "password123"))
		if r, err := s.AskShills(ctx, me, get()); err != nil || len(r.List) != 0 {
			t.Errorf("注销以后：%+v %v", r, err)
		}
		if n := s.DB().Footprint.Query().Where(footprint.UserID(b.ID)).CountX(ctx); n != 0 {
			t.Errorf("注销以后脚印还有 %d 行", n)
		}
	})
}

// 交易版块：楼主还有别的号在交易版块说过话就提醒，不凭网络，看不到的版块不说。
func TestTradeWatch(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		w := newSameWorld(t, s)
		admin, trade := setup(t, s)
		boards, _ := s.Boards(ctx)
		other := boards[1]
		me, a, b, c := register(t, s, "me"), register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")
		th, err := s.CreateThread(ctx, a, trade.ID, "出 4070 显卡", "1500")
		w.must(err)
		look := func() *forum.TradeWatch {
			t.Helper()
			x, err := s.ThreadFor(ctx, th.ID, me)
			w.must(err)
			r, err := s.TradeWatch(ctx, x, me)
			w.must(err)
			return r
		}
		if look() != nil {
			t.Error("不是交易版块")
		}
		w.must(s.DB().Board.UpdateOneID(trade.ID).SetTrade(true).Exec(ctx))
		if r := look(); r == nil || len(r.Others) != 0 || !r.New || r.Days != 0 || !r.First {
			t.Errorf("新来的：%+v", r)
		}
		w.now = w.now.AddDate(0, 0, forum.TradeNew)
		if r := look(); r.New {
			t.Errorf("注册满 %d 天了：%+v", forum.TradeNew, r)
		}
		w.step(a, "home", "203.0.113.5")
		w.step(b, "home", "203.0.113.5")
		for range 3 { // 只是网络一样的不提醒
			w.step(a, "home", "203.0.113.5")
			w.step(c, "carols", "203.0.113.5")
			w.now = w.now.Add(24 * time.Hour)
		}
		_, err = s.CreateThread(ctx, c, trade.ID, "收显卡", "x")
		w.must(err)
		_, err = s.CreateThread(ctx, b, other.ID, "今天吃什么", "x") // 不是交易版块里的
		w.must(err)
		if r := look(); len(r.Others) != 0 {
			t.Errorf("另一个号没在交易版块说过话：%+v", r.Others)
		}
		buy, err := s.CreateThread(ctx, b, trade.ID, "高价收 4070", "2200")
		w.must(err)
		r := look()
		if len(r.Others) != 1 || r.Others[0].Thread.ID != buy.ID || r.Others[0].User.ID != b.ID || r.Others[0].Floor != 1 || r.Others[0].Here != 0 {
			t.Fatalf("该提醒：%+v", r.Others)
		}
		_, err = s.Reply(ctx, b, th.ID, "这价真香", 0)
		w.must(err)
		if r := look(); len(r.Others) != 2 || r.Others[0].Here != 1 || r.Others[1].Thread.ID != buy.ID {
			t.Errorf("就在这个帖子里说过话：%+v", r.Others)
		}

		// 那个版块我看不到：不说。
		w.must(s.DB().Board.UpdateOneID(other.ID).SetTrade(true).SetViewAccess("staff").Exec(ctx))
		w.must(s.DB().Thread.UpdateOneID(buy.ID).SetBoardID(other.ID).Exec(ctx))
		if r := look(); len(r.Others) != 1 || r.Others[0].Here == 0 {
			t.Errorf("看不到的版块：%+v", r.Others)
		}

		// 版主说不是、说是但不公开的，都不提醒。
		for _, say := range []forum.SameSay{forum.SameNo, forum.SameYes} {
			w.must(s.DecideSame(ctx, admin, "alice", "bob", say, false))
			if r := look(); len(r.Others) != 0 {
				t.Errorf("版主说 %s：%+v", say, r.Others)
			}
		}
		w.must(s.DecideSame(ctx, admin, "alice", "bob", forum.SameYes, true))
		if r := look(); len(r.Others) != 1 || !r.Others[0].Sure() {
			t.Errorf("公开了的：%+v", r.Others)
		}
		w.must(s.SetSameSet(ctx, admin, forum.SameSet{On: true}))
		if r := look(); r == nil || len(r.Others) != 0 {
			t.Errorf("关了以后：%+v", r)
		}
		if err := s.DecideSame(ctx, admin, "alice", "bob", "maybe", true); !errors.Is(err, forum.ErrNotFound) {
			t.Errorf("乱填：%v", err)
		}
	})
}
