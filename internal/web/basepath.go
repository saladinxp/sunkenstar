package web

import (
	"bytes"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"sunkenstar/internal/say"
)

// 装在子路径下（SUNKENSTAR_BASE_URL 带路径，比如 https://example.com/forum）时，站内的路由、模板、
// 存在数据库里的地址都照旧按根路径写（/t/1、/uploads/…），只在进出的地方加减前缀：
//
//   - 进来的请求去掉前缀。没带前缀的也照常处理：反向代理可能已经去掉了前缀（Caddy 的 handle_path、
//     Traefik 的 StripPrefix），本机的健康检查也直接请求 /healthz。前缀不会和站内地址撞上（见 checkBasePath）。
//   - 跳转（Location、HX-Redirect）和 Set-Cookie 的 Path 加上前缀。
//   - HTML 里浏览器要去请求的地址属性（basePathAttrs）以 / 开头的加上前缀。帖子正文是保存时就渲染好的 HTML，
//     里面的 /uploads/…、/u/名字 也在这里一起换掉，不用改数据库，以后换路径也不用。
//     会交回服务器的站内路径（next 参数、隐藏输入框的 value、data-next）不动，它们一直是根路径的写法。
//   - 页面脚本自己拼的地址由 app.js 加前缀（<html data-base>）。
//
// 已经带着前缀的地址不再加。装在域名根上时不挂这个中间件，什么都不变。

// basePathAttrs 是值为地址、浏览器会去请求的属性。
var basePathAttrs = regexp.MustCompile(`\s(?:href|src|action|formaction|poster|data-live|hx-get|hx-post|hx-put|hx-patch|hx-delete)="/`)

// withBasePath 给 next 套上子路径的处理；prefix 为空时原样返回。
func withBasePath(prefix string, next http.Handler) http.Handler {
	if prefix == "" {
		return next
	}
	return &basePath{prefix: prefix, next: next}
}

type basePath struct {
	prefix string // 比如 /forum，结尾没有 /
	next   http.Handler
}

func (b *basePath) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p, ok := b.strip(r.URL.Path); ok {
		r2 := new(http.Request)
		*r2 = *r
		u := *r.URL
		u.Path = p
		if r.URL.RawPath != "" {
			// 前缀本身被编码过（/fo%72um/…）时去不掉，就不要原始写法了，免得和 Path 对不上。
			if rp, ok := b.strip(r.URL.RawPath); ok {
				u.RawPath = rp
			} else {
				u.RawPath = ""
			}
		}
		r2.URL = &u
		r = r2
	}
	bw := &basePathWriter{ResponseWriter: w, b: b, head: r.Method == http.MethodHead}
	b.next.ServeHTTP(bw, r)
	bw.finish()
}

// has 表示 p 已经带着前缀。
func (b *basePath) has(p string) bool {
	return p == b.prefix || strings.HasPrefix(p, b.prefix+"/")
}

// strip 去掉 p 开头的前缀；没有前缀时原样返回 false。
func (b *basePath) strip(p string) (string, bool) {
	switch {
	case p == b.prefix:
		return "/", true
	case strings.HasPrefix(p, b.prefix+"/"):
		return p[len(b.prefix):], true
	}
	return p, false
}

// url 给站内的根路径地址加上前缀；绝对地址、//主机、相对地址、已经带前缀的原样返回。
func (b *basePath) url(v string) string {
	if !strings.HasPrefix(v, "/") || strings.HasPrefix(v, "//") || strings.HasPrefix(v, `/\`) || b.has(v) {
		return v
	}
	return b.prefix + v
}

// cookiePath 是 Cookie 的 Path：/ 换成前缀本身（不带结尾的 /，这样直接打开 /forum 也带得上）。
func (b *basePath) cookiePath(p string) string {
	if p == "/" {
		return b.prefix
	}
	return b.url(p)
}

// html 把 HTML 里 basePathAttrs 的站内地址加上前缀。
func (b *basePath) html(h []byte) []byte {
	idx := basePathAttrs.FindAllIndex(h, -1)
	if idx == nil {
		return h
	}
	var out bytes.Buffer
	out.Grow(len(h) + len(idx)*len(b.prefix))
	last := 0
	for _, m := range idx {
		slash := m[1] - 1 // 值开头的 /
		end := bytes.IndexByte(h[slash:], '"')
		if end < 0 {
			break
		}
		if v := string(h[slash : slash+end]); b.url(v) != v {
			out.Write(h[last:slash])
			out.WriteString(b.prefix)
			last = slash
		}
	}
	out.Write(h[last:])
	return out.Bytes()
}

// basePathWriter 改写响应头；正文是 HTML 时先攒着，处理完再写出去（页面本来就是整页渲染好再写的）。
type basePathWriter struct {
	http.ResponseWriter
	b           *basePath
	head        bool
	wroteHeader bool
	html        bool // 正文要改写，攒在 buf 里
	status      int
	buf         bytes.Buffer
}

func (w *basePathWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	if code < 200 {
		w.ResponseWriter.WriteHeader(code) // 1xx 不是最终的响应
		return
	}
	w.wroteHeader = true
	h := w.Header()
	for _, k := range []string{"Location", "HX-Redirect", "HX-Location"} {
		if v := h.Get(k); v != "" {
			h.Set(k, w.b.url(v))
		}
	}
	if cs := h.Values("Set-Cookie"); len(cs) > 0 {
		fixed := make([]string, len(cs))
		for i, c := range cs {
			fixed[i] = w.b.setCookie(c)
		}
		h["Set-Cookie"] = fixed
	}
	// 已经压缩过的正文原样发出去，不把压缩的字节当 HTML 改坏。网页是在外面那层压的，到这里还没压。
	enc := h.Get("Content-Encoding")
	if strings.HasPrefix(h.Get("Content-Type"), "text/html") && (enc == "" || enc == "identity") && !w.head && code != http.StatusNoContent && code != http.StatusNotModified {
		w.html, w.status = true, code
		h.Del("Content-Length")
		return
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *basePathWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		if _, set := w.Header()["Content-Type"]; !set {
			w.Header().Set("Content-Type", http.DetectContentType(p)) // 和 net/http 一样先猜类型（设成 nil 表示不要猜）
		}
		w.WriteHeader(http.StatusOK)
	}
	if w.html {
		return w.buf.Write(p)
	}
	return w.ResponseWriter.Write(p)
}

// Flush 给实时推送用：HTML 正文要整页改写，不在中途写出去。
func (w *basePathWriter) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if !w.html {
		_ = http.NewResponseController(w.ResponseWriter).Flush()
	}
}

// Unwrap 让 http.ResponseController 拿到底层的 ResponseWriter（设读写超时）。
func (w *basePathWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *basePathWriter) finish() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK) // 只设了响应头就返回的（比如只有 HX-Redirect），响应头也要改
	}
	if !w.html {
		return
	}
	out := w.b.html(w.buf.Bytes())
	w.ResponseWriter.Header().Set("Content-Length", fmt.Sprint(len(out)))
	w.ResponseWriter.WriteHeader(w.status)
	_, _ = w.ResponseWriter.Write(out)
}

// setCookie 给一行 Set-Cookie 的 Path 加上前缀；没写 Path 的补上前缀（不然浏览器按当前页面的目录算）。
func (b *basePath) setCookie(c string) string {
	parts := strings.Split(c, ";")
	found := false
	for i, p := range parts {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if i > 0 && ok && strings.EqualFold(k, "path") {
			parts[i] = " Path=" + b.cookiePath(v)
			found = true
		}
	}
	if !found {
		parts = append(parts, " Path="+b.prefix)
	}
	return strings.Join(parts, ";")
}

// checkBasePath 确认前缀和站内的地址不重：比如前缀是 /t，/t/1 就分不清是去掉前缀的首页还是 1 号主题。
func checkBasePath(mux *http.ServeMux, prefix string) error {
	if prefix == "" {
		return nil
	}
	for _, m := range []string{http.MethodGet, http.MethodPost} {
		for _, p := range []string{prefix, prefix + "/x"} {
			r, err := http.NewRequest(m, p, nil)
			if err != nil {
				return err
			}
			if _, pat := mux.Handler(r); pat != "" && pat != "/" {
				return say.Errorf("SUNKENSTAR_BASE_URL 的路径 %s 和论坛自己的地址（%s）重了，换一个，比如 /forum", prefix, pat)
			}
		}
	}
	return nil
}
