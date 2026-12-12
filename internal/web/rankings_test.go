package web_test

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent/thread"
)

// 每日话题和排行榜：后台写话题、首页的今日看点、从话题去发帖、帖子页的话题小标、排行榜三个时间段、英文界面。
func TestTopicsAndRankings(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := e.client(true) // 第一个注册的是管理员
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-2"}}, nil)
	guest := e.client(true)
	boards, _ := e.svc.Boards(ctx)
	board := strconv.Itoa(boards[0].ID)

	// 还没有话题、也没有人点过表态：首页没有今日看点。
	_, html := e.do(guest, "GET", "/", nil, nil)
	if strings.Contains(html, `class="today`) {
		t.Fatal("没有话题也没有最佳楼层时首页不显示今日看点")
	}

	// 普通用户改不了话题。
	res, _ := e.do(bob, "POST", "/admin/topics", url.Values{"topics": {"随便"}}, nil)
	expect(t, res, http.StatusForbidden)
	// 太长的话题：报错，文本框里的内容留着。
	long := strings.Repeat("长", 61)
	res, html = e.do(alice, "POST", "/admin/topics", url.Values{"topics": {"早餐吃什么\n" + long}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "有的话题太长了") || !strings.Contains(html, long) {
		t.Fatal("话题太长时应报错并保留填的内容")
	}
	// 空行、重复的、首尾空白都去掉。
	res, _ = e.do(alice, "POST", "/admin/topics", url.Values{"topics": {"  早餐吃什么 \n\n早餐吃什么\n周末去哪儿\n"}}, nil)
	expect(t, res, http.StatusOK)
	if res.Request.URL.Path != "/admin/front" {
		t.Fatalf("保存话题后应回到后台，到了 %s", res.Request.URL)
	}
	if ts, _ := e.svc.DailyTopics(ctx); strings.Join(ts, "|") != "早餐吃什么|周末去哪儿" {
		t.Fatalf("话题应为两个，得到 %q", ts)
	}
	today, ok, err := e.svc.TodayTopic(ctx)
	if err != nil || !ok {
		t.Fatal("写了话题以后今天应该有话题", err)
	}
	_, html = e.do(alice, "GET", "/admin/front", nil, nil)
	for _, s := range []string{`<section id="topics">`, "今天轮到", today.Text, "一共 2 个话题"} {
		if !strings.Contains(html, s) {
			t.Fatalf("后台话题区块应该有 %q", s)
		}
	}

	// 首页：游客看到今天的话题，"聊两句"先去登录。
	_, html = e.do(guest, "GET", "/", nil, nil)
	newURL := "/new?topic=" + today.Day
	for _, s := range []string{`<p class="today-q">` + today.Text + `</p>`, "还没人开口", `href="/login?next=` + url.QueryEscape(newURL) + `"`} {
		if !strings.Contains(html, s) {
			t.Fatalf("首页今日话题应该有 %q", s)
		}
	}
	if strings.Contains(html, "today-best") {
		t.Fatal("还没有最佳楼层")
	}

	// 发帖页：带着今天的话题时标题填好、带着隐藏的 topic；别的日子的不认。
	_, html = e.do(bob, "GET", newURL, nil, nil)
	if !strings.Contains(html, `<input type="hidden" name="topic" value="`+today.Day+`">`) || !strings.Contains(html, `name="title" type="text" value="`+today.Text+`"`) {
		t.Fatal("从话题点进发帖页应带着话题、填好标题")
	}
	_, html = e.do(bob, "GET", "/new?topic=2000-01-01", nil, nil)
	if strings.Contains(html, `name="topic"`) {
		t.Fatal("不是今天的话题不该带着")
	}
	res, _ = e.do(bob, "POST", "/new", url.Values{"board": {board}, "title": {today.Text}, "body": {"我先来"}, "topic": {today.Day}}, nil)
	topicPath := res.Request.URL.Path
	id, _ := strconv.Atoi(strings.TrimPrefix(topicPath, "/t/"))
	th, err := e.svc.DB().Thread.Get(ctx, id)
	if err != nil || th.TopicDay != today.Day || th.Topic != today.Text {
		t.Fatalf("话题帖应记着话题，得到 %+v %v", th, err)
	}
	// 隐藏字段被改成别的日子：照常发帖，只是不算话题帖。
	e.do(bob, "POST", "/new", url.Values{"board": {board}, "title": {"普通帖"}, "body": {"正文"}, "topic": {"2000-01-01"}}, nil)
	if n, _ := e.svc.DB().Thread.Query().Where(thread.Title("普通帖"), thread.TopicDay("")).Count(ctx); n != 1 {
		t.Fatal("不是今天的话题时应发成普通帖")
	}
	day, _ := time.Parse(time.DateOnly, today.Day)
	_, html = e.do(guest, "GET", topicPath, nil, nil)
	if !strings.Contains(html, `class="topic-chip"`) || !strings.Contains(html, day.Format("1月2日")+"的话题") {
		t.Fatal("帖子页应有话题小标")
	}

	// alice 给 bob 的 1 楼点个表态、回一层：首页有今日最佳，话题下面列出 bob 的帖子。
	posts, _ := e.svc.Posts(ctx, th, 1)
	e.do(alice, "POST", "/p/"+strconv.Itoa(posts[0].ID)+"/react", url.Values{"e": {"👍"}}, nil)
	e.do(alice, "POST", topicPath+"/reply", url.Values{"body": {"我也来"}}, nil)
	e.do(alice, "POST", "/admin/topics", url.Values{"topics": {"早餐吃什么\n周末去哪儿"}}, nil)
	e.web.ForgetCaches() // 最佳楼层一分钟才重算一次
	_, html = e.do(guest, "GET", "/", nil, nil)
	for _, s := range []string{"已经有 1 个帖子在聊", `<span class="today-t">` + today.Text + `</span>`, "today-best", `<a class="today-quote" href="` + topicPath + `#f1">我先来</a>`, "1 个表态"} {
		if !strings.Contains(html, s) {
			t.Fatalf("首页今日看点应该有 %q", s)
		}
	}

	// 排行榜：默认本周，导航上"排行"亮着。
	res, html = e.do(guest, "GET", "/top", nil, nil)
	expect(t, res, http.StatusOK)
	for _, s := range []string{
		`<a href="/top" class="on">排行</a>`,
		`<a href="/top" class="on" aria-current="page">本周</a>`,
		"热帖榜", `<a class="rk-title" href="` + topicPath + `">`, "<b>+1</b>",
		"达人榜", `<span class="rk-name">bob</span>`, `<span class="rk-name">alice</span>`,
		"最佳楼层", `<a class="best-quote" href="` + topicPath + `#f1">我先来</a>`,
	} {
		if !strings.Contains(html, s) {
			t.Fatalf("排行榜应该有 %q", s)
		}
	}
	_, html = e.do(guest, "GET", "/top?period=day", nil, nil)
	if !strings.Contains(html, `<a href="/top?period=day" class="on" aria-current="page">今日</a>`) || !strings.Contains(html, "今天零点起算") {
		t.Fatal("今日榜的标签应选中")
	}
	_, html = e.do(guest, "GET", "/top?period=year", nil, nil)
	if !strings.Contains(html, `<a href="/top" class="on" aria-current="page">本周</a>`) {
		t.Fatal("不认识的时间段当作本周")
	}
	_, html = e.do(guest, "GET", "/top?period=month", nil, map[string]string{"Accept-Language": "en"})
	for _, s := range []string{"Leaderboard", "This month", "Hot threads", "Rising members", "Best posts", "1 reactions"} {
		if !strings.Contains(html, s) {
			t.Fatalf("英文排行榜应该有 %q", s)
		}
	}
}
