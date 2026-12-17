package web_test

import (
	"bufio"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// liveConn 是一条读着的实时推送连接，收到的每条消息（空行分隔）放进 ch。
type liveConn struct {
	res *http.Response
	ch  chan string
}

func (e *env) live(c *http.Client, path string) *liveConn {
	e.t.Helper()
	req, err := http.NewRequest("GET", e.srv.URL+path, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	l := &liveConn{res: res, ch: make(chan string, 32)}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		close(l.ch)
		return l
	}
	e.t.Cleanup(func() { res.Body.Close() }) // 在关闭测试服务器之前断开，不然要等它
	go func() {
		defer close(l.ch)
		sc := bufio.NewScanner(res.Body)
		var msg []string
		for sc.Scan() {
			if line := sc.Text(); line != "" {
				msg = append(msg, line)
			} else if len(msg) > 0 {
				l.ch <- strings.Join(msg, "\n")
				msg = nil
			}
		}
	}()
	return l
}

func (l *liveConn) next(t *testing.T) string {
	t.Helper()
	select {
	case m, ok := <-l.ch:
		if !ok {
			t.Fatal("推送连接断了")
		}
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("5 秒内没收到推送")
	}
	return ""
}

// quiet 确认一小段时间里没有收到推送。
func (l *liveConn) quiet(t *testing.T) {
	t.Helper()
	select {
	case m := <-l.ch:
		t.Fatalf("不应该收到推送：%q", m)
	case <-time.After(200 * time.Millisecond):
	}
}

// TestLive 测实时推送：帖子页订阅新回复（连上时先给最新楼层）、登录的人订阅通知，就地加载新楼层，连接数上限和关闭。
func TestLive(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	hx := map[string]string{"HX-Request": "true"}
	for _, n := range []string{"阿猫", "alice", "bob"} {
		e.do(e.client(false), "POST", "/register", url.Values{"username": {n}, "email": {n + "@example.com"}, "password": {"password-" + n}}, nil)
	}
	login := func(name string) *http.Client {
		c := e.client(false)
		res, _ := e.do(c, "POST", "/login", url.Values{"login": {name}, "password": {"password-" + name}}, nil)
		expect(t, res, http.StatusSeeOther)
		return c
	}
	alice, bob, guest := login("alice"), login("bob"), e.client(false)
	au, _ := e.svc.UserByName(ctx, "alice")
	boards, _ := e.svc.Boards(ctx)
	th, err := e.svc.CreateThread(ctx, au, boards[0].ID, "实时推送", "一楼")
	if err != nil {
		t.Fatal(err)
	}
	tp := "/t/" + strconv.Itoa(th.ID)

	// 页面上的推送地址：帖子页订阅主题，登录了在别的页面订阅自己的通知，游客在别的页面不连。
	_, page := e.do(guest, "GET", tp, nil, nil)
	for _, s := range []string{`data-live="/live?t=` + strconv.Itoa(th.ID) + `"`, `id="live-pill"`, `data-many="有 {n} 条新回复，点击加载"`, `data-thread="` + strconv.Itoa(th.ID) + `" data-page="1" data-per="30"`} {
		if !strings.Contains(page, s) {
			t.Fatalf("帖子页应该有 %q", s)
		}
	}
	if strings.Contains(page, "data-me=") {
		t.Fatal("游客没有 data-me")
	}
	if _, page = e.do(guest, "GET", "/", nil, nil); strings.Contains(page, "data-live") || strings.Contains(page, "live-pill") {
		t.Fatal("游客在首页不连推送")
	}
	if _, page = e.do(alice, "GET", "/", nil, nil); !strings.Contains(page, `data-live="/live"`) || strings.Contains(page, "data-me=") {
		t.Fatal("登录以后首页订阅自己的通知（不在帖子页，没有 data-me）")
	}
	if _, page = e.do(alice, "GET", "/", nil, nil); !strings.Contains(page, `hx-trigger="every 120s, bell from:body"`) {
		t.Fatal("铃铛要听 bell 事件")
	}

	// 游客不带主题没什么可订阅的；看不到的主题不能订阅。
	if l := e.live(guest, "/live"); l.res.StatusCode != http.StatusNoContent {
		t.Fatalf("游客不带主题应该 204：%d", l.res.StatusCode)
	}
	if l := e.live(guest, "/live?t=99999"); l.res.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在的主题应该 404：%d", l.res.StatusCode)
	}

	gl := e.live(guest, "/live?t="+strconv.Itoa(th.ID))
	if ct := gl.res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") || gl.res.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("推送的响应头不对：%v", gl.res.Header)
	}
	// 每条连接不一样，重启以后不会一起连回来。
	if m := gl.next(t); !regexp.MustCompile(`^retry: (1\d|2[0-4])\d{3}$`).MatchString(m) {
		t.Fatalf("先告诉浏览器断开以后隔多久重连：%q", m)
	}
	if m := gl.next(t); m != "event: floor\ndata: {\"last\":1}" {
		t.Fatalf("连上时先告诉页面最新楼层：%q", m)
	}
	al := e.live(alice, "/live")
	al.next(t)

	// bob 回帖：看着帖子的游客收到新楼层，楼主 alice 的铃铛要刷新。
	res, _ := e.do(bob, "POST", tp+"/reply", url.Values{"body": {"沙发"}}, nil)
	expect(t, res, http.StatusSeeOther)
	// 推送里不是 bob 的用户 ID（匿名主题里会露出是谁），是 bob 在这个主题里的记号，和他打开帖子页时 data-me 的值一样。
	_, bobPage := e.do(bob, "GET", tp, nil, nil)
	me := regexp.MustCompile(`data-me="([0-9a-f]{18})"`).FindStringSubmatch(bobPage)
	if me == nil {
		t.Fatal("帖子页上要有看的人的推送记号")
	}
	if m := gl.next(t); m != "event: reply\ndata: {\"author\":\""+me[1]+"\",\"floor\":2}" {
		t.Fatalf("新回复的推送不对：%q", m)
	}
	if m := al.next(t); m != "event: bell\ndata: {}" {
		t.Fatalf("通知的推送不对：%q", m)
	}
	al.quiet(t) // alice 没看着这个帖子，收不到新楼层

	// 重连（比如切回前台）时，最新楼层已经是 2 楼：断开期间漏掉的回复靠它补上。
	if _, page = e.do(guest, "GET", tp, nil, nil); !strings.Contains(page, `data-last="2"`) {
		t.Fatal("帖子页要带上打开时的最新楼层")
	}
	rl := e.live(guest, "/live?t="+strconv.Itoa(th.ID))
	rl.next(t)
	if m := rl.next(t); m != "event: floor\ndata: {\"last\":2}" {
		t.Fatalf("重连以后的最新楼层：%q", m)
	}
	rl.res.Body.Close()

	// 点"有新回复"：只返回 1 楼之后的楼层，看过的通知算已读，让铃铛刷新。
	res, body := e.do(alice, "GET", tp+"/new?after=1&page=1", nil, hx)
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, `id="f2"`) || strings.Contains(body, `id="f1"`) || strings.Contains(body, "<html") || !strings.Contains(body, "沙发") {
		t.Fatalf("新楼层不对：%s", body)
	}
	if res.Header.Get("HX-Trigger") != "bell" {
		t.Fatal("通知标为已读以后要刷新铃铛")
	}
	if n, _ := e.svc.UnreadCount(ctx, au.ID); n != 0 {
		t.Fatalf("看过新楼层以后未读应该是 0：%d", n)
	}
	if n := strconv.Itoa(strings.Count(body, `<li class="post`)); !strings.Contains(body, `<b id="rc-list" hx-swap-oob="true">`+n+`</b>`) {
		t.Fatalf("就地加载以后回复数应该跟着变成 %s：%.300s", n, body)
	}
	if res, _ = e.do(guest, "GET", tp+"/new?after=2&page=1", nil, hx); res.StatusCode != http.StatusNoContent {
		t.Fatalf("没有更新的楼层时 204：%d", res.StatusCode)
	}
	if res, _ = e.do(guest, "GET", tp+"/new?after=1", nil, nil); res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != tp+"#f2" {
		t.Fatalf("没开 JS 时跳到下一楼：%d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if res, _ = e.do(guest, "GET", "/t/99999/new?after=1", nil, hx); res.StatusCode != http.StatusNotFound {
		t.Fatalf("不存在的主题：%d", res.StatusCode)
	}

	// 楼中楼：只刷新被评论的 bob 的铃铛，看帖子的人不会收到新楼层。
	bl := e.live(bob, "/live")
	bl.next(t)
	f2, _ := e.svc.PostAt(ctx, th.ID, 2)
	if _, err := e.svc.AddComment(ctx, au, f2.ID, "欢迎", 0); err != nil {
		t.Fatal(err)
	}
	if m := bl.next(t); m != "event: bell\ndata: {}" {
		t.Fatalf("评论的通知：%q", m)
	}
	gl.quiet(t)

	// 一个 IP 最多 32 条连接，多出来的 429；断开一条又能连。
	time.Sleep(50 * time.Millisecond) // 等上面断开的那条连接释放
	var extra []*liveConn
	for len(extra) < 29 { // 已经开着 3 条
		l := e.live(guest, "/live?t="+strconv.Itoa(th.ID))
		if l.res.StatusCode != http.StatusOK {
			t.Fatalf("第 %d 条连接：%d", len(extra)+4, l.res.StatusCode)
		}
		extra = append(extra, l)
	}
	if l := e.live(guest, "/live?t="+strconv.Itoa(th.ID)); l.res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("超过上限应该 429：%d", l.res.StatusCode)
	}
	extra[0].res.Body.Close()
	ok := false
	for i := 0; i < 50 && !ok; i++ {
		time.Sleep(20 * time.Millisecond)
		l := e.live(guest, "/live?t="+strconv.Itoa(th.ID))
		ok = l.res.StatusCode == http.StatusOK
		extra[0] = l
	}
	if !ok {
		t.Fatal("断开一条以后应该又能连")
	}

	// 关闭服务器（后台任务的 ctx 取消）时断开所有推送连接，不拖住关闭。
	bctx, cancel := context.WithCancel(ctx)
	e.web.StartBackground(bctx)
	cancel()
	for _, l := range []*liveConn{gl, al, bl} {
		select {
		case _, open := <-l.ch:
			for open {
				_, open = <-l.ch
			}
		case <-time.After(5 * time.Second):
			t.Fatal("关闭以后推送连接应该断开")
		}
	}
	if l := e.live(alice, "/live"); l.res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("关闭以后不再接受新连接：%d", l.res.StatusCode)
	}
}

// IPv6 上一台机器有一整段地址：推送的连接数按 /64 算，换着地址连也不行；别的网段不受影响。
func TestLiveIPv6(t *testing.T) {
	e := newEnv(t)
	author := regUser(t, e, "站长")
	res, _ := e.do(author, "POST", "/new", url.Values{"board": {"1"}, "title": {"占连接"}, "body": {"试试"}}, nil)
	path := res.Header.Get("Location")
	open := func(ip string) int {
		t.Helper()
		req, _ := http.NewRequest("GET", e.srv.URL+"/live?t="+strings.TrimPrefix(path, "/t/"), nil)
		req.Header.Set("X-Forwarded-For", ip)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		return res.StatusCode
	}
	for i := range 32 {
		if code := open("2001:db8:1:2::" + strconv.FormatInt(int64(i+1), 16)); code != http.StatusOK {
			t.Fatalf("第 %d 条：%d", i+1, code)
		}
	}
	if code := open("2001:db8:1:2:ffff::9"); code != http.StatusTooManyRequests {
		t.Errorf("同一段里换个地址：%d，应为 429", code)
	}
	if code := open("2001:db8:1:3::1"); code != http.StatusOK {
		t.Errorf("别的网段：%d", code)
	}
}
