package forum_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/appvip"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/forum"
)

func vipApp(t *testing.T, e *vipEnv, name string, most int) *ent.App {
	t.Helper()
	in := appIn(forum.ScopeVIP)
	in.Name, in.VIPCap = name, most
	_, a := newApp(t, e.s, e.admin, in)
	return a
}

func TestAppVIP(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newVIP(t, s)
		cat := register(t, s, "阿猫")
		a := vipApp(t, e, "小卖部", 100)
		give := func(days int, key string) (*ent.AppVIP, bool, error) {
			return s.AppGiveVIP(e.ctx, a, cat.ID, days, key)
		}

		x, again, err := give(30, "o1")
		if err != nil || again || x.Days != 30 || !x.Until.Equal(e.now.Add(30*vipDay)) {
			t.Fatal(x, again, err)
		}
		cat = e.left("开通", cat, 30, forum.VIPByApp)
		e.bell("开通", cat, 1)
		if n, err := s.VIPNoteApp(e.ctx, cat); err != nil || n != "小卖部" {
			t.Fatal(n, err)
		}
		// 没收到回应再来一次，只算一次；换了天数、换了人不行。
		if x, again, err = give(30, "o1"); err != nil || !again || x.Days != 30 {
			t.Fatal(x, again, err)
		}
		e.left("重发", cat, 30, forum.VIPByApp)
		_, _, err = give(31, "o1")
		wantErr(t, err, forum.ErrAppKey)
		_, _, err = s.AppGiveVIP(e.ctx, a, e.admin.ID, 30, "o1")
		wantErr(t, err, forum.ErrAppKey)

		// 每天的上限是所有人加起来的，退掉的不还回来。
		_, _, err = s.AppGiveVIP(e.ctx, a, e.admin.ID, 71, "o2")
		wantErr(t, err, forum.ErrAppVIPCap)
		if _, _, err = give(70, "o2"); err != nil {
			t.Fatal(err)
		}
		if x, _, err = s.AppTakeVIP(e.ctx, a, cat.ID, "o2"); err != nil || x.Days != -70 || !x.Until.Equal(e.now.Add(30*vipDay)) {
			t.Fatal(x, err)
		}
		cat = e.left("退掉", cat, 30, forum.VIPAppBack)
		_, _, err = give(1, "o3")
		wantErr(t, err, forum.ErrAppVIPCap)
		if x, again, err = s.AppTakeVIP(e.ctx, a, cat.ID, "o2"); err != nil || !again || x.Days != -70 {
			t.Fatal("退了两次", x, again, err)
		}
		e.left("退了两次", cat, 30, forum.VIPAppBack)
		if rows, err := s.Apps(e.ctx); err != nil || rows[0].VIPDays != 100 {
			t.Fatal(rows, err)
		}
		e.now = e.now.Add(vipDay)
		if _, _, err = give(100, "o3"); err != nil {
			t.Fatal("第二天还不能给", err)
		}

		// 参数不对的。
		for _, n := range []int{0, -1, forum.MaxShopVIPDays + 1} {
			var fe forum.FormError
			if _, _, err := give(n, "x"); !errors.As(err, &fe) || fe["days"] == "" {
				t.Errorf("%d 天：%v", n, err)
			}
		}
		for _, k := range []string{"", "a b", "refund:o1", strings.Repeat("x", 65)} {
			_, _, err := give(1, k)
			formErr(t, err, "key", "err.app_key")
		}
		for _, k := range []string{"nope", "refund:o2", ""} {
			_, _, err := s.AppTakeVIP(e.ctx, a, cat.ID, k)
			wantErr(t, err, forum.ErrAppVIPRefund)
		}
		_, _, err = s.AppTakeVIP(e.ctx, a, e.admin.ID, "o1") // 不是给他的
		wantErr(t, err, forum.ErrAppVIPRefund)
		b := vipApp(t, e, "别家", 10)
		_, _, err = s.AppTakeVIP(e.ctx, b, cat.ID, "o1") // 不是它给的
		wantErr(t, err, forum.ErrAppVIPRefund)

		// 插件关着给不了，退得了；以前给过的再问一次照样回。
		e.must(s.SetPlugin(e.ctx, e.admin, forum.PluginVIP, false))
		_, _, err = s.AppGiveVIP(e.ctx, b, cat.ID, 1, "b1")
		wantErr(t, err, forum.ErrAppVIPOff)
		if _, again, err := give(100, "o3"); err != nil || !again {
			t.Fatal(again, err)
		}
		if _, _, err = s.AppTakeVIP(e.ctx, a, cat.ID, "o3"); err != nil {
			t.Fatal(err)
		}
		e.must(s.SetPlugin(e.ctx, e.admin, forum.PluginVIP, true))
		e.left("关着时退掉", cat, 29, forum.VIPAppBack)

		// 管理日志里写着是哪个应用。
		var got []string
		for _, l := range logs(t, s) {
			if l.Action == modlog.ActionVipGive || l.Action == modlog.ActionVipTake {
				got = append(got, string(l.Action)+" "+l.Subject+" "+l.Detail)
			}
		}
		if want := []string{"vip_take 阿猫 100 · 小卖部", "vip_give 阿猫 100 · 小卖部", "vip_take 阿猫 70 · 小卖部", "vip_give 阿猫 70 · 小卖部", "vip_give 阿猫 30 · 小卖部"}; !slices.Equal(got, want) {
			t.Fatalf("管理日志：%q", got)
		}

		// 已经一直有效的：没法加，什么也不改，key 还能用。
		_, err = s.GiveVIP(e.ctx, e.admin, cat, forum.MaxVIPDays)
		e.must(err)
		_, _, err = s.AppGiveVIP(e.ctx, b, cat.ID, 10, "b2")
		wantErr(t, err, forum.ErrVIPEnough)
		dog := register(t, s, "阿狗")
		if _, again, err := s.AppGiveVIP(e.ctx, b, dog.ID, 10, "b2"); err != nil || again {
			t.Fatal(again, err)
		}

		// 应用删了，给过的还算；注销了的给不了，记录也没了。
		if _, err := s.DeleteApp(e.ctx, e.admin, b.ID); err != nil {
			t.Fatal(err)
		}
		dog = e.left("应用删了", dog, 10, forum.VIPByApp)
		if n, err := s.VIPNoteApp(e.ctx, dog); err != nil || n != "" {
			t.Fatal(n, err)
		}
		e.must(s.DeleteAccount(e.ctx, cat, cat.Username, "password123"))
		if n := s.DB().AppVIP.Query().Where(appvip.UserID(cat.ID)).CountX(e.ctx); n != 0 {
			t.Error("注销了还留着", n)
		}
		e.now = e.now.Add(vipDay)
		_, _, err = give(1, "o9")
		wantErr(t, err, forum.ErrNotFound)
		in := appIn(forum.ScopeVIP)
		in.VIPCap = forum.MaxAppVIPCap + 1
		_, _, err = s.CreateApp(e.ctx, e.admin, in)
		var fe forum.FormError
		if !errors.As(err, &fe) || fe["vip_cap"] == "" {
			t.Error(err)
		}
	})
}

// 退的时候只收得回自己给的、还没用完的那几天。
func TestAppVIPRefundOwn(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newVIP(t, s)
		a, b := vipApp(t, e, "小卖部", 1000), vipApp(t, e, "别家", 1000)
		it := e.add(forum.ShopInput{Kind: forum.ShopVIP, Name: "会员一个月", Days: 30, Price: 50, Stock: -1})
		day := func(n int) { e.now = e.now.Add(time.Duration(n) * vipDay) }
		give := func(a *ent.App, u *ent.User, days int, key string) {
			t.Helper()
			if _, _, err := s.AppGiveVIP(e.ctx, a, u.ID, days, key); err != nil {
				t.Fatal(err)
			}
		}
		take := func(a *ent.App, u *ent.User, key string, days int) {
			t.Helper()
			if x, _, err := s.AppTakeVIP(e.ctx, a, u.ID, key); err != nil || x.Days != -days {
				t.Fatalf("退 %s：%+v %v，应该收回 %d 天", key, x, err, days)
			}
		}

		// 应用给的先用完，后面商城换的一天不少。
		u := e.rich("用户甲", 200)
		give(a, u, 30, "a1")
		day(20)
		_, err := e.buy(u, it, "")
		e.must(err)
		day(20)
		take(a, u, "a1", 0)
		e.left("自己那 30 天早用完了", u, 20, "")

		// 用了一半退：剩下的收回，后面别家的往前挪；别家再退，也只收它自己的。
		u = e.rich("用户乙", 200)
		give(a, u, 30, "a2")
		give(b, u, 30, "b2")
		_, err = s.GiveVIP(e.ctx, e.admin, u, 7)
		e.must(err)
		day(10)
		take(a, u, "a2", 20)
		e.left("剩别家和站长的", u, 37, forum.VIPAppBack)
		day(5)
		take(b, u, "b2", 25)
		e.left("剩站长的", u, 7, forum.VIPAppBack)

		// 用了半天：不满一天的算一天，时间按实际的收。
		u = e.rich("用户丙", 200)
		give(a, u, 2, "a3")
		e.now = e.now.Add(12 * time.Hour)
		take(a, u, "a3", 2)
		e.left("全退了", u, 0, forum.VIPAppBack)

		// 站长收回以后又从别处开通的，动不了。
		u = e.rich("用户丁", 200)
		give(a, u, 30, "a4")
		e.must(s.TakeVIP(e.ctx, e.admin, u))
		_, err = e.buy(u, it, "")
		e.must(err)
		take(a, u, "a4", 0)
		e.left("收回以后换的", u, 30, "")

		// 前面有一单商城的退掉了，后面应用给的跟着往前挪。
		u = e.rich("用户戊", 200)
		o, err := e.buy(u, it, "")
		e.must(err)
		day(1)
		give(a, u, 30, "a5")
		give(b, u, 30, "b5")
		_, err = s.RefundShopOrder(e.ctx, e.admin, o.ID, "")
		e.must(err)
		e.left("商城的退了", u, 59, "")
		day(9)
		take(a, u, "a5", 20)
		e.left("应用的也退了", u, 30, forum.VIPAppBack)

		// 别家刚给的还没看，这家来退一笔早用完的：铃铛里说的还是别家。
		u = e.rich("用户庚", 200)
		give(a, u, 1, "a7")
		day(2)
		give(b, u, 5, "b7")
		take(a, u, "a7", 0)
		if n, err := s.VIPNoteApp(e.ctx, e.left("说的是别家", u, 5, forum.VIPByApp)); err != nil || n != "别家" {
			t.Fatal(n, err)
		}

		// 过期了再退。
		u = e.rich("用户己", 200)
		give(a, u, 5, "a6")
		_, _, err = s.SweepVIP(e.ctx) // 前面几个人的先说完
		e.must(err)
		day(6)
		_, _, err = s.SweepVIP(e.ctx)
		e.must(err)
		take(a, u, "a6", 0)
		e.left("过期了", u, 0, forum.VIPOver)
	})
}

// 随便来：两个应用、商城、站长轮着给，应用随时退，和一份笨办法记的账对。
func TestAppVIPModel(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newVIP(t, s)
		apps := []*ent.App{vipApp(t, e, "小卖部", forum.MaxAppVIPCap), vipApp(t, e, "别家", forum.MaxAppVIPCap)}
		it := e.add(forum.ShopInput{Kind: forum.ShopVIP, Name: "会员", Days: 9, Price: 1, Stock: -1})
		u := e.rich("阿猫", 100000)
		type part struct {
			app  int // -1 是商城和站长的
			key  string
			left time.Duration
		}
		var queue []*part // 排着的，先用前面的
		type sold struct {
			app int
			key string
		}
		var open []sold
		for i := range 160 {
			what := ""
			switch n := rand.IntN(10); {
			case n < 3:
				k, days := rand.IntN(2), 1+rand.IntN(20)
				key := fmt.Sprint("k", i)
				what = fmt.Sprintf("%d 给 %d 天 %s", k, days, key)
				_, _, err := s.AppGiveVIP(e.ctx, apps[k], u.ID, days, key)
				e.must(err)
				queue, open = append(queue, &part{k, key, time.Duration(days) * vipDay}), append(open, sold{k, key})
			case n < 4:
				what = "商城"
				_, err := e.buy(u, it, "")
				e.must(err)
				queue = append(queue, &part{-1, "", 9 * vipDay})
			case n < 5:
				what = "站长给"
				_, err := s.GiveVIP(e.ctx, e.admin, u, 4)
				e.must(err)
				queue = append(queue, &part{-1, "", 4 * vipDay})
			case n < 8:
				d := time.Duration(1+rand.IntN(200)) * time.Hour
				what = fmt.Sprint("过了 ", d)
				e.now = e.now.Add(d)
				for len(queue) > 0 && d > 0 {
					use := min(d, queue[0].left)
					queue[0].left -= use
					if d -= use; queue[0].left == 0 {
						queue = queue[1:]
					}
				}
			case len(open) > 0:
				j := rand.IntN(len(open))
				o := open[j]
				open = slices.Delete(open, j, j+1)
				what = fmt.Sprintf("%d 退 %s", o.app, o.key)
				_, _, err := s.AppTakeVIP(e.ctx, apps[o.app], u.ID, o.key)
				e.must(err)
				queue = slices.DeleteFunc(queue, func(p *part) bool { return p.app == o.app && p.key == o.key })
			}
			var want, got time.Duration
			for _, p := range queue {
				want += p.left
			}
			if u = reload(t, s, u); u.VipUntil != nil {
				got = max(u.VipUntil.Sub(e.now), 0)
			}
			if got != want {
				t.Fatalf("第 %d 步 %s：还剩 %v，应该是 %v", i, what, got, want)
			}
		}
	})
}

// 一起来的几笔：同一个 key 只给一次，加起来不超过上限，退也只退一次。
func TestAppVIPTogether(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newVIP(t, s)
		u := register(t, s, "阿猫")
		a, b := vipApp(t, e, "小卖部", 50), vipApp(t, e, "别家", 1000)
		var fns []func() error
		for i := range 8 {
			fns = append(fns,
				func() error { _, _, err := s.AppGiveVIP(e.ctx, a, u.ID, 10, "same"); return err },
				func() error { _, _, err := s.AppGiveVIP(e.ctx, a, u.ID, 10, fmt.Sprint("k", i)); return err },
				func() error { _, _, err := s.AppGiveVIP(e.ctx, b, u.ID, 3, fmt.Sprint("b", i)); return err })
		}
		capped := 0
		for _, err := range together(fns...) {
			if errors.Is(err, forum.ErrAppVIPCap) {
				capped++
			} else if err != nil {
				t.Error(err)
			}
		}
		u = e.left("一起给", u, 50+8*3, forum.VIPByApp)
		got := s.DB().AppVIP.Query().Where(appvip.AppID(a.ID)).AllX(e.ctx)
		if len(got) != 5 || capped < 4 {
			t.Fatalf("给了 %d 笔，挡下 %d", len(got), capped)
		}
		fns = nil
		for _, x := range got {
			for range 3 {
				fns = append(fns, func() error { _, _, err := s.AppTakeVIP(e.ctx, a, u.ID, x.Key); return err })
			}
		}
		noErrs(t, together(fns...))
		e.left("一起退", u, 8*3, forum.VIPAppBack)
	})
}
