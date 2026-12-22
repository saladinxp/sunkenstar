package web

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/gzip"
)

// gunzip 解开一段 gzip。
func gunzip(t *testing.T, b []byte) string {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("不是 gzip：%v", err)
	}
	out, err := io.ReadAll(z)
	if err != nil {
		t.Fatalf("没压完整：%v", err)
	}
	return string(out)
}

func TestAcceptsGzip(t *testing.T) {
	for v, want := range map[string]bool{
		"": false, "gzip": true, "br, gzip": true, "GZIP;q=0.5": true, "gzip; q=1.0, br": true,
		"gzip;q=0": false, "gzip; q=0.000": false, "br": false, "identity": false, "xgzip": false,
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Accept-Encoding", v)
		if acceptsGzip(r) != want {
			t.Errorf("%q 应为 %v", v, want)
		}
	}
}

func TestCompressWriter(t *testing.T) {
	long := strings.Repeat("沉在海底的星星，", 400)
	run := func(method, accept string, f http.HandlerFunc) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/", nil)
		r.Header.Set("Accept-Encoding", accept)
		w := httptest.NewRecorder()
		withCompress(f).ServeHTTP(w, r)
		return w
	}
	send := func(status int, body string, kv ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			for i := 0; i < len(kv); i += 2 {
				w.Header().Set(kv[i], kv[i+1])
			}
			w.WriteHeader(status)
			for len(body) > 0 { // 一小段一小段写
				n := min(len(body), 300)
				_, _ = io.WriteString(w, body[:n])
				body = body[n:]
			}
		}
	}
	const html = "text/html; charset=utf-8"

	w := run("GET", "gzip, br", send(404, long, "Content-Type", html, "Content-Length", fmt.Sprint(len(long)), "ETag", `"abc"`, "Vary", "HX-Request"))
	if h := w.Header(); w.Code != 404 || h.Get("Content-Encoding") != "gzip" || h.Get("Content-Length") != strconv.Itoa(w.Body.Len()) || h.Get("ETag") != `W/"abc"` || strings.Join(h.Values("Vary"), ",") != "HX-Request,Accept-Encoding" {
		t.Fatalf("该压的响应头：%d %v", w.Code, h)
	}
	if got := gunzip(t, w.Body.Bytes()); got != long {
		t.Fatal("解开以后和原来的不一样")
	}

	// 没写类型的自己猜
	if w := run("GET", "gzip", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<!doctype html>"+long) }); w.Header().Get("Content-Type") != html || w.Header().Get("Content-Encoding") != "gzip" {
		t.Errorf("没写类型的：%v", w.Header())
	}

	// 不压的：原样发，一个字节不差
	for name, c := range map[string]struct {
		accept string
		f      http.HandlerFunc
	}{
		"浏览器收不了":       {"br", send(200, long, "Content-Type", html)},
		"太小":           {"gzip", send(200, long[:600], "Content-Type", html)},
		"图片":           {"gzip", send(200, long, "Content-Type", "image/webp")},
		"实时推送":         {"gzip", send(200, long, "Content-Type", "text/event-stream; charset=utf-8")},
		"附件":           {"gzip", send(200, long, "Content-Type", "text/css", "Content-Disposition", `attachment; filename="a.css"`)},
		"只要一段":         {"gzip", send(206, long, "Content-Type", html, "Content-Range", "bytes 0-1/9")},
		"已经压过":         {"gzip", send(200, long, "Content-Type", html, "Content-Encoding", "br")},
		"no-transform": {"gzip", send(200, long, "Content-Type", html, "Cache-Control", "no-cache, no-transform")},
	} {
		w := run("GET", c.accept, c.f)
		want := long
		if name == "太小" {
			want = long[:600]
		}
		if w.Header().Get("Content-Encoding") == "gzip" || w.Body.String() != want {
			t.Errorf("%s：不该压 %v", name, w.Header())
		}
	}
	if w := run("GET", "gzip", send(304, "", "ETag", `"abc"`)); w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("Content-Encoding") != "" {
		t.Errorf("304：%d %v", w.Code, w.Header())
	}

	// 大得离谱的不攒着，原样发
	huge := strings.Repeat("0123456789", compressMax/10+500)
	if w := run("GET", "gzip", send(200, huge, "Content-Type", html)); w.Header().Get("Content-Encoding") != "" || w.Body.String() != huge {
		t.Errorf("太大的：%v，%d 字节", w.Header(), w.Body.Len())
	}

	// 每次长短不一样，靠长度猜不出内容
	sizes := map[int]bool{}
	for range 40 {
		sizes[run("GET", "gzip", send(200, long, "Content-Type", html)).Body.Len()] = true
	}
	if len(sizes) < 10 {
		t.Errorf("同一页压出来只有 %d 种长短", len(sizes))
	}
}

// 写到一半 Flush 的马上发出去，不攒着；中途断开的，浏览器看得出没收全。
func TestCompressFlush(t *testing.T) {
	next := make(chan bool)
	srv := httptest.NewServer(withCompress(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if r.URL.Path == "/big" {
			_, _ = io.WriteString(w, strings.Repeat("星", 1000))
		}
		_, _ = io.WriteString(w, "第一段")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
		}
		<-next
		if r.URL.Path == "/big" {
			panic(http.ErrAbortHandler)
		}
		_, _ = io.WriteString(w, "第二段")
	})))
	defer srv.Close()
	for _, path := range []string{"/small", "/big"} {
		res, err := http.Get(srv.URL + path) // Go 的客户端自己会要 gzip、自己解开
		if err != nil {
			t.Fatal(err)
		}
		if res.Uncompressed {
			t.Errorf("%s 写到一半就要发的不压", path)
		}
		var got []byte
		for one := make([]byte, 4096); !bytes.HasSuffix(got, []byte("第一段")); {
			n, err := res.Body.Read(one)
			if got = append(got, one[:n]...); err != nil {
				t.Fatalf("%s 第一段没先到：%v", path, err)
			}
		}
		next <- true
		rest, err := io.ReadAll(res.Body)
		if path == "/small" && (err != nil || string(rest) != "第二段") {
			t.Errorf("后面的：%q %v", rest, err)
		}
		if path == "/big" && err == nil {
			t.Error("断开的应该读出错来")
		}
		res.Body.Close()
	}
}

// stuckWriter 是收得很慢的人：写进去就卡住，直到 free 关掉。
type stuckWriter struct {
	*httptest.ResponseRecorder
	at   chan<- bool
	free <-chan bool
}

func (w stuckWriter) Write(p []byte) (int, error) {
	w.at <- true
	<-w.free
	return w.ResponseRecorder.Write(p)
}

// 压完才往外发：再多收得慢的人，也不占着压缩器（一个一兆多内存），不挡着别人。
func TestCompressSlowReaders(t *testing.T) {
	page := strings.Repeat("沉在海底的星星，", 400)
	h := withCompress(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, page)
	}))
	n := 4*cap(gzipSlots) + 1
	at, free := make(chan bool, n), make(chan bool)
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			r := httptest.NewRequest("GET", "/", nil)
			r.Header.Set("Accept-Encoding", "gzip")
			w := stuckWriter{httptest.NewRecorder(), at, free}
			h.ServeHTTP(w, r)
			if got := gunzip(t, w.Body.Bytes()); got != page {
				t.Error("内容不对")
			}
		})
	}
	for i := range n {
		select {
		case <-at:
		case <-time.After(10 * time.Second):
			t.Fatalf("只有 %d 个压完了，别的在等压缩器", i)
		}
	}
	if len(gzipSlots) != 0 {
		t.Errorf("还占着 %d 个", len(gzipSlots))
	}
	close(free)
	wg.Wait()
}

func BenchmarkCompress(b *testing.B) {
	page := []byte(strings.Repeat(`<li class="tide-row st-active depth-0"><a href="/t/6">隔壁小区的猫又把快递站占领了</a><time>28 分钟前</time></li>`, 450))
	h := withCompress(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	}))
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	b.SetBytes(int64(len(page)))
	for b.Loop() {
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
}
