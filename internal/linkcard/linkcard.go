// Package linkcard 去网页上取标题、简介和一张图，帖子里单独一行的网址用它们显示成卡片。
//
// 网址是会员贴的，所以只连公网上的（netguard.Public）、只用 80 和 443 端口，跳转的每一步也一样；
// 网页和图片都有大小上限，整件事有时间上限。照实说自己是谁，不带 Cookie，不装成浏览器：
// 网站不让看就算了，照样显示成链接。
package linkcard

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"

	"sunkenstar/internal/netguard"
	"sunkenstar/internal/say"
	"sunkenstar/internal/video"
)

const (
	maxPage  = 2 << 20 // 网页最多读这么多，标题和简介都在开头
	maxImage = 6 << 20
	maxTitle = 120 // 几个字
	maxAbout = 200
	maxHops  = 5
	perCall  = 15 * time.Second
)

// ErrNone 表示这个网页做不成卡片，过一阵再试也一样：不在了、不是网页、没有标题。别的错误可以以后再试。
var ErrNone = say.New("这个网页做不成卡片")

// Page 是取到的东西。Image 是图片原样的字节，没有图时为空，调用方自己检查格式、缩小。
type Page struct {
	Title, About string
	Image        []byte
}

// Fetcher 去网页上取。零值不能用，见 New。
type Fetcher struct {
	client *http.Client
	agent  string
	lang   string
}

// New 建一个。lang 是站点的语言：有好几种语言的网站照它给。rt 为空时用只连公网的那个（测试里换成假的）。
func New(agent, lang string, rt http.RoundTripper) *Fetcher {
	if rt == nil {
		rt = netguard.Public()
	}
	return &Fetcher{agent: agent, lang: lang, client: &http.Client{
		Transport: rt, Timeout: perCall,
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) >= maxHops || !Fetchable(r.URL) {
				return ErrNone
			}
			return nil
		},
	}}
}

// Fetchable 说明这个地址能不能去取。
func Fetchable(u *url.URL) bool {
	if u == nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || netguard.Local(u.Hostname()) {
		return false
	}
	return u.Port() == "" || u.Port() == "80" || u.Port() == "443"
}

// Fetch 取 link 的标题、简介和图。
func (f *Fetcher) Fetch(ctx context.Context, link string) (*Page, error) {
	u, err := url.Parse(link)
	if err != nil || !Fetchable(u) {
		return nil, ErrNone
	}
	res, err := f.get(ctx, u, "text/html,application/xhtml+xml;q=0.9,*/*;q=0.1")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if kind != "text/html" && kind != "application/xhtml+xml" {
		return nil, ErrNone
	}
	// 老的中文网站还有很多是 GBK 的
	r, err := charset.NewReader(io.LimitReader(res.Body, maxPage), res.Header.Get("Content-Type"))
	if err != nil {
		return nil, err
	}
	m := scan(r)
	p := &Page{Title: video.CleanText(m.title(), maxTitle), About: video.CleanText(m.about(), maxAbout)}
	if p.Title == "" || !utf8.ValidString(p.Title) || gate(p.Title) {
		return nil, ErrNone
	}
	if strings.HasPrefix(p.About, strings.TrimSuffix(p.Title, "…")) && len(p.About) < len(p.Title)+12 {
		p.About = "" // 简介就是标题再写一遍
	}
	if src := m.image(); src != "" {
		if iu, err := res.Request.URL.Parse(src); err == nil && Fetchable(iu) {
			p.Image = f.image(ctx, iu)
		}
	}
	return p, nil
}

func (f *Fetcher) get(ctx context.Context, u *url.URL, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, ErrNone
	}
	req.Header.Set("User-Agent", f.agent)
	req.Header.Set("Accept", accept)
	if f.lang != "" {
		req.Header.Set("Accept-Language", f.lang)
	}
	res, err := f.client.Do(req)
	switch {
	case errors.Is(err, ErrNone), errors.Is(err, netguard.ErrPrivate), errors.Is(err, netguard.ErrBlocked):
		return nil, ErrNone
	case err != nil:
		var ue *url.Error // 里面写着整个网址，日志里只要出了什么错
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, say.Errorf("%s：%w", u.Hostname(), err)
	case res.StatusCode == http.StatusOK:
		return res, nil
	}
	res.Body.Close()
	if res.StatusCode >= 500 || slices.Contains([]int{http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests}, res.StatusCode) {
		return nil, say.Errorf("%s 回了 %d", u.Hostname(), res.StatusCode)
	}
	return nil, ErrNone
}

// image 取图片，取不到就不要图。
func (f *Fetcher) image(ctx context.Context, u *url.URL) []byte {
	b, _ := f.Image(ctx, u)
	return b
}

// Image 取一张图片，原样的字节。取不到、以后也取不到的返回 ErrNone。
func (f *Fetcher) Image(ctx context.Context, u *url.URL) ([]byte, error) {
	if !Fetchable(u) {
		return nil, ErrNone
	}
	res, err := f.get(ctx, u, "image/webp,image/png,image/jpeg,image/gif;q=0.9")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxImage+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxImage {
		return nil, ErrNone
	}
	return bytes.Clone(b), nil
}

// meta 是网页开头写着的东西，键是 og:title 这些。同一个写了几遍的用第一个。
type meta map[string]string

func (m meta) first(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(m[k]); v != "" {
			return v
		}
	}
	return ""
}

func (m meta) title() string { return m.first("og:title", "twitter:title", "<title>") }
func (m meta) about() string {
	return m.first("og:description", "description", "twitter:description")
}
func (m meta) image() string {
	return m.first("og:image:secure_url", "og:image", "og:image:url", "twitter:image", "twitter:image:src")
}

// scan 读网页的开头：到 </head> 就停。有的网站把这些写在 <body> 里，没读到标题时接着往下找。
func scan(r io.Reader) meta {
	m := meta{}
	z := html.NewTokenizer(r)
	z.SetMaxBuf(256 << 10)
	for {
		switch z.Next() {
		case html.ErrorToken:
			return m
		case html.EndTagToken:
			if t := z.Token(); t.DataAtom == atom.Head && m.title() != "" {
				return m
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			switch t.DataAtom {
			case atom.Body:
				if m.title() != "" {
					return m
				}
			case atom.Title:
				if z.Next() == html.TextToken && m["<title>"] == "" {
					m["<title>"] = z.Token().Data
				}
			case atom.Meta:
				var key, val string
				for _, a := range t.Attr {
					switch a.Key {
					case "property", "name":
						if key == "" {
							key = strings.ToLower(strings.TrimSpace(a.Val))
						}
					case "content":
						val = a.Val
					}
				}
				if key != "" && m[key] == "" {
					m[key] = val
				}
			}
		}
	}
}

// gates 是网站拦着不让看、又回 200 时的标题：拿它当卡片只会让人看不懂。
var gates = []string{"just a moment", "attention required", "access denied", "are you a robot", "安全验证", "人机验证", "访问验证", "访问异常", "请求异常", "404 not found", "403 forbidden"}

func gate(title string) bool {
	t := strings.ToLower(title)
	return utf8.RuneCountInString(t) < 40 && slices.ContainsFunc(gates, func(g string) bool { return strings.Contains(t, g) })
}
