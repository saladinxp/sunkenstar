package web

import (
	"bytes"
	"io/fs"
	"math/rand/v2"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/klauspost/compress/gzip"
)

// 网页、样式、脚本压缩了再发：首页第一次打开原来要 600 多 KB，大半是样式和脚本，压缩后两百来 KB。
// 前面有 Nginx、Caddy、CDN 的，它们看到已经压过就原样转发，不会再压一遍。只用 gzip，哪里都认。
//
// 不压的：不是文字的（图片、字体、备份包本来就是压过的）、太小的、下载的附件（要能续传、看得到进度）、
// 只要一段的（Range）、实时推送（一条几十个字节，也怕攒着不发）、写着 no-transform 的。

// compressMin 是多大才压：再小的本来就装得进一个网络包，压了也不会快。
const compressMin = 1024

// compressLevel 是现压现发的网页用的级别。首页 60 来 KB 用不到 1 毫秒，再往上只小百分之几。
const compressLevel = 5

var gzipPool = sync.Pool{New: func() any {
	z, err := gzip.NewWriterLevel(nil, compressLevel)
	if err != nil {
		panic(err) // 级别写错了才会
	}
	return z
}}

// withCompress 把 next 发出来的文字压缩了再给浏览器。要放在子路径的外面：那一层要改 HTML，得看到没压过的。
func withCompress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		cw := &compressWriter{ResponseWriter: w, gzip: acceptsGzip(r)}
		next.ServeHTTP(cw, r) // 中途 panic（断开连接）时不收尾，浏览器才知道没收全
		cw.finish()
	})
}

// acceptsGzip 表示浏览器收得了 gzip。
func acceptsGzip(r *http.Request) bool {
	for _, v := range r.Header.Values("Accept-Encoding") {
		for one := range strings.SplitSeq(v, ",") {
			name, q, _ := strings.Cut(one, ";")
			if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
				continue
			}
			q, ok := strings.CutPrefix(strings.ToLower(strings.ReplaceAll(q, " ", "")), "q=")
			if n, err := strconv.ParseFloat(q, 64); ok && err == nil && n == 0 {
				return false // gzip;q=0 是说不要
			}
			return true
		}
	}
	return false
}

// compressible 表示这种响应值得压。
func compressible(h http.Header, status int) bool {
	if status == http.StatusNoContent || status == http.StatusNotModified || status == http.StatusPartialContent ||
		h.Get("Content-Encoding") != "" || h.Get("Content-Range") != "" ||
		strings.HasPrefix(h.Get("Content-Disposition"), "attachment") || strings.Contains(h.Get("Cache-Control"), "no-transform") {
		return false
	}
	t, _, err := mime.ParseMediaType(h.Get("Content-Type"))
	if err != nil {
		return false
	}
	switch t {
	case "text/event-stream":
		return false
	case "application/json", "application/javascript", "application/xml", "image/svg+xml":
		return true
	}
	return strings.HasPrefix(t, "text/") || strings.HasPrefix(t, "application/") && strings.HasSuffix(t, "+xml")
}

// compressWriter 先攒着开头的一点，够大了才开始压；没攒够就写完了的原样发。
type compressWriter struct {
	http.ResponseWriter
	gzip   bool // 浏览器收得了
	wrote  bool // 已经定了状态码
	hold   bool // 还在攒，响应头也没发
	status int
	buf    bytes.Buffer
	z      *gzip.Writer
}

func (w *compressWriter) WriteHeader(code int) {
	if w.wrote {
		return
	}
	if code < 200 {
		w.ResponseWriter.WriteHeader(code) // 1xx 不是最终的响应
		return
	}
	w.wrote = true
	h := w.Header()
	if compressible(h, code) {
		h.Add("Vary", "Accept-Encoding") // 中间的缓存别把压过的给收不了的
		n, err := strconv.Atoi(h.Get("Content-Length"))
		if w.gzip && (err != nil || n >= compressMin) {
			w.hold, w.status = true, code
			return
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *compressWriter) Write(p []byte) (int, error) {
	if !w.wrote {
		if _, set := w.Header()["Content-Type"]; !set {
			w.Header().Set("Content-Type", http.DetectContentType(p)) // 压过以后 net/http 就猜不了了，在这里先猜
		}
		w.WriteHeader(http.StatusOK)
	}
	switch {
	case w.z != nil:
		return w.z.Write(p)
	case !w.hold:
		return w.ResponseWriter.Write(p)
	}
	w.buf.Write(p)
	if w.buf.Len() >= compressMin {
		if err := w.start(); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// start 开始压：改好响应头，把攒着的写进去。
func (w *compressWriter) start() error {
	h := w.Header()
	h.Set("Content-Encoding", "gzip")
	h.Del("Content-Length")
	h.Del("Accept-Ranges")
	if tag := h.Get("ETag"); strings.HasPrefix(tag, `"`) {
		h.Set("ETag", "W/"+tag) // 压过的和没压的不是一个字节一个字节一样，只能算弱的；带着它来问照样回 304
	}
	w.hold = false
	w.ResponseWriter.WriteHeader(w.status)
	w.z = gzipPool.Get().(*gzip.Writer)
	w.z.Reset(w.ResponseWriter)
	// 压过以后的长短会透露内容里有没有重复的字。有的页面带着密钥，网址里的字又会印在页面上，
	// 看得到流量的人能一点点试出来（BREACH）。每次多带一段长短随机的文件名，长度就靠不住了；浏览器不看它。
	w.z.Name = strings.Repeat("a", 1+rand.IntN(100))
	_, err := w.z.Write(w.buf.Bytes())
	w.buf = bytes.Buffer{}
	return err
}

// plain 不压了，把攒着的原样发出去。
func (w *compressWriter) plain() error {
	w.hold = false
	w.ResponseWriter.WriteHeader(w.status)
	_, err := w.ResponseWriter.Write(w.buf.Bytes())
	w.buf = bytes.Buffer{}
	return err
}

// FlushError 是 http.ResponseController 的 Flush：写到这里的马上发出去，不攒着。
func (w *compressWriter) FlushError() error {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.hold {
		if err := w.plain(); err != nil {
			return err
		}
	}
	if w.z != nil {
		if err := w.z.Flush(); err != nil {
			return err
		}
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *compressWriter) Flush() { _ = w.FlushError() }

// Unwrap 让 http.ResponseController 拿到底层的 ResponseWriter（设读写超时）。
func (w *compressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *compressWriter) finish() {
	if w.hold {
		_ = w.plain()
	}
	if w.z != nil {
		_ = w.z.Close()
		gzipPool.Put(w.z)
		w.z = nil
	}
}

// ---- 自带的样式和脚本 ----

// gzipFiles 是压好的静态文件：文件名 → func() []byte。文件打包在程序里不会变，用最高的级别压一次，以后都用它。
var gzipFiles sync.Map

// gzipped 是压好的静态文件；不用压的（图片、字体、太小的）返回 nil。
func (a *assets) gzipped(name string) []byte {
	switch path.Ext(name) {
	case ".css", ".js", ".svg":
	default:
		return nil
	}
	if _, ok := a.hashes[name]; !ok {
		return nil // 没有这个文件，别让人拿乱编的名字往里塞
	}
	f, _ := gzipFiles.LoadOrStore(name, sync.OnceValue(func() []byte {
		b, err := fs.ReadFile(a.fs, name)
		if err != nil || len(b) < compressMin {
			return nil
		}
		var out bytes.Buffer
		z, err := gzip.NewWriterLevel(&out, gzip.BestCompression)
		if err != nil {
			return nil
		}
		_, _ = z.Write(b) // 写进内存，不会出错
		_ = z.Close()
		return out.Bytes()
	}))
	return f.(func() []byte)()
}

// sendGzipped 发压好的那一份；没有，或者浏览器收不了时返回 false。
func (a *assets) sendGzipped(w http.ResponseWriter, r *http.Request) bool {
	name := r.URL.Path
	z := a.gzipped(name)
	if z == nil {
		return false
	}
	h := w.Header()
	if !acceptsGzip(r) || r.Header.Get("Range") != "" || r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	h.Add("Vary", "Accept-Encoding")
	h.Set("Content-Type", mime.TypeByExtension(path.Ext(name)))
	h.Set("Content-Encoding", "gzip")
	h.Set("Content-Length", strconv.Itoa(len(z)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(z)
	}
	return true
}
