package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

// 道具从头走一遍：站长上架，楼主在帖子页用，列表里看得到，版主去掉颜色，站长退单。
func TestPropsPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, cat, dog := regUser(t, e, "站长"), regUser(t, e, "阿猫"), regUser(t, e, "阿狗")
	tid := e.postThread(cat, "周末去哪爬山", "杭州附近")
	other := e.postThread(dog, "后来发的", "排在上面")
	th := "/t/" + strconv.Itoa(tid)
	setCoins := func(name string, n int) {
		t.Helper()
		if err := e.svc.DB().User.UpdateOneID(mustUser(t, e, name).ID).SetCoins(n).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	setCoins("阿猫", 60)
	use := func(c *http.Client, path string, v url.Values) (*http.Response, string) {
		t.Helper()
		return e.do(c, "POST", path+"/props", v, nil)
	}

	// 没开商城、没上架：没有"用道具"，硬发过去也没有
	page := func(c *http.Client, path string) string {
		t.Helper()
		res, html := e.do(c, "GET", path, nil, nil)
		expect(t, res, 200)
		return html
	}
	notContains(t, "没开商城", page(cat, th), `id="props"`)
	res, _ := use(cat, th, url.Values{"kind": {"bump"}, "key": {"a"}})
	expect(t, res, 404)
	res, _ = e.do(admin, "POST", "/admin/plugins/shop/toggle", url.Values{"on": {"1"}}, nil)
	expect(t, res, 303)
	notContains(t, "没上架", page(cat, th), `id="props"`)

	// 上架：一种一件，天数有限
	add := func(v url.Values, code int) string {
		t.Helper()
		res, html := e.do(admin, "POST", "/admin/plugins/shop/items", v, nil)
		expect(t, res, code)
		return html
	}
	contains(t, "天数", add(url.Values{"kind": {"tint"}, "name": {"标题上颜色"}, "price": {"30"}, "days": {"31"}}, 422), "1 到 30")
	add(url.Values{"kind": {"bump"}, "name": {"顶一下 <b>"}, "about": {"排到最前面"}, "price": {"20"}}, 303)
	add(url.Values{"kind": {"tint"}, "name": {"标题上颜色"}, "price": {"30"}, "days": {"3"}}, 303)
	contains(t, "只能有一件", add(url.Values{"kind": {"bump"}, "name": {"再来"}, "price": {"1"}}, 422), "这种只能有一件")
	contains(t, "后台说一声", page(admin, "/admin/plugins/shop"), "已经有一件了", "一天一次", "亮 3 天")
	html := page(cat, "/shop")
	contains(t, "商城里", html, "顶一下 &lt;b&gt;", "去我的帖子里用", `href="/u/`+url.PathEscape("阿猫")+`"`)
	notContains(t, "不在商城里换", html, "确定，花 20 星砂")

	// 只有楼主有
	html = page(cat, th)
	contains(t, "楼主", html, `id="props"`, "顶一下 &lt;b&gt;", "排到最前面", "同一个帖子一天一次", "亮 3 天", "就用这个颜色", `value="plum"`)
	notContains(t, "没用过时收着", html, `id="props" open`)
	key := shopKeyRe.FindStringSubmatch(html)[1]
	for _, c := range []*http.Client{admin, dog, e.client(false)} {
		notContains(t, "别人没有", page(c, th), `id="props"`)
	}
	res, _ = use(dog, th, url.Values{"kind": {"bump"}, "key": {key}})
	expect(t, res, 403)
	res, _ = use(e.client(false), th, url.Values{"kind": {"bump"}, "key": {key}})
	if res.StatusCode == 200 || strings.Contains(res.Header.Get("Location"), "used=") {
		t.Errorf("没登录：%d %s", res.StatusCode, res.Header.Get("Location"))
	}

	// 顶：排到前面，标着顶，只扣一次
	first := func() string {
		t.Helper()
		html := page(dog, "/?sort=active")
		a, b := strings.Index(html, "周末去哪爬山"), strings.Index(html, "后来发的")
		if a < 0 || b < 0 {
			t.Fatal("列表里少了")
		}
		if a < b {
			return "周末去哪爬山"
		}
		return "后来发的"
	}
	if first() != "后来发的" {
		t.Error("顶之前后来发的在前")
	}
	for range 2 { // 连点两下
		res, _ = use(cat, th, url.Values{"kind": {"bump"}, "key": {key}})
		expect(t, res, 303)
	}
	contains(t, "说一声", page(cat, res.Header.Get("Location")), "顶上去了，花了 20 星砂。", "今天顶过了，明天再来")
	if first() != "周末去哪爬山" {
		t.Error("顶了该在前面")
	}
	contains(t, "标着顶", page(dog, "/?sort=active"), "tag-bump")
	if u := mustUser(t, e, "阿猫"); u.Coins != 40 {
		t.Errorf("该剩 40：%d", u.Coins)
	}
	res, html = use(cat, th, url.Values{"kind": {"bump"}, "key": {"b"}})
	expect(t, res, 422)
	contains(t, "今天顶过了", html, `id="props" open`, `role="alert"`)

	// 上颜色
	res, html = use(cat, th, url.Values{"kind": {"tint"}, "tint": {"pink"}, "key": {"c"}})
	expect(t, res, 422)
	contains(t, "没这种颜色", html, "选一个颜色", `id="props" open`)
	res, _ = use(cat, th, url.Values{"kind": {"tint"}, "tint": {"plum"}, "key": {"d"}})
	expect(t, res, 303)
	contains(t, "说一声", page(cat, res.Header.Get("Location")), "“水母”", `class="tt tt-plum"`, "还差 20")
	contains(t, "列表里也有", page(dog, "/"), `class="tt tt-plum"`)
	api := newToken(t, e, "站长").call(200, "GET", "/threads/"+strconv.Itoa(tid), nil)["thread"]
	if sent := at(api, "created_at"); at(api, "title_color") != "plum" || at(api, "bumped_at") == nil || at(api, "last_post_at") != sent {
		t.Error("接口里写着颜色和顶的时间，最后回复还是发帖的时间", api)
	}
	res, html = use(cat, th, url.Values{"kind": {"tint"}, "tint": {"red"}, "key": {"e"}})
	expect(t, res, 422)
	contains(t, "星砂不够，颜色留着", html, "星砂不够", `value="red" checked`)

	// 单子连着帖子；版主去掉颜色，记日志
	contains(t, "我换过的", page(cat, "/shop/orders"), `href="`+th+`"`, "用在这个帖子")
	contains(t, "后台的单子", page(admin, "/admin/plugins/shop/orders?all=1"), `href="`+th+`"`)
	notContains(t, "楼主自己没有版务", page(cat, th), "去掉标题颜色")
	res, _ = e.do(cat, "POST", th+"/mod", url.Values{"action": {"untint"}}, nil)
	expect(t, res, 403)
	contains(t, "版主有", page(admin, th), "去掉标题颜色")
	res, _ = e.do(admin, "POST", th+"/mod", url.Values{"action": {"untint"}}, nil)
	expect(t, res, 303)
	notContains(t, "去掉了", page(dog, "/"), "tt-plum")
	contains(t, "记日志", page(admin, "/admin/log"), "去掉标题颜色")

	// 退掉那次顶：回到原来的地方，星砂还他
	os, _, err := e.svc.ShopOrders(ctx, false, 1)
	if err != nil || len(os) != 2 {
		t.Fatal(os, err)
	}
	for _, o := range os {
		if string(o.Kind) == forum.ShopBump {
			res, _ = e.do(admin, "POST", "/admin/plugins/shop/orders/"+strconv.Itoa(o.ID), url.Values{"do": {"refund"}}, nil)
			expect(t, res, 303)
		}
	}
	if first() != "后来发的" {
		t.Error("退了该回原来的地方")
	}
	if u := mustUser(t, e, "阿猫"); u.Coins != 30 {
		t.Errorf("该有 30：%d", u.Coins)
	}

	// 锁了、置顶了
	res, _ = e.do(admin, "POST", th+"/mod", url.Values{"action": {"lock"}}, nil)
	expect(t, res, 303)
	notContains(t, "锁了没有", page(cat, th), `id="props"`)
	res, _ = use(cat, th, url.Values{"kind": {"bump"}, "key": {"f"}})
	expect(t, res, 403)
	setCoins("阿狗", 50)
	res, _ = e.do(admin, "POST", "/t/"+strconv.Itoa(other)+"/mod", url.Values{"action": {"pin"}}, nil)
	expect(t, res, 303)
	contains(t, "置顶不用顶", page(dog, "/t/"+strconv.Itoa(other)), "已经置顶了，不用顶")
}
