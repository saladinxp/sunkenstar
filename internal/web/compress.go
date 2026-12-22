package web

import (
	"bytes"
	"io/fs"
	"math/rand/v2"
	"mime"
	"net/http"
	"path"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/klauspost/compress/gzip"
)

// 网页、样式、脚本压缩了再发：首页第一次打开原来要 600 多 KB，大半是样式和脚本，压缩后两百来 KB。
// 前面有 Nginx、Caddy、CDN 的，它们看到已经压过就原样转发，不会再压一遍。只用 gzip，哪里都认。
//
// 不压的：不是文字的（图片、字体、备份包本来就是压过的）、太小的、下载的附件（要能续传、看得到进度）、
// 只要一段的（Range）、实时推送（一条几十个字节，也怕攒着不发）、写着 no-transform 的、写到一半要先发出去的。
//
// 压缩器一个就占一兆多内存，所以整页攒齐了再压，压完马上还回去，再慢慢往外发，同时最多几个在压（gzipSlots）。
// 边压边发的话，网速慢的人没收完就一直占着：一千个人一起打开首页，光压缩器就要一两个 GB。

// compressMin 是多大才压：再小的本来就装得进一个网络包，压了也不会快。
const compressMin = 1024

// compressMax 是最多攒多少：再大的（没有这么大的网页）就不压了，免得占着内存。
const compressMax = 4 << 20

// compressLevel 是现压现发的网页用的级别。首页 60 来 KB 用不到 1 毫秒，再往上只小百分之几。
const compressLevel = 5

// gzipSlots 是同时最多几个在压：压缩全靠 CPU，比核数多了也不会快，只多占内存。
var gzipSlots = make(chan struct{}, runtime.GOMAXPROCS(0))

var gzipPool = sync.Pool{New: func() any { return newGzip(compressLevel) }}

func newGzip(level int) *gzip.Writer {
	z, err := gzip.NewWriterLevel(nil, level)
	if err != nil {
		panic(err) // 级别写错了才会
	}
	return z
}

// bufPool 是攒网页用的缓冲。偶尔有一页特别大的，用完就扔，不留着占内存。
var bufPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

func putBuf(b *bytes.Buffer) {
	if b.Cap() <= 256<<10 {
		b.Reset()
		bufPool.Put(b)
	}
}

// gzipTo 把 b 压进 out。
func gzipTo(out *bytes.Buffer, b []byte) {
	gzipSlots <- struct{}{}
	defer func() { <-gzipSlots }()
	z := gzipPool.Get().(*gzip.Writer)
	z.Reset(out)
	// 压过以后的长短会透露内容里有没有重复的字。有的页面带着密钥，网址里的字又会印在页面上，
	// 看得到流量的人能一点点试出来（BREACH）。每次多带一段长短随机的文件名，长度就靠不住了；浏览器不看它。
	z.Name = strings.Repeat("a", 1+rand.IntN(100))
	_, _ = z.Write(b) // 写进内存，不会出错
	_ = z.Close()
	z.Reset(nil) // 别拽着 out 不放
	gzipPool.Put(z)
}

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

// compressWriter 把值得压的正文攒着，写完了一起压、一起发（见 finish）。别的直接往下写。
type compressWriter struct {
	http.ResponseWriter
	gzip   bool          // 浏览器收得了
	wrote  bool          // 已经定了状态码
	buf    *bytes.Buffer // 正在攒的正文，响应头也还没发；nil 是不攒
	status int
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
		if w.gzip && (err != nil || n >= compressMin && n <= compressMax) {
			w.buf, w.status = bufPool.Get().(*bytes.Buffer), code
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
	if w.buf != nil {
		if w.buf.Len()+len(p) <= compressMax {
			return w.buf.Write(p)
		}
		if err := w.plain(); err != nil {
			return 0, err
		}
	}
	return w.ResponseWriter.Write(p)
}

// plain 不压了，把攒着的原样发出去，后面的直接写。
func (w *compressWriter) plain() error {
	b := w.buf
	w.buf = nil
	defer putBuf(b)
	w.ResponseWriter.WriteHeader(w.status)
	_, err := w.ResponseWriter.Write(b.Bytes())
	return err
}

// FlushError 是 http.ResponseController 的 Flush：写到这里的马上发出去，不攒着。
func (w *compressWriter) FlushError() error {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	if w.buf != nil {
		if err := w.plain(); err != nil {
			return err
		}
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *compressWriter) Flush() { _ = w.FlushError() }

// Unwrap 让 http.ResponseController 拿到底层的 ResponseWriter（设读写超时）。
func (w *compressWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// finish 在处理完以后把攒着的压好发出去，太小的原样发。
func (w *compressWriter) finish() {
	if w.buf == nil {
		return
	}
	if w.buf.Len() < compressMin {
		_ = w.plain()
		return
	}
	out := bufPool.Get().(*bytes.Buffer)
	defer putBuf(out)
	gzipTo(out, w.buf.Bytes())
	putBuf(w.buf) // 没压过的先还回去：对方收得慢时，只占着压过的
	w.buf = nil
	h := w.Header()
	h.Set("Content-Encoding", "gzip")
	h.Set("Content-Length", strconv.Itoa(out.Len()))
	h.Del("Accept-Ranges")
	if tag := h.Get("ETag"); strings.HasPrefix(tag, `"`) {
		h.Set("ETag", "W/"+tag) // 压过的和没压的不是一个字节一个字节一样，只能算弱的；带着它来问照样回 304
	}
	w.ResponseWriter.WriteHeader(w.status)
	_, _ = w.ResponseWriter.Write(out.Bytes())
}

// ---- 压一次发很多次的 ----

// gzipBest 用最高的级别压：自带的样式和脚本、存着的游客页面用。都是对谁都一样的，不怕从长短里看出什么。
func gzipBest(b []byte) []byte {
	var out bytes.Buffer
	z := newGzip(gzip.BestCompression)
	z.Reset(&out)
	_, _ = z.Write(b) // 写进内存，不会出错
	_ = z.Close()
	return out.Bytes()
}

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
		return gzipBest(b)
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
