package web

import (
	"bufio"
	"context"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/upload"
)

// 用接口传图片：POST /api/v1/images，处理和存放跟网页上的一样（uploads.go），限制按令牌算。
//
// MCP 的工具只能收发文字，图片换成文字有几百万个字符，AI 写不出来。所以在 MCP 里给的是一条 curl 命令，
// 带着一把 10 分钟内有效、只能传图片的临时钥匙：AI 不用知道真正的令牌，令牌也不会留在命令的历史里。

const (
	ticketPrefix = "ssimg_"
	ticketFor    = 10 * time.Minute
)

// tickets 是给出去的临时钥匙，只在内存里：重启就没了，再要一把就行。
type tickets struct {
	mu sync.Mutex
	m  map[string]ticket
}

type ticket struct {
	key   string // 换来的令牌（或者外接应用的密钥）。用的时候重新认一遍，中间作废了就不行了
	until time.Time
}

// give 给令牌 key 发一把临时钥匙。
func (t *tickets) give(key string, now time.Time) (string, error) {
	raw, err := auth.NewToken()
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[string]ticket{}
	}
	for k, x := range t.m {
		if !x.until.After(now) {
			delete(t.m, k)
		}
	}
	t.m[ticketPrefix+raw] = ticket{key, now.Add(ticketFor)}
	return ticketPrefix + raw, nil
}

// swap 把临时钥匙换回令牌。不是临时钥匙、过期了的原样返回，后面会当成不对的令牌。
func (t *tickets) swap(key string, now time.Time) string {
	if !strings.HasPrefix(key, ticketPrefix) {
		return key
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if x, ok := t.m[key]; ok && x.until.After(now) {
		return x.key
	}
	return key
}

type imageJSON struct {
	URL      string `json:"url"`
	Markdown string `json:"markdown"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
}

// ticketJSON 是 MCP 里的回答：怎么把图片传上来。
type ticketJSON struct {
	Command string `json:"command"`
	Expires int    `json:"expires_in"` // 秒
	How     string `json:"how"`
}

// shellQuote 给写进命令里的网址加引号。没设对外网址时，里面的域名是请求自己带来的，可以有 $( ) 和单引号；
// 平常的网址用双引号（Windows 的命令行只认它），有这些字的才换成单引号。
func shellQuote(v string) string {
	if !strings.ContainsAny(v, "$`\\\"!") {
		return `"` + v + `"`
	}
	return `'` + strings.ReplaceAll(v, `'`, `'\''`) + `'`
}

func apiUploadImage(s *Server, c *apiCall) (any, error) {
	switch {
	case !s.uploadEnabled():
		return nil, &apiError{status: http.StatusForbidden, code: "forbidden", key: "upload.disabled"}
	case s.svc.Gate().Frozen(): // 等图片都收完、存好了才在写数据库时失败，太晚了
		return nil, db.ErrFrozen
	}
	if uerr := s.checkUpload(c.ctx, c.as, c.tok.ID); uerr != nil {
		return nil, imageError(c.ctx, uerr)
	}
	if c.w == nil {
		key, err := s.tickets.give(c.key, s.svc.Now())
		if err != nil {
			return nil, err
		}
		return ticketJSON{
			Command: `curl ` + shellQuote(s.absURL(c.r, apiBase+"/images")) + ` -H "Authorization: Bearer ` + key + `" -F "file=@photo.jpg"`,
			Expires: int(ticketFor / time.Second), How: i18n.T(c.ctx, "api.upload_how"),
		}, nil
	}
	if !s.uploadLimit.allow("t" + strconv.Itoa(c.tok.ID)) {
		return nil, rateError()
	}

	slowBody(c.w, uploadTime)
	c.r.Body = http.MaxBytesReader(c.w, c.r.Body, s.uploadMax()+1<<20) // 表单里别的东西很少，多留 1 MB
	file := imageBody(c.r)
	if file == nil {
		return nil, &apiError{status: http.StatusBadRequest, code: "no_image", key: "api.err.no_image"}
	}
	img, uerr := s.saveImageBy(c.ctx, c.as, c.tok.ID, file, upload.Process)
	if uerr != nil {
		return nil, imageError(c.ctx, uerr)
	}
	link := img.URL
	if strings.HasPrefix(link, "/") {
		link = s.absURL(c.r, link)
	}
	return created{imageJSON{URL: link, Markdown: "![](" + img.URL + ")", Width: img.Width, Height: img.Height}}, nil
}

// imageBody 找到请求里的图片：表单里叫 file 的那个，不是表单就是整个请求体。没有时返回 nil。
func imageBody(r *http.Request) io.Reader {
	if kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind == "multipart/form-data" {
		file, _ := filePart(r)
		return file
	}
	b := bufio.NewReader(r.Body)
	if _, err := b.Peek(1); err != nil {
		return nil
	}
	return b
}

// imageError 把传图片出的错换成接口的错误。
func imageError(ctx context.Context, e *uploadErr) error {
	if e.status == 0 {
		return context.Canceled // 对方断开了
	}
	out := &apiError{status: e.status, message: i18n.T(ctx, e.key, e.args...)}
	switch e.status {
	case http.StatusForbidden:
		out.code = "forbidden"
	case http.StatusTooManyRequests: // 只有一天的张数满了是这个
		out.code, out.message, out.retry = "daily_limit", i18n.T(ctx, "api.err.image_quota", forum.APIUploadsPerDay), 3600
	case http.StatusRequestEntityTooLarge:
		out.code = "too_large"
	case http.StatusUnsupportedMediaType, http.StatusBadRequest:
		out.status, out.code = http.StatusUnsupportedMediaType, "bad_image"
	default:
		out.code = "server"
	}
	return out
}
