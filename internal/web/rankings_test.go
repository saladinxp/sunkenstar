package web_test

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 宽屏三栏：首页、后面几页和版块页最外层带 tri，今日看点在首页第一页一直显示，别的页带 today-wide（窗口够宽才显示）；
// 没有今日看点时右边没东西可放，就不排三栏，潮汐右边还有签到、概况，一直排。
func TestWideList(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.signup(t, "alice")
	boards, _ := e.svc.Boards(ctx)
	board := "/b/" + boards[0].Slug
	res, _ := e.do(admin, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"第一帖"}, "body": {"正文"}}, nil)
	expect(t, res, http.StatusOK)
	thread := res.Request.URL.Path
	page := func(skin, path string) string {
		t.Helper()
		res, html := e.do(admin, "GET", "/skin/"+skin+"?next="+path, nil, nil)
		expect(t, res, http.StatusOK)
		return html
	}
	tri := regexp.MustCompile(`class="[^"]*\btri\b[^"]*"`)
	for _, skin := range []string{"muse", "nano", "clean", "tide"} {
		for _, path := range []string{"/", "/?page=2", board, thread} {
			html, list := page(skin, path), path != thread
			if tri.MatchString(html) != list || strings.Contains(html, "today-topic") != list {
				t.Errorf("%s %s：列表页才排三栏、才有今日看点", skin, path)
			}
			if strings.Contains(html, "today-wide") != (list && path != "/") {
				t.Errorf("%s %s：首页第一页以外的今日看点只在宽屏显示", skin, path)
			}
			if strings.Contains(html, `<aside class="n-side">`) != (list && skin == "nano") {
				t.Errorf("%s %s：纳米的列表页才有左边的版块", skin, path)
			}
		}
	}
	res, _ = e.do(admin, "POST", "/admin/topics", url.Values{"topics": {" "}}, nil)
	expect(t, res, http.StatusOK)
	for _, skin := range []string{"muse", "nano", "clean", "tide"} {
		for _, path := range []string{"/", board} {
			if html := page(skin, path); tri.MatchString(html) != (skin == "tide") || strings.Contains(html, "today-card") || strings.Contains(html, "n-side") {
				t.Errorf("%s %s：没有今日看点，只有潮汐排三栏", skin, path)
			}
		}
	}
}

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

	// 刚装好、没写过话题：用自带的，首页就有今日话题；后台写着是自带的，都列在框里。清空就关掉。
	builtin := forum.TopicLines(i18n.T(i18n.WithLang(ctx, "zh-CN"), "topics.default"))
	if len(builtin) != 30 {
		t.Fatalf("自带 30 个话题，现在 %d 个", len(builtin))
	}
	for _, l := range []string{"zh-CN", "zh-TW", "en"} { // 站长在后台原样点保存也得存得上
		if err := e.svc.SetDailyTopics(ctx, &ent.User{Role: user.RoleAdmin}, forum.TopicLines(i18n.T(i18n.WithLang(ctx, l), "topics.default"))); err != nil {
			t.Fatal(l, err)
		}
	}
	e.db.Setting.Delete().ExecX(ctx)
	e.web.ForgetCaches()
	first, ok, _ := e.svc.TodayTopic(ctx)
	_, html := e.do(guest, "GET", "/", nil, nil)
	if !ok || !slices.Contains(builtin, first.Text) || !strings.Contains(html, "today-topic") || !strings.Contains(html, first.Text) {
		t.Fatalf("首页应有自带的今日话题：%+v", first)
	}
	_, html = e.do(alice, "GET", "/admin/front", nil, nil)
	if !strings.Contains(html, "当前使用自带的 30 个话题") || !strings.Contains(html, builtin[29]+"</textarea>") {
		t.Fatal("后台要写明是自带的，列在框里")
	}
	e.do(alice, "POST", "/admin/topics", url.Values{"topics": {" \n"}}, nil)
	if _, html = e.do(guest, "GET", "/", nil, nil); strings.Contains(html, `class="today`) {
		t.Fatal("清空以后没有话题，也没有最佳楼层，首页不显示今日看点")
	}

	// 普通用户改不了话题。
	res, _ := e.do(bob, "POST", "/admin/topics", url.Values{"topics": {"随机浏览"}}, nil)
	expect(t, res, http.StatusForbidden)
	// 太长的话题：报错，文本框里的内容留着。
	long := strings.Repeat("长", 61)
	res, html = e.do(alice, "POST", "/admin/topics", url.Values{"topics": {"早餐吃什么\n" + long}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "部分话题过长") || !strings.Contains(html, long) {
		t.Fatal("话题太长时应报错并保留填的内容")
	}
	// 空行、重复的、首尾空白都去掉。
	res, _ = e.do(alice, "POST", "/admin/topics", url.Values{"topics": {"  早餐吃什么 \n\n早餐吃什么\n周末去哪儿\n"}}, nil)
	expect(t, res, http.StatusOK)
	if res.Request.URL.Path != "/admin/front" {
		t.Fatalf("保存话题后应回到后台，到了 %s", res.Request.URL)
	}
	if ts, _, _ := e.svc.DailyTopics(ctx); strings.Join(ts, "|") != "早餐吃什么|周末去哪儿" {
		t.Fatalf("话题应为两个，得到 %q", ts)
	}
	today, ok, err := e.svc.TodayTopic(ctx)
	if err != nil || !ok {
		t.Fatal("写了话题以后今天应该有话题", err)
	}
	_, html = e.do(alice, "GET", "/admin/front", nil, nil)
	for _, s := range []string{`id="topics"`, "今日话题", today.Text, "共 2 个话题"} {
		if !strings.Contains(html, s) {
			t.Fatalf("后台话题区块应该有 %q", s)
		}
	}

	// 首页：游客看到今天的话题，"聊两句"先去登录。
	_, html = e.do(guest, "GET", "/", nil, nil)
	newURL := "/new?topic=" + today.Day
	for _, s := range []string{`<p class="today-q">` + today.Text + `</p>`, "暂无讨论", `href="/login?next=` + url.QueryEscape(newURL) + `"`} {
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
	for _, s := range []string{"已有 1 个帖子参与讨论", `<span class="today-t">` + today.Text + `</span>`, "today-best", `<a class="today-quote" href="` + topicPath + `#f1">我先来</a>`, "1 个表态"} {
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

// 很大的站上榜单算得慢，过期了先给旧的。删了的主题也得马上从每一份里消失，不能等后台算好。
func TestDeletedLeavesSlowLists(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, alice, guest := e.client(false), e.client(false), e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	e.do(admin, "POST", "/admin/topics", url.Values{"topics": {"早餐吃什么"}}, nil)
	today, _, err := e.svc.TodayTopic(ctx)
	if err != nil {
		t.Fatal(err)
	}
	boards, _ := e.svc.Boards(ctx)
	post := func(c *http.Client, title string) (path, first string) {
		t.Helper()
		res, _ := e.do(c, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {title}, "body": {title + "的一楼"}, "topic": {today.Day}}, nil)
		path = res.Header.Get("Location")
		id, _ := strconv.Atoi(strings.TrimPrefix(path, "/t/"))
		th, err := e.svc.Thread(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		ps, _ := e.svc.Posts(ctx, th, 1)
		return path, "/p/" + strconv.Itoa(ps[0].ID)
	}
	stay, first := post(admin, "留着的主题")
	e.do(alice, "POST", first+"/react", url.Values{"e": {"👍"}}, nil)
	// 游客的首页另外整页存一小会儿（见 guest.go），作者自己删的不马上清，所以用登录的人看；
	// 主题页底下的"看看别的"不给登录的人列自己的、看过的，用游客看。
	see := func(p string) string {
		who := alice
		if p == stay {
			who = guest
		}
		_, html := e.do(who, "GET", p, nil, nil)
		return html
	}
	for _, how := range []struct {
		name string
		by   *http.Client
		del  func(path, first string)
	}{
		{"作者自己删", alice, func(_, first string) { e.do(alice, "POST", first+"/delete", url.Values{}, nil) }},
		{"版主已删除", alice, func(_, first string) { e.do(admin, "POST", first+"/delete", url.Values{"reason": {"广告"}}, nil) }},
		{"后台一批删", alice, func(path, _ string) {
			e.do(admin, "POST", "/admin/posts", url.Values{"id": {strings.TrimPrefix(path, "/t/")}, "action": {"delete"}}, nil)
		}},
	} {
		title := how.name + "的主题"
		path, first := post(how.by, title)
		e.do(admin, "POST", first+"/react", url.Values{"e": {"👍"}}, nil)
		e.web.ForgetCaches()
		pages := []string{"/", "/top", "/top?period=day", stay}
		for _, p := range pages {
			if html := see(p); !strings.Contains(html, title) {
				t.Fatalf("%s：删之前 %s 上应该有", how.name, p)
			}
		}
		if n := e.web.SlowCaches(); n < 5 {
			t.Fatalf("应该都存着：%d 份", n)
		}
		how.del(path, first)
		for _, p := range pages {
			html := see(p)
			if strings.Contains(html, title) {
				i := strings.Index(html, title)
				t.Errorf("%s：删了以后 %s 上还有：%s", how.name, p, html[max(0, i-300):i+80])
			}
			if !strings.Contains(html, "留着的主题") {
				t.Errorf("%s：没删的 %s 上应该还在", how.name, p)
			}
		}
	}
}

// 改名、注销以后，排行榜和首页（今日看点、游客看的那份）马上不再挂着原来的名字：注销了的人，名字不该还留在公开的页面上，点进去也是 404。
func TestNamesLeaveSlowLists(t *testing.T) {
	e := newEnv(t)
	admin, amy, guest := e.signup(t, "alice"), e.signup(t, "amy"), e.client(false)
	e.do(admin, "POST", "/admin/topics", url.Values{"topics": {"早餐吃什么"}}, nil)
	today, _, err := e.svc.TodayTopic(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	boards, _ := e.svc.Boards(t.Context())
	e.do(amy, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"今天吃面"}, "body": {"热干面"}, "topic": {today.Day}}, nil)
	see := func(name string, want bool) {
		t.Helper()
		for who, c := range map[string]*http.Client{"登录的人": admin, "游客": guest} {
			for _, p := range []string{"/", "/top"} {
				if _, html := e.do(c, "GET", p, nil, nil); strings.Contains(html, `/u/`+url.PathEscape(name)+`"`) != want {
					t.Errorf("%s看 %s：有 %s 是 %v，应该是 %v", who, p, name, !want, want)
				}
			}
		}
	}
	see("amy", true)
	res, _ := e.do(amy, "POST", "/settings/username", url.Values{"username": {"amelia"}}, nil)
	expect(t, res, http.StatusOK)
	see("amy", false)
	see("amelia", true)
	res, _ = e.do(admin, "POST", "/u/amelia/rename", url.Values{"username": {"mia"}}, nil)
	expect(t, res, http.StatusOK)
	see("amelia", false)
	see("mia", true)
	res, _ = e.do(amy, "POST", "/settings/delete", url.Values{"confirm": {"mia"}, "password": {"password-amy"}}, nil)
	expect(t, res, http.StatusOK)
	see("mia", false)
}
