package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/forum"
)

// 竞猜帖：发帖时加竞猜（出错时展开、和投票只能选一个）、帖子页竞猜卡（楼主、游客、能押的、押过的管理员）、
// 下注（HTMX 换卡片，不开 JS 回竞猜卡，出错的原因）、封盘、开奖、作废、通知、钱包流水、列表标记和英文界面。
func TestWagerPages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true) // 第一个注册的是管理员
	e.do(admin, "POST", "/register", url.Values{"username": {"admin"}, "email": {"admin@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-1"}}, nil)
	carol := e.client(true)
	e.do(carol, "POST", "/register", url.Values{"username": {"carol"}, "email": {"carol@example.com"}, "password": {"password-1"}}, nil)
	guest := e.client(false)
	hx := map[string]string{"HX-Request": "true"}
	boards, _ := e.svc.Boards(ctx)
	board := strconv.Itoa(boards[0].ID)
	root := mustUser(t, e, "admin")
	for name, n := range map[string]int{"admin": 50, "bob": 200, "carol": 100} {
		if _, err := e.svc.AdjustCoins(ctx, root, mustUser(t, e, name).ID, n, ""); err != nil {
			t.Fatal(err)
		}
	}
	coins := func(name string) int { return mustUser(t, e, name).Coins }

	// 发帖页有折起来的"加个竞猜"，封盘时间默认是明天这个整点。
	_, html := e.do(alice, "GET", "/new", nil, nil)
	if !strings.Contains(html, `<details class="poll-compose wager-compose">`) || !strings.Contains(html, `name="wager_options"`) ||
		!strings.Contains(html, `type="datetime-local" value="`+e.svc.WagerCloseDefault()+`"`) {
		t.Fatal("发帖页应有加个竞猜，带着默认的封盘时间")
	}
	// 出错：展开着，带着原因和填过的内容。
	later := e.svc.WagerTimeValue(time.Now().Add(48 * time.Hour))
	for _, c := range []struct {
		form url.Values
		want string
	}{
		{url.Values{"wager_options": {"只有一个"}, "wager_closes": {later}}, "竞猜须有 2 到 10 个选项"},
		{url.Values{"wager_options": {"红\n蓝"}, "wager_closes": {later}, "poll_options": {"甲\n乙"}, "poll_max": {"1"}}, "投票和竞猜只能选一个"},
		{url.Values{"wager_options": {"红\n蓝"}, "wager_closes": {e.svc.WagerTimeValue(time.Now().Add(-time.Hour))}}, "封盘时间须在 10 分钟之后、90 天之内"},
	} {
		c.form.Set("board", board)
		c.form.Set("title", "决赛谁赢")
		c.form.Set("body", "押一把")
		res, html := e.do(alice, "POST", "/new", c.form, nil)
		expect(t, res, http.StatusUnprocessableEntity)
		if !strings.Contains(html, `<details class="poll-compose wager-compose" open>`) || !strings.Contains(html, c.want) ||
			!strings.Contains(html, ">"+c.form.Get("wager_options")+"</textarea>") {
			t.Fatalf("竞猜出错时应展开、显示 %q、留着填过的选项", c.want)
		}
	}
	res, html := e.do(alice, "POST", "/new", url.Values{
		"board": {board}, "title": {"周日决赛谁能赢"}, "body": {"押星砂"},
		"wager_question": {"谁赢"}, "wager_options": {"红队\n蓝队"}, "wager_closes": {later},
	}, nil)
	expect(t, res, http.StatusOK)
	path := res.Request.URL.Path
	tid := mustAtoi(t, strings.TrimPrefix(path, "/t/"))
	if !strings.Contains(html, `<section class="wager" id="wager" aria-labelledby="wager-q" data-have="`) || !strings.Contains(html, `<h2 class="wager-q" id="wager-q">谁赢</h2>`) ||
		!strings.Contains(html, "0 人下注") || !strings.Contains(html, "封盘") {
		t.Fatal("帖子页应有竞猜卡")
	}
	if !strings.Contains(html, "你是楼主，不能押自己的竞猜。") || !strings.Contains(html, "提前封盘") || !strings.Contains(html, "作废退回") ||
		strings.Contains(html, `name="amount"`) || strings.Contains(html, "wager/settle") {
		t.Fatal("楼主：不能押，能封盘和作废，还不能开奖")
	}
	th, _ := e.svc.Thread(ctx, tid)
	wv, err := e.svc.Wager(ctx, th, nil)
	if err != nil {
		t.Fatal(err)
	}
	red, blue := strconv.Itoa(wv.Options[0].ID), strconv.Itoa(wv.Options[1].ID)
	bet := path + "/wager"

	// 列表里有"竞猜"标记；游客去登录。
	_, html = e.do(bob, "GET", "/", nil, nil)
	if !strings.Contains(html, `<span class="tag tag-wager" title="竞猜帖">`) {
		t.Fatal("列表里应标出竞猜帖")
	}
	_, html = e.do(guest, "GET", path, nil, nil)
	if !strings.Contains(html, `>登录后下注</a>`) || strings.Contains(html, `name="amount"`) {
		t.Fatal("游客的竞猜卡：提示登录")
	}
	res, _ = e.do(guest, "POST", bet, url.Values{"o": {red}, "amount": {"10"}}, nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login") {
		t.Fatalf("游客下注应去登录，得到 %d", res.StatusCode)
	}

	// bob：能押，表单上是两个选项和余额。
	_, html = e.do(bob, "GET", path, nil, nil)
	if !strings.Contains(html, `action="`+bet+`"`) || strings.Count(html, `type="radio" name="o"`) != 2 || !strings.Contains(html, `最多还可押 <span data-sand="most">200</span>，余额 <span data-sand="have">200</span>`) ||
		strings.Contains(html, "提前封盘") {
		t.Fatal("bob 的竞猜卡应是下注表单")
	}
	// 出错：HTMX 换回带着原因的卡片；不开 JS 是错误页。
	for _, c := range []struct {
		form url.Values
		want string
	}{
		{url.Values{"amount": {"10"}}, "请先选择一个选项"},
		{url.Values{"o": {red}, "amount": {"501"}}, "可押 1 到 500 星砂"},
		{url.Values{"o": {red}, "amount": {"abc"}}, "可押 1 到 500 星砂"},
	} {
		res, html = e.do(bob, "POST", bet, c.form, hx)
		expect(t, res, http.StatusOK)
		if !strings.HasPrefix(html, `<section class="wager" id="wager"`) || !strings.Contains(html, `<p class="wager-msg wager-msg-err" role="alert">`+c.want) {
			t.Fatalf("HTMX 下注出错应显示 %q：%s", c.want, html)
		}
	}
	res, html = e.do(bob, "POST", bet, url.Values{"o": {red}, "amount": {"50"}}, hx)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, "押注成功：“红队” 50 星砂") || !strings.Contains(html, "你押了“红队” 50 星砂") || !strings.Contains(html, "加注") ||
		!strings.Contains(html, "1 人下注") || !strings.Contains(html, `最多还可押 <span data-sand="most">150</span>，余额 <span data-sand="have">150</span>`) {
		t.Fatalf("押好以后的卡片：%s", html)
	}
	res, html = e.do(bob, "POST", bet, url.Values{"o": {blue}, "amount": {"10"}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "你已押注另一个选项，只能对同一选项加注") {
		t.Fatal("不开 JS 押另一个选项：错误页")
	}
	// carol 不开 JS：押好回到竞猜卡；押多了余额不够。
	res, html = e.do(carol, "POST", bet, url.Values{"o": {blue}, "amount": {"30"}}, nil)
	expect(t, res, http.StatusOK)
	if res.Request.URL.Path != path || !strings.Contains(html, "你押了“蓝队” 30 星砂") {
		t.Fatal("不开 JS 押好以后回到帖子页")
	}
	_, html = e.do(carol, "POST", bet, url.Values{"o": {blue}, "amount": {"100"}}, hx)
	if !strings.Contains(html, "星砂不足") {
		t.Fatal("余额不够")
	}
	if c := coins("carol"); c != 70 {
		t.Fatalf("carol 押了 30，余额应为 70，得到 %d", c)
	}

	// 押过的管理员：不能封盘、开奖、作废。
	e.do(admin, "POST", bet, url.Values{"o": {blue}, "amount": {"10"}}, hx)
	_, html = e.do(admin, "GET", path, nil, nil)
	if !strings.Contains(html, "你已参与此竞猜的押注，封盘、开奖和作废须由楼主或其他版主操作。") || strings.Contains(html, "提前封盘") {
		t.Fatal("押过的管理员看到的竞猜卡不对")
	}
	_, html = e.do(admin, "POST", path+"/wager/close", url.Values{}, hx)
	if !strings.Contains(html, `role="alert">你已参与此竞猜的押注`) {
		t.Fatal("押过的管理员封盘应被拒")
	}
	res, _ = e.do(bob, "POST", path+"/wager/close", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)

	// 楼主：还没封盘不能开奖；封盘以后不能再押；开奖。
	_, html = e.do(alice, "POST", path+"/wager/settle", url.Values{"o": {blue}}, hx)
	if !strings.Contains(html, "尚未封盘，封盘后才能开奖") {
		t.Fatal("没封盘不能开奖")
	}
	_, html = e.do(alice, "POST", path+"/wager/close", url.Values{}, hx)
	if !strings.Contains(html, "已封盘，待开奖") || strings.Contains(html, "提前封盘") || !strings.Contains(html, `action="`+path+`/wager/settle"`) ||
		strings.Count(html, `type="radio" name="o"`) != 2 {
		t.Fatalf("封盘以后楼主能开奖：%s", html)
	}
	_, html = e.do(bob, "POST", bet, url.Values{"o": {red}, "amount": {"5"}}, hx)
	if !strings.Contains(html, "已封盘，不能再押注") {
		t.Fatal("封盘以后不能押")
	}
	_, html = e.do(alice, "POST", path+"/wager/settle", url.Values{}, hx)
	if !strings.Contains(html, "请先选择一个选项") {
		t.Fatal("开奖要选一个选项")
	}
	carol0, admin0 := coins("carol"), coins("admin")
	res, html = e.do(alice, "POST", path+"/wager/settle", url.Values{"o": {blue}}, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(html, "已开奖") || !strings.Contains(html, "wo wo-win") || strings.Contains(html, "wager-acts") {
		t.Fatal("开奖以后的竞猜卡不对")
	}
	// 彩池 90，押蓝队的 40：carol 30 → 67，管理员 10 → 22（零头不发）。
	if c, a := coins("carol")-carol0, coins("admin")-admin0; c != 67 || a != 22 {
		t.Fatalf("carol 应分到 67，管理员 22，得到 %d %d", c, a)
	}
	_, html = e.do(carol, "GET", path, nil, nil)
	if !strings.Contains(html, "你已押中，分得 67 星砂") {
		t.Fatal("carol 应看到押中")
	}
	_, html = e.do(bob, "GET", path, nil, nil)
	if !strings.Contains(html, "未押中，所押的 50 星砂已计入彩池") {
		t.Fatal("bob 应看到没押中")
	}
	_, html = e.do(alice, "POST", path+"/wager/settle", url.Values{"o": {red}}, hx)
	if !strings.Contains(html, "此竞猜已结束") {
		t.Fatal("开过奖不能再开")
	}
	_, html = e.do(carol, "GET", "/notifications", nil, nil)
	if !strings.Contains(html, "已开奖，你押中了") {
		t.Fatal("carol 应收到押中的通知")
	}
	_, html = e.do(bob, "GET", "/notifications", nil, nil)
	if !strings.Contains(html, "已开奖，你未押中") {
		t.Fatal("bob 应收到没押中的通知")
	}
	_, html = e.do(carol, "GET", "/wallet", nil, nil)
	if !strings.Contains(html, "竞猜押中“蓝队”") || !strings.Contains(html, "竞猜押“蓝队”") || !strings.Contains(html, "竞猜押中") {
		t.Fatal("钱包流水应有下注和押中")
	}

	// 普通主题没有竞猜。
	alice0 := mustUser(t, e, "alice")
	plain, err := e.svc.CreateThreadIn(ctx, alice0, forum.ThreadInput{BoardID: boards[0].ID, Title: "普通主题", Body: "没有竞猜"})
	if err != nil {
		t.Fatal(err)
	}
	res, _ = e.do(bob, "POST", "/t/"+strconv.Itoa(plain.ID)+"/wager", url.Values{"o": {red}, "amount": {"5"}}, nil)
	expect(t, res, http.StatusNotFound)

	// 作废：押的全部退回，有通知。
	void, err := e.svc.CreateThreadIn(ctx, alice0, forum.ThreadInput{BoardID: boards[0].ID, Title: "明天下雨吗", Body: "押",
		Wager: &forum.WagerInput{Options: []string{"下", "不下"}, Closes: later}})
	if err != nil {
		t.Fatal(err)
	}
	vpath := "/t/" + strconv.Itoa(void.ID)
	vwv, _ := e.svc.Wager(ctx, void, nil)
	bob0 := coins("bob")
	e.do(bob, "POST", vpath+"/wager", url.Values{"o": {strconv.Itoa(vwv.Options[0].ID)}, "amount": {"20"}}, hx)
	if c := coins("bob"); c != bob0-20 {
		t.Fatalf("bob 押了 20，得到 %d", c)
	}
	_, html = e.do(alice, "POST", vpath+"/wager/void", url.Values{}, hx)
	if !strings.Contains(html, "已作废") || !strings.Contains(html, "此竞猜已作废，所押星砂全部退回。") {
		t.Fatalf("作废以后的竞猜卡：%s", html)
	}
	if c := coins("bob"); c != bob0 {
		t.Fatalf("作废以后 bob 拿回 20，得到 %d", c)
	}
	_, html = e.do(bob, "GET", vpath, nil, nil)
	if !strings.Contains(html, "所押的 20 星砂已退回") {
		t.Fatal("bob 应看到退回")
	}
	_, html = e.do(bob, "GET", "/notifications", nil, nil)
	if !strings.Contains(html, "退回了你押的星砂") {
		t.Fatal("bob 应收到退回的通知")
	}

	// 英文界面。
	_, html = e.do(carol, "GET", path, nil, map[string]string{"Accept-Language": "en"})
	for _, s := range []string{"Settled", "You won 67 stardust", "Winner", "3 bettors", "Pool"} {
		if !strings.Contains(html, s) {
			t.Fatalf("英文竞猜卡应有 %q", s)
		}
	}
	_, html = e.do(alice, "GET", "/new", nil, map[string]string{"Accept-Language": "en"})
	if !strings.Contains(html, "Add a wager") || !strings.Contains(html, "Betting closes") {
		t.Fatal("英文发帖页应有 Add a wager")
	}
}
