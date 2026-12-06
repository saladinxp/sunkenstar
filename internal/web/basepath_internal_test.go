package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestBasePathHelpers 测子路径中间件的几个小函数：去前缀、加前缀、Cookie 的 Path、HTML 改写。
func TestBasePathHelpers(t *testing.T) {
	b := &basePath{prefix: "/forum"}
	for in, want := range map[string]string{
		"/forum": "/", "/forum/": "/", "/forum/t/1": "/t/1", "/forumx": "/forumx", "/t/1": "/t/1", "/": "/",
	} {
		if got, _ := b.strip(in); got != want {
			t.Errorf("strip(%q) = %q，应为 %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"/": "/forum/", "/t/1?page=2#f3": "/forum/t/1?page=2#f3", "/forum": "/forum", "/forum/t/1": "/forum/t/1",
		"/forumx": "/forum/forumx", "//evil.example": "//evil.example", `/\evil`: `/\evil`,
		"https://example.com/t/1": "https://example.com/t/1", "t/1": "t/1", "?page=2": "?page=2", "#f1": "#f1", "": "",
	} {
		if got := b.url(in); got != want {
			t.Errorf("url(%q) = %q，应为 %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"sunkenstar_session=abc; Path=/; HttpOnly; SameSite=Lax": "sunkenstar_session=abc; Path=/forum; HttpOnly; SameSite=Lax",
		"oauth=x; Path=/oauth; Max-Age=600":                      "oauth=x; Path=/forum/oauth; Max-Age=600",
		"lang=en; path=/; Max-Age=31536000":                      "lang=en; Path=/forum; Max-Age=31536000",
		"draft_done=a=b; Path=/forum; Max-Age=60":                "draft_done=a=b; Path=/forum; Max-Age=60",
		"x=1; HttpOnly":  "x=1; HttpOnly; Path=/forum",
		"path=1; Path=/": "path=1; Path=/forum",
		"sunkenstar_session=; Path=/; Max-Age=0; Expires=Thu, 01 Jan 1970": "sunkenstar_session=; Path=/forum; Max-Age=0; Expires=Thu, 01 Jan 1970",
	} {
		if got := b.setCookie(in); got != want {
			t.Errorf("setCookie(%q)\n = %q\n应为 %q", in, got, want)
		}
	}

	in := `<a href="/">首页</a><a class="x" href="/t/1?page=2">帖</a><img src="/uploads/a.jpg" alt="">` +
		`<form action="/logout" method="post"><button formaction="/login">x</button><input type="hidden" name="next" value="/settings"></form>` +
		`<div hx-get="/notifications/bell" hx-post="/t/1/react" data-next="/settings" data-live="/live"></div>` +
		`<a href="//cdn.example.com/x">外</a><a href="https://example.com/">外</a><a href="#f1">锚</a><a href="?page=2">页</a>` +
		`<a href="/forum/t/2">已经带了</a><video poster="/uploads/p.jpg"></video><p>文字里的 href="/x" 不动</p>` +
		`<script type="application/ld+json">{"url":"https://example.com/forum/t/1","text":"href=\"/x\""}</script>`
	want := `<a href="/forum/">首页</a><a class="x" href="/forum/t/1?page=2">帖</a><img src="/forum/uploads/a.jpg" alt="">` +
		`<form action="/forum/logout" method="post"><button formaction="/forum/login">x</button><input type="hidden" name="next" value="/settings"></form>` +
		`<div hx-get="/forum/notifications/bell" hx-post="/forum/t/1/react" data-next="/settings" data-live="/forum/live"></div>` +
		`<a href="//cdn.example.com/x">外</a><a href="https://example.com/">外</a><a href="#f1">锚</a><a href="?page=2">页</a>` +
		`<a href="/forum/t/2">已经带了</a><video poster="/forum/uploads/p.jpg"></video><p>文字里的 href="/forum/x" 不动</p>` +
		`<script type="application/ld+json">{"url":"https://example.com/forum/t/1","text":"href=\"/x\""}</script>`
	// 正文里的文字是转义过的（" 写成 &#34;），真到不了这一步；这里只是说明匹配的是"空白 + 属性名 + ="/"。
	if got := string(b.html([]byte(in))); got != want {
		t.Errorf("html 改写\n得到 %s\n应为 %s", got, want)
	}
}

// TestBasePathWriter 测响应：跳转和 Cookie 加前缀，HTML 改写后长度对得上，别的类型原样写出。
func TestBasePathWriter(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /go", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "a", Value: "1", Path: "/"})
		http.Redirect(w, r, "/login?next="+r.URL.Path, http.StatusSeeOther)
	})
	mux.HandleFunc("GET /hx", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("HX-Redirect", "/t/1")
	})
	mux.HandleFunc("GET /page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", "999")
		_, _ = io.WriteString(w, `<a href="/t/1">`+r.URL.Path+`</a>`)
	})
	mux.HandleFunc("GET /sniff", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `<!DOCTYPE html><a href="/x">`)
	})
	mux.HandleFunc("GET /text", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `href="/x"`)
	})
	mux.HandleFunc("GET /json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"redirect":"/settings","html":" href=\"/x\""}`)
	})
	mux.HandleFunc("GET /gz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = io.WriteString(w, ` href="/x"`) // 假装是压缩过的字节
	})
	mux.HandleFunc("GET /raw/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.URL.Path+"|"+r.URL.RawPath)
	})
	mux.HandleFunc("GET /nosniff", func(w http.ResponseWriter, r *http.Request) {
		w.Header()["Content-Type"] = nil // 不要猜类型
		_, _ = io.WriteString(w, `<html><a href="/x">`)
	})
	srv := httptest.NewServer(withBasePath("/forum", mux))
	defer srv.Close()
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	get := func(path string) (*http.Response, string) {
		t.Helper()
		res, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, string(b)
	}

	res, _ := get("/forum/go")
	if loc := res.Header.Get("Location"); loc != "/forum/login?next=/go" {
		t.Errorf("跳转 %q", loc)
	}
	if ck := res.Header.Get("Set-Cookie"); ck != "a=1; Path=/forum" {
		t.Errorf("Cookie %q", ck)
	}
	res, _ = get("/go") // 反向代理已经去掉了前缀
	if loc := res.Header.Get("Location"); loc != "/forum/login?next=/go" {
		t.Errorf("没带前缀的请求跳转 %q", loc)
	}
	if res, _ = get("/forum/hx"); res.Header.Get("HX-Redirect") != "/forum/t/1" {
		t.Errorf("HX-Redirect %q", res.Header.Get("HX-Redirect"))
	}
	res, body := get("/forum/page")
	if body != `<a href="/forum/t/1">/page</a>` || res.ContentLength != int64(len(body)) {
		t.Errorf("HTML %q 长度 %d", body, res.ContentLength)
	}
	if _, body = get("/forum"); !strings.Contains(body, "404") {
		t.Errorf("/forum 应该交给 / 处理（这里没有首页，是 404）：%q", body)
	}
	if _, body = get("/forum/sniff"); body != `<!DOCTYPE html><a href="/forum/x">` {
		t.Errorf("没写类型的 HTML %q", body)
	}
	if _, body = get("/forum/text"); body != `href="/x"` {
		t.Errorf("纯文本不该改 %q", body)
	}
	if _, body = get("/forum/json"); body != `{"redirect":"/settings","html":" href=\"/x\""}` {
		t.Errorf("JSON 不该改 %q", body)
	}
	if _, body = get("/forum/raw/a%2Fb"); body != "/raw/a/b|/raw/a%2Fb" {
		t.Errorf("编码过的路径 %q", body)
	}
	if _, body = get("/fo%72um/raw/a%2Fb"); body != "/raw/a/b|" {
		t.Errorf("前缀被编码过时 RawPath 要清空：%q", body)
	}
	if res, body = get("/forum/nosniff"); body != `<html><a href="/x">` || res.Header.Get("Content-Type") != "" {
		t.Errorf("不要猜类型的响应 %q %q", body, res.Header.Get("Content-Type"))
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/forum/gz", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	if res, err := c.Do(req); err != nil {
		t.Error(err)
	} else if b, _ := io.ReadAll(res.Body); string(b) != ` href="/x"` {
		t.Errorf("压缩过的正文不该改 %q", b)
	}
	req, _ = http.NewRequest(http.MethodHead, srv.URL+"/forum/page", nil)
	if res, err := c.Do(req); err != nil || res.StatusCode != http.StatusOK {
		t.Errorf("HEAD %v %v", res, err)
	}
}

// TestCheckBasePath 测前缀和论坛自己的地址撞上时报错。
func TestCheckBasePath(t *testing.T) {
	a, err := loadAssets()
	if err != nil {
		t.Fatal(err)
	}
	mux := (&Server{assets: a}).routes()
	for _, p := range []string{"/forum", "/bbs", "/community/forum", "/sunkenstar"} {
		if err := checkBasePath(mux, p); err != nil {
			t.Errorf("%s 应该能用：%v", p, err)
		}
	}
	for _, p := range []string{"/t", "/u", "/b", "/admin", "/static", "/uploads", "/login", "/t/1", "/b/x", "/healthz", "/sitemap.xml", "/live"} {
		if err := checkBasePath(mux, p); err == nil || !strings.Contains(err.Error(), "SUNKENSTAR_BASE_URL") {
			t.Errorf("%s 应该报重了：%v", p, err)
		}
	}
}
