package web_test

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

func TestTopupPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, cat, dog := regUser(t, e, "站长"), regUser(t, e, "阿猫"), regUser(t, e, "阿狗")
	const at = "/admin/plugins/topup"

	// 关着：钱包还是老样子，竞猜能发
	res, html := e.do(cat, "GET", "/wallet", nil, nil)
	expect(t, res, 200)
	contains(t, "关着", html, "不支持充值，也不能兑换为现金", "竞猜押中")
	notContains(t, "关着", html, `id="topup"`, "/wallet/topup")
	res, _ = e.do(cat, "POST", "/wallet/topup", url.Values{"code": {"ABCD-ABCD-ABCD-ABCD"}}, nil)
	expect(t, res, 404)
	_, html = e.do(cat, "GET", "/new", nil, nil)
	contains(t, "能发竞猜", html, `name="wager_options"`)

	// 后台只有管理员进得来，没打开也能先生成
	for _, u := range []string{at, at + "/1", at + "/1/open", at + "/1/codes.txt"} {
		res, _ = e.do(cat, "GET", u, nil, nil)
		expect(t, res, 403)
	}
	for _, u := range []string{"/batches", "/shop", "/find", "/1/off", "/1/delete"} {
		res, _ = e.do(cat, "POST", at+u, url.Values{"amount": {"9"}, "count": {"9"}}, nil)
		expect(t, res, 403)
	}
	res, html = e.do(admin, "GET", at, nil, nil)
	expect(t, res, 200)
	contains(t, "关着时提一句", html, "当前已关闭", "否则属于赌博", "生成一批")
	res, html = e.do(admin, "POST", at+"/batches", url.Values{"amount": {"0"}, "count": {"x"}, "name": {"<b>店"}}, nil)
	expect(t, res, 422)
	contains(t, "填得不对", html, "请填写 1 到 1000000 的整数", "请填写 1 到 1000 的整数", `value="&lt;b&gt;店"`)
	res, _ = e.do(admin, "POST", at+"/batches", url.Values{"amount": {"300"}, "count": {"3"}, "days": {""}, "name": {"<b>店"}}, nil)
	expect(t, res, 303)
	open := func(loc string) string { // 跳回列表，那一批点开着
		t.Helper()
		page, anchor, _ := strings.Cut(loc, "#")
		res, html = e.do(admin, "GET", page, nil, nil)
		expect(t, res, 200)
		if anchor == "" || !strings.Contains(html, `id="`+anchor+`"`) {
			t.Errorf("%s 里没有要跳到的那一批", loc)
		}
		return html
	}
	html = open(res.Header.Get("Location"))
	rows, _, err := e.svc.TopupBatches(ctx, 1)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	id := strconv.Itoa(rows[0].ID)
	codes, err := e.svc.TopupFresh(ctx, rows[0].ID)
	if err != nil || len(codes) != 3 {
		t.Fatal(codes, err)
	}
	contains(t, "一批", html, "已生成", "未使用的 3 个", "已用 0 个", "剩余 3 个", "永久有效", strings.Join(codes, "\n"), "&lt;b&gt;店", at+"/"+id+"/delete")
	if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
		t.Error("有码的页面不该缓存：", cc)
	}
	res, txt := e.do(admin, "GET", at+"/"+id+"/codes.txt", nil, nil)
	expect(t, res, 200)
	if txt != strings.Join(codes, "\r\n")+"\r\n" || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("下载的不对：%q %v", txt, res.Header)
	}

	// 列表里没点开的不带着码，点开了脚本再来取；没有脚本时点进去是同一批点开着
	_, html = e.do(admin, "GET", at, nil, nil)
	contains(t, "没点开", html, `hx-get="`+at+"/"+id+`/open"`, "使用记录", at+"/"+id+`/codes.txt" data-copy-from`)
	notContains(t, "没点开的不带码", html, codes[0])
	res, html = e.do(admin, "GET", at+"/"+id+"/open", nil, nil)
	expect(t, res, 200)
	contains(t, "取来的那一块", html, "未使用的 3 个", codes[2], at+"/"+id+"/off")
	notContains(t, "只有那一块", html, "<html", "生成一批")
	if cc := res.Header.Get("Cache-Control"); cc != "no-store" {
		t.Error("有码的不该缓存：", cc)
	}

	// 去哪买
	contains(t, "还没写去哪买", func() string { _, h := e.do(admin, "GET", at, nil, nil); return h }(), "尚未填写，用户无法得知购买渠道")
	res, html = e.do(admin, "POST", at+"/shop", url.Values{"url": {"javascript:alert(1)"}, "note": {"一块钱"}}, nil)
	expect(t, res, 422)
	contains(t, "地址不对", html, "网址不正确", "一块钱")
	res, _ = e.do(admin, "POST", at+"/shop", url.Values{"url": {"https://shop.example/x?a=1&b=2"}, "note": {"一块钱 <300> 星砂"}}, nil)
	expect(t, res, 303)
	_, html = e.do(admin, "GET", strings.TrimSuffix(res.Header.Get("Location"), "#where"), nil, nil)
	contains(t, "去哪买存好了", html, "钱包中的按钮", ">shop.example<", "一块钱 &lt;300&gt; 星砂")

	// 打开
	res, _ = e.do(admin, "POST", at+"/toggle", url.Values{"on": {"1"}, "back": {"1"}}, nil)
	goesTo(t, "在自己那一页上打开的，回那一页", res, at+"?done=plugin-on")
	_, html = e.do(admin, "GET", at+"?done=plugin-on", nil, nil)
	contains(t, "打开了", html, "已开启", `aria-checked="true"`)
	notContains(t, "打开了", html, "当前已关闭")
	_, html = e.do(cat, "GET", "/wallet", nil, nil)
	contains(t, "开着", html, `id="topup"`, `href="https://shop.example/x?a=1&amp;b=2"`, "一块钱 &lt;300&gt; 星砂", "不能兑换为现金")
	notContains(t, "开着", html, "不支持充值", "竞猜押中", "到账")
	_, html = e.do(cat, "GET", "/new", nil, nil)
	notContains(t, "不能发竞猜", html, `name="wager_options"`)

	// 输错了、用掉、再输一次、别人再输
	send := func(c string, who string) (int, string) {
		t.Helper()
		cl := cat
		if who == "阿狗" {
			cl = dog
		}
		res, html := e.do(cl, "POST", "/wallet/topup", url.Values{"code": {c}}, nil)
		if res.StatusCode == 303 {
			_, html = e.do(cl, "GET", strings.TrimSuffix(res.Header.Get("Location"), "#topup"), nil, nil)
		}
		return res.StatusCode, html
	}
	n, html := send("<x>", "阿猫")
	if n != 422 {
		t.Fatal(n)
	}
	contains(t, "没有这个码", html, "该充值码不存在", `value="&lt;x&gt;"`)
	n, html = send(strings.ToLower(codes[0]), "阿猫")
	if n != 303 {
		t.Fatal(n, html)
	}
	contains(t, "到账了", html, "已到账 300 星砂，当前余额 "+strconv.Itoa(mustUser(t, e, "阿猫").Coins)+"。", "+300", "充值码", "····"+codes[0][15:])
	notContains(t, "流水里不写全", html, codes[0])
	if n, html = send(codes[0], "阿猫"); n != 422 || !strings.Contains(html, "你已使用过该充值码") {
		t.Error(n, "自己再输一次")
	}
	if n, html = send(codes[0], "阿狗"); n != 422 || !strings.Contains(html, "该充值码已被使用") {
		t.Error(n, "别人再输")
	}
	// 地址栏里写 ok=topup 不会凭空说到账
	_, html = e.do(dog, "GET", "/wallet?ok=topup", nil, nil)
	notContains(t, "没充过", html, "到账")

	// 后台：谁用的、查码、有人用过的不能删、停用
	res, _ = e.do(admin, "GET", at+"/"+id, nil, nil)
	expect(t, res, 303)
	html = open(res.Header.Get("Location"))
	contains(t, "谁用的", html, "已用 1 个", "剩余 2 个", "<dd>2</dd>", "<dd>1</dd>", "<dd>300</dd>", "未使用的 2 个", "已使用的 1 个", codes[0], `href="/u/%E9%98%BF%E7%8C%AB"`)
	notContains(t, "用过的不能删", html, at+"/"+id+"/delete")
	res, _ = e.do(admin, "POST", at+"/"+id+"/delete", nil, nil)
	goesTo(t, "用过的不能删", res, at+"?at="+id+"&done=keep#batch-"+id)
	contains(t, "用过的不能删", open(res.Header.Get("Location")), "不能删除，可以停用")
	for c, want := range map[string]string{codes[0]: " 使用，使用者", codes[1]: "未使用，可以正常使用", "没有的": "该充值码不存在。"} {
		res, html = e.do(admin, "POST", at+"/find", url.Values{"code": {c}}, nil)
		expect(t, res, 200)
		contains(t, "查 "+c, html, want)
	}
	res, _ = e.do(admin, "POST", at+"/"+id+"/off", nil, nil)
	expect(t, res, 303)
	if n, html = send(codes[1], "阿狗"); n != 422 || !strings.Contains(html, "该充值码已停用或已过期") {
		t.Error(n, "停用了")
	}
	res, html = e.do(admin, "POST", at+"/find", url.Values{"code": {codes[1]}}, nil)
	expect(t, res, 200)
	contains(t, "停用了查得出来", html, "但这一批已停用或已过期", "已停用")
	res, _ = e.do(admin, "POST", at+"/"+id+"/nope", nil, nil)
	expect(t, res, 404)
	for _, u := range []string{at + "?at=99", at + "/99/open", at + "/99/codes.txt"} {
		res, _ = e.do(admin, "GET", u, nil, nil)
		expect(t, res, 404)
	}

	// 开着的时候，老页面里提交的竞猜说清楚为什么不行，填的还在
	board, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, html = e.do(cat, "POST", "/new", url.Values{"board": {strconv.Itoa(board[0].ID)}, "title": {"谁会赢啊"}, "body": {"来押"}, "wager_options": {"甲\n乙"}, "wager_closes": {"2099-01-01T00:00"}}, nil)
	expect(t, res, 422)
	contains(t, "不能发竞猜帖", html, "因此不能发布竞猜帖", "甲\n乙")

	// 关掉以后回到老样子，码留着
	if err := e.svc.SetPlugin(ctx, mustUser(t, e, "站长"), forum.PluginTopup, false); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(cat, "GET", "/wallet", nil, nil)
	notContains(t, "又关了", html, `id="topup"`)
	contains(t, "又关了", html, "不支持充值", "充值码") // 流水还在
}
