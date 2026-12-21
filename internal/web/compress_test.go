package web_test

import (
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/klauspost/compress/gzip"
)

// rawGet 自己说要什么压缩、自己解开：Go 的客户端默认会悄悄解压，看不出发过来的是什么样。
func rawGet(t *testing.T, addr string, kv ...string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", addr, nil)
	for i := 0; i < len(kv); i += 2 {
		req.Header.Set(kv[i], kv[i+1])
	}
	res, err := (&http.Transport{DisableCompression: true, DisableKeepAlives: true}).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var body io.Reader = res.Body
	if res.Header.Get("Content-Encoding") == "gzip" {
		if body, err = gzip.NewReader(res.Body); err != nil {
			t.Fatal(err)
		}
	}
	b, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(b)
}

func TestCompressedPages(t *testing.T) {
	e := newEnv(t)
	const enc = "Accept-Encoding"
	gz := func(res *http.Response) bool { return res.Header.Get("Content-Encoding") == "gzip" }

	res, html := rawGet(t, e.srv.URL+"/", enc, "gzip, deflate, br, zstd")
	if !gz(res) || !strings.Contains(html, "</html>") || !strings.Contains(strings.Join(res.Header.Values("Vary"), ","), enc) {
		t.Fatalf("首页应该压缩：%v", res.Header)
	}
	if res, plain := rawGet(t, e.srv.URL+"/"); gz(res) || plain != html || !strings.Contains(strings.Join(res.Header.Values("Vary"), ","), enc) {
		t.Fatalf("收不了的给原样的：%v", res.Header)
	}

	// 自带的样式：压好的那份，长度写着，照样长期存着
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // 第二次是存着的那份
		res, got := rawGet(t, e.srv.URL+"/static/app.css?v=1", enc, "gzip")
		n, _ := strconv.Atoi(res.Header.Get("Content-Length"))
		if !gz(res) || got != string(css) || n == 0 || n > len(css)/3 || res.Header.Get("Content-Type") != "text/css; charset=utf-8" ||
			!strings.Contains(res.Header.Get("Cache-Control"), "immutable") || len(res.Header.Values("Vary")) != 1 {
			t.Fatalf("app.css：%d 字节 %v", len(got), res.Header)
		}
	}
	if res, got := rawGet(t, e.srv.URL+"/static/app.css"); gz(res) || got != string(css) {
		t.Fatalf("收不了的给原样的：%v", res.Header)
	}
	if res, got := rawGet(t, e.srv.URL+"/static/app.css", enc, "gzip", "Range", "bytes=0-9"); res.StatusCode != http.StatusPartialContent || gz(res) || got != string(css[:10]) {
		t.Fatalf("只要一段：%d %v", res.StatusCode, res.Header)
	}
	if res, _ := rawGet(t, e.srv.URL+"/static/tide-whale.webp", enc, "gzip"); gz(res) {
		t.Error("图片不压")
	}
	if res, _ := rawGet(t, e.srv.URL+"/static/nope.css", enc, "gzip"); res.StatusCode != http.StatusNotFound {
		t.Errorf("没有的文件：%d", res.StatusCode)
	}
	if res, _ := e.do(e.client(false), "HEAD", "/static/app.css", nil, map[string]string{enc: "gzip"}); res.StatusCode != 200 || !gz(res) {
		t.Errorf("HEAD：%d %v", res.StatusCode, res.Header)
	}

	// 订阅带着压过以后的 ETag 再来问，没变的还是 304
	c := regUser(t, e, "站长")
	bs, _ := e.svc.Boards(t.Context())
	e.do(c, "POST", "/new", vals("board", strconv.Itoa(bs[0].ID), "title", "订阅里的帖子", "body", strings.Repeat("一楼的正文。", 200)), nil)
	res, xml := rawGet(t, e.srv.URL+"/feed.xml", enc, "gzip")
	tag := res.Header.Get("ETag")
	if !gz(res) || !strings.HasPrefix(tag, `W/"`) || !strings.Contains(xml, "订阅里的帖子") {
		t.Fatalf("订阅：%v", res.Header)
	}
	if res, _ := rawGet(t, e.srv.URL+"/feed.xml", enc, "gzip", "If-None-Match", tag); res.StatusCode != http.StatusNotModified {
		t.Errorf("没变的订阅应该 304，得到 %d", res.StatusCode)
	}
}
