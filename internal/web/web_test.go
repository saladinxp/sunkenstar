package web_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/update"
	"sunkenstar/internal/web"
)

type env struct {
	t    *testing.T
	srv  *httptest.Server
	svc  *forum.Service
	cfg  *config.Config
	web  *web.Server
	logs *syncBuffer // 程序的日志
	db   *ent.Client // 直接改数据（比如把帖子的最后回复时间往前挪）
}

// syncBuffer 是可以一边写一边读的日志缓冲区（后台发信的 goroutine 也会写日志）。
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func newEnv(t *testing.T) *env { return newEnvWith(t, nil) }

// newEnvArgs 可以加启动参数（比如邮件服务器）。
func newEnvArgs(t *testing.T, args ...string) *env { return newEnvOpts(t, nil, args) }

// newEnvWith 可以传入一个在线升级器（拿到配置以后再创建）。
func newEnvWith(t *testing.T, mkUpd func(*config.Config) *update.Updater) *env {
	return newEnvOpts(t, mkUpd, nil)
}

func newEnvOpts(t *testing.T, mkUpd func(*config.Config) *update.Updater, args []string) *env {
	t.Helper()
	dir := t.TempDir()
	// 测试不连外网：要测抓封面的自己传 --video-covers=true，再换上假的 Fetcher。
	cfg, err := config.Load(append([]string{"--data-dir", dir, "--db-dsn", filepath.Join(dir, "test.db"), "--video-covers=false"}, args...))
	if err != nil {
		t.Fatal(err)
	}
	client, err := db.Open(cfg.DBDriver, cfg.DBDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	ctx := context.Background()
	if err := db.Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	svc := forum.New(client, cfg.DBDriver)
	// 站点时区挑一个"现在是中午"的：凌晨跑测试时发帖不会多拿一枚夜猫子勋章，铃铛上的数字不变。
	svc.Loc = time.FixedZone("test-noon", (12-time.Now().UTC().Hour())*3600)
	if err := svc.EnsureDefaultBoards(ctx, cfg.Lang); err != nil {
		t.Fatal(err)
	}
	if err := svc.EnsureBuiltinEmoji(ctx); err != nil {
		t.Fatal(err)
	}
	// 新站注册默认要填图形验证码。测试里要注册很多人，先关掉；测验证的用 captchaDefault 打开。
	if err := svc.SetCaptchaSettings(ctx, &ent.User{Role: user.RoleAdmin}, forum.CaptchaSettings{}); err != nil {
		t.Fatal(err)
	}
	var upd *update.Updater
	if mkUpd != nil {
		upd = mkUpd(cfg)
	}
	logs := &syncBuffer{}
	s, err := web.New(cfg, svc, slog.New(slog.NewTextHandler(logs, nil)), upd, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(func() {
		srv.Close()
		wctx, cancel := context.WithTimeout(ctx, 30*time.Second) // 后台可能还在做封面，等它做完再删目录
		defer cancel()
		s.WaitCovers(wctx)
	})
	return &env{t: t, srv: srv, svc: svc, cfg: cfg, web: s, logs: logs, db: client}
}

// client 是一个带 Cookie 的浏览器。follow 为 false 时不自动跟随跳转。
func (e *env) client(follow bool) *http.Client {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	if !follow {
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return c
}

// wear 让 c 用一种风格看：测某种风格自己的版面时明说，不靠默认的是哪一种。
func (e *env) wear(c *http.Client, skin string) {
	e.t.Helper()
	res, _ := e.do(c, "GET", "/skin/"+skin+"?next=/login", nil, nil)
	if res.StatusCode >= 400 {
		e.t.Fatalf("换成 %s 风格：%d", skin, res.StatusCode)
	}
}

func (e *env) do(c *http.Client, method, path string, form url.Values, headers map[string]string) (*http.Response, string) {
	e.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, e.srv.URL+path, body)
	if err != nil {
		e.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range headers {
		if k == "Host" {
			req.Host = v // 用别的域名访问（比如 Passkey 要 localhost）
		} else {
			req.Header.Set(k, v)
		}
	}
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func expect(t *testing.T, res *http.Response, status int) {
	t.Helper()
	if res.StatusCode != status {
		where := ""
		if loc := res.Header.Get("Location"); loc != "" {
			where = "，跳到 " + loc
		}
		t.Fatalf("%s %s：状态码 %d，应为 %d%s", res.Request.Method, res.Request.URL.Path, res.StatusCode, status, where)
	}
}

func TestPagesAndHeaders(t *testing.T) {
	e := newEnv(t)
	c := e.client(true)

	res, html := e.do(c, "GET", "/", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, "沉星") {
		t.Error("首页没有中文站名")
	}
	for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "Referrer-Policy"} {
		if res.Header.Get(h) == "" {
			t.Errorf("缺少响应头 %s", h)
		}
	}
	if csp := res.Header.Get("Content-Security-Policy"); strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "unsafe-eval") {
		t.Errorf("CSP 不应允许内联脚本：%s", csp)
	}

	// 静态文件带版本号，长期缓存。
	m := regexp.MustCompile(`href="(/static/app\.css\?v=[^"]+)"`).FindStringSubmatch(html)
	if m == nil {
		t.Fatal("首页没有引用带版本号的 app.css")
	}
	res, _ = e.do(c, "GET", m[1], nil, nil)
	expect(t, res, 200)
	if cc := res.Header.Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Errorf("带版本号的静态文件应该长期缓存，实际 %q", cc)
	}

	res, html = e.do(c, "GET", "/nope", nil, nil)
	expect(t, res, 404)
	if !strings.Contains(html, "404") {
		t.Error("404 页面没有错误码")
	}

	res, _ = e.do(c, "GET", "/healthz", nil, nil)
	expect(t, res, 200)

	// 切到英文后，没设置站名时显示英文默认名。
	res, html = e.do(c, "GET", "/lang/en?next=/", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `lang="en"`) || strings.Contains(html, `<span class="brand-name">沉星</span>`) {
		t.Error("切换英文后站名或语言没有变")
	}
}

func TestForumFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client(true)
	e.wear(c, "muse") // 下面看的是缪斯的版面，潮汐的另外换过去看

	// 注册：第一个用户自动成为管理员，注册完直接登录。
	res, _ := e.do(c, "POST", "/register", url.Values{
		"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"correct horse"},
	}, nil)
	expect(t, res, 200)
	if res.Request.URL.Path != "/" {
		t.Fatalf("注册后应回到首页，实际 %s", res.Request.URL.Path)
	}
	res, _ = e.do(c, "GET", "/admin", nil, nil)
	expect(t, res, 200)

	// 发帖。
	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, html := e.do(c, "POST", "/new", url.Values{
		"board": {strconv.Itoa(boards[0].ID)}, "title": {"第一个帖子"}, "body": {"楼主的**正文**"},
	}, nil)
	expect(t, res, 200)
	if !strings.HasPrefix(res.Request.URL.Path, "/t/") || !strings.Contains(html, "<strong>正文</strong>") {
		t.Fatalf("发帖后应跳到帖子页，实际 %s", res.Request.URL.Path)
	}
	threadPath := res.Request.URL.Path
	// 1 楼单独一张卡片，回复列表还是空的，提示抢沙发。
	if !strings.Contains(html, `<ol class="posts posts-op"><li class="post post-op" id="f1">`) ||
		!regexp.MustCompile(`<ol class="posts" id="posts" data-thread="\d+" data-page="1" data-per="30" data-last="1" data-read="0"></ol>`).MatchString(html) ||
		!strings.Contains(html, `class="replies-empty"`) {
		t.Fatal("没有回复时应该是 1 楼卡片加空的回复列表和抢沙发提示")
	}

	// HTMX 回帖：返回新楼层的片段。
	hx := map[string]string{"HX-Request": "true"}
	res, frag := e.do(c, "POST", threadPath+"/reply", url.Values{"body": {"沙发！"}, "page": {"1"}, "reply_to": {"1"}}, hx)
	expect(t, res, 200)
	if !strings.Contains(frag, `id="f2"`) || strings.Contains(frag, "<html") {
		t.Fatalf("HTMX 回帖应只返回第 2 楼的片段：%.200s", frag)
	}
	// 页面上三处回复数跟着换，页面里也真有这三处。
	for _, s := range []string{`<span id="rc-top" hx-swap-oob="true">1 回复</span>`, `<b id="rc-list" hx-swap-oob="true">1</b>`, `<dd id="rc-side" hx-swap-oob="true">1</dd>`} {
		if !strings.Contains(frag, s) {
			t.Fatalf("回帖的回应里应该有 %q", s)
		}
	}
	for _, s := range []string{`<span id="rc-top">0 回复</span>`, `<b id="rc-list">0</b>`, `<dd id="rc-side">0</dd>`} {
		if strings.Count(html, s) != 1 {
			t.Fatalf("帖子页应该正好有一处 %q", s)
		}
	}

	// 潮汐风格右边没有那张卡片，不带它的回复数。
	_, tide := e.do(c, "GET", threadPath+"/new?after=1&page=1", nil, map[string]string{"HX-Request": "true", "Cookie": "skin=tide"})
	if !strings.Contains(tide, `id="rc-list"`) || strings.Contains(tide, `id="rc-side"`) {
		t.Fatalf("潮汐风格就地加载时回复数不对：%.300s", tide)
	}

	// 右边跟着换：参与的人、最新一层的链接；潮汐风格换的是楼层深度尺。换的几块页面上都正好有一处。
	contains(t, "回帖的回应", frag, `<dd id="side-count" hx-swap-oob="true">1</dd>`, `<section class="side-sec" id="side-who" hidden hx-swap-oob="true">`, `<nav class="side-jump" id="side-jump" hx-swap-oob="true">`, `href="`+threadPath+`#f2">↓`)
	missing(t, "回帖的回应", frag, `id="side-depth"`)
	contains(t, "潮汐风格的新楼层", tide, `<div class="rl-box" id="side-depth" hx-swap-oob="true">`, `<b>2 楼</b>`, `title="本页：1–2 楼"`, `<span class="ts-n" id="side-count" hx-swap-oob="true">`, `<div class="av-stack" id="side-who" hx-swap-oob="true">`)
	missing(t, "潮汐风格的新楼层", tide, `id="side-jump"`)
	_, tidePage := e.do(c, "GET", threadPath, nil, map[string]string{"Cookie": "skin=tide"})
	for _, x := range []struct{ got, id string }{{html, "side-count"}, {html, "side-who"}, {html, "side-jump"}, {tidePage, "side-count"}, {tidePage, "side-who"}, {tidePage, "side-depth"}} {
		if n := strings.Count(x.got, `id="`+x.id+`"`); n != 1 {
			t.Errorf("帖子页上有 %d 处 %s", n, x.id)
		}
	}

	// 刷新以后 2 楼在回复列表里，1 楼不在；侧栏的参与人数是 1（只有楼主自己）。
	_, html = e.do(c, "GET", threadPath, nil, nil)
	if !regexp.MustCompile(`<ol class="posts" id="posts"[^>]*>\s*<li class="post" id="f2">`).MatchString(html) || strings.Contains(html, `class="replies-empty"`) {
		t.Fatal("回复列表里应该从 2 楼开始，也不再显示抢沙发提示")
	}
	if !strings.Contains(html, `<dt>参与</dt><dd id="side-count">1</dd>`) {
		t.Fatal("侧栏应显示参与人数 1")
	}

	// 个人主页上的数字：1 个主题、1 条回复。
	_, html = e.do(c, "GET", "/u/"+url.PathEscape("阿猫"), nil, nil)
	if !strings.Contains(html, `<dt>主题</dt><dd>1</dd>`) || !strings.Contains(html, `<dt>回复</dt><dd>1</dd>`) {
		t.Fatal("个人主页应显示 1 个主题、1 条回复")
	}

	// 空回复：HTMX 请求把错误放进 #reply-error。
	res, frag = e.do(c, "POST", threadPath+"/reply", url.Values{"body": {"   "}, "page": {"1"}}, hx)
	if res.Header.Get("HX-Retarget") != "#reply-error" || frag == "" {
		t.Fatalf("空回复应返回错误提示，HX-Retarget=%q body=%q", res.Header.Get("HX-Retarget"), frag)
	}

	// 表情回应：点一下亮，再点一下灭。
	id, _ := strconv.Atoi(strings.TrimPrefix(threadPath, "/t/"))
	th, err := e.svc.Thread(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	posts, err := e.svc.Posts(ctx, th, 1)
	if err != nil {
		t.Fatal(err)
	}
	reactPath := "/p/" + strconv.Itoa(posts[0].ID) + "/react"
	_, frag = e.do(c, "POST", reactPath, url.Values{"e": {"🍉"}}, hx)
	if !strings.Contains(frag, `class="rx on"`) {
		t.Fatalf("点表情后应高亮：%.300s", frag)
	}
	_, frag = e.do(c, "POST", reactPath, url.Values{"e": {"🍉"}}, hx)
	if strings.Contains(frag, `class="rx on"`) {
		t.Fatal("再点一次应取消")
	}

	// 退出后不能再发帖。
	res, _ = e.do(c, "POST", "/logout", url.Values{}, nil)
	expect(t, res, 200)
	res, _ = e.do(c, "GET", "/new", nil, nil)
	if res.Request.URL.Path != "/login" {
		t.Fatalf("退出后访问发帖页应跳到登录页，实际 %s", res.Request.URL.Path)
	}

	// 用用户名或邮箱都能登录。
	res, _ = e.do(c, "POST", "/login", url.Values{"login": {"cat@example.com"}, "password": {"correct horse"}, "next": {threadPath}}, nil)
	expect(t, res, 200)
	if res.Request.URL.Path != threadPath {
		t.Fatalf("登录后应回到原来的页面，实际 %s", res.Request.URL.Path)
	}
	res, html = e.do(c, "POST", "/login", url.Values{"login": {"阿猫"}, "password": {"wrong password"}}, nil)
	if res.StatusCode == 200 && res.Request.URL.Path != "/login" {
		t.Fatal("密码错误不应登录成功")
	}
	_ = html
}

func TestGuards(t *testing.T) {
	e := newEnv(t)
	anon := e.client(false)

	// 没登录不能回帖，跳到登录页并带上回跳地址。
	res, _ := e.do(anon, "POST", "/t/1/reply", url.Values{"body": {"hi"}}, nil)
	if res.StatusCode != http.StatusSeeOther || !strings.HasPrefix(res.Header.Get("Location"), "/login?next=") {
		t.Fatalf("未登录回帖应跳转登录，实际 %d %s", res.StatusCode, res.Header.Get("Location"))
	}

	// 跨站提交表单被拒绝。
	res, _ = e.do(anon, "POST", "/login", url.Values{"login": {"x"}, "password": {"y"}}, map[string]string{
		"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site",
	})
	expect(t, res, http.StatusForbidden)

	// 普通用户进不了管理页。
	c := e.client(true)
	e.do(c, "POST", "/register", url.Values{"username": {"admin1"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	c2 := e.client(true)
	e.do(c2, "POST", "/register", url.Values{"username": {"member"}, "email": {"m@example.com"}, "password": {"password-2"}}, nil)
	res, _ = e.do(c2, "GET", "/admin", nil, nil)
	expect(t, res, http.StatusForbidden)

	// 外站地址不能当回跳目标。
	res, _ = e.do(e.client(false), "POST", "/login", url.Values{"login": {"member"}, "password": {"password-2"}, "next": {"//evil.example/x"}}, nil)
	if loc := res.Header.Get("Location"); res.StatusCode != http.StatusSeeOther || loc != "/" {
		t.Fatalf("外站回跳地址应被改成 /，实际 %d %q", res.StatusCode, loc)
	}
}

func TestThemeSwitch(t *testing.T) {
	e := newEnv(t)
	c := e.client(true)

	res, html := e.do(c, "GET", "/", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `data-skin="tide"`) || !strings.Contains(html, `data-theme="ice"`) || !strings.Contains(html, `data-mode="auto"`) {
		t.Fatal("默认应是潮汐风格、冰蓝配色、跟随系统")
	}
	if !strings.Contains(html, "skin-tide.css") || !strings.Contains(html, `class="tide-grid tri"`) {
		t.Fatal("潮汐风格应加载 skin-tide.css 并显示潮汐的首页")
	}
	res, html = e.do(c, "GET", "/skin/muse?next=/", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, "skin-muse.css") || !strings.Contains(html, `class="m-hero"`) {
		t.Fatal("缪斯风格应加载 skin-muse.css 并显示状态栏欢迎区")
	}
	res, html = e.do(c, "GET", "/theme/teal?next=/", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `data-theme="teal"`) {
		t.Fatal("换成青碧后页面没有变")
	}
	res, html = e.do(c, "GET", "/mode/dark?next=/", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `data-mode="dark"`) || !strings.Contains(html, `data-theme="teal"`) {
		t.Fatal("换成黑夜后应保留青碧配色")
	}

	// 换风格：页面结构跟着变，配色和模式不变。
	res, html = e.do(c, "GET", "/skin/nano?next=/", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `data-skin="nano"`) || !strings.Contains(html, "skin-nano.css") || !strings.Contains(html, `class="n-top"`) || !strings.Contains(html, `<dl class="n-stats">`) {
		t.Fatal("换成纳米风格后应加载 skin-nano.css，顶上是带数字的横幅")
	}
	if !strings.Contains(html, `data-theme="teal"`) || !strings.Contains(html, `data-mode="dark"`) {
		t.Fatal("换风格不应改配色和模式")
	}
	res, html = e.do(c, "GET", "/skin/clean?next=/", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `data-skin="clean"`) || !strings.Contains(html, `class="layout tri"`) {
		t.Fatal("换成简约风格后应是左边版块导航的布局")
	}

	// 列表密度：只有潮汐风格的外观菜单里有，<html> 上一直带着（默认舒适）。
	if !strings.Contains(html, `data-density="comfortable"`) || strings.Contains(html, "data-set-density") {
		t.Fatal("默认是舒适密度，简约风格的外观菜单里没有列表密度")
	}
	res, html = e.do(c, "GET", "/skin/tide?next=/", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `data-set-density="compact"`) || !strings.Contains(html, "列表密度") {
		t.Fatal("潮汐风格的外观菜单里应有列表密度")
	}
	res, html = e.do(c, "GET", "/density/compact?next=/", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `data-density="compact"`) || !strings.Contains(html, `class="on" data-set-density="compact"`) || !strings.Contains(html, `data-theme="teal"`) {
		t.Fatal("换成紧凑后 <html> 上应是 compact，菜单里紧凑高亮，配色不变")
	}

	for _, bad := range []string{"/theme/nope", "/skin/nope", "/mode/nope", "/density/nope"} {
		res, _ = e.do(c, "GET", bad, nil, nil)
		expect(t, res, 404)
	}
}

// TestBoardHeroAndActs 测这一轮界面调整里有判断的地方：
// 版块头右边的主题数和"在本版发帖"（简约风格不放）、版块页不再重复"主题列表"标题、
// 置顶标签在标题下面那行、帖子页给触屏用的"⋯"只在有收起来的操作时才有。
// 个人主页两个标签：主题（默认）和回复；回复条目的摘要不带被引用的原文，图片显示成标记。
func TestProfileTabs(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client(true)
	res, _ := e.do(c, "POST", "/register", url.Values{
		"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"correct horse"},
	}, nil)
	expect(t, res, 200)
	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, _ = e.do(c, "POST", "/new", url.Values{
		"board": {strconv.Itoa(boards[0].ID)}, "title": {"今天吃什么"}, "body": {"原来的话"},
	}, nil)
	expect(t, res, 200)
	threadPath := res.Request.URL.Path
	profile := "/u/" + url.PathEscape("阿猫")

	// 还没回过帖：回复标签是空状态。
	_, html := e.do(c, "GET", profile+"?tab=replies", nil, nil)
	if !strings.Contains(html, "你在帖子中的回复会显示在这里") {
		t.Fatal("没有回复时应显示空状态")
	}

	res, _ = e.do(c, "POST", threadPath+"/reply", url.Values{
		"body": {"> @阿猫 #1\n>\n> 原来的话\n\n楼上说得对 ![图](/uploads/x.webp)"}, "page": {"1"},
	}, nil)
	expect(t, res, 200)

	// 默认是主题标签：主题列表在，回复列表不在；等级方块里只有数字和小的 LV。
	_, html = e.do(c, "GET", profile, nil, nil)
	if !strings.Contains(html, `class="threads card"`) || strings.Contains(html, `class="u-replies card"`) {
		t.Fatal("默认应显示主题列表")
	}
	if !regexp.MustCompile(`<a href="/u/[^"?]+" class="on" aria-current="page">主题`).MatchString(html) {
		t.Fatal("主题标签应高亮")
	}
	if !strings.Contains(html, `<small>LV</small>1</span>`) {
		t.Fatal("等级方块里应是小的 LV 加数字")
	}

	_, html = e.do(c, "GET", profile+"?tab=replies", nil, nil)
	if !regexp.MustCompile(`<a href="/u/[^"]+\?tab=replies" class="on" aria-current="page">回复`).MatchString(html) {
		t.Fatal("回复标签应高亮")
	}
	if strings.Contains(html, `class="threads card"`) || !strings.Contains(html, `class="u-reply-thread" href="`+threadPath+`">今天吃什么</a>`) {
		t.Fatal("回复标签应列出回在哪个帖子，不显示主题列表")
	}
	if !strings.Contains(html, ">楼上说得对 [图片]</a>") || strings.Contains(html, "原来的话</a>") {
		t.Fatal("回复摘要应去掉被引用的原文，图片显示成标记")
	}
	if !strings.Contains(html, `href="`+threadPath+`#f2">沙发</a>`) {
		t.Fatal("回复条目应链接到那一楼")
	}

	// 等级标签：20 级都在，现在这一级框出来（发主题 5 + 回帖 2 = 7 经验，Lv1 还差 13），没到的 19 级是虚线格；
	// 下面写怎么攒经验。只有一页，带着 page 也不翻页。
	_, html = e.do(c, "GET", profile+"?tab=levels&page=3", nil, nil)
	if !regexp.MustCompile(`<a href="/u/[^"]+\?tab=levels" class="on" aria-current="page">等级`).MatchString(html) {
		t.Fatal("等级标签应高亮")
	}
	for _, want := range []string{
		`<li class="lv-cell lv-now" aria-current="true">`, "当前等级 · 距 Lv2 还差 13", "苍穹", "5,000 经验起", "不落星", "50,000 经验起",
		"每日签到得 5 点，连续签到每天增加 1 点，最多增加 5 点", "发帖、回帖、楼中楼每天最多获得 50 点", "达到 Lv6 流星 后可自行设置头衔",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("等级标签应有 %s", want)
		}
	}
	if n := strings.Count(html, `class="lv-cell lv-ahead"`); n != 19 {
		t.Fatalf("没到的等级应有 19 格，实际 %d", n)
	}
	if strings.Contains(html, `class="threads card"`) || strings.Contains(html, `class="pager"`) {
		t.Fatal("等级标签不显示主题列表，也没有翻页")
	}
}

func TestBoardHeroAndActs(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client(true)
	res, _ := e.do(c, "POST", "/register", url.Values{
		"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"correct horse"},
	}, nil)
	expect(t, res, 200)
	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, _ = e.do(c, "POST", "/new", url.Values{
		"board": {strconv.Itoa(boards[0].ID)}, "title": {"置顶的帖子"}, "body": {"正文"},
	}, nil)
	expect(t, res, 200)
	threadPath := res.Request.URL.Path
	id, _ := strconv.Atoi(strings.TrimPrefix(threadPath, "/t/"))
	admin, err := e.svc.UserByName(ctx, "阿猫")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetPinned(ctx, admin, id, true); err != nil {
		t.Fatal(err)
	}
	boardPath := "/b/" + boards[0].Slug

	// 缪斯：首页有"主题列表"小节标题，版块页没有，换成版块头里的数字和发帖按钮。
	e.wear(c, "muse")
	_, html := e.do(c, "GET", "/", nil, nil)
	if !strings.Contains(html, `class="sec-head"`) {
		t.Fatal("缪斯首页应有主题列表小节标题")
	}
	if !strings.Contains(html, `<p class="t-meta"><span class="tag tag-pin">置顶</span>`) || strings.Contains(html, `<h3 class="t-title"><span class="tag`) {
		t.Fatal("置顶标签应在标题下面那行，不在标题前面")
	}
	_, html = e.do(c, "GET", boardPath, nil, nil)
	if strings.Contains(html, `class="sec-head"`) || !strings.Contains(html, `class="board-hero-num"><b>1</b>`) || !strings.Contains(html, "在本版发帖") {
		t.Fatal("缪斯版块页应去掉小节标题，版块头显示主题数和在本版发帖")
	}
	// 纳米：版块页没有列表标题，卡片上不再写版块名，发帖按钮只在版块头里。
	e.do(c, "GET", "/skin/nano?next=/", nil, nil)
	_, html = e.do(c, "GET", boardPath, nil, nil)
	if strings.Contains(html, `class="n-dir-title"`) || strings.Contains(html, `class="n-board"`) || !strings.Contains(html, `class="n-cards"`) || strings.Count(html, "在本版发帖") != 1 {
		t.Fatal("纳米版块页应去掉列表标题和卡片上的版块名，发帖按钮放在版块头")
	}
	// 简约：左栏已经有发帖按钮，版块头只放数字。
	e.do(c, "GET", "/skin/clean?next=/", nil, nil)
	_, html = e.do(c, "GET", boardPath, nil, nil)
	if !strings.Contains(html, `class="board-hero-num"`) || strings.Contains(html, "在本版发帖") {
		t.Fatal("简约版块页的版块头不放发帖按钮")
	}

	// 帖子页：作者自己能编辑、删除、引用，有"⋯"；没登录的人什么操作都没有，也就没有"⋯"。
	_, html = e.do(c, "GET", threadPath, nil, nil)
	if !strings.Contains(html, `class="act-more"`) {
		t.Fatal("有收起来的操作时应有更多按钮")
	}
	_, html = e.do(e.client(true), "GET", threadPath, nil, nil)
	if strings.Contains(html, `class="act-more"`) {
		t.Fatal("没登录时不应有更多按钮")
	}
}

// TestTideSkin 测潮汐风格：页头搜索框和两栏列表、帖子按多久没人回沉到不同深度、
// 帖子页的面包屑和楼层深度尺（楼主发言的楼层、这一页的范围）、沉了很久的帖子在回复框上面有捞帖提示，
// 发帖页版块和标题一行。
func TestTideSkin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client(true)
	res, _ := e.do(c, "POST", "/register", url.Values{
		"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"correct horse"},
	}, nil)
	expect(t, res, 200)
	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, _ = e.do(c, "POST", "/new", url.Values{
		"board": {strconv.Itoa(boards[0].ID)}, "title": {"潮汐里的帖子"}, "body": {"一楼"},
	}, nil)
	expect(t, res, 200)
	threadPath := res.Request.URL.Path
	id, _ := strconv.Atoi(strings.TrimPrefix(threadPath, "/t/"))
	for _, body := range []string{"楼主自己顶一下", "再顶一下"} {
		res, _ = e.do(c, "POST", threadPath+"/reply", url.Values{"body": {body}, "page": {"1"}}, nil)
		expect(t, res, 200)
	}

	// 别的风格不查楼主发言的楼层，也没有深度尺。
	e.wear(c, "muse")
	_, html := e.do(c, "GET", threadPath, nil, nil)
	if strings.Contains(html, `class="tide-ruler"`) {
		t.Fatal("缪斯风格不应有楼层深度尺")
	}

	res, html = e.do(c, "GET", "/skin/tide?next=/", nil, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `data-skin="tide"`) || !strings.Contains(html, "skin-tide.css") || !strings.Contains(html, `class="top-search"`) {
		t.Fatal("潮汐风格应加载 skin-tide.css，页头有搜索框")
	}
	if !regexp.MustCompile(`class="tide-row [^"]*depth-0[ "]`).MatchString(html) {
		t.Fatal("刚有人回的帖子应浮在水面（depth-0）")
	}
	if !strings.Contains(html, `class="tide-side"`) {
		t.Fatal("潮汐首页右边应有版块栏")
	}

	// 帖子页：面包屑、标题收进 1 楼的卡片、深度尺上 1 楼在最上面、3 楼在最下面，这一页是整根。
	_, html = e.do(c, "GET", threadPath, nil, nil)
	for _, want := range []string{
		`class="tide-crumbs"`, `<span aria-current="page">潮汐里的帖子</span>`,
		`class="tide-op"`, `class="tide-ruler"`,
		`class="rl-here at-0 to-20"`, `class="rl-op at-0"`, `class="rl-op at-10"`, `class="rl-op at-20"`,
		"本页：1–3 楼",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("潮汐帖子页应有 %s", want)
		}
	}
	if strings.Contains(html, `class="tide-bump"`) {
		t.Fatal("刚有人回的帖子不应有捞帖提示")
	}

	// 一个多月没人回：列表里沉底，帖子页回复框上面提示回复会把它捞上来。
	if err := e.db.Thread.UpdateOneID(id).SetLastPostAt(time.Now().Add(-40 * 24 * time.Hour)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(c, "GET", threadPath, nil, nil)
	if !strings.Contains(html, "这个帖子已沉 40 天，回复即可将其捞起") {
		t.Fatal("沉了 40 天的帖子应有捞帖提示")
	}
	_, html = e.do(c, "GET", "/", nil, nil)
	if !regexp.MustCompile(`class="tide-row [^"]*depth-4[ "]`).MatchString(html) {
		t.Fatal("一个多月没人回的帖子应沉底（depth-4）")
	}

	// 锁了的帖子不能回，也就不提示捞帖。
	admin, err := e.svc.UserByName(ctx, "阿猫")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetLocked(ctx, admin, id, true); err != nil {
		t.Fatal(err)
	}
	_, html = e.do(e.client(true), "GET", threadPath, nil, nil)
	if strings.Contains(html, `class="tide-bump"`) {
		t.Fatal("锁了的帖子不应有捞帖提示")
	}

	_, html = e.do(c, "GET", "/new", nil, nil)
	if !strings.Contains(html, `class="field-pair"`) || !strings.Contains(html, `<span aria-current="page">发新帖</span>`) {
		t.Fatal("潮汐发帖页应有面包屑，版块和标题在一行")
	}
}

// 潮汐风格首页侧栏：登录了有签到卡，大家都能看到本周热议；在卡上签到会换掉整张卡、拿掉页头的按钮，
// 在页头签到时卡也跟着变（只在首页和版块页）。别的风格没有这两张卡。
func TestTideSidebar(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	c := e.client(true)
	e.wear(c, "muse") // 注册完会回首页：潮汐的首页这时就把空的本周热议存一分钟
	res, _ := e.do(c, "POST", "/register", url.Values{
		"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"correct horse"},
	}, nil)
	expect(t, res, 200)
	boards, err := e.svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, _ = e.do(c, "POST", "/new", url.Values{
		"board": {strconv.Itoa(boards[0].ID)}, "title": {"这周最热闹的帖子"}, "body": {"一楼"},
	}, nil)
	expect(t, res, 200)
	threadPath := res.Request.URL.Path
	res, _ = e.do(c, "POST", threadPath+"/reply", url.Values{"body": {"二楼"}, "page": {"1"}}, nil)
	expect(t, res, 200)

	// 缪斯风格没有签到卡和本周热议。
	_, html := e.do(c, "GET", "/", nil, nil)
	if strings.Contains(html, `id="tide-checkin"`) || strings.Contains(html, `class="tide-hot"`) {
		t.Fatal("缪斯风格不应有签到卡和本周热议")
	}

	_, html = e.do(c, "GET", "/skin/tide?next=/", nil, nil)
	for _, want := range []string{
		`id="tide-checkin"`, "<b>签到</b> <span>经验 +5</span>", `hx-target="#tide-checkin"`, "距 Lv2 浮光 还差 13 经验",
		`class="tide-hot"`, `<a class="th-title" href="` + threadPath + `">这周最热闹的帖子</a>`, "1 条回复",
		`class="b-ico"`, `id="checkin-slot"`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("潮汐首页侧栏应有 %s", want)
		}
	}

	// 签到卡在 HTML 里排在列表前面（窄屏放在列表上面，键盘和读屏的顺序跟看到的一样），
	// 版块按钮那一排在列表的那一栏里；侧栏各张卡有自己的 class，窄屏按它决定显示哪几张。
	card, main, side := strings.Index(html, `id="tide-checkin"`), strings.Index(html, `class="tide-main"`), strings.Index(html, `class="tide-side"`)
	if !strings.Contains(html, `class="tide-grid tri with-checkin"`) || card < 0 || card > main || main > side {
		t.Fatal("登录后签到卡应排在列表前面，网格带 with-checkin")
	}
	if strip := strings.Index(html, `class="board-strip"`); strip < main || strip > side {
		t.Fatal("版块按钮那一排应在列表那一栏里")
	}
	for _, want := range []string{`class="tide-panel tide-side-sec tide-side-boards"`, `class="tide-panel tide-side-sec tide-side-hot"`, `class="tide-panel tide-side-sec tide-side-stats"`} {
		if !strings.Contains(html, want) {
			t.Fatalf("侧栏应有 %s", want)
		}
	}

	// 游客：没有签到卡，有本周热议。
	guest := e.client(true)
	_, html = e.do(guest, "GET", "/skin/tide?next=/b/"+boards[0].Slug, nil, nil)
	if strings.Contains(html, `id="tide-checkin"`) || !strings.Contains(html, `class="tide-hot"`) || !strings.Contains(html, `<div class="tide-grid tri">`) {
		t.Fatal("游客没有签到卡，但能看到本周热议")
	}
	if !strings.Contains(html, `<a class="btn btn-primary btn-block tide-post" href="/new?board=`+boards[0].Slug+`">`) {
		t.Fatal("游客的右栏最上面应该有发新帖，去登录以后接着写")
	}
	if _, html = e.do(c, "GET", "/", nil, nil); strings.Contains(html, "tide-post") {
		t.Fatal("登录以后发新帖在页头，右栏不再放")
	}

	// 在卡上签到：回一张新卡（已签到、刚签到的提示），顺便拿掉页头的按钮。
	res, body := e.do(c, "POST", "/checkin", url.Values{}, map[string]string{"HX-Request": "true", "HX-Target": "tide-checkin", "HX-Current-URL": e.srv.URL + "/"})
	expect(t, res, 200)
	for _, want := range []string{`id="tide-checkin"`, "签到成功，经验 +5", "<b>今天已签到</b> <span>连续 1 天</span>", `<span id="checkin-slot" hx-swap-oob="true"></span>`} {
		if !strings.Contains(body, want) {
			t.Fatalf("卡上签到的结果应有 %s：%s", want, body)
		}
	}
	if strings.Contains(body, "<html") || strings.Contains(body, `class="checkin-toast`) {
		t.Fatalf("卡上签到只回卡片：%s", body)
	}
	_, html = e.do(c, "GET", "/", nil, nil)
	if strings.Contains(html, `id="checkin-slot"`) || !strings.Contains(html, "<b>今天已签到</b> <span>连续 1 天</span>") || strings.Contains(html, "<span>经验 +") {
		t.Fatal("签到以后页头没有按钮，卡上显示已签到")
	}

	// 在页头签到：回提示，在首页、版块页上还带着侧栏的卡（OOB），在帖子页上不带。
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-3"}}, nil)
	e.do(bob, "GET", "/skin/tide?next=/", nil, nil)
	hx := map[string]string{"HX-Request": "true", "HX-Target": "checkin-slot", "HX-Current-URL": e.srv.URL + "/b/" + boards[0].Slug + "?sort=new"}
	_, body = e.do(bob, "POST", "/checkin", url.Values{}, hx)
	if !strings.Contains(body, `class="checkin-toast"`) || !strings.Contains(body, `id="tide-checkin" hx-swap-oob="true"`) || !strings.Contains(body, "<b>今天已签到</b> <span>连续 1 天</span>") {
		t.Fatalf("在版块页的页头签到应带上侧栏的卡：%s", body)
	}
	if strings.Contains(body, "签到成功，经验 +5</p>") {
		t.Fatal("侧栏的卡不再重复刚签到的提示")
	}
	hx["HX-Current-URL"] = e.srv.URL + threadPath
	_, body = e.do(bob, "POST", "/checkin", url.Values{}, hx)
	if !strings.Contains(body, "今天已经签到过了") || strings.Contains(body, "tide-checkin") {
		t.Fatalf("帖子页没有侧栏的签到卡：%s", body)
	}
}
