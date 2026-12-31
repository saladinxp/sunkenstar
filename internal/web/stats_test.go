package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent/daystat"
	"sunkenstar/internal/forum"
)

const (
	firefox = "Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0"
	cubot   = "Mozilla/5.0 (Linux; Android 13; CUBOT P80) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Mobile Safari/537.36"
)

// waitVisits 等今天的数字到 want：访问是页面送出去以后才数的，比客户端收到晚一点点。
func waitVisits(t *testing.T, e *env, what string, views, visitors, members int) {
	t.Helper()
	var got forum.DayCount
	for range 200 {
		if got = e.svc.VisitsToday(); got.Views >= views {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got.Views != views || got.Visitors != visitors || got.Members != members {
		t.Fatalf("%s：打开 %d 次、访客 %d、用户 %d，应为 %d、%d、%d", what, got.Views, got.Visitors, got.Members, views, visitors, members)
	}
}

// 只数真的打开了一页的人。
func TestCountVisits(t *testing.T) {
	e := newEnv(t)
	// 人数是估的：盐是随机的，三个人一千多次里会有一次撞进同一格，少数一位。这里接着一份盐固定的草稿数，每次都一样。
	e.db.DayStat.Create().SetDay(e.svc.Today()).SetViews(0).SetVisitors(0).SetMembers(0).SetState(make([]byte, 16+2*4096)).ExecX(t.Context())
	if err := e.svc.LoadVisits(t.Context()); err != nil {
		t.Fatal(err)
	}
	admin := regUser(t, e, "站长") // Go 自己的浏览器标识，不算
	guest := e.client(false)
	ua := map[string]string{"User-Agent": firefox}
	with := func(more ...string) map[string]string {
		h := map[string]string{"User-Agent": firefox}
		for i := 0; i < len(more); i += 2 {
			h[more[i]] = more[i+1]
		}
		return h
	}

	// 都不算的
	for _, x := range []struct {
		what, method, path string
		h                  map[string]string
	}{
		{"没有的页面", "GET", "/nothing", ua},
		{"跳走的", "GET", "/new", ua},
		{"静态文件", "GET", "/static/app.css", ua},
		{"页面里局部更新", "GET", "/", with("HX-Request", "true")},
		{"浏览器预读", "GET", "/", with("Sec-Purpose", "prefetch;prerender")},
		{"只问一下", "HEAD", "/", ua},
		{"订阅", "GET", "/feed.xml", ua},
		{"谷歌", "GET", "/", with("User-Agent", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)")},
		{"百度", "GET", "/", with("User-Agent", "Mozilla/5.0 (compatible; Baiduspider/2.0; +http://www.baidu.com/search/spider.html)")},
		{"脚本", "GET", "/", with("User-Agent", "curl/8.5.0")},
		{"监控", "GET", "/", with("User-Agent", "Mozilla/5.0 (compatible; UptimeRobot/2.0; http://www.uptimerobot.com/)")},
		{"没有标识", "GET", "/", with("User-Agent", "")},
	} {
		e.do(guest, x.method, x.path, nil, x.h)
	}
	for _, p := range []string{"/admin", "/admin/stats"} {
		res, _ := e.do(admin, "GET", p, nil, ua)
		expect(t, res, http.StatusOK)
	}
	res, _ := e.do(guest, "POST", "/login", url.Values{"login": {"x"}, "password": {"y"}}, ua)
	if res.StatusCode == http.StatusOK {
		t.Fatal("登录不该成功")
	}

	// 游客第一次打开和拿到存着的那一页都算；同一个人算一位，换个浏览器是另一位；用户按账号算。
	for range 3 {
		res, _ := e.do(guest, "GET", "/", nil, ua)
		expect(t, res, http.StatusOK)
	}
	waitVisits(t, e, "游客", 3, 1, 0)
	e.do(guest, "GET", "/", nil, with("User-Agent", cubot))
	waitVisits(t, e, "另一台手机", 4, 2, 0)
	e.do(admin, "GET", "/", nil, ua)
	e.do(admin, "GET", "/u/"+url.PathEscape("站长"), nil, with("User-Agent", cubot))
	waitVisits(t, e, "会员", 6, 3, 1)

	// 存进数据库；关站前也会存。
	e.web.SaveVisits(context.Background())
	r, err := e.db.DayStat.Query().Where(daystat.Day(e.svc.VisitsToday().Day)).Only(context.Background())
	if err != nil || r.Views != 6 || r.Visitors != 3 || r.Members != 1 {
		t.Fatalf("存下来的：%+v %v", r, err)
	}
}

func TestStatsPage(t *testing.T) {
	e := newEnv(t)
	admin, bob := regUser(t, e, "阿猫"), regUser(t, e, "bob")
	res, _ := e.do(bob, "GET", "/admin/stats", nil, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(e.client(false), "GET", "/admin/stats", nil, nil)
	expect(t, res, http.StatusSeeOther)

	// 还没人来过：三张访问的图说一声，注册的照样画。
	res, html := e.do(admin, "GET", "/admin/stats", nil, nil)
	expect(t, res, http.StatusOK)
	if n := strings.Count(html, "暂无记录"); n != 3 {
		t.Errorf("空的图有 %d 张", n)
	}
	contains(t, "默认 30 天", html, `<a href="/admin/stats?span=30d" class="on" aria-current="page">30 天</a>`, "2 人注册", "（尚未结束）", "该时段内没有新帖", "上一个 30 天为 0")
	notContains(t, "图", html, "NaN", "Inf", "%!", "访问数据从")

	mustReplyThread(t, e, mustBoard(t, e))
	now := e.svc.Now().In(e.svc.Zone())
	for i, n := range []int{0, 30, 60} {
		e.db.DayStat.Create().SetDay(now.AddDate(0, 0, -i).Format(time.DateOnly)).SetViews(n * 100).SetVisitors(n).SetMembers(n / 10).ExecX(context.Background())
	}
	for span, name := range map[string]string{"7d": "7 天", "13w": "13 周", "12m": "12 个月"} {
		res, html = e.do(admin, "GET", "/admin/stats?span="+span, nil, nil)
		expect(t, res, http.StatusOK)
		contains(t, span, html, `class="on" aria-current="page">`+name+`</a>`, "9,000", "<b>45</b>", "访问数据从 "+now.AddDate(0, 0, -2).Format(time.DateOnly)+" 开始记录", `<progress value="1" max="1"`, "主题 1 · 回帖 0", "无记录")
		notContains(t, span, html, "NaN", "Inf", "%!", "暂无记录")
	}
	// 乱填的范围当作默认的。
	res, html = e.do(admin, "GET", "/admin/stats?span=%3Cb%3E", nil, map[string]string{"Accept-Language": "en"})
	expect(t, res, http.StatusOK)
	contains(t, "英文", html, "30 days</a>", "New members", "Sign-ups: 2", "Previous 30 days: 0")
	notContains(t, "英文", html, "%!")

	// 概况上今天的数字、和昨天比、14 天的图，下面是最新的帖子和新来的人。没有脚本也能换着看：单选框和四张图都在。
	_, html = e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "概况", html, `<span>新注册</span> <b>2</b>`, "共 2", "比昨天多 2", `id="ov-day-3"`, "暂无待处理事项", "新注册最近 14 天：0 0 0 0 0 0 0 0 0 0 0 0 0 2", `<a class="ov-title" href="/t/1">`, ">bob</b>")
	notContains(t, "概况", html, "NaN", "%!")
}

func mustBoard(t *testing.T, e *env) int {
	t.Helper()
	bs, err := e.svc.Boards(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return bs[0].ID
}

// 帖子被看过多少次：只数真的打开了帖子页的人，页面和列表里都看得到。
func TestThreadViewCount(t *testing.T) {
	e := newEnv(t)
	op := regUser(t, e, "楼主")
	th, err := e.svc.CreateThread(context.Background(), mustUser(t, e, "楼主"), mustBoard(t, e), "随便聊聊", "来吧")
	if err != nil {
		t.Fatal(err)
	}
	guest, ua := e.client(false), map[string]string{"User-Agent": firefox}
	path := "/t/" + strconv.Itoa(th.ID)
	for _, h := range []map[string]string{
		{"User-Agent": "curl/8.5.0"},
		{"User-Agent": "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"},
		{"User-Agent": firefox, "Sec-Purpose": "prefetch"},
		{"User-Agent": firefox, "HX-Request": "true"},
	} {
		e.do(guest, "GET", path, nil, h)
	}
	e.web.SaveVisits(context.Background())
	if n := e.db.ThreadView.Query().CountX(context.Background()); n != 0 {
		t.Fatalf("程序来抓的也算了")
	}
	for range 3 {
		res, body := e.do(guest, "GET", path, nil, ua)
		expect(t, res, http.StatusOK)
		if strings.Contains(body, "查看 1 次") {
			t.Fatal("还没存就有了")
		}
	}
	e.do(guest, "GET", path, nil, map[string]string{"User-Agent": cubot})
	e.do(op, "GET", path+"?page=1", nil, ua)
	e.web.SaveVisits(context.Background())
	for _, p := range []string{path, "/", "/u/" + url.PathEscape("楼主")} {
		if _, body := e.do(op, "GET", p, nil, ua); !strings.Contains(body, `title="查看 3 次"`) {
			t.Errorf("%s 上没有写看过 3 次", p)
		}
	}
}
