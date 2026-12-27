package forum_test

import (
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/shoporder"
	"sunkenstar/internal/forum"
)

// propEnv 是上架了两样道具的一站，时间能拨。阿猫有 1000 星砂，和小狗各发了几个帖子。
type propEnv struct {
	*shopEnv
	now        time.Time
	board      *ent.Board
	cat, dog   *ent.User
	bump, tint *ent.ShopItem
}

func newProps(t *testing.T, s *forum.Service) *propEnv {
	t.Helper()
	e := &propEnv{now: time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)}
	s.Now, s.Loc = func() time.Time { return e.now }, time.UTC
	e.shopEnv = newShop(t, s)
	bs, err := s.Boards(e.ctx)
	e.must(err)
	e.board = bs[0]
	e.cat, e.dog = e.rich("阿猫", 1000), e.rich("小狗", 1000)
	e.bump = e.add(forum.ShopInput{Kind: forum.ShopBump, Name: "顶上去", Price: 20, Stock: 3, PerUser: 1})
	e.tint = e.add(forum.ShopInput{Kind: forum.ShopTint, Name: "标题上颜色", Price: 30, Days: 3})
	return e
}

func (e *propEnv) post(u *ent.User, title string) *ent.Thread {
	e.Helper()
	th, err := e.s.CreateThread(e.ctx, u, e.board.ID, title, "正文正文")
	e.must(err)
	e.now = e.now.Add(time.Minute)
	return th
}

func (e *propEnv) use(u *ent.User, th *ent.Thread, kind string, tint int) (*ent.ShopOrder, error) {
	return e.s.UseProp(e.ctx, u, th.ID, kind, tint, "p"+strconv.FormatInt(e.n.Add(1), 10))
}

func (e *propEnv) get(th *ent.Thread) *ent.Thread {
	e.Helper()
	th, err := e.s.DB().Thread.Get(e.ctx, th.ID)
	e.must(err)
	return th
}

// order 核对一种排序里主题的先后。
func (e *propEnv) order(what string, so forum.Sort, want ...*ent.Thread) {
	e.Helper()
	ts, _, err := e.s.ListThreads(e.ctx, forum.ListOptions{Sort: so, BoardID: e.board.ID})
	e.must(err)
	var got, exp []string
	for _, t := range ts {
		got = append(got, t.Title)
	}
	for _, t := range want {
		exp = append(exp, t.Title)
	}
	if !slices.Equal(got, exp) {
		e.Fatalf("%s（%s）：%q，应为 %q", what, so, got, exp)
	}
}

func TestPropsShelf(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newProps(t, s)
		if e.bump.Stock != -1 || e.bump.PerUser != 0 || e.tint.Days != 3 {
			t.Errorf("道具不限件数：%v %v", e.bump, e.tint)
		}
		for _, k := range []string{forum.ShopBump, forum.ShopTint} { // 一样只能有一件
			_, _, err := s.SaveShopItem(e.ctx, e.admin, 0, forum.ShopInput{Kind: k, Name: "又一件", Days: 3})
			if fe, ok := err.(forum.FormError); !ok || fe["kind"] != "err.shop_one" {
				t.Errorf("%s 又上架了一件：%v", k, err)
			}
		}
		for _, d := range []int{0, forum.MaxTintDays + 1} {
			_, _, err := s.SaveShopItem(e.ctx, e.admin, e.tint.ID, forum.ShopInput{Name: "上颜色", Days: d})
			if fe, ok := err.(forum.FormError); !ok || fe["days"] == "" {
				t.Errorf("亮 %d 天存上了：%v", d, err)
			}
		}
		for _, it := range []*ent.ShopItem{e.bump, e.tint} {
			_, err := e.buy(e.cat, it, "") // 只能在帖子页上用
			wantErr(t, err, forum.ErrNotFound)
		}
		e.want("商城里换不了", e.cat, 1000)

		th := e.post(e.cat, "我的帖子")
		see := func(what string, u *ent.User, bump, tint bool) {
			t.Helper()
			p, err := s.PropsOn(e.ctx, u, e.get(th))
			if err != nil || (p.Bump != nil) != bump || (p.Tint != nil) != tint {
				t.Errorf("%s：%+v %v", what, p, err)
			}
		}
		see("楼主", e.cat, true, true)
		see("别人", e.dog, false, false)
		see("没登录", nil, false, false)
		_, err := s.SetShopItemOff(e.ctx, e.admin, e.tint.ID, true)
		e.must(err)
		see("上颜色下架了", e.cat, true, false)
		_, err = e.use(e.cat, th, forum.ShopTint, 1)
		wantErr(t, err, forum.ErrNotFound)
		e.must(s.SetPlugin(e.ctx, e.admin, forum.PluginShop, false))
		see("商城关了", e.cat, false, false)
		_, err = e.use(e.cat, th, forum.ShopBump, 0)
		wantErr(t, err, forum.ErrNotFound)
		e.want("都没扣", e.cat, 1000)
	})
}

func TestBump(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newProps(t, s)
		old, mid, hot := e.post(e.cat, "老帖"), e.post(e.dog, "中间的"), e.post(e.dog, "热闹的")
		for _, u := range []*ent.User{e.cat, e.admin, e.cat} {
			_, err := s.Reply(e.ctx, u, hot.ID, "来了", 0)
			e.must(err)
			e.now = e.now.Add(time.Minute)
		}
		top := e.post(e.dog, "置顶的")
		_, err := s.SetPinned(e.ctx, e.admin, top.ID, true)
		e.must(err)
		e.order("没顶以前", forum.SortActive, top, hot, mid, old)
		was := e.get(old)

		o, err := e.use(e.cat, old, forum.ShopBump, 0)
		e.must(err)
		if o.Kind != shoporder.KindBump || o.ThreadID != old.ID || o.Price != 20 || o.Status != shoporder.StatusDone {
			t.Errorf("记的单子不对：%v", o)
		}
		e.want("顶一次", e.cat, 980)
		if e.cat.Coins != 980 {
			t.Errorf("手上的余额没跟着变：%d", e.cat.Coins)
		}
		for _, so := range []forum.Sort{forum.SortActive, forum.SortHot} {
			ts, _, err := s.ListThreads(e.ctx, forum.ListOptions{Sort: so})
			e.must(err)
			if ts[0].ID != top.ID || ts[1].ID != old.ID {
				t.Errorf("%s：前两个是 %q、%q", so, ts[0].Title, ts[1].Title)
			}
		}
		e.order("新帖不受影响", forum.SortNew, top, hot, mid, old)
		now := e.get(old)
		if !forum.LastReplyAt(now).Equal(was.LastPostAt) || !now.UpdatedAt.Equal(was.UpdatedAt) || !forum.Bumped(now, e.now) {
			t.Errorf("顶了以后：最后回复 %v（原来 %v），改动 %v（原来 %v）", forum.LastReplyAt(now), was.LastPostAt, now.UpdatedAt, was.UpdatedAt)
		}

		// 同一个帖子一天一次；一个人一天两次；第二天又能顶。
		_, err = e.use(e.cat, old, forum.ShopBump, 0)
		wantErr(t, err, forum.ErrBumped)
		a, b := e.post(e.cat, "第二个"), e.post(e.cat, "第三个")
		_, err = e.use(e.cat, a, forum.ShopBump, 0)
		e.must(err)
		_, err = e.use(e.cat, b, forum.ShopBump, 0)
		wantErr(t, err, forum.ErrBumpLimit)
		p, err := s.PropsOn(e.ctx, e.cat, e.get(old))
		if err != nil || !p.BumpedToday || p.BumpsLeft != 0 {
			t.Errorf("还能顶几次：%+v %v", p, err)
		}
		e.want("不让顶的不扣", e.cat, 960)
		e.now = time.Date(2026, 5, 21, 0, 0, 1, 0, time.UTC)
		_, err = e.use(e.cat, old, forum.ShopBump, 0)
		e.must(err)
		e.order("第二天", forum.SortActive, top, old, a, b, hot, mid)

		// 有人回了，最后回复就是真的；回的那层删了，还排在顶上去的地方。
		e.now = e.now.Add(time.Hour)
		r, err := s.Reply(e.ctx, e.dog, old.ID, "广告", 0)
		e.must(err)
		if x := e.get(old); x.RepliedAt != nil || !forum.LastReplyAt(x).Equal(e.now) {
			t.Errorf("回了以后：%v %v", x.RepliedAt, x.LastPostAt)
		}
		_, _, err = s.DeletePost(e.ctx, e.admin, r.ID, "")
		e.must(err)
		x := e.get(old)
		if x.BumpedAt == nil || !x.LastPostAt.Equal(*x.BumpedAt) || !forum.LastReplyAt(x).Equal(was.LastPostAt) {
			t.Errorf("删了以后：排在 %v，最后回复 %v，顶在 %v", x.LastPostAt, forum.LastReplyAt(x), x.BumpedAt)
		}
		e.order("删了以后", forum.SortActive, top, old, a, b, hot, mid)

		// 顶上去给的热度慢慢往下掉，重算、点表情都不会一下子弄没。
		before := x.HotScore
		e.now = e.now.Add(6 * time.Hour)
		_, err = s.RecomputeHot(e.ctx)
		e.must(err)
		later := e.get(old).HotScore
		if later >= before || later <= forum.HotScore(x.ReplyCount, x.ReactionCount, x.CreatedAt, e.now) {
			t.Errorf("六小时以后的热度：%v，原来 %v", later, before)
		}
		op, err := s.PostAt(e.ctx, old.ID, 1)
		e.must(err)
		_, err = s.ToggleReaction(e.ctx, e.dog, op.ID, "👍")
		e.must(err)
		if got := e.get(old).HotScore; got < later*0.99 {
			t.Errorf("有人点了表情，热度反而掉了：%v → %v", later, got)
		}
	})
}

// 求助、关注和关注着的主题照真正有人回的时间排：花星砂顶的不能占住求助的前排。
func TestBumpElsewhere(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newProps(t, s)
		var ths []*ent.Thread
		for _, title := range []string{"先问的", "中间问的", "后问的"} {
			th, err := s.CreateThreadIn(e.ctx, e.cat, forum.ThreadInput{BoardID: e.board.ID, Title: title, Body: "怎么办", Help: &forum.HelpInput{}})
			e.must(err)
			e.must(s.SetWatch(e.ctx, e.dog, th.ID, true))
			ths = append(ths, th)
			e.now = e.now.Add(time.Minute)
		}
		e.must(s.SetFollow(e.ctx, e.dog, e.cat, true))
		a, b, c := ths[0], ths[1], ths[2]
		check := func(what string, want ...*ent.Thread) {
			t.Helper()
			var exp []string
			for _, th := range want {
				exp = append(exp, th.Title)
			}
			for _, o := range []forum.ListOptions{{Sort: forum.SortHelp}, {Sort: forum.SortHelp, BoardID: e.board.ID}, {Sort: forum.SortFollow, Viewer: e.dog.ID}} {
				ts, _, err := s.ListThreads(e.ctx, o)
				e.must(err)
				var got []string
				for _, th := range ts {
					got = append(got, th.Title)
				}
				if !slices.Equal(got, exp) {
					t.Errorf("%s（%s，版块 %d）：%q，应为 %q", what, o.Sort, o.BoardID, got, exp)
				}
			}
			ws, _, err := s.UserWatches(e.ctx, e.dog.ID, 1)
			e.must(err)
			var got []string
			for _, w := range ws {
				got = append(got, w.Edges.Thread.Title)
			}
			if !slices.Equal(got, exp) {
				t.Errorf("%s（关注着的）：%q，应为 %q", what, got, exp)
			}
		}
		check("没顶以前", c, b, a)
		_, err := e.use(e.cat, a, forum.ShopBump, 0)
		e.must(err)
		e.order("最新回复里顶上去了", forum.SortActive, a, c, b)
		check("顶了也不动", c, b, a)
		e.now = e.now.Add(time.Minute)
		_, err = s.Reply(e.ctx, e.admin, a.ID, "试试重启", 0)
		e.must(err)
		check("真有人回了才往前", a, c, b)
	})
}

func TestBumpNo(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newProps(t, s)
		th := e.post(e.cat, "阿猫的")
		no := func(what string, u *ent.User, want error) {
			t.Helper()
			was := e.get(th)
			for _, k := range []string{forum.ShopBump, forum.ShopTint} {
				if k == forum.ShopTint && want == forum.ErrBumpPinned {
					continue
				}
				_, err := e.use(u, th, k, 1)
				wantErr(t, err, want)
			}
			if x := e.get(th); !x.LastPostAt.Equal(was.LastPostAt) || x.Tint != was.Tint || x.HotScore != was.HotScore {
				t.Errorf("%s：没让用，帖子却变了", what)
			}
		}
		no("别人的帖子", e.dog, forum.ErrForbidden)
		no("没登录", nil, forum.ErrForbidden)
		_, err := s.SetPinned(e.ctx, e.admin, th.ID, true)
		e.must(err)
		no("置顶的", e.cat, forum.ErrBumpPinned)
		_, err = s.SetPinned(e.ctx, e.admin, th.ID, false)
		e.must(err)
		_, err = s.SetLocked(e.ctx, e.admin, th.ID, true)
		e.must(err)
		no("锁了的", e.cat, forum.ErrLocked)
		_, err = s.SetLocked(e.ctx, e.admin, th.ID, false)
		e.must(err)
		poor := e.rich("穷光蛋", 19)
		mine := e.post(poor, "没钱的")
		_, err = e.use(poor, mine, forum.ShopBump, 0)
		wantErr(t, err, forum.ErrCoins)
		if x := e.get(mine); x.BumpedAt != nil {
			t.Error("星砂不够，却顶上去了")
		}
		_, _, err = s.SaveShopItem(e.ctx, e.admin, e.bump.ID, forum.ShopInput{Name: "顶上去", Price: 20, MinLevel: 9})
		e.must(err)
		_, err = e.use(e.cat, th, forum.ShopBump, 0)
		wantErr(t, err, forum.ErrShopLevel)
		for _, c := range []int{0, len(forum.Tints) + 1} {
			if _, err = e.use(e.cat, th, forum.ShopTint, c); err == nil {
				t.Errorf("没有第 %d 种颜色", c)
			}
		}
		e.want("一次都没扣", e.cat, 1000)
	})
}

// 连点两下、两个窗口一起点，都只扣一次。
func TestBumpOnce(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newProps(t, s)
		th := e.post(e.cat, "抢着顶")
		a, err := s.UseProp(e.ctx, e.cat, th.ID, forum.ShopBump, 0, "same")
		e.must(err)
		b, err := s.UseProp(e.ctx, e.cat, th.ID, forum.ShopBump, 0, "same")
		e.must(err)
		if a.ID != b.ID {
			t.Errorf("同一个 key 记了两单：%d、%d", a.ID, b.ID)
		}
		e.want("连点两下", e.cat, 980)
		th = e.post(e.cat, "两个窗口")
		var wg sync.WaitGroup
		for i := range 6 {
			wg.Go(func() {
				u := *e.cat
				_, _ = s.UseProp(e.ctx, &u, th.ID, forum.ShopBump, 0, "w"+strconv.Itoa(i))
			})
		}
		wg.Wait()
		e.want("六个窗口一起点", e.cat, 960)
	})
}

func TestTint(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newProps(t, s)
		th := e.post(e.cat, "上颜色")
		color := func(what, want string, days float64) {
			t.Helper()
			x := e.get(th)
			if got := forum.TintOf(x, e.now); got != want {
				t.Fatalf("%s：颜色是 %q，应为 %q", what, got, want)
			}
			if want != "" {
				if got := x.TintUntil.Sub(e.now).Hours() / 24; got != days {
					t.Fatalf("%s：还有 %v 天，应为 %v", what, got, days)
				}
			}
		}
		one, err := e.use(e.cat, th, forum.ShopTint, forum.TintNo("blue"))
		e.must(err)
		color("第一次", "blue", 3)
		e.want("第一次", e.cat, 970)
		e.now = e.now.Add(24 * time.Hour)
		two, err := e.use(e.cat, th, forum.ShopTint, forum.TintNo("plum"))
		e.must(err)
		color("换个颜色，天数往后加", "plum", 5)
		_, err = s.RefundShopOrder(e.ctx, e.admin, one.ID, "")
		e.must(err)
		color("退掉第一单，第二单还亮三天", "plum", 3)
		_, err = s.RefundShopOrder(e.ctx, e.admin, two.ID, "")
		e.must(err)
		color("都退了", "", 0)
		e.want("都退了", e.cat, 1000)

		_, err = e.use(e.cat, th, forum.ShopTint, forum.TintNo("red"))
		e.must(err)
		e.now = e.now.Add(3 * 24 * time.Hour)
		color("到期了", "", 0)
		_, _, err = s.SaveShopItem(e.ctx, e.admin, e.tint.ID, forum.ShopInput{Name: "上颜色", Price: 1, Days: forum.MaxTintDays})
		e.must(err)
		for range forum.MaxTintLeft / forum.MaxTintDays {
			_, err = e.use(e.cat, th, forum.ShopTint, forum.TintNo("gold"))
			e.must(err)
		}
		_, err = e.use(e.cat, th, forum.ShopTint, forum.TintNo("gold"))
		wantErr(t, err, forum.ErrTintEnough)
		color("够长了", "gold", forum.MaxTintLeft)

		wantErr(t, s.ClearTint(e.ctx, e.cat, th.ID), forum.ErrForbidden)
		e.must(s.ClearTint(e.ctx, e.admin, th.ID))
		e.must(s.ClearTint(e.ctx, e.admin, th.ID)) // 已经没有了，再点一下不算
		color("版主去掉了", "", 0)
		if n, err := s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionThreadTintOff), modlog.ThreadID(th.ID)).Count(e.ctx); err != nil || n != 1 {
			t.Errorf("管理日志记了 %d 条：%v", n, err)
		}
	})
}

func TestBumpRefund(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newProps(t, s)
		old, fresh := e.post(e.cat, "老的"), e.post(e.dog, "新的")
		was := e.get(old)
		o, err := e.use(e.cat, old, forum.ShopBump, 0)
		e.must(err)
		e.order("顶上去", forum.SortActive, old, fresh)
		_, err = s.RefundShopOrder(e.ctx, e.admin, o.ID, "")
		e.must(err)
		x := e.get(old)
		if x.BumpedAt != nil || x.RepliedAt != nil || !x.LastPostAt.Equal(was.LastPostAt) {
			t.Errorf("退了以后：%v", x)
		}
		e.order("退了，回到原来的位置", forum.SortActive, fresh, old)
		e.want("退了", e.cat, 1000)
		for range forum.BumpPerDay { // 退掉的不算次数
			_, err = e.use(e.cat, old, forum.ShopBump, 0)
			e.must(err)
			old = e.post(e.cat, "再来一个")
		}
		// 注销、导出的时候带得出来
		_, err = e.use(e.cat, old, forum.ShopBump, 0)
		wantErr(t, err, forum.ErrBumpLimit)
	})
}
