package forum_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/forum"
)

const vipDay = 24 * time.Hour

// vipEnv 是打开了会员和商城插件的一站，时间能拨。
type vipEnv struct {
	*shopEnv
	now time.Time
}

func newVIP(t *testing.T, s *forum.Service) *vipEnv {
	t.Helper()
	e := &vipEnv{now: time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)}
	s.Now = func() time.Time { return e.now }
	e.shopEnv = newShop(t, s)
	e.must(s.SetPlugin(e.ctx, e.admin, forum.PluginVIP, true))
	return e
}

// left 是 u 还剩几天，note 是没看过的提醒。
func (e *vipEnv) left(what string, u *ent.User, days int, note string) *ent.User {
	e.Helper()
	u = reload(e.T, e.s, u)
	switch {
	case days == 0 && forum.IsVIP(u, e.now):
		e.Fatalf("%s：不该是会员了，到 %v", what, u.VipUntil)
	case days > 0 && (u.VipUntil == nil || !u.VipUntil.Equal(e.now.Add(time.Duration(days)*vipDay))):
		e.Fatalf("%s：到 %v，应该还有 %d 天", what, u.VipUntil, days)
	}
	if u.VipNote != note {
		e.Fatalf("%s：提醒是 %q，应为 %q", what, u.VipNote, note)
	}
	return u
}

func (e *vipEnv) sweep(what string, soon, over int) {
	e.Helper()
	a, b, err := e.s.SweepVIP(e.ctx)
	e.must(err)
	if a != soon || b != over {
		e.Fatalf("%s：快到期 %d 个、到期 %d 个，应为 %d、%d", what, a, b, soon, over)
	}
}

// bell 看铃铛上会员那一份是 n：新注册的人本来就有一枚元老勋章没看过。
func (e *vipEnv) bell(what string, u *ent.User, n int) {
	e.Helper()
	if got, err := e.s.BellCount(e.ctx, u.ID); err != nil || got != n+1 {
		e.Fatalf("%s：铃铛上是 %d（%v），应为 %d", what, got, err, n+1)
	}
}

func TestVIPGive(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newVIP(t, s)
		cat, dog := register(t, s, "阿猫"), register(t, s, "阿狗")

		// 只有管理员能给、能收。
		_, err := s.GiveVIP(e.ctx, cat, cat, 30)
		wantErr(t, err, forum.ErrForbidden)
		wantErr(t, s.TakeVIP(e.ctx, cat, dog), forum.ErrForbidden)
		for _, n := range []int{0, -1, forum.MaxVIPDays + 1} {
			var fe forum.FormError
			if _, err := s.GiveVIP(e.ctx, e.admin, cat, n); !errors.As(err, &fe) || fe["days"] == "" {
				t.Fatalf("%d 天：%v", n, err)
			}
		}
		wantErr(t, s.TakeVIP(e.ctx, e.admin, cat), forum.ErrVIPNone)
		e.left("没开通", cat, 0, "")

		_, err = s.GiveVIP(e.ctx, e.admin, cat, 30)
		e.must(err)
		cat = e.left("开通", cat, 30, forum.VIPGiven)
		e.bell("开通", cat, 1)
		e.must(s.MarkVIPSeen(e.ctx, cat))
		cat = e.left("看过了", cat, 30, "")
		e.bell("看过了", cat, 0)
		_, err = s.GiveVIP(e.ctx, e.admin, cat, 10) // 往后加
		e.must(err)
		e.left("续了", cat, 40, forum.VIPGiven)

		// 一直有效：再给也不会超过一百年，不报错。
		for range 2 {
			until, err := s.GiveVIP(e.ctx, e.admin, dog, forum.MaxVIPDays)
			e.must(err)
			if !forum.VIPForever(until, e.now) || until.After(e.now.Add(forum.MaxVIPDays*vipDay)) {
				t.Fatalf("一直有效：到 %v", until)
			}
		}
		us, more, total, err := s.VIPUsers(e.ctx, 1)
		if err != nil || total != 2 || more || len(us) != 2 || us[0].ID != cat.ID {
			t.Fatalf("名单：%v %v %d %v", us, more, total, err)
		}

		e.must(s.TakeVIP(e.ctx, e.admin, cat))
		cat = e.left("收回", cat, 0, forum.VIPTaken)
		wantErr(t, s.TakeVIP(e.ctx, e.admin, cat), forum.ErrVIPNone)
		if cat.VipUntil != nil {
			t.Fatal("收回以后没有到期时间")
		}
		var got []string
		for _, l := range logs(t, s) {
			if l.Action == modlog.ActionVipGive || l.Action == modlog.ActionVipTake {
				got = append(got, string(l.Action)+" "+l.Subject+" "+l.Detail)
			}
		}
		if want := []string{"vip_take 阿猫 ", "vip_give 阿狗 36500", "vip_give 阿猫 10", "vip_give 阿猫 30"}; !slices.Equal(got, want) {
			t.Fatalf("管理日志：%q", got)
		}

		// 注销了的不能给，注销时到期时间也清掉。
		e.must(s.DeleteAccount(e.ctx, dog, dog.Username, "password123"))
		if d := reload(t, s, dog); d.VipUntil != nil || d.VipNote != "" || forum.IsVIP(d, e.now) {
			t.Fatalf("注销以后还留着：%v %q", d.VipUntil, d.VipNote)
		}
		_, err = s.GiveVIP(e.ctx, e.admin, dog, 1)
		wantErr(t, err, forum.ErrUserGone)

		// 名字和说明。
		wantErr(t, s.SetVIPSettings(e.ctx, cat, forum.VIPSettings{Name: "VIP"}), forum.ErrForbidden)
		var fe forum.FormError
		if err := s.SetVIPSettings(e.ctx, e.admin, forum.VIPSettings{Name: strings.Repeat("长", 11), About: strings.Repeat("长", 501)}); !errors.As(err, &fe) || len(fe) != 2 {
			t.Fatalf("太长：%v", err)
		}
		e.must(s.SetVIPSettings(e.ctx, e.admin, forum.VIPSettings{Name: "  VIP\n", About: " 找站长买 "}))
		if v, err := s.VIPSettings(e.ctx); err != nil || v.Name != "VIP" || v.About != "找站长买" {
			t.Fatalf("设置：%+v %v", v, err)
		}
	})
}

// 每一期快到期、到期各说一次；续上了重新算。
func TestVIPReminders(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newVIP(t, s)
		cat, dog, pig := register(t, s, "阿猫"), register(t, s, "阿狗"), register(t, s, "阿猪")
		give := func(u *ent.User, days int) {
			t.Helper()
			_, err := s.GiveVIP(e.ctx, e.admin, u, days)
			e.must(err)
			e.must(s.MarkVIPSeen(e.ctx, reload(t, s, u)))
		}
		give(cat, 30)
		give(dog, 2) // 只开两天的，刚开通不用马上说快到期
		give(pig, 90)
		e.sweep("刚开通", 0, 0)

		e.now = e.now.Add(vipDay)
		e.sweep("过了一天", 0, 0)
		e.now = e.now.Add(vipDay)
		e.sweep("两天的到期了", 0, 1)
		e.left("到期", dog, 0, forum.VIPOver)
		e.bell("到期", dog, 1)
		e.sweep("不再说第二遍", 0, 0)

		e.now = e.now.Add(25 * vipDay) // 还剩 3 天
		e.sweep("快到期", 1, 0)
		e.left("快到期", cat, 3, forum.VIPSoon)
		e.sweep("快到期不再说第二遍", 0, 0)
		give(cat, 30)
		e.sweep("续上了", 0, 0)
		e.now = e.now.Add(30 * vipDay)
		e.sweep("下一期又说", 1, 0)

		// 停机好几天：两步都错过的只说到期了。
		e.now = e.now.Add(60 * vipDay)
		e.sweep("停机以后", 0, 2)
		e.left("停机以后", pig, 0, forum.VIPOver)

		// 看的时候刚好又来一条新的，不能一起清掉。
		old := reload(t, s, pig)
		_, err := s.GiveVIP(e.ctx, e.admin, pig, 5)
		e.must(err)
		e.must(s.MarkVIPSeen(e.ctx, old))
		e.left("新来的留着", pig, 5, forum.VIPGiven)
	})
}

func TestVIPShop(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newVIP(t, s)
		cat := e.rich("阿猫", 200)
		for _, n := range []int{0, forum.MaxShopVIPDays + 1} {
			var fe forum.FormError
			if _, _, err := s.SaveShopItem(e.ctx, e.admin, 0, forum.ShopInput{Kind: forum.ShopVIP, Name: "会员", Days: n, Stock: -1}); !errors.As(err, &fe) || fe["days"] == "" {
				t.Fatalf("%d 天：%v", n, err)
			}
		}
		it := e.add(forum.ShopInput{Kind: forum.ShopVIP, Name: "会员一个月", Days: 30, Price: 50, Stock: -1})
		o, err := e.buy(cat, it, "")
		e.must(err)
		if o.Days != 30 || o.Status != "done" {
			t.Fatalf("订单：%+v", o)
		}
		if !forum.IsVIP(cat, e.now) {
			t.Error("传进去的那个人也要更新，页面马上要用")
		}
		e.left("换了", cat, 30, "")
		e.want("换了", cat, 150)
		o2, err := e.buy(cat, it, "")
		e.must(err)
		e.left("没到期再换", cat, 60, "")

		// 改了商品的天数，退的时候照当时那一单减。
		_, _, err = s.SaveShopItem(e.ctx, e.admin, it.ID, forum.ShopInput{Name: "会员一个月", Days: 90, Price: 50, Stock: -1})
		e.must(err)
		_, err = s.RefundShopOrder(e.ctx, e.admin, o2.ID, "")
		e.must(err)
		cat = e.left("退了一单", cat, 30, "")
		e.want("退了一单", cat, 150)
		e.now = e.now.Add(20 * vipDay)
		_, err = s.RefundShopOrder(e.ctx, e.admin, o.ID, "")
		e.must(err)
		e.left("用了二十天退掉", cat, 0, "")
		e.sweep("退掉的不再说到期", 0, 0)

		// 加起来不能超过一百年，星砂不扣。
		_, err = s.GiveVIP(e.ctx, e.admin, cat, forum.MaxVIPDays)
		e.must(err)
		_, err = e.buy(cat, it, "")
		wantErr(t, err, forum.ErrVIPEnough)
		e.want("没换成", cat, 200)
		// 过了一阵，离一百年又有余地了，还是一直有效，也不收。
		e.now = e.now.Add(40 * vipDay)
		_, err = e.buy(cat, it, "")
		wantErr(t, err, forum.ErrVIPEnough)
		e.want("一直有效的没换成", cat, 200)
		e.must(s.TakeVIP(e.ctx, e.admin, cat))

		// 插件关着：前台没有，换不了，后台看得到、标着睡着。
		e.must(s.SetPlugin(e.ctx, e.admin, forum.PluginVIP, false))
		if rs, err := s.ShopItems(e.ctx, false); err != nil || len(rs) != 0 {
			t.Fatalf("关着时前台：%v %v", rs, err)
		}
		if rs, err := s.ShopItems(e.ctx, true); err != nil || len(rs) != 1 || !rs[0].Asleep {
			t.Fatalf("关着时后台：%v %v", rs, err)
		}
		_, err = e.buy(cat, it, "")
		wantErr(t, err, forum.ErrNotFound)
		e.want("关着换不了", cat, 200)
	})
}

// 会员版块：不是会员的只看得到标题，每个能看到内容的出口都查一遍；到期以后自己发的还打得开。
func TestVIPBoard(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newVIP(t, s)
		ctx := e.ctx
		boards, err := s.Boards(ctx)
		e.must(err)
		b, other := boards[0], boards[1]
		cat, dog, owl := register(t, s, "阿猫"), register(t, s, "阿狗"), register(t, s, "猫头鹰")
		mod, err := s.SetBoardMod(ctx, e.admin, b.ID, register(t, s, "管事的"), true)
		e.must(err)

		// 插件关着时设不了；本来就是的，改别的不受影响。
		e.must(s.SetPlugin(ctx, e.admin, forum.PluginVIP, false))
		in := forum.BoardInput{Name: b.Name, Color: b.Color, Position: b.Position, View: board.ViewAccessVip}
		_, err = s.UpdateBoard(ctx, b.ID, in)
		formErr(t, err, "view_access", "err.vip_off")
		_, err = s.CreateBoardIn(ctx, forum.BoardInput{Slug: "vip", Name: "会员版", Color: b.Color, View: board.ViewAccessVip})
		formErr(t, err, "view_access", "err.vip_off")
		e.must(s.SetPlugin(ctx, e.admin, forum.PluginVIP, true))
		b = setAccess(t, s, b, forum.BoardInput{View: board.ViewAccessVip})
		e.must(s.SetPlugin(ctx, e.admin, forum.PluginVIP, false))
		b = setAccess(t, s, b, forum.BoardInput{View: board.ViewAccessVip})
		e.must(s.SetPlugin(ctx, e.admin, forum.PluginVIP, true))
		if bs, err := s.VIPBoards(ctx); err != nil || len(bs) != 1 || bs[0].ID != b.ID {
			t.Fatalf("会员版块：%v %v", bs, err)
		}

		for _, u := range []*ent.User{cat, dog} {
			_, err := s.GiveVIP(ctx, e.admin, u, 30)
			e.must(err)
		}
		cat, dog = reload(t, s, cat), reload(t, s, dog)

		// 不是会员的不能发。
		_, err = s.CreateThread(ctx, owl, b.ID, "偷偷发", "正文")
		if d := denied(t, "不是会员发主题", err, false, false); !d.VIP {
			t.Fatalf("要说是会员版块：%+v", d)
		}
		mine, err := s.CreateThread(ctx, cat, b.ID, "暗号一", "暗号正文 @猫头鹰 @阿狗")
		e.must(err)
		his, err := s.CreateThread(ctx, dog, b.ID, "暗号二", "暗号正文 @阿猫")
		e.must(err)
		open, err := s.CreateThread(ctx, cat, other.ID, "谁都能看", "正文")
		e.must(err)
		p, err := s.Reply(ctx, dog, mine.ID, "暗号回帖 @猫头鹰", 0)
		e.must(err)
		_, err = s.Reply(ctx, owl, mine.ID, "插一句", 0)
		var gate *forum.VIPError
		if d := (*forum.BoardDenied)(nil); !errors.As(err, &gate) && !errors.As(err, &d) {
			t.Fatalf("不是会员回帖：%v", err)
		}

		gated := func(who string, u *ent.User, th *ent.Thread) {
			t.Helper()
			_, err := s.ThreadFor(ctx, th.ID, u)
			var gate *forum.VIPError
			if !errors.As(err, &gate) || gate.Thread == nil || gate.Thread.Title != th.Title || gate.Board.ID != b.ID || !errors.Is(err, forum.ErrNotFound) {
				t.Fatalf("%s 打开主题：%v", who, err)
			}
		}
		opens := func(who string, u *ent.User, th *ent.Thread) {
			t.Helper()
			if _, err := s.ThreadFor(ctx, th.ID, u); err != nil {
				t.Fatalf("%s 打不开 %s：%v", who, th.Title, err)
			}
		}
		titles := func(o forum.ListOptions) string {
			t.Helper()
			ts, _, err := s.ListThreads(ctx, o)
			e.must(err)
			var out []string
			for _, x := range ts {
				out = append(out, x.Title)
			}
			slices.Sort(out)
			return strings.Join(out, "、")
		}
		eq := func(what, got, want string) {
			t.Helper()
			if got != want {
				t.Fatalf("%s：%q，应为 %q", what, got, want)
			}
		}

		for who, u := range map[string]*ent.User{"游客": nil, "不是会员": owl} {
			gated(who, u, mine)
			_, _, err := s.PostFor(ctx, p.ID, u)
			if !errors.As(err, &gate) || gate.Thread == nil {
				t.Fatalf("%s 打开楼层：%v", who, err)
			}
			if _, err := s.BoardFor(ctx, b.Slug, u); !errors.As(err, &gate) || gate.Board.ID != b.ID {
				t.Fatalf("%s 打开版块：%v", who, err)
			}
			bs, err := s.BoardsFor(ctx, u)
			if err != nil || !slices.ContainsFunc(bs, func(x *ent.Board) bool { return x.ID == b.ID }) {
				t.Fatalf("%s 的导航里要有会员版块：%v", who, err)
			}
		}
		for who, u := range map[string]*ent.User{"会员": dog, "版块版主": mod, "管理员": e.admin} {
			opens(who, u, mine)
			if _, err := s.BoardFor(ctx, b.Slug, u); err != nil {
				t.Fatalf("%s 打开版块：%v", who, err)
			}
		}

		// 首页、个人主页、搜索：不是会员的看不到；版块里只列标题的那一份看得到。
		eq("首页", titles(forum.ListOptions{Sort: forum.SortNew, Viewer: owl.ID}), "谁都能看")
		eq("游客看版块", titles(forum.ListOptions{Sort: forum.SortNew, BoardID: b.ID}), "")
		eq("锁着的版块", titles(forum.ListOptions{Sort: forum.SortNew, BoardID: b.ID, Locked: true}), "暗号一、暗号二")
		eq("Locked 不能拿来看别的", titles(forum.ListOptions{Sort: forum.SortNew, Locked: true}), "谁都能看")
		eq("别人看他的主页", titles(forum.ListOptions{Sort: forum.SortNew, AuthorID: cat.ID, Viewer: owl.ID}), "谁都能看")
		eq("会员看首页", titles(forum.ListOptions{Sort: forum.SortNew, Viewer: dog.ID}), "暗号一、暗号二、谁都能看")
		find := func(u int) int {
			t.Helper()
			ps, _, _, err := s.Search(ctx, forum.SearchOptions{Query: "暗号", Viewer: u})
			e.must(err)
			return len(ps)
		}
		if n := find(owl.ID); n != 0 {
			t.Fatalf("不是会员搜到 %d 条", n)
		}
		if n := find(dog.ID); n == 0 {
			t.Fatal("会员搜不到")
		}
		if hot, err := s.HotThreads(ctx); err != nil || slices.ContainsFunc(hot, func(x *ent.Thread) bool { return x.BoardID == b.ID }) {
			t.Fatalf("热帖里有会员的：%v", err)
		}
		if ts, _, err := s.FeedThreads(ctx, 0); err != nil || slices.ContainsFunc(ts, func(x *ent.Thread) bool { return x.BoardID == b.ID }) {
			t.Fatalf("订阅里有会员的：%v", err)
		}
		if ns, _, err := s.Notifications(ctx, owl.ID, 1); err != nil || len(ns) != 0 {
			t.Fatalf("不是会员收到 %d 条通知（%v）", len(ns), err)
		}
		if ns, _, err := s.Notifications(ctx, dog.ID, 1); err != nil || len(ns) == 0 {
			t.Fatalf("会员没收到通知：%v", err)
		}

		// ---- 到期以后 ----
		e.now = e.now.Add(31 * vipDay)
		cat, dog = reload(t, s, cat), reload(t, s, dog)
		opens("到期了看自己的", cat, mine)
		gated("到期了看别人的", cat, his)
		if _, _, err := s.PostFor(ctx, p.ID, cat); err != nil {
			t.Fatalf("自己帖子里别人的回帖：%v", err)
		}
		if _, _, err := s.PostFor(ctx, p.ID, dog); !errors.As(err, &gate) {
			t.Fatalf("自己在别人帖子里的回帖：%v", err)
		}
		_, err = s.Reply(ctx, cat, mine.ID, "再回一句", 0)
		if d := denied(t, "到期了回自己的帖子", err, true, false); !d.VIP {
			t.Fatalf("要说是会员版块：%+v", d)
		}
		eq("到期了看自己的主页", titles(forum.ListOptions{Sort: forum.SortNew, AuthorID: cat.ID, Viewer: cat.ID}), "暗号一、谁都能看")
		eq("到期了看首页", titles(forum.ListOptions{Sort: forum.SortNew, Viewer: cat.ID}), "谁都能看")
		before, _, err := s.Notifications(ctx, cat.ID, 1)
		e.must(err)
		_, err = s.Reply(ctx, e.admin, mine.ID, "暗号新回帖 @阿猫", 0)
		e.must(err)
		after, _, err := s.Notifications(ctx, cat.ID, 1)
		e.must(err)
		if len(after) != len(before) {
			t.Fatalf("到期以后还收到会员版块的通知：%d → %d", len(before), len(after))
		}
		_, err = s.Reply(ctx, owl, open.ID, "公开的照旧", 0)
		e.must(err)

		// 关了插件，会员版块不能对所有人敞开。
		e.must(s.SetPlugin(ctx, e.admin, forum.PluginVIP, false))
		gated("关了插件", owl, mine)
		_, err = s.GiveVIP(ctx, e.admin, owl, 1)
		e.must(err)
		opens("关了插件，会员照样算", reload(t, s, owl), mine)

		// 主题删了：不是会员的不用知道有过它。
		_, err = s.DeleteThread(ctx, e.admin, his.ID, "")
		e.must(err)
		if _, err := s.ThreadFor(ctx, his.ID, cat); !errors.Is(err, forum.ErrNotFound) || errors.As(err, &gate) && gate.Thread != nil && gate.Thread.ID == his.ID {
			t.Fatalf("删掉的：%v", err)
		}
	})
}

func TestVIPExport(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newVIP(t, s)
		cat := e.rich("阿猫", 100)
		it := e.add(forum.ShopInput{Kind: forum.ShopVIP, Name: "会员一周", Days: 7, Price: 10, Stock: -1})
		_, err := e.buy(cat, it, "")
		e.must(err)
		var buf bytes.Buffer
		e.must(s.ExportData(e.ctx, reload(t, s, cat), &buf, nil))
		z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		e.must(err)
		all := map[string]string{}
		for _, f := range z.File {
			r, err := f.Open()
			e.must(err)
			b, _ := io.ReadAll(r)
			all[f.Name] = string(b)
			r.Close()
		}
		if !strings.Contains(all["account.json"], `"vip_until": "2026-05-27T12:00:00Z"`) || !strings.Contains(all["orders.json"], `"days": 7`) {
			t.Fatalf("导出：%s\n%s", all["account.json"], all["orders.json"])
		}
	})
}
