package forum_test

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/shoporder"
	"sunkenstar/internal/forum"
)

type shopEnv struct {
	*testing.T
	s     *forum.Service
	ctx   context.Context
	admin *ent.User
	n     atomic.Int64
}

func newShop(t *testing.T, s *forum.Service) *shopEnv {
	t.Helper()
	admin, _ := setup(t, s)
	e := &shopEnv{T: t, s: s, ctx: context.Background(), admin: admin}
	e.must(s.SetPlugin(e.ctx, admin, forum.PluginShop, true))
	return e
}

func (e *shopEnv) must(err error) {
	e.Helper()
	if err != nil {
		e.Fatal(err)
	}
}

func (e *shopEnv) rich(name string, coins int) *ent.User {
	e.Helper()
	u := register(e.T, e.s, name)
	u, err := e.s.DB().User.UpdateOneID(u.ID).SetCoins(coins).Save(e.ctx)
	e.must(err)
	return u
}

func (e *shopEnv) add(in forum.ShopInput) *ent.ShopItem {
	e.Helper()
	it, _, err := e.s.SaveShopItem(e.ctx, e.admin, 0, in)
	e.must(err)
	return it
}

func (e *shopEnv) buy(u *ent.User, it *ent.ShopItem, input string) (*ent.ShopOrder, error) {
	return e.s.BuyShopItem(e.ctx, u, it.ID, input, "k"+strconv.FormatInt(e.n.Add(1), 10))
}

func (e *shopEnv) want(what string, u *ent.User, coins int) {
	e.Helper()
	if got := reload(e.T, e.s, u).Coins; got != coins {
		e.Errorf("%s：还有 %d 星砂，应为 %d", what, got, coins)
	}
}

func TestPlugins(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		cat := register(t, s, "阿猫")
		for _, k := range forum.Plugins {
			if on, err := s.PluginOn(ctx, k); err != nil || on {
				t.Errorf("%s 应该默认关着：%v %v", k, on, err)
			}
		}
		wantErr(t, s.SetPlugin(ctx, cat, forum.PluginShop, true), forum.ErrForbidden)
		wantErr(t, s.SetPlugin(ctx, admin, "nope", true), forum.ErrNotFound)
		if err := s.SetPlugin(ctx, admin, forum.PluginShop, true); err != nil {
			t.Fatal(err)
		}
		if on, _ := s.PluginOn(ctx, forum.PluginShop); !on {
			t.Error("打开了")
		}
		if err := s.SetPlugin(ctx, admin, forum.PluginShop, false); err != nil {
			t.Fatal(err)
		}
		if on, _ := s.PluginOn(ctx, forum.PluginShop); on {
			t.Error("关掉了")
		}
	})
}

func TestShop(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newShop(t, s)
		cat, dog := e.rich("阿猫", 100), e.rich("阿狗", 100)

		// 填错的
		var fe forum.FormError
		_, _, err := s.SaveShopItem(e.ctx, e.admin, 0, forum.ShopInput{Kind: "x", Price: -1, Stock: -2, PerUser: -1, MinLevel: 99})
		if !errors.As(err, &fe) || len(fe) != 6 {
			t.Fatalf("每一样都不对：%v", err)
		}
		_, _, err = s.SaveShopItem(e.ctx, cat, 0, forum.ShopInput{Kind: forum.ShopManual, Name: "贴纸"})
		wantErr(t, err, forum.ErrForbidden)

		// 换图：只收论坛自己的图和 https 的；没有图就谈不上铺满
		for _, u := range []string{"javascript:alert(1)", "http://example.com/a.png", "/uploads/../x.png", "/logo.png"} {
			if _, _, err := s.SaveShopItem(e.ctx, e.admin, 0, forum.ShopInput{Kind: forum.ShopManual, Name: "贴纸", Image: u}); !errors.As(err, &fe) || fe["image"] == "" {
				t.Fatalf("%s 不该收：%v", u, err)
			}
		}
		pic := e.add(forum.ShopInput{Kind: forum.ShopManual, Name: "带图的", Price: 999, Image: "https://img.example.com/a.png", ImageFull: true})
		if pic.Image != "https://img.example.com/a.png" || !pic.ImageFull {
			t.Fatalf("图没存上：%+v", pic)
		}
		pic, _, err = s.SaveShopItem(e.ctx, e.admin, pic.ID, forum.ShopInput{Kind: forum.ShopManual, Name: "带图的", Price: 999, ImageFull: true})
		if e.must(err); pic.Image != "" || pic.ImageFull {
			t.Fatalf("换回自带的图案：%+v", pic)
		}
		_, err = s.DeleteShopItem(e.ctx, e.admin, pic.ID)
		e.must(err)

		// 兑换码：一人发一个，发完就没了
		codes := e.add(forum.ShopInput{Kind: forum.ShopCodes, Name: "视频会员 7 天", Price: 30, Codes: "AAA-1\n\n BBB-2 \r\nAAA-1\n"})
		row := func(id int) forum.ShopRow {
			t.Helper()
			rs, err := s.ShopItems(e.ctx, true)
			e.must(err)
			for _, r := range rs {
				if r.ID == id {
					return r
				}
			}
			t.Fatalf("没有 %d", id)
			return forum.ShopRow{}
		}
		if r := row(codes.ID); r.Left != 2 || !r.CanSell() {
			t.Fatalf("该有两个码：%+v", r)
		}
		o, err := e.buy(cat, codes, "不用填的")
		e.must(err)
		if o.Code != "AAA-1" || o.Status != shoporder.StatusDone || o.Input != "" || cat.Coins != 70 {
			t.Fatalf("换到的：%+v，还有 %d", o, cat.Coins)
		}
		e.want("换了兑换码", cat, 70)
		if l, _ := s.DB().CoinLog.Query().Where(coinlog.UserID(cat.ID), coinlog.ReasonEQ(coinlog.ReasonShop)).Only(e.ctx); l == nil || l.Amount != -30 || l.Note != "视频会员 7 天" {
			t.Errorf("流水：%+v", l)
		}
		// 发出去的再贴一次不会再发
		_, n, err := s.SaveShopItem(e.ctx, e.admin, codes.ID, forum.ShopInput{Name: "视频会员 7 天", Price: 30, Codes: "AAA-1\nBBB-2\nCCC-3"})
		e.must(err)
		if n != 1 || row(codes.ID).Left != 2 {
			t.Errorf("加了 %d 个，还有 %d 个", n, row(codes.ID).Left)
		}
		same, err := s.BuyShopItem(e.ctx, dog, codes.ID, "", "same")
		e.must(err)
		again, err := s.BuyShopItem(e.ctx, dog, codes.ID, "", "same")
		e.must(err)
		if same.ID != again.ID || again.Code != "BBB-2" {
			t.Errorf("连点两下只算一次：%+v %+v", same, again)
		}
		e.want("连点两下", dog, 70)
		_, err = e.buy(dog, codes, "")
		e.must(err)
		_, err = e.buy(dog, codes, "")
		wantErr(t, err, forum.ErrShopGone)
		e.want("换完了不扣", dog, 40)

		// 勋章：一人一枚
		b, err := s.SaveSiteBadge(e.ctx, e.admin, 0, forum.SiteBadgeInput{Name: "老板", About: "换来的", Tier: "gold", Glyph: "gem"})
		e.must(err)
		badge := e.add(forum.ShopInput{Kind: forum.ShopBadge, Name: "老板勋章", Badge: b.Site, Price: 10, Stock: 5})
		o, err = e.buy(cat, badge, "")
		e.must(err)
		has := func(u *ent.User) bool {
			bs, err := s.UserBadges(e.ctx, u.ID)
			e.must(err)
			for _, x := range bs {
				if x.Site == b.Site {
					return true
				}
			}
			return false
		}
		if !has(cat) || row(badge.ID).Left != 4 || row(badge.ID).Sold != 1 {
			t.Errorf("该戴上了，还剩 4：%+v", row(badge.ID).ShopItem)
		}
		_, err = e.buy(cat, badge, "")
		wantErr(t, err, forum.ErrShopHave)
		e.want("已经有的不扣", cat, 60)
		_, err = s.RefundShopOrder(e.ctx, e.admin, o.ID, "发错了")
		e.must(err)
		if has(cat) || row(badge.ID).Left != 5 || row(badge.ID).Sold != 0 {
			t.Errorf("退了以后勋章收回来，库存加回去：%+v", row(badge.ID).ShopItem)
		}
		e.want("退了", cat, 70)
		_, err = s.RefundShopOrder(e.ctx, e.admin, o.ID, "")
		wantErr(t, err, forum.ErrShopDone)
		e.want("不能退两回", cat, 70)
		if os, _ := s.UnseenShopOrders(e.ctx, cat.ID); len(os) != 1 || os[0].Reply != "发错了" {
			t.Errorf("该告诉他退了：%+v", os)
		}
		if n, _ := s.BellCount(e.ctx, cat.ID); n == 0 {
			t.Error("铃铛该有数")
		}
		e.must(s.MarkShopSeen(e.ctx, cat.ID))
		if os, _ := s.UnseenShopOrders(e.ctx, cat.ID); len(os) != 0 {
			t.Error("看过了")
		}
		if _, err := s.DeleteSiteBadge(e.ctx, e.admin, b.Site); err != nil {
			t.Fatal(err)
		}
		if r := row(badge.ID); !r.Lost || r.CanSell() {
			t.Errorf("勋章没了就换不了：%+v", r)
		}
		_, err = e.buy(cat, badge, "")
		wantErr(t, err, forum.ErrShopGone)

		// 要管理员动手的：要填、限购、等级
		mail := e.add(forum.ShopInput{Kind: forum.ShopManual, Name: "贴纸", Ask: "收货地址", Price: 20, Stock: 3, PerUser: 1})
		_, err = e.buy(cat, mail, " ")
		if !errors.As(err, &fe) || fe["input"] == "" {
			t.Fatalf("要填地址：%v", err)
		}
		o, err = e.buy(cat, mail, "火星 1 号\n第二行")
		e.must(err)
		if o.Status != shoporder.StatusWait || o.Input != "火星 1 号\n第二行" {
			t.Errorf("等处理：%+v", o)
		}
		_, err = e.buy(cat, mail, "再来一份")
		wantErr(t, err, forum.ErrShopLimit)
		if n, _ := s.ShopWaiting(e.ctx); n != 1 || row(mail.ID).Waiting != 1 {
			t.Error("有一单等着")
		}
		_, err = s.FinishShopOrder(e.ctx, cat, o.ID, "")
		wantErr(t, err, forum.ErrForbidden)
		o, err = s.FinishShopOrder(e.ctx, e.admin, o.ID, "单号 123")
		e.must(err)
		if o.Status != shoporder.StatusDone || o.Reply != "单号 123" || o.HandledBy == nil {
			t.Errorf("处理好了：%+v", o)
		}
		_, err = s.FinishShopOrder(e.ctx, e.admin, o.ID, "")
		wantErr(t, err, forum.ErrShopDone)

		high := e.add(forum.ShopInput{Kind: forum.ShopManual, Name: "改头衔", MinLevel: 5, Stock: -1})
		_, err = e.buy(cat, high, "")
		wantErr(t, err, forum.ErrShopLevel)
		_, _, err = s.SaveShopItem(e.ctx, e.admin, high.ID, forum.ShopInput{Name: "改头衔", Price: 1000, Stock: -1})
		e.must(err)
		_, err = e.buy(cat, high, "")
		wantErr(t, err, forum.ErrCoins)

		// 下架、删掉
		_, err = s.SetShopItemOff(e.ctx, e.admin, mail.ID, true)
		e.must(err)
		_, err = e.buy(dog, mail, "地址")
		wantErr(t, err, forum.ErrNotFound)
		if rs, _ := s.ShopItems(e.ctx, false); len(rs) != 3 {
			t.Errorf("用户看到 %d 件", len(rs))
		}
		_, err = s.DeleteShopItem(e.ctx, e.admin, mail.ID)
		e.must(err)
		os, _, err := s.ShopOrdersOf(e.ctx, cat.ID, 1)
		e.must(err)
		if len(os) != 3 || os[0].Name != "贴纸" || os[0].ItemID != nil {
			t.Errorf("单子还在：%+v", os)
		}
		before := reload(t, s, cat).Coins
		_, err = s.RefundShopOrder(e.ctx, e.admin, os[0].ID, "")
		e.must(err)
		e.want("东西删了也能退", cat, before+20)

		// 关掉以后换不了
		e.must(s.SetPlugin(e.ctx, e.admin, forum.PluginShop, false))
		_, err = e.buy(cat, high, "")
		wantErr(t, err, forum.ErrNotFound)

		// 码清掉
		_, _, err = s.SaveShopItem(e.ctx, e.admin, codes.ID, forum.ShopInput{Name: "视频会员 7 天", Codes: "X1\nX2"})
		e.must(err)
		if n, err := s.ClearShopCodes(e.ctx, e.admin, codes.ID); err != nil || n != 2 {
			t.Errorf("清掉 %d %v", n, err)
		}
	})
}

// 好多人抢最后几件：不会多卖，也不会扣了星砂没给。
func TestShopTogether(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newShop(t, s)
		it := e.add(forum.ShopInput{Kind: forum.ShopManual, Name: "限量", Price: 10, Stock: 3})
		cs := e.add(forum.ShopInput{Kind: forum.ShopCodes, Name: "码", Price: 1, Codes: "1\n2\n3"})
		var wg sync.WaitGroup
		var got, code atomic.Int32
		us := make([]*ent.User, 8)
		for i := range us {
			us[i] = e.rich("人"+strconv.Itoa(i), 50)
		}
		for _, u := range us {
			for _, x := range []struct {
				it *ent.ShopItem
				n  *atomic.Int32
			}{{it, &got}, {cs, &code}} {
				wg.Go(func() {
					me := *u
					switch _, err := e.buy(&me, x.it, ""); {
					case err == nil:
						x.n.Add(1)
					case !errors.Is(err, forum.ErrShopGone):
						t.Error(err)
					}
				})
			}
		}
		wg.Wait()
		if got.Load() != 3 || code.Load() != 3 {
			t.Fatalf("卖出去 %d 件、%d 个码，应该都是 3", got.Load(), code.Load())
		}
		sum := 0
		for _, u := range us {
			sum += reload(t, s, u).Coins
		}
		if sum != 8*50-33 {
			t.Errorf("一共还有 %d", sum)
		}
		seen := map[string]bool{}
		os, _ := s.DB().ShopOrder.Query().Where(shoporder.CodeNEQ("")).All(e.ctx)
		for _, o := range os {
			if seen[o.Code] {
				t.Errorf("%s 发给了两个人", o.Code)
			}
			seen[o.Code] = true
		}
	})
}
