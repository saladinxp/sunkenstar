package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// 星砂：管理员调整余额、楼层打赏（开 JS 换菜单、不开 JS 回楼层、出错的原因）、
// 楼主和游客看到的打赏数、通知、钱包页和头像框（买、戴、摘、锁着的、买不起的）、英文界面。
func TestCoinPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := e.client(true) // 第一个注册的是管理员
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-2"}}, nil)
	carol := e.client(true)
	e.do(carol, "POST", "/register", url.Values{"username": {"carol"}, "email": {"carol@example.com"}, "password": {"password-3"}}, nil)
	guest := e.client(false)
	boards, _ := e.svc.Boards(ctx)
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"求打赏"}, "body": {"一楼"}}, nil)
	expect(t, res, http.StatusOK)
	path := res.Request.URL.Path
	tid := mustAtoi(t, strings.TrimPrefix(path, "/t/"))
	bob0, _ := e.svc.UserByName(ctx, "bob")
	reply, err := e.svc.Reply(ctx, bob0, tid, "二楼", 0)
	if err != nil {
		t.Fatal(err)
	}
	th, _ := e.svc.Thread(ctx, tid)
	posts, err := e.svc.Posts(ctx, th, 1)
	if err != nil {
		t.Fatal(err)
	}
	op := posts[0].ID
	opTip := "/p/" + strconv.Itoa(op) + "/tip"

	// 管理员调整：填错的原样留在表单里，成功了回到版务卡；别人调不了。
	noFollow := e.client(false)
	e.do(noFollow, "POST", "/login", url.Values{"login": {"alice"}, "password": {"password-1"}}, nil)
	for _, c := range []struct{ amount, note, want string }{
		{"abc", "", "请填写不为 0 的整数"},
		{"0", "", "请填写不为 0 的整数"},
		{"100001", "", "请填写不为 0 的整数"},
		{"5", strings.Repeat("长", 101), "原因最多 100 个字"},
	} {
		res, html := e.do(noFollow, "POST", "/u/bob/coins", url.Values{"amount": {c.amount}, "note": {c.note}}, nil)
		expect(t, res, http.StatusUnprocessableEntity)
		if !strings.Contains(html, c.want) || !strings.Contains(html, `value="`+c.amount+`"`) || !strings.Contains(html, `<details class="card ban-box" id="ban" open`) {
			t.Fatalf("调整 %q 应显示 %q 并留着填的数", c.amount, c.want)
		}
	}
	res, _ = e.do(noFollow, "POST", "/u/bob/coins", url.Values{"amount": {"100"}, "note": {"开站红包"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/u/bob#ban" {
		t.Fatalf("调整成功应回到版务卡，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	res, _ = e.do(bob, "POST", "/u/alice/coins", url.Values{"amount": {"100"}}, nil)
	expect(t, res, http.StatusForbidden)
	_, html := e.do(alice, "GET", "/u/bob", nil, nil)
	if !strings.Contains(html, `action="/u/bob/coins"`) || !strings.Contains(html, "当前有 100 星砂") {
		t.Fatal("管理员的版务卡里应有调整星砂，显示现在的余额")
	}
	_, html = e.do(carol, "GET", "/u/bob", nil, nil)
	if strings.Contains(html, "/u/bob/coins") {
		t.Fatal("普通用户看不到调整星砂")
	}

	// 帖子页：别人的楼层有打赏按钮，自己的没有；游客没有按钮，也没有数字。
	_, html = e.do(bob, "GET", path, nil, nil)
	if !strings.Contains(html, `id="tip`+strconv.Itoa(op)+`"`) || !strings.Contains(html, `action="`+opTip+`"`) || !strings.Contains(html, `余额 <span data-sand="have">100</span>`) {
		t.Fatal("bob 应能给 1 楼打赏")
	}
	if strings.Contains(html, `id="tip`+strconv.Itoa(reply.ID)+`"`) {
		t.Fatal("自己的楼层没有打赏按钮")
	}
	_, html = e.do(guest, "GET", path, nil, nil)
	if strings.Contains(html, "act-tip") || strings.Contains(html, "tip-rx") {
		t.Fatal("还没人打赏：游客什么都看不到")
	}

	// 开了 JS：换掉打赏菜单，打开着，带着结果和打赏的人。
	hx := map[string]string{"HX-Request": "true"}
	res, html = e.do(bob, "POST", opTip, url.Values{"amount": {"10"}}, hx)
	expect(t, res, http.StatusOK)
	for _, s := range []string{
		`id="tip` + strconv.Itoa(op) + `" open`, "已打赏 10 星砂，感谢你的支持", `<span class="tip-n">10</span>`,
		`余额 <span data-sand="have">90</span>`, `今日还可打赏 <span data-sand="left">190</span>`, `<span class="tip-name">bob</span>`, "1 人打赏",
	} {
		if !strings.Contains(html, s) {
			t.Fatalf("打赏以后的菜单应有 %q：%s", s, html)
		}
	}
	if strings.Contains(html, "<html") {
		t.Fatal("HTMX 打赏只返回菜单")
	}
	// 没开 JS：回到那层楼。
	bobNoJS := e.client(false)
	e.do(bobNoJS, "POST", "/login", url.Values{"login": {"bob"}, "password": {"password-2"}}, nil)
	res, _ = e.do(bobNoJS, "POST", opTip, url.Values{"amount": {"50"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != path+"#f1" {
		t.Fatalf("没开 JS 打赏应回到 1 楼，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	// 余额不够：菜单上说原因，点不了的数额变灰。
	_, html = e.do(bob, "POST", opTip, url.Values{"amount": {"50"}}, hx)
	if !strings.Contains(html, `class="tip-note tip-note-err"`) || !strings.Contains(html, "星砂不足") || !strings.Contains(html, `value="50" disabled`) || strings.Contains(html, `value="10" disabled`) {
		t.Fatalf("余额 40 时打赏 50 应说不够：%s", html)
	}
	// 不是给定的数额、给自己打赏、游客打赏。
	_, html = e.do(bob, "POST", opTip, url.Values{"amount": {"7"}}, hx)
	if !strings.Contains(html, "没有权限") {
		t.Fatal("打赏 7 不在可选的数额里")
	}
	res, html = e.do(bobNoJS, "POST", "/p/"+strconv.Itoa(reply.ID)+"/tip", url.Values{"amount": {"1"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "不能给自己打赏") {
		t.Fatal("给自己打赏应说明原因")
	}
	res, _ = e.do(guest, "POST", opTip, url.Values{"amount": {"1"}}, nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatalf("游客打赏应去登录，得到 %d", res.StatusCode)
	}
	res, _ = e.do(bob, "POST", "/p/99999/tip", url.Values{"amount": {"1"}}, nil)
	expect(t, res, http.StatusNotFound)
	if u, _ := e.svc.UserByName(ctx, "bob"); u.Coins != 40 {
		t.Fatalf("bob 应剩 40，得到 %d", u.Coins)
	}

	// 楼主自己和游客：打赏总数在表态那一排；楼主收到通知。
	for _, c := range []*http.Client{alice, guest} {
		_, html = e.do(c, "GET", path, nil, nil)
		if !strings.Contains(html, `<span class="rx tip-rx" title="收到 60 星砂">`) || strings.Contains(html, `id="tip`+strconv.Itoa(op)+`"`) {
			t.Fatal("楼主和游客应在表态一排看到打赏总数，没有打赏按钮")
		}
	}
	_, html = e.do(alice, "GET", "/notifications", nil, nil)
	if !strings.Contains(html, "打赏了你的楼层") || !strings.Contains(html, `title="此楼层共收到 60 星砂"`) {
		t.Fatal("楼主应收到打赏通知，带着这层楼一共收到的星砂")
	}
	if n := strings.Count(html, "打赏了你的楼层"); n != 1 {
		t.Fatalf("同一层楼的打赏只占一条通知，得到 %d 条", n)
	}

	// 钱包页：余额、今天打赏了多少、流水（带楼层链接和管理员写的原因）。
	_, html = e.do(bob, "GET", "/wallet", nil, nil)
	for _, s := range []string{
		`<p class="wallet-num">40</p>`, "今日已打赏 60，还可打赏 140。",
		"打赏 alice", `href="` + path + `#f1">求打赏 · 楼主</a>`, "−50", "管理员调整", "开站红包", "+100",
		`id="fr-foam"`, `id="fr-sunken"`, "Lv5 起可购买", "获得勋章“重见天日”后可领取",
	} {
		if !strings.Contains(html, s) {
			t.Fatalf("bob 的钱包应有 %q", s)
		}
	}
	if !strings.Contains(html, `fr-buy" type="submit" disabled`) {
		t.Fatal("买不起的头像框按钮应是灰的")
	}
	_, html = e.do(alice, "GET", "/wallet", nil, nil)
	if !strings.Contains(html, "收到 bob 的打赏") || !strings.Contains(html, `<p class="wallet-num">60</p>`) {
		t.Fatal("alice 的钱包应有收到的打赏")
	}
	_, html = e.do(bob, "GET", "/u/bob", nil, nil)
	if !strings.Contains(html, `class="btn btn-ghost btn-sm wallet-btn"`) || !strings.Contains(html, `href="/wallet"`) {
		t.Fatal("自己的主页上应有去钱包的按钮")
	}

	// 头像框：买不起、锁着、没有的戴不上、不认识的动作。
	res, html = e.do(bobNoJS, "POST", "/wallet/frame", url.Values{"do": {"buy"}, "frame": {"foam"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, `<p class="form-error fr-err" role="alert">星砂不足</p>`) {
		t.Fatal("买不起应在那张卡上说明")
	}
	if _, err := e.svc.AdjustCoins(ctx, mustUser(t, e, "alice"), bob0.ID, 500, ""); err != nil {
		t.Fatal(err)
	}
	res, _ = e.do(bobNoJS, "POST", "/wallet/frame", url.Values{"do": {"buy"}, "frame": {"lighthouse"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	res, _ = e.do(bobNoJS, "POST", "/wallet/frame", url.Values{"do": {"buy"}, "frame": {"sunken"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	res, _ = e.do(bobNoJS, "POST", "/wallet/frame", url.Values{"do": {"wear"}, "frame": {"abyss"}}, nil)
	expect(t, res, http.StatusNotFound)
	res, _ = e.do(bobNoJS, "POST", "/wallet/frame", url.Values{"do": {"sell"}, "frame": {"foam"}}, nil)
	expect(t, res, http.StatusBadRequest)

	// 买下马上戴上；连点两下当作戴上；换着戴；摘下。
	res, _ = e.do(bobNoJS, "POST", "/wallet/frame", url.Values{"do": {"buy"}, "frame": {"foam"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/wallet?ok=buy&frame=foam#frames" {
		t.Fatalf("买下以后回钱包，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	_, html = e.do(bob, "GET", "/wallet?ok=buy&frame=foam", nil, nil)
	if !strings.Contains(html, "已购买“浪花”，并已佩戴。") || !strings.Contains(html, `<li class="fr-card on" id="fr-foam">`) || !strings.Contains(html, `<p class="wallet-num">480</p>`) || !strings.Contains(html, "购买头像框“浪花”") {
		t.Fatal("买下以后钱包上应说一声、标出戴着、扣掉价钱")
	}
	res, _ = e.do(bobNoJS, "POST", "/wallet/frame", url.Values{"do": {"buy"}, "frame": {"foam"}}, nil)
	if res.Header.Get("Location") != "/wallet?ok=wear&frame=foam#frames" {
		t.Fatalf("已经有的再买一次当作戴上，得到 %s", res.Header.Get("Location"))
	}
	if u, _ := e.svc.UserByName(ctx, "bob"); u.Coins != 480 {
		t.Fatalf("再买一次不该扣钱，得到 %d", u.Coins)
	}
	_, html = e.do(guest, "GET", path, nil, nil)
	if !strings.Contains(html, "fr fr-foam") {
		t.Fatal("帖子页 bob 的头像应戴着浪花")
	}
	_, html = e.do(guest, "GET", "/u/bob", nil, nil)
	if !strings.Contains(html, "fr fr-foam") {
		t.Fatal("个人主页的头像应戴着浪花")
	}
	e.do(bobNoJS, "POST", "/wallet/frame", url.Values{"do": {"buy"}, "frame": {"coral"}}, nil)
	res, _ = e.do(bobNoJS, "POST", "/wallet/frame", url.Values{"do": {"wear"}, "frame": {"foam"}}, nil)
	if res.Header.Get("Location") != "/wallet?ok=wear&frame=foam#frames" {
		t.Fatalf("换回浪花，得到 %s", res.Header.Get("Location"))
	}
	_, html = e.do(bob, "GET", "/wallet?ok=wear&frame=foam", nil, nil)
	if !strings.Contains(html, "已更换为“浪花”。") || !strings.Contains(html, `<span class="tag">已拥有</span>`) {
		t.Fatal("换着戴：浪花戴着，珊瑚已拥有")
	}
	res, _ = e.do(bobNoJS, "POST", "/wallet/frame", url.Values{"do": {"off"}}, nil)
	if res.Header.Get("Location") != "/wallet?ok=off#frames" {
		t.Fatalf("摘下以后回钱包，得到 %s", res.Header.Get("Location"))
	}
	_, html = e.do(guest, "GET", "/u/bob", nil, nil)
	if strings.Contains(html, " fr fr-") {
		t.Fatal("摘下以后头像没有框")
	}
	if u, _ := e.svc.UserByName(ctx, "bob"); u.Coins != 480-forum.Frames[1].Price {
		t.Fatalf("买珊瑚扣 %d，得到余额 %d", forum.Frames[1].Price, u.Coins)
	}

	// 游客去登录；英文界面。
	res, _ = e.do(guest, "GET", "/wallet", nil, nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatalf("游客看钱包应去登录，得到 %d", res.StatusCode)
	}
	_, html = e.do(carol, "GET", "/wallet", nil, map[string]string{"Accept-Language": "en"})
	for _, s := range []string{"Stardust balance", "How to earn", "Avatar frames", "Seafoam", "No stardust in or out yet."} {
		if !strings.Contains(html, s) {
			t.Fatalf("英文钱包应有 %q", s)
		}
	}
}

func mustUser(t *testing.T, e *env, name string) *ent.User {
	t.Helper()
	u, err := e.svc.UserByName(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
