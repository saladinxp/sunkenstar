package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"image/color"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/mail/mailtest"
	"sunkenstar/internal/web"
)

const subBase = "https://forum.example.com/forum"

// 页面里的地址属性；value 和 data-next 是交回服务器的站内路径，单独检查。
var (
	subAttrRe = regexp.MustCompile(`\s(href|src|action|formaction|poster|data-live|hx-get|hx-post|hx-put|hx-patch|hx-delete)="([^"]*)"`)
	subNextRe = regexp.MustCompile(`(?:name="next" value|data-next)="([^"]*)"`)
)

// subCrawl 从 start 开始顺着页面上的链接走（最多 limit 页），检查每一页：
// 站内的地址都带着 /forum，绝对地址也是，交回服务器的 next 不带；顺着走到的地址不是 404、不出错，跳转也带着前缀。
func subCrawl(t *testing.T, e *env, c *http.Client, start string, limit int) int {
	t.Helper()
	seen := map[string]bool{start: true}
	queue := []string{start}
	n := 0
	for len(queue) > 0 && n < limit {
		p := queue[0]
		queue = queue[1:]
		n++
		res, body := e.do(c, "GET", p, nil, nil)
		switch {
		case res.StatusCode >= 300 && res.StatusCode < 400:
			loc := res.Header.Get("Location")
			if !strings.HasPrefix(loc, "/forum/") && loc != "/forum" && !strings.HasPrefix(loc, subBase) {
				t.Errorf("%s 跳到 %q，没带前缀", p, loc)
			}
			continue
		case res.StatusCode != http.StatusOK:
			t.Errorf("%s：状态码 %d", p, res.StatusCode)
			continue
		}
		if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
			continue
		}
		if !strings.Contains(body, `data-base="/forum"`) && strings.Contains(body, "<html") {
			t.Errorf("%s 的 <html> 没有 data-base", p)
		}
		for _, m := range subNextRe.FindAllStringSubmatch(body, -1) {
			if v := html.UnescapeString(m[1]); strings.HasPrefix(v, "/forum") {
				t.Errorf("%s：交回服务器的 next 不该带前缀：%s", p, m[0])
			}
		}
		for _, m := range subAttrRe.FindAllStringSubmatch(body, -1) {
			attr, v := m[1], html.UnescapeString(m[2])
			switch {
			case strings.HasPrefix(v, "//"):
				continue
			case strings.HasPrefix(v, "/"):
				if !strings.HasPrefix(v, "/forum/") && v != "/forum" {
					t.Errorf("%s：%s=%q 没加前缀", p, attr, v)
					continue
				}
			case strings.HasPrefix(v, "https://forum.example.com"):
				if !strings.HasPrefix(v, subBase+"/") && v != subBase {
					t.Errorf("%s：%s=%q 绝对地址少了子路径", p, attr, v)
				}
				continue
			default:
				continue // 外站、锚点、?page= 这种相对地址
			}
			if attr != "href" && attr != "src" && attr != "hx-get" {
				continue
			}
			next, _, _ := strings.Cut(v, "#")
			skip := next == "/forum/logout" || next == "/forum/live" || strings.HasPrefix(next, "/forum/live?")
			for _, pre := range []string{"/forum/lang/", "/forum/skin/", "/forum/theme/", "/forum/mode/", "/forum/density/"} {
				skip = skip || strings.HasPrefix(next, pre) // 只是切换外观和语言，走了会换掉后面页面的样子
			}
			key := next
			if q, _, ok := strings.Cut(next, "?"); ok && (q == "/forum/login" || q == "/forum/register" || q == "/forum/login/email") {
				key = q // 每页都有一个带 next 的登录链接，算一个
			}
			if !skip && !seen[key] {
				seen[key] = true
				queue = append(queue, next)
			}
		}
	}
	return n
}

// 潮汐风格在页头签到时侧栏的卡跟着变：浏览器报的当前地址带着子路径，也要认得出是首页和版块页。
func TestSubPathCheckin(t *testing.T) {
	e := newEnvArgs(t, "--base-url", subBase)
	for i, tc := range []struct {
		page string
		card bool
	}{{"/", true}, {"/b/chat?sort=new", true}, {"/t/1", false}, {"", true}} {
		c := e.client(true)
		name := "user" + strconv.Itoa(i)
		e.do(c, "POST", "/forum/register", url.Values{"username": {name}, "email": {name + "@example.com"}, "password": {"password-1"}}, nil)
		e.do(c, "GET", "/forum/skin/tide?next=/", nil, nil)
		res, body := e.do(c, "POST", "/forum/checkin", url.Values{}, map[string]string{
			"HX-Request": "true", "HX-Target": "checkin-slot", "HX-Current-URL": subBase + tc.page,
		})
		expect(t, res, http.StatusOK)
		contains(t, tc.page, body, `class="checkin-toast"`)
		if got := strings.Contains(body, `id="tide-checkin" hx-swap-oob="true"`); got != tc.card {
			t.Errorf("在 %q 签到，侧栏的卡 %v，应为 %v", tc.page, got, tc.card)
		}
	}
}

// subUpload 往 /forum/upload 传一张图（测试里的 e.upload 不带前缀，Cookie 带不上）。
func subUpload(t *testing.T, e *env, c *http.Client) (string, string) {
	t.Helper()
	var body bytes.Buffer
	fmt.Fprintf(&body, "--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\nContent-Type: image/png\r\n\r\n")
	body.Write(testPNG(t, 40, 30, color.RGBA{200, 80, 60, 255}))
	fmt.Fprintf(&body, "\r\n--b--\r\n")
	req, _ := http.NewRequest("POST", e.srv.URL+"/forum/upload", &body)
	req.Header.Set("Content-Type", "multipart/form-data; boundary=b")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out uploadJSON
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("上传：%d %v %+v", res.StatusCode, err, out)
	}
	return out.URL, out.Markdown
}

// TestBasePathSite 把论坛装在 https://forum.example.com/forum 下面走一遍：登录、发帖、传图、回帖、跳转、
// Cookie、反向代理去掉前缀的请求、邮件、订阅、站点地图、robots.txt，最后顺着链接把整站爬一遍。
func TestBasePathSite(t *testing.T) {
	e, fs := mailEnv(t, mailtest.Options{}, "--base-url", subBase+"/", "--verify-email=false")
	ctx := context.Background()

	// 注册：跳转和 Cookie 都带着前缀。
	admin := e.client(false)
	res, _ := e.do(admin, "POST", "/forum/register", url.Values{"username": {"站长"}, "email": {"admin@example.com"}, "password": {"password-admin"}}, from("203.0.113.70"))
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); !strings.HasPrefix(loc, "/forum/") {
		t.Errorf("注册以后跳到 %q", loc)
	}
	if ck := res.Header.Get("Set-Cookie"); !strings.Contains(ck, "sunkenstar_session=") || !strings.Contains(ck, "; Path=/forum;") {
		t.Errorf("登录的 Cookie：%q", ck)
	}
	alice := e.client(false)
	res, _ = e.do(alice, "POST", "/forum/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-alice"}}, from("203.0.113.71"))
	expect(t, res, http.StatusSeeOther)

	// 传图：返回的地址和 Markdown 是根路径的写法（存进数据库的不带前缀），图从带前缀的地址取得到。
	imgURL, md := subUpload(t, e, admin)
	if !strings.HasPrefix(imgURL, "/uploads/") || !strings.Contains(md, "](/uploads/") {
		t.Fatalf("上传返回 %q %q", imgURL, md)
	}
	res, _ = e.do(admin, "GET", "/forum"+imgURL, nil, nil)
	expect(t, res, http.StatusOK)

	// 发帖：正文里的站内链接、@ 和图片都换成带前缀的。
	boards, _ := e.svc.Boards(ctx)
	res, _ = e.do(admin, "POST", "/forum/new", url.Values{
		"board": {fmt.Sprint(boards[0].ID)}, "title": {"装在子路径下"},
		"body": {"看看 [1 号主题](/t/1)，@alice 你好。\n\n" + md + "\n\n外站 https://example.org/x"},
	}, from("203.0.113.72"))
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); !strings.HasPrefix(loc, "/forum/t/1") {
		t.Fatalf("发帖以后跳到 %q", loc)
	}
	res, page := e.do(alice, "GET", "/forum/t/1", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "帖子页", page, `data-base="/forum"`, `href="/forum/t/1"`, `href="/forum/u/alice"`, `src="/forum`+imgURL+`"`,
		`href="https://example.org/x"`, `<link rel="canonical" href="https://forum.example.com/forum/t/1">`, `action="/forum/t/1/reply"`)
	res, _ = e.do(alice, "POST", "/forum/t/1/reply", url.Values{"body": {"回复一下"}}, from("203.0.113.73"))
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); !strings.HasPrefix(loc, "/forum/t/1") {
		t.Errorf("回帖以后跳到 %q", loc)
	}

	// 没登录：GET 跳到带前缀的登录页，next 是根路径的写法；POST 按 Referer 回来源页（去掉前缀）。
	guest := e.client(false)
	res, _ = e.do(guest, "GET", "/forum/settings", nil, nil)
	if loc := res.Header.Get("Location"); loc != "/forum/login?next=%2Fsettings" {
		t.Errorf("没登录打开设置页跳到 %q", loc)
	}
	res, _ = e.do(guest, "POST", "/forum/t/1/reply", url.Values{"body": {"x"}}, map[string]string{"Referer": subBase + "/t/1?page=1"})
	if loc := res.Header.Get("Location"); loc != "/forum/login?next=%2Ft%2F1%3Fpage%3D1" {
		t.Errorf("没登录回帖跳到 %q", loc)
	}
	res, _ = e.do(guest, "POST", "/forum/login", url.Values{"login": {"alice"}, "password": {"password-alice"}, "next": {"/settings"}}, from("203.0.113.74"))
	if loc := res.Header.Get("Location"); loc != "/forum/settings" {
		t.Errorf("登录以后跳到 %q", loc)
	}
	res, _ = e.do(guest, "POST", "/forum/logout", nil, nil)
	if loc := res.Header.Get("Location"); loc != "/forum/" {
		t.Errorf("退出登录跳到 %q", loc)
	}
	if ck := res.Header.Get("Set-Cookie"); !strings.Contains(ck, "sunkenstar_session=;") || !strings.Contains(ck, "; Path=/forum;") {
		t.Errorf("退出登录清 Cookie：%q", ck)
	}
	res, _ = e.do(e.client(false), "POST", "/forum/t/1/reply", url.Values{"body": {"x"}}, map[string]string{"HX-Request": "true", "Referer": subBase + "/t/1"})
	if hx := res.Header.Get("HX-Redirect"); hx != "/forum/login?next=%2Ft%2F1" {
		t.Errorf("HTMX 请求没登录跳到 %q", hx)
	}

	// 反向代理去掉了前缀的请求照样能用，出来的地址还是带前缀的；健康检查直接请求根路径。
	res, page = e.do(e.client(false), "GET", "/t/1", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "去掉前缀的请求", page, `href="/forum/t/1"`, `data-base="/forum"`)
	res, _ = e.do(e.client(false), "GET", "/healthz", nil, nil)
	expect(t, res, http.StatusOK)
	res, _ = e.do(e.client(false), "GET", "/forum", nil, nil)
	expect(t, res, http.StatusOK)

	// 给搜索引擎和订阅阅读器的：都是带子路径的绝对地址，robots.txt 按完整路径写。
	_, robots := e.do(e.client(false), "GET", "/forum/robots.txt", nil, nil)
	contains(t, "robots.txt", robots, "Disallow: /forum/admin\n", "Disallow: /forum/t/*/new\n", "Sitemap: https://forum.example.com/forum/sitemap.xml", "域名根上")
	_, sm := e.do(e.client(false), "GET", "/forum/sitemap.xml?part=threads-1", nil, nil)
	contains(t, "站点地图", sm, "<loc>https://forum.example.com/forum/t/1</loc>")
	_, feed := e.do(e.client(false), "GET", "/forum/feed.xml", nil, nil)
	contains(t, "订阅", feed, "https://forum.example.com/forum/t/1", html.EscapeString(`src="https://forum.example.com/forum`+imgURL+`"`))

	// 邮件里的链接带着子路径，打开得了。
	res, _ = e.do(e.client(false), "POST", "/forum/forgot", url.Values{"login": {"alice"}}, from("203.0.113.75"))
	expect(t, res, http.StatusOK)
	m, err := fs.Wait(t, 5*time.Second).Parse()
	if err != nil {
		t.Fatal(err)
	}
	link := regexp.MustCompile(`https://forum\.example\.com/forum/reset/[A-Za-z0-9_-]{43}`).FindString(m.Text)
	if link == "" {
		t.Fatalf("重置邮件里的链接：%s", m.Text)
	}
	res, _ = e.do(e.client(false), "GET", strings.TrimPrefix(link, "https://forum.example.com"), nil, nil)
	expect(t, res, http.StatusOK)

	// 顺着链接爬：站长看到的（后台、版务）和游客看到的（登录、注册、找回密码）。
	if n := subCrawl(t, e, admin, "/forum/", 500); n < 60 {
		t.Errorf("站长只爬到 %d 页", n)
	}
	if n := subCrawl(t, e, e.client(false), "/forum/", 150); n < 20 {
		t.Errorf("游客只爬到 %d 页", n)
	}
}

// TestBasePathRoot 测装在根上时什么都不加：没有 data-base，Cookie 的 Path 是 /，robots.txt 没有提示。
func TestBasePathRoot(t *testing.T) {
	e := newEnv(t)
	c := e.client(false)
	res, _ := e.do(c, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-admin"}}, nil)
	if ck := res.Header.Get("Set-Cookie"); !strings.Contains(ck, "; Path=/;") {
		t.Errorf("Cookie %q", ck)
	}
	_, page := e.do(c, "GET", "/", nil, nil)
	if strings.Contains(page, "data-base") || !strings.Contains(page, `href="/new"`) {
		t.Error("装在根上时页面不该有 data-base，地址照旧")
	}
	_, robots := e.do(c, "GET", "/robots.txt", nil, nil)
	if strings.Contains(robots, "#") || !strings.Contains(robots, "Disallow: /admin\n") {
		t.Errorf("robots.txt：%s", robots)
	}
}

// TestBasePathConflict 测前缀和论坛自己的地址撞上时起不来。
func TestBasePathConflict(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Load([]string{"--data-dir", dir, "--db-dsn", filepath.Join(dir, "test.db"), "--base-url", "https://example.com/admin", "--video-covers=false"})
	if err != nil {
		t.Fatal(err)
	}
	client, err := db.Open(cfg.DBDriver, cfg.DBDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := db.Migrate(context.Background(), client); err != nil {
		t.Fatal(err)
	}
	_, err = web.New(cfg, forum.New(client, cfg.DBDriver), slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "/admin") || !strings.Contains(err.Error(), "重了") {
		t.Errorf("前缀 /admin 应该起不来：%v", err)
	}
}

// TestSetupBasePath 测安装向导和子路径：事先设好子路径时向导就在子路径下；没设好、直接访问向导时填了带子路径的地址，
// 装好以后跳转和 Cookie 按新的子路径来，论坛接手以后就装在那里。
func TestSetupBasePath(t *testing.T) {
	t.Run("事先设好", func(t *testing.T) {
		e := newSetupEnv(t, false, "--base-url", subBase)
		c := e.client(false)
		res, _ := e.do(c, "GET", "/forum/", nil, nil)
		if loc := res.Header.Get("Location"); loc != "/forum/setup" {
			t.Fatalf("跳到 %q", loc)
		}
		res, body := e.do(c, "GET", "/forum/setup?code="+e.setup.Code(), nil, map[string]string{"Accept-Language": "zh-CN"})
		expect(t, res, http.StatusOK)
		contains(t, "安装页", body, `data-base="/forum"`, `action="/forum/setup"`, `href="/forum/static/app.css`, `value="`+subBase+`"`)
		res, _ = e.do(c, "POST", "/forum/setup", e.form("base_url", "https://other.example.com"), nil)
		expect(t, res, http.StatusSeeOther)
		if loc := res.Header.Get("Location"); loc != "/forum/admin?welcome=1" {
			t.Fatalf("装好以后跳到 %q", loc)
		}
		if ck := res.Header.Get("Set-Cookie"); !strings.Contains(ck, "; Path=/forum;") {
			t.Errorf("Cookie %q", ck)
		}
		cfg, _ := e.boot()
		if cfg.BaseURL != subBase {
			t.Errorf("命令行锁定的对外地址被改成了 %q", cfg.BaseURL)
		}
		res, body = e.do(c, "GET", "/forum/admin?welcome=1", nil, nil)
		expect(t, res, http.StatusOK)
		contains(t, "后台", body, "安装完成，欢迎使用", `data-base="/forum"`, `href="/forum/admin/boards`)
	})
	t.Run("写在配置文件里", func(t *testing.T) {
		// 配置文件里的不算锁定，向导里能改；但向导已经开在 /forum 下，换别的子路径或者根上要先改配置再重启。
		file := filepath.Join(t.TempDir(), "config.env")
		if err := os.WriteFile(file, []byte("SUNKENSTAR_BASE_URL="+subBase+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		e := newSetupEnv(t, false, "--config", file)
		c := e.client(false)
		for _, bad := range []string{"https://forum.example.com/bbs", "https://forum.example.com", "https://forum.example.com/forum/x"} {
			res, body := e.do(c, "POST", "/forum/setup", e.form("base_url", bad), nil)
			expect(t, res, http.StatusUnprocessableEntity)
			if !strings.Contains(body, "对外网址的子路径须与当前打开安装向导的地址一致") {
				t.Errorf("对外网址填 %s 没有提示", bad)
			}
		}
		res, _ := e.do(c, "POST", "/forum/setup", e.form("base_url", "https://other.example.com/forum/"), nil)
		expect(t, res, http.StatusSeeOther)
		if loc := res.Header.Get("Location"); loc != "/forum/admin?welcome=1" {
			t.Fatalf("装好以后跳到 %q", loc)
		}
		cfg, _ := e.boot()
		if cfg.BaseURL != "https://other.example.com/forum" {
			t.Errorf("换了域名、子路径不变应该能装：%q", cfg.BaseURL)
		}
	})
	t.Run("装的时候填", func(t *testing.T) {
		e := newSetupEnv(t, false)
		c := e.client(false)
		res, body := e.do(c, "GET", "/setup?code="+e.setup.Code(), nil, nil)
		if strings.Contains(body, "data-base") {
			t.Error("还没设子路径，安装页不该有 data-base")
		}
		res, _ = e.do(c, "POST", "/setup", e.form("base_url", subBase+"/"), nil)
		expect(t, res, http.StatusSeeOther)
		if loc := res.Header.Get("Location"); loc != "/forum/admin?welcome=1" {
			t.Fatalf("装好以后跳到 %q", loc)
		}
		if ck := res.Header.Get("Set-Cookie"); !strings.Contains(ck, "; Path=/forum;") {
			t.Errorf("Cookie %q", ck)
		}
		cfg, _ := e.boot()
		if cfg.BaseURL != subBase || cfg.BasePath() != "/forum" {
			t.Fatalf("新配置的对外地址 %q", cfg.BaseURL)
		}
		res, body = e.do(c, "GET", "/forum/admin?welcome=1", nil, nil)
		expect(t, res, http.StatusOK)
		contains(t, "后台", body, "安装完成，欢迎使用", `data-base="/forum"`)
	})
}
