package linkcard

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"

	"sunkenstar/internal/netguard"
)

// web 是假的外网：地址 → 回什么。
type web map[string]func(r *http.Request) (int, string, string) // 状态码、类型（3xx 时是跳到哪）、内容

func (w web) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("User-Agent") != "SunkenStar/test" || r.Header.Get("Cookie") != "" {
		return nil, errors.New("请求头不对")
	}
	f := w[r.URL.String()]
	if f == nil {
		return nil, errors.New("dial tcp: no such host")
	}
	code, kind, body := f(r)
	h := http.Header{}
	if code/100 == 3 {
		h.Set("Location", kind)
	} else {
		h.Set("Content-Type", kind)
	}
	return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func page(code int, kind, body string) func(*http.Request) (int, string, string) {
	return func(*http.Request) (int, string, string) { return code, kind, body }
}

func TestFetch(t *testing.T) {
	gbk, err := simplifiedchinese.GBK.NewEncoder().String(`<html><head><meta charset="gbk"><title>老论坛的帖子</title><meta name="description" content="简体中文"></head>`)
	if err != nil {
		t.Fatal(err)
	}
	const htm = "text/html; charset=utf-8"
	w := web{
		"https://example.com/full": page(200, htm, `<!doctype html><html><head><title>页面 - 网站</title>
			<meta property="og:title" content=" 猫 &amp;  粮&#x202e;怎么选 "><meta property="og:description" content="三种  
			猫粮的对比"><meta property="og:image" content="/i.png"><meta name="description" content="别的"></head><body><title>不是这个</title>`),
		"https://example.com/i.png":  page(200, "image/png", "PNG"),
		"https://example.com/plain":  page(200, htm, `<title>只有标题</title><p>正文`),
		"https://example.com/gbk":    page(200, "text/html", gbk),
		"https://example.com/late":   page(200, htm, `<html><head></head><body><div></div><meta property="og:title" content="写在后面"></body>`),
		"https://example.com/same":   page(200, htm, `<title>一样</title><meta name="description" content="一样。">`),
		"https://example.com/noimg":  page(200, htm, `<title>图没了</title><meta property="og:image" content="https://example.com/gone.png">`),
		"https://example.com/priv":   page(200, htm, `<title>图在内网</title><meta property="og:image" content="http://10.0.0.8/x.png">`),
		"https://example.com/jump":   page(302, "https://example.com/plain", ""),
		"https://example.com/in":     page(302, "http://127.0.0.1/", ""),
		"https://example.com/port":   page(302, "https://example.com:8443/", ""),
		"https://example.com/loop":   page(302, "https://example.com/loop", ""),
		"https://example.com/empty":  page(200, htm, `<html><body>什么都没写`),
		"https://example.com/pdf":    page(200, "application/pdf", `<title>不是网页</title>`),
		"https://example.com/404":    page(404, htm, `<title>没有</title>`),
		"https://example.com/busy":   page(503, htm, `<title>忙</title>`),
		"https://example.com/slow":   page(429, htm, ``),
		"https://example.com/robot":  page(200, htm, `<title>Just a moment...</title>`),
		"https://example.com/baidu":  page(200, htm, `<title>百度安全验证</title>`),
		"https://example.com/long":   page(200, htm, `<title>`+strings.Repeat("长", 5000)+`</title>`),
		"https://example.com/script": page(200, htm, `<title><script>alert(1)</script></title>`),
	}
	f := New("SunkenStar/test", "zh-CN", w)
	for path, want := range map[string]Page{
		"full": {Title: "猫 & 粮怎么选", About: "三种 猫粮的对比", Image: []byte("PNG")}, "plain": {Title: "只有标题"}, "gbk": {Title: "老论坛的帖子", About: "简体中文"},
		"late": {Title: "写在后面"}, "same": {Title: "一样"}, "noimg": {Title: "图没了"}, "priv": {Title: "图在内网"}, "jump": {Title: "只有标题"},
		"long": {Title: strings.Repeat("长", maxTitle) + "…"}, "script": {Title: "<script>alert(1)</script>"},
	} {
		p, err := f.Fetch(context.Background(), "https://example.com/"+path)
		if err != nil {
			t.Errorf("%s：%v", path, err)
			continue
		}
		if p.Title != want.Title || p.About != want.About || string(p.Image) != string(want.Image) {
			t.Errorf("%s：%+v", path, p)
		}
	}
	for path, none := range map[string]bool{"in": true, "port": true, "loop": true, "empty": true, "pdf": true, "404": true, "robot": true, "baidu": true, "busy": false, "slow": false, "nohost": false} {
		if _, err := f.Fetch(context.Background(), "https://example.com/"+path); err == nil || errors.Is(err, ErrNone) != none {
			t.Errorf("%s：%v", path, err)
		} else if strings.Contains(err.Error(), "/"+path) {
			t.Errorf("%s：错误里写了整个网址：%v", path, err)
		}
	}
}

func TestFetchable(t *testing.T) {
	for link, want := range map[string]bool{
		"https://example.com/": true, "http://example.com:80/a": true, "https://example.com:443/": true,
		"ftp://example.com/": false, "https://example.com:8443/": false, "http://localhost/": false, "http://redis/": false, "http://192.168.1.1/": false, "https://u:p@example.com/": false,
	} {
		if u, _ := url.Parse(link); Fetchable(u) != want {
			t.Errorf("%s 应为 %v", link, want)
		}
	}
	// 真的那个 RoundTripper 连不了本机：域名解析出来是内网的也一样，见 netguard 的测试
	if _, err := New("x", "", nil).get(context.Background(), &url.URL{Scheme: "http", Host: "127.0.0.1:9"}, ""); !errors.Is(err, ErrNone) && !errors.Is(err, netguard.ErrPrivate) {
		t.Errorf("连了本机：%v", err)
	}
}
