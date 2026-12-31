package web_test

import (
	"context"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

var shopKeyRe = regexp.MustCompile(`name="key" value="([^"]+)"`)

func TestShopPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, cat := regUser(t, e, "站长"), regUser(t, e, "阿猫")
	guest := e.client(false)

	// 默认关着：没有入口，也没有这一页
	for _, u := range []string{"/shop", "/shop/orders"} {
		res, _ := e.do(cat, "GET", u, nil, nil)
		expect(t, res, 404)
	}
	res, html := e.do(cat, "GET", "/", nil, nil)
	expect(t, res, 200)
	notContains(t, "关着时没有入口", html, `href="/shop"`)

	// 后台：用户进不来；没打开也能先上架
	for _, u := range []string{"/admin/plugins", "/admin/plugins/shop", "/admin/plugins/shop/orders"} {
		res, _ = e.do(cat, "GET", u, nil, nil)
		expect(t, res, 403)
		res, html = e.do(admin, "GET", u, nil, nil)
		expect(t, res, 200)
		contains(t, "后台菜单", html, `href="/admin/plugins"`, `href="/admin/apps"`)
	}
	res, _ = e.do(cat, "POST", "/admin/plugins/shop/toggle", url.Values{"on": {"1"}}, nil)
	expect(t, res, 403)
	res, html = e.do(admin, "GET", "/admin/plugins/shop", nil, nil)
	contains(t, "关着时提一句", html, "商城当前已关闭", "上架商品")
	res, html = e.do(admin, "POST", "/admin/plugins/shop/items", url.Values{"kind": {"manual"}, "name": {"贴纸 <b>"}, "price": {"x"}}, nil)
	expect(t, res, 422)
	contains(t, "价钱不对", html, "请填写 0 到 1000000 的整数", `value="贴纸 &lt;b&gt;"`)
	add := func(v url.Values) {
		t.Helper()
		res, _ := e.do(admin, "POST", "/admin/plugins/shop/items", v, nil)
		expect(t, res, 303)
	}
	add(url.Values{"kind": {"manual"}, "name": {"贴纸 <b>"}, "about": {"寄到家"}, "ask": {"收货地址"}, "price": {"20"}, "stock": {"5"}, "per_user": {"1"}, "min_level": {""}})
	add(url.Values{"kind": {"code"}, "name": {"视频会员"}, "price": {"30"}, "codes": {"SECRET-1\nSECRET-2"}, "stock": {""}})
	res, _ = e.do(admin, "POST", "/admin/plugins/nope/toggle", url.Values{"on": {"1"}}, nil)
	expect(t, res, 404)
	res, _ = e.do(admin, "POST", "/admin/plugins/shop/toggle", url.Values{"on": {"1"}}, nil)
	expect(t, res, 303)
	res, html = e.do(admin, "GET", res.Header.Get("Location"), nil, nil)
	contains(t, "打开了", html, "已开启", "星砂商城", `value="0"`)

	// 用户
	res, html = e.do(cat, "GET", "/", nil, nil)
	contains(t, "有入口了", html, `href="/shop"`)
	res, html = e.do(guest, "GET", "/shop", nil, nil)
	expect(t, res, 200)
	contains(t, "游客看得到东西", html, "贴纸 &lt;b&gt;", "视频会员", "剩余 2 件", "/login?next=")
	notContains(t, "码不能露出来", html, "SECRET-", `name="key"`)
	res, html = e.do(cat, "GET", "/shop", nil, nil)
	contains(t, "星砂不够", html, "还差 20")
	me := mustUser(t, e, "阿猫")
	if err := e.svc.DB().User.UpdateOneID(me.ID).SetCoins(100).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := e.svc.ShopItems(ctx, true)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	sticker, video := "/shop/"+strconv.Itoa(rows[0].ID), "/shop/"+strconv.Itoa(rows[1].ID)
	_, html = e.do(cat, "GET", "/shop", nil, nil)
	key := shopKeyRe.FindStringSubmatch(html)[1]
	contains(t, "能换了", html, "确定，花费 20 星砂", "收货地址")
	res, html = e.do(cat, "POST", sticker, url.Values{"key": {key}, "input": {""}}, nil)
	expect(t, res, 422)
	contains(t, "没填地址", html, "请填写：收货地址")
	res, _ = e.do(cat, "POST", video, url.Values{"key": {key}}, nil)
	expect(t, res, 303)
	to := res.Header.Get("Location")
	res, _ = e.do(cat, "POST", video, url.Values{"key": {key}}, nil) // 连点两下
	expect(t, res, 303)
	if res.Header.Get("Location") != to {
		t.Error("应该是同一单")
	}
	res, html = e.do(cat, "GET", strings.SplitN(to, "#", 2)[0], nil, nil)
	expect(t, res, 200)
	contains(t, "换到了", html, "SECRET-1", "兑换码见下方", ">70<")
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Error("有兑换码，不该让浏览器存")
	}
	res, _ = e.do(cat, "POST", sticker, url.Values{"key": {"k2"}, "input": {"火星 <1> 号"}}, nil)
	expect(t, res, 303)
	res, html = e.do(cat, "POST", sticker, url.Values{"key": {"k3"}, "input": {"再来"}}, nil)
	expect(t, res, 422)
	contains(t, "一人一件", html, "该商品已达兑换上限")
	_, html = e.do(cat, "GET", "/wallet", nil, nil)
	contains(t, "流水", html, "商城兑换", "视频会员", `href="/shop"`)

	// 后台处理
	_, html = e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "概况上说一声", html, "商城订单")
	_, html = e.do(admin, "GET", "/admin/plugins", nil, nil)
	contains(t, "卡片上说一声", html, "有 1 单待处理")
	res, html = e.do(admin, "GET", "/admin/plugins/shop/orders", nil, nil)
	contains(t, "等处理的", html, "火星 &lt;1&gt; 号", "阿猫", "退回 20 星砂")
	notContains(t, "自动发的不用管", html, "SECRET-1")
	os, _, _ := e.svc.ShopOrders(ctx, true, 1)
	order := "/admin/plugins/shop/orders/" + strconv.Itoa(os[0].ID)
	res, _ = e.do(cat, "POST", order, url.Values{"do": {"refund"}}, nil)
	expect(t, res, 403)
	res, _ = e.do(admin, "POST", order, url.Values{"do": {"done"}, "reply": {"单号 9527"}}, nil)
	expect(t, res, 303)
	res, html = e.do(admin, "POST", order, url.Values{"do": {"done"}}, nil)
	expect(t, res, 422)
	res, html = e.do(cat, "GET", "/notifications", nil, nil)
	contains(t, "告诉他了", html, "“贴纸 &lt;b&gt;”已处理完成", "单号 9527")
	_, html = e.do(cat, "GET", "/notifications", nil, nil)
	notContains(t, "看过就收起来", html, "单号 9527")
	res, _ = e.do(admin, "POST", order, url.Values{"do": {"refund"}}, nil)
	expect(t, res, 303)
	if u := mustUser(t, e, "阿猫"); u.Coins != 70 {
		t.Errorf("退回来了，应该有 70：%d", u.Coins)
	}
	_, html = e.do(admin, "GET", "/admin/plugins/shop/orders?all=1", nil, nil)
	contains(t, "全部订单", html, "SECRET-1", "已退回")

	// 商品卡上的按钮
	item := "/admin/plugins/shop/items/" + strconv.Itoa(rows[1].ID)
	res, _ = e.do(admin, "POST", item, url.Values{"name": {"视频会员"}, "price": {"30"}, "codes": {"SECRET-1\nSECRET-3"}}, nil)
	expect(t, res, 303)
	_, html = e.do(admin, "GET", strings.SplitN(res.Header.Get("Location"), "#", 2)[0], nil, nil)
	contains(t, "加了一个", html, "新增 1 个兑换码")
	for _, do := range []string{"clear", "toggle", "delete"} {
		res, _ = e.do(admin, "POST", item+"/"+do, nil, nil)
		expect(t, res, 303)
	}
	res, _ = e.do(admin, "POST", item+"/nope", nil, nil)
	expect(t, res, 404)
	_, html = e.do(cat, "GET", "/shop", nil, nil)
	notContains(t, "删掉了", html, "视频会员")

	// 关掉：入口和页面都没有，单子还在
	res, _ = e.do(admin, "POST", "/admin/plugins/shop/toggle", url.Values{"on": {"0"}}, nil)
	expect(t, res, 303)
	res, _ = e.do(cat, "GET", "/shop", nil, nil)
	expect(t, res, 404)
	if on, _ := e.svc.PluginOn(ctx, forum.PluginShop); on {
		t.Error("关掉了")
	}
	if os, _, _ := e.svc.ShopOrdersOf(ctx, me.ID, 1); len(os) != 2 {
		t.Errorf("单子还在：%d", len(os))
	}
}

// 有人换东西时发 Webhook，不带用户填的和兑换码。
func TestShopWebhook(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "http://forum.example.com")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.web.StartBackground(ctx)
	k := newHookSink(t)
	admin, _ := regUser(t, e, "站长"), regUser(t, e, "阿猫")
	res, _ := e.do(admin, "POST", "/admin/webhooks", url.Values{"name": {"x"}, "url": {k.URL}, "event": {forum.HookOrder}}, nil)
	expect(t, res, 303)
	boss, cat := mustUser(t, e, "站长"), mustUser(t, e, "阿猫")
	if err := e.svc.SetPlugin(ctx, boss, forum.PluginShop, true); err != nil {
		t.Fatal(err)
	}
	it, _, err := e.svc.SaveShopItem(ctx, boss, 0, forum.ShopInput{Kind: forum.ShopManual, Name: "贴纸", Ask: "地址", Stock: -1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.BuyShopItem(ctx, cat, it.ID, "火星 1 号", "k"); err != nil {
		t.Fatal(err)
	}
	g := k.next(t, "换东西")
	g.want(t, "换东西", "event", "shop.ordered", "data.order.name", "贴纸", "data.order.status", "wait", "data.user.name", "阿猫")
	if strings.Contains(string(g.raw), "火星") {
		t.Errorf("地址不能发出去：%s", g.raw)
	}
}
