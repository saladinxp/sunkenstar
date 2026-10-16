package video

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 封面抓取：服务器替访客去视频网站拿一张封面图，存到本站。列表里显示封面时访客的浏览器不用连视频网站
// （不暴露 IP，也不怕防盗链），封面也不会因为视频网站换了地址就裂掉。
//
// 只用各网站公开的接口和图片地址，按网站写死要连的主机，图片也只从这个网站自己的图片主机下载：
// 帖子里的链接只决定"哪个网站、哪个视频"，决定不了服务器去连哪里。
// 拿不到就算了：没有封面的视频帖照样显示深色的播放器占位。

// ErrNoCover 表示这个视频拿不到封面，过一阵再试也一样：网站不支持、视频删了或者不公开、没有图。
// 其他错误（连不上、网站限流、返回 5xx）可以以后再试。
var ErrNoCover = errors.New("这个视频拿不到封面")

// Cover 是抓到的封面。
type Cover struct {
	Image    []byte // 图片原样的字节，调用方自己检查格式、缩小
	Duration int    // 视频时长（秒），0 表示不知道
}

// Fetcher 去视频网站抓封面。零值可以直接用。
type Fetcher struct {
	// Client 发请求用。为 nil 时用一个 20 秒超时的默认客户端。
	// 不管传进来的是什么，跳转都只跟到 https 和这次请求允许的主机。
	Client *http.Client
	// UserAgent 是请求头里的 User-Agent。为空时用 "SunkenStar"。
	UserAgent string
	// MaxBytes 是封面图片的大小上限，为 0 时是 8 MB。
	MaxBytes int64
}

// CoverSupported 表示会不会去这个网站抓封面。
// 优酷、腾讯视频、西瓜视频、抖音没有不登录就能用的公开接口，直接链接的视频文件要解码才有画面，都不抓。
func CoverSupported(s Site) bool {
	switch s {
	case Bilibili, YouTube, AcFun, Vimeo, Dailymotion, Niconico, TikTok:
		return true
	}
	return false
}

// imageHosts 是每个网站的图片主机：以 . 开头的是后缀（任意子域名），否则要完全一样。
var imageHosts = map[Site][]string{
	Bilibili:    {".hdslb.com", ".biliimg.com"},
	YouTube:     {"i.ytimg.com"},
	AcFun:       {".acfun.cn", ".aixifan.com"},
	Vimeo:       {"i.vimeocdn.com"},
	Dailymotion: {".dmcdn.net"},
	Niconico:    {".nimg.jp", ".smilevideo.jp"},
	TikTok:      {".tiktokcdn.com", ".tiktokcdn-us.com", ".tiktokcdn-eu.com"},
}

// 各网站的接口地址。
const (
	bilibiliAPI    = "https://api.bilibili.com/x/web-interface/view"
	vimeoOEmbed    = "https://vimeo.com/api/oembed.json"
	dailymotionAPI = "https://api.dailymotion.com/video/"
	niconicoAPI    = "https://ext.nicovideo.jp/api/getthumbinfo/"
	tiktokOEmbed   = "https://www.tiktok.com/oembed"
)

const (
	defaultMaxBytes = 8 << 20
	apiMaxBytes     = 4 << 20 // 接口返回的 JSON、XML 和 AcFun 的网页
)

// Fetch 抓 v 的封面。不支持的网站返回 ErrNoCover。
func (f *Fetcher) Fetch(ctx context.Context, v Video) (*Cover, error) {
	if !CoverSupported(v.Site) || v.ID == "" {
		return nil, ErrNoCover
	}
	images, dur, err := f.locate(ctx, v)
	if err != nil {
		return nil, err
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("%w：网站没给封面地址", ErrNoCover)
	}
	data, err := f.download(ctx, v.Site, images)
	if err != nil {
		return nil, err
	}
	return &Cover{Image: data, Duration: dur}, nil
}

// locate 问网站要封面地址（按顺序试，前面的清楚）和时长。
func (f *Fetcher) locate(ctx context.Context, v Video) ([]string, int, error) {
	switch v.Site {
	case YouTube:
		// 图片地址是固定的，不用先问接口。maxresdefault 不是每个视频都有，没有时返回 404；
		// hq720 和 mqdefault 也是 16:9，hqdefault、sddefault 是 4:3 带黑边的，不用。
		base := "https://i.ytimg.com/vi/" + v.ID + "/"
		return []string{base + "maxresdefault.jpg", base + "hq720.jpg", base + "mqdefault.jpg"}, 0, nil
	case Bilibili:
		return f.bilibili(ctx, v)
	case Vimeo:
		return f.vimeo(ctx, v)
	case Dailymotion:
		return f.dailymotion(ctx, v)
	case Niconico:
		return f.niconico(ctx, v)
	case TikTok:
		return f.tiktok(ctx, v)
	case AcFun:
		return f.acfun(ctx, v)
	}
	return nil, 0, ErrNoCover
}

func (f *Fetcher) bilibili(ctx context.Context, v Video) ([]string, int, error) {
	q := url.Values{}
	if strings.HasPrefix(v.ID, "av") {
		q.Set("aid", v.ID[2:])
	} else {
		q.Set("bvid", v.ID)
	}
	var r struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Pic      string `json:"pic"`
			Duration int    `json:"duration"`
			Pages    []struct {
				Duration int `json:"duration"`
			} `json:"pages"`
		} `json:"data"`
	}
	if err := f.getJSON(ctx, bilibiliAPI+"?"+q.Encode(), &r); err != nil {
		return nil, 0, err
	}
	switch r.Code {
	case 0:
	case -404, 62002, 62004, 62012: // 视频不存在、不可见、审核中、仅自己可见
		return nil, 0, fmt.Errorf("%w：哔哩哔哩说 %d %s", ErrNoCover, r.Code, r.Message)
	default: // -412（请求太频繁被拦）等，过一阵再试
		return nil, 0, fmt.Errorf("哔哩哔哩接口返回 %d %s", r.Code, r.Message)
	}
	// 分 P 的视频总时长是各 P 加起来的，链接指的是哪一 P 就用那一 P 的时长。
	dur := r.Data.Duration
	if i := max(v.Page, 1) - 1; i < len(r.Data.Pages) {
		dur = r.Data.Pages[i].Duration
	}
	return compact(httpsURL(r.Data.Pic)), dur, nil
}

func (f *Fetcher) vimeo(ctx context.Context, v Video) ([]string, int, error) {
	page := "https://vimeo.com/" + v.ID
	if v.Hash != "" {
		page += "/" + v.Hash
	}
	var r struct {
		Thumb    string `json:"thumbnail_url"`
		Duration int    `json:"duration"`
	}
	if err := f.getJSON(ctx, vimeoOEmbed+"?"+url.Values{"url": {page}, "width": {"1280"}}.Encode(), &r); err != nil {
		return nil, 0, err
	}
	// 缩略图地址末尾是尺寸（…-d_640、…-d_295x166），换成 1280 宽的；没有这么大的图时退回原地址。
	var urls []string
	if m := reVimeoSize.FindStringIndex(r.Thumb); m != nil {
		urls = append(urls, r.Thumb[:m[0]]+"_1280")
	}
	return compact(append(urls, r.Thumb)...), r.Duration, nil
}

var reVimeoSize = regexp.MustCompile(`_[0-9]+(x[0-9]+)?$`)

func (f *Fetcher) dailymotion(ctx context.Context, v Video) ([]string, int, error) {
	var r struct {
		T720     string `json:"thumbnail_720_url"`
		T480     string `json:"thumbnail_480_url"`
		Duration int    `json:"duration"`
	}
	q := url.Values{"fields": {"thumbnail_720_url,thumbnail_480_url,duration"}}
	if err := f.getJSON(ctx, dailymotionAPI+url.PathEscape(v.ID)+"?"+q.Encode(), &r); err != nil {
		return nil, 0, err
	}
	return compact(r.T720, r.T480), r.Duration, nil
}

func (f *Fetcher) niconico(ctx context.Context, v Video) ([]string, int, error) {
	body, err := f.get(ctx, niconicoAPI+url.PathEscape(v.ID), apiMaxBytes)
	if err != nil {
		return nil, 0, err
	}
	var r struct {
		Status string `xml:"status,attr"`
		Thumb  struct {
			URL    string `xml:"thumbnail_url"`
			Length string `xml:"length"`
		} `xml:"thumb"`
		Error struct {
			Code string `xml:"code"`
		} `xml:"error"`
	}
	if err := xml.Unmarshal(body, &r); err != nil {
		return nil, 0, fmt.Errorf("niconico 返回的不是 XML：%w", err)
	}
	if r.Status != "ok" {
		// DELETED、NOT_FOUND、COMMUNITY（只给社区成员看）都不会变好。
		return nil, 0, fmt.Errorf("%w：niconico 说 %s", ErrNoCover, r.Error.Code)
	}
	// 缩略图加 .L 是大图（不是每个视频都有），加 .M 是中图，都没有就用原来的小图。
	t := httpsURL(r.Thumb.URL)
	var urls []string
	if t != "" {
		urls = []string{t + ".L", t + ".M", t}
	}
	return urls, clock(r.Thumb.Length), nil
}

func (f *Fetcher) tiktok(ctx context.Context, v Video) ([]string, int, error) {
	var r struct {
		Thumb string `json:"thumbnail_url"`
	}
	if err := f.getJSON(ctx, tiktokOEmbed+"?"+url.Values{"url": {v.watchURL()}}.Encode(), &r); err != nil {
		return nil, 0, err
	}
	return compact(r.Thumb), 0, nil
}

var (
	reAcfunCover = regexp.MustCompile(`"coverUrl":("(?:[^"\\]|\\.){1,1000}")`)
	reAcfunDur   = regexp.MustCompile(`"durationMillis":([0-9]{1,10})`)
)

// acfun 从视频页里找封面：AcFun 没有公开的接口，页面里内嵌的 JSON 带着封面地址和时长。
func (f *Fetcher) acfun(ctx context.Context, v Video) ([]string, int, error) {
	body, err := f.get(ctx, "https://www.acfun.cn/v/ac"+v.ID, apiMaxBytes)
	if err != nil {
		return nil, 0, err
	}
	m := reAcfunCover.FindSubmatch(body)
	if m == nil {
		return nil, 0, fmt.Errorf("%w：AcFun 页面里没有封面", ErrNoCover)
	}
	var cover string
	if err := json.Unmarshal(m[1], &cover); err != nil {
		return nil, 0, fmt.Errorf("%w：AcFun 页面里的封面地址读不出来", ErrNoCover)
	}
	dur := 0
	if d := reAcfunDur.FindSubmatch(body); d != nil {
		ms, _ := strconv.Atoi(string(d[1]))
		dur = (ms + 500) / 1000
	}
	return compact(httpsURL(cover)), dur, nil
}

// download 按顺序下载封面地址，返回第一张拿到的图。地址都是 404 时返回 ErrNoCover。
func (f *Fetcher) download(ctx context.Context, site Site, urls []string) ([]byte, error) {
	max := f.MaxBytes
	if max <= 0 {
		max = defaultMaxBytes
	}
	var last error
	for _, raw := range urls {
		u, ok := allowed(raw, imageHosts[site])
		if !ok {
			last = fmt.Errorf("%w：封面地址 %q 不在 %s 的图片主机里", ErrNoCover, raw, site)
			continue
		}
		data, err := f.fetch(ctx, u, imageHosts[site], max, "image/*")
		if err == nil {
			return data, nil
		}
		last = err
		var se *statusError
		if errors.As(err, &se) && se.notFound() {
			continue // 这个尺寸没有，换下一个
		}
		if errors.Is(err, ErrNoCover) {
			continue
		}
		return nil, err // 连不上、限流：后面的地址也是同一个主机，不用再试
	}
	if last == nil {
		last = ErrNoCover
	}
	var se *statusError
	if errors.As(last, &se) && se.notFound() {
		return nil, fmt.Errorf("%w：%v", ErrNoCover, last)
	}
	return nil, last
}

// statusError 是网站返回的不是 200。
type statusError struct {
	URL    string
	Status int
}

func (e *statusError) Error() string { return fmt.Sprintf("%s 返回 HTTP %d", e.URL, e.Status) }

func (e *statusError) notFound() bool {
	return e.Status == http.StatusNotFound || e.Status == http.StatusGone
}

// permanent 表示视频不在了或者不公开，接口以后也是这个答复。
func (e *statusError) permanent() bool {
	switch e.Status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return true
	}
	return false
}

// get 请求接口（主机是写死在代码里的），返回最多 max 字节的响应。
func (f *Fetcher) get(ctx context.Context, raw string, max int64) ([]byte, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	b, err := f.fetch(ctx, u, []string{u.Hostname()}, max, "")
	var se *statusError
	if errors.As(err, &se) && se.permanent() {
		return nil, fmt.Errorf("%w：%v", ErrNoCover, err)
	}
	return b, err
}

func (f *Fetcher) getJSON(ctx context.Context, raw string, v any) error {
	b, err := f.get(ctx, raw, apiMaxBytes)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s 返回的不是 JSON：%w", hostOf(raw), err)
	}
	return nil
}

type hostsKey struct{}

// fetch 发一个 GET。跳转只跟到 https 和 hosts 里的主机。accept 是 image/* 时，响应必须是图片。
func (f *Fetcher) fetch(ctx context.Context, u *url.URL, hosts []string, max int64, accept string) ([]byte, error) {
	ctx = context.WithValue(ctx, hostsKey{}, hosts)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	ua := f.UserAgent
	if ua == "" {
		ua = "SunkenStar"
	}
	req.Header.Set("User-Agent", ua)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	res, err := f.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		_, _ = io.CopyN(io.Discard, res.Body, 4096)
		return nil, &statusError{URL: u.Redacted(), Status: res.StatusCode}
	}
	if accept == "image/*" {
		if ct := res.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "image/") && !strings.HasPrefix(ct, "application/octet-stream") {
			return nil, fmt.Errorf("%w：%s 返回的不是图片（%s）", ErrNoCover, u.Hostname(), ct)
		}
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%w：%s 返回的内容超过 %d 字节", ErrNoCover, u.Hostname(), max)
	}
	return b, nil
}

func (f *Fetcher) client() *http.Client {
	c := http.Client{Timeout: 20 * time.Second}
	if f.Client != nil {
		c = *f.Client
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("跳转太多次")
		}
		hosts, _ := req.Context().Value(hostsKey{}).([]string)
		if _, ok := allowed(req.URL.String(), hosts); !ok {
			return fmt.Errorf("%w：跳转到了 %s，不跟过去", ErrNoCover, req.URL.Redacted())
		}
		return nil
	}
	return &c
}

// allowed 检查地址是不是 https、端口是默认的、主机在 hosts 里。
func allowed(raw string, hosts []string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return nil, false
	}
	h := strings.ToLower(u.Hostname())
	for _, a := range hosts {
		if h == a || (strings.HasPrefix(a, ".") && strings.HasSuffix(h, a) && len(h) > len(a)) {
			return u, true
		}
	}
	return nil, false
}

// httpsURL 把 http:// 和 // 开头的图片地址换成 https://（B 站接口给的封面常常是 http://）。
func httpsURL(s string) string {
	s = strings.TrimSpace(s)
	switch {
	case strings.HasPrefix(s, "http://"):
		return "https://" + s[len("http://"):]
	case strings.HasPrefix(s, "//"):
		return "https:" + s
	}
	return s
}

func compact(s ...string) []string {
	out := s[:0]
	for _, x := range s {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Hostname()
	}
	return raw
}

// clock 把 "5:19"、"1:02:03" 这样的时长换成秒。
func clock(s string) int {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0
	}
	n := 0
	for _, p := range parts {
		x, err := strconv.Atoi(p)
		if err != nil || x < 0 || x > 99999 {
			return 0
		}
		n = n*60 + x
	}
	return n
}

// FormatDuration 把秒数写成 "4:05"、"1:02:03"，给封面角上的时长用。0 返回空字符串。
func FormatDuration(sec int) string {
	if sec <= 0 {
		return ""
	}
	h, m, s := sec/3600, sec/60%60, sec%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}
