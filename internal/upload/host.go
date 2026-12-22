package upload

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/netguard"
	"sunkenstar/internal/say"
)

// Host 把图片传到外部图床的上传接口（兰空图床 Lsky Pro、Chevereto、SM.MS、Imgur、Cloudinary……）。
// 大多数图床的接口都差不多：POST 一个 multipart 表单，返回一段 JSON，图片地址在里面某个位置。
// 不同的图床只是地址、文件字段名、令牌放在哪、返回结果的结构不一样，都可以配置。
// 帖子里直接用图床返回的地址。
type Host struct {
	URL    string      // 上传接口，比如 https://img.example.com/api/v1/upload
	Field  string      // 文件的字段名，默认 file
	Form   url.Values  // 一起发过去的其他字段，比如 strategy_id=1、upload_preset=…
	Header http.Header // 额外的请求头，一般是令牌，比如 Authorization: Bearer …
	// Result 是返回的 JSON 里图片地址的位置，用点分隔，数字表示数组下标，比如 data.links.url。
	Result string

	Client *http.Client
}

func (h *Host) Name() string {
	if u, err := url.Parse(h.URL); err == nil && u.Host != "" {
		return u.Host
	}
	return h.URL
}

func (h *Host) Put(ctx context.Context, key string, data []byte) (string, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, vs := range h.Form {
		for _, v := range vs {
			if err := mw.WriteField(k, v); err != nil {
				return "", err
			}
		}
	}
	field := h.Field
	if field == "" {
		field = "file"
	}
	part := textproto.MIMEHeader{}
	part.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, path.Base(key)))
	part.Set("Content-Type", ContentType(key))
	w, err := mw.CreatePart(part)
	if err != nil {
		return "", err
	}
	if _, err := w.Write(data); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL, &body)
	if err != nil {
		return "", err
	}
	for k, vs := range h.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	c := h.Client
	if c == nil {
		// 不跟着跳转：Go 跳到别的主机时只去掉 Authorization，X-API-Key 这类自己填的头会原样带过去。
		c = &http.Client{
			Transport:     netguard.Default,
			Timeout:       60 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", say.Errorf("上传到图床失败：%w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if to, err := resp.Location(); err == nil && resp.StatusCode/100 == 3 {
		return "", say.Errorf("上传到图床失败：图床让跳转到 %s://%s%s（HTTP %d），把图床的地址改成跳转以后的再试", to.Scheme, to.Host, to.Path, resp.StatusCode)
	}
	if resp.StatusCode/100 != 2 {
		return "", say.Errorf("上传到图床失败：HTTP %d %s", resp.StatusCode, snippet(raw))
	}
	link, err := pick(raw, h.Result)
	if err != nil {
		return "", say.Errorf("图床返回的结果里找不到图片地址（%s）：%w；返回内容：%s", h.Result, err, snippet(raw))
	}
	// 页面的内容安全策略只允许 https 的外链图片，http 地址放进帖子也显示不出来。
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", say.Errorf("图床返回的图片地址不是 https 开头的完整地址：%q", link)
	}
	return u.String(), nil
}

// pick 按点分隔的路径从 JSON 里取出一个字符串。
func pick(raw []byte, p string) (string, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", say.New("不是 JSON")
	}
	for _, k := range strings.Split(p, ".") {
		switch x := v.(type) {
		case map[string]any:
			var ok bool
			if v, ok = x[k]; !ok {
				return "", say.Errorf("没有 %q", k)
			}
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(x) {
				return "", say.Errorf("没有第 %s 个", k)
			}
			v = x[i]
		default:
			return "", say.Errorf("%q 前面不是对象", k)
		}
	}
	s, ok := v.(string)
	if !ok || s == "" {
		return "", say.New("不是字符串")
	}
	return s, nil
}

func snippet(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}

// ParseHeader 把 "名字: 值" 写法的一行请求头拆开（配置里的令牌用这种写法）。
func ParseHeader(line string) (http.Header, error) {
	h := http.Header{}
	line = strings.TrimSpace(line)
	if line == "" {
		return h, nil
	}
	name, value, ok := strings.Cut(line, ":")
	name, value = strings.TrimSpace(name), strings.TrimSpace(value)
	if !ok || name == "" || strings.ContainsAny(name, " \t\r\n") || strings.ContainsAny(value, "\r\n") {
		return nil, say.Errorf("请求头要写成 \"名字: 值\"，比如 \"Authorization: Bearer 令牌\"")
	}
	h.Set(name, value)
	return h, nil
}
