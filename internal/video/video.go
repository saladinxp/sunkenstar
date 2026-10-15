// Package video 识别主流视频网站的链接，算出能嵌进页面的播放器地址。
//
// 只认能从链接本身看出视频编号的写法，不联网：b23.tv、v.douyin.com 这类短链接要请求一次才知道指向哪里，
// 这里不认，帖子里照常显示成链接。
package video

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Site 是支持的视频网站。
type Site string

const (
	Bilibili    Site = "bilibili"
	YouTube     Site = "youtube"
	Youku       Site = "youku"
	TencentV    Site = "qq"
	Xigua       Site = "xigua"
	Douyin      Site = "douyin"
	AcFun       Site = "acfun"
	Vimeo       Site = "vimeo"
	Dailymotion Site = "dailymotion"
	Niconico    Site = "niconico"
	TikTok      Site = "tiktok"
	File        Site = "file" // 直接指向视频文件的链接（.mp4、.webm 等），用浏览器自带的播放器
)

// Sites 是支持的网站，按在帮助里列出的顺序。
var Sites = []Site{Bilibili, YouTube, Youku, TencentV, Xigua, Douyin, AcFun, Vimeo, Dailymotion, Niconico, TikTok}

// FrameHosts 是播放器所在的域名，CSP 的 frame-src 只放行这些。
var FrameHosts = []string{
	"player.bilibili.com",
	"www.youtube-nocookie.com",
	"player.youku.com",
	"v.qq.com",
	"www.ixigua.com",
	"open.douyin.com",
	"www.acfun.cn",
	"player.vimeo.com",
	"geo.dailymotion.com",
	"embed.nicovideo.jp",
	"www.tiktok.com",
}

// Video 是认出来的一个视频。
type Video struct {
	Site  Site
	ID    string // 网站自己的视频编号；直链时为空
	Page  int    // B 站的分 P，从 1 开始；0 表示第 1 P
	Start int    // 从第几秒开始放
	Hash  string // Vimeo 不公开视频链接里的密钥
	Owner string // TikTok 链接里的用户名（不带 @）
	Tall  bool   // 竖屏视频（抖音、TikTok、YouTube Shorts）
	URL   string // 规范化以后的观看地址：去掉了来源、分享人这类跟踪参数；直链时就是原地址
}

// Host 是播放前提示"会连接到哪里"用的域名。
func (v Video) Host() string {
	switch v.Site {
	case Bilibili:
		return "bilibili.com"
	case YouTube:
		return "youtube.com"
	case Youku:
		return "youku.com"
	case TencentV:
		return "v.qq.com"
	case Xigua:
		return "ixigua.com"
	case Douyin:
		return "douyin.com"
	case AcFun:
		return "acfun.cn"
	case Vimeo:
		return "vimeo.com"
	case Dailymotion:
		return "dailymotion.com"
	case Niconico:
		return "nicovideo.jp"
	case TikTok:
		return "tiktok.com"
	}
	if u, err := url.Parse(v.URL); err == nil {
		return strings.TrimPrefix(u.Hostname(), "www.")
	}
	return ""
}

// Embed 是 iframe 用的播放器地址。autoplay 为真时加上自动播放的参数：
// 只在读者点了播放以后才插入 iframe，这时让它直接开始放，不用再点一次。直链没有播放器地址，返回空。
func (v Video) Embed(autoplay bool) string {
	q := url.Values{}
	on := func(k, yes, no string) {
		if autoplay {
			q.Set(k, yes)
		} else if no != "" {
			q.Set(k, no)
		}
	}
	var base string
	switch v.Site {
	case Bilibili:
		base = "https://player.bilibili.com/player.html"
		if strings.HasPrefix(v.ID, "av") {
			q.Set("aid", v.ID[2:])
		} else {
			q.Set("bvid", v.ID)
		}
		q.Set("p", strconv.Itoa(max(v.Page, 1)))
		if v.Start > 0 {
			q.Set("t", strconv.Itoa(v.Start))
		}
		on("autoplay", "1", "0")
	case YouTube:
		base = "https://www.youtube-nocookie.com/embed/" + v.ID
		if v.Start > 0 {
			q.Set("start", strconv.Itoa(v.Start))
		}
		on("autoplay", "1", "")
	case Youku:
		base = "https://player.youku.com/embed/" + v.ID
	case TencentV:
		base = "https://v.qq.com/txp/iframe/player.html"
		q.Set("vid", v.ID)
	case Xigua:
		base = "https://www.ixigua.com/iframe/" + v.ID
		on("autoplay", "1", "0")
	case Douyin:
		base = "https://open.douyin.com/player/video"
		q.Set("vid", v.ID)
		on("autoplay", "1", "0")
	case AcFun:
		base = "https://www.acfun.cn/player/ac" + v.ID
	case Vimeo:
		base = "https://player.vimeo.com/video/" + v.ID
		if v.Hash != "" {
			q.Set("h", v.Hash)
		}
		on("autoplay", "1", "")
	case Dailymotion:
		// 旧的 www.dailymotion.com/embed/video/<id> 会跳到这里（start 换成 startTime，不认自动播放）。
		// 直接用新地址：CSP 检查跳转以后的地址，少一次跳转也少放行一个域名。
		base = "https://geo.dailymotion.com/player.html"
		q.Set("video", v.ID)
		if v.Start > 0 {
			q.Set("startTime", strconv.Itoa(v.Start))
		}
	case Niconico:
		base = "https://embed.nicovideo.jp/watch/" + v.ID
		if v.Start > 0 {
			q.Set("from", strconv.Itoa(v.Start))
		}
		on("autoplay", "1", "")
	case TikTok:
		base = "https://www.tiktok.com/player/v1/" + v.ID
		on("autoplay", "1", "")
	default:
		return ""
	}
	s := base
	if len(q) > 0 {
		s += "?" + q.Encode()
	}
	if v.Site == Vimeo && v.Start > 0 {
		s += "#t=" + strconv.Itoa(v.Start) + "s"
	}
	return s
}

var (
	reBV      = regexp.MustCompile(`^BV[0-9A-Za-z]{10}$`)
	reAV      = regexp.MustCompile(`^av[0-9]{1,12}$`)
	reYouTube = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	reYouku   = regexp.MustCompile(`^id_([A-Za-z0-9]{6,40}={0,2})\.html$`)
	reQQVid   = regexp.MustCompile(`^[A-Za-z0-9]{6,20}$`)
	reQQPage  = regexp.MustCompile(`^([A-Za-z0-9]{6,20})\.html$`)
	reDigits  = regexp.MustCompile(`^[0-9]{6,25}$`)
	reAcFun   = regexp.MustCompile(`^ac([0-9]{1,12})(?:_[0-9]+)?$`)
	reVimeoH  = regexp.MustCompile(`^[0-9a-f]{6,20}$`)
	reDM      = regexp.MustCompile(`^x[0-9a-z]{4,12}$`)
	reNico    = regexp.MustCompile(`^(?:sm|nm|so)[0-9]{1,12}$`)
	reTTUser  = regexp.MustCompile(`^@[A-Za-z0-9_.]{1,40}$`)
	reFileExt = regexp.MustCompile(`(?i)\.(mp4|m4v|webm|ogv|mov)$`)
	reHMS     = regexp.MustCompile(`^(?:([0-9]+)h)?(?:([0-9]+)m)?(?:([0-9]+)s?)?$`)
)

// Parse 认出链接是哪个网站的哪个视频。认不出来时第二个返回值为假。
func Parse(raw string) (Video, bool) {
	raw = strings.TrimSpace(raw)
	if len(raw) > 2048 {
		return Video{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return Video{}, false
	}
	if u.Port() != "" && u.Port() != "443" && u.Port() != "80" {
		return Video{}, false
	}
	host := strings.ToLower(u.Hostname())
	segs := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	q := u.Query()

	var v Video
	ok := false
	switch trimHost(host, "www.", "m.") {
	case "bilibili.com":
		v, ok = bilibili(segs, q)
	case "youtube.com", "music.youtube.com", "youtube-nocookie.com":
		v, ok = youtube(segs, q)
	case "youtu.be":
		if len(segs) == 1 && reYouTube.MatchString(segs[0]) {
			v, ok = Video{Site: YouTube, ID: segs[0], Start: seconds(q.Get("t"))}, true
		}
	case "v.youku.com", "youku.com":
		if len(segs) == 2 && (segs[0] == "v_show" || segs[0] == "video") {
			if m := reYouku.FindStringSubmatch(segs[1]); m != nil {
				v, ok = Video{Site: Youku, ID: m[1]}, true
			}
		}
	case "v.qq.com":
		v, ok = tencent(segs, q)
	case "ixigua.com":
		if len(segs) == 1 && reDigits.MatchString(segs[0]) {
			v, ok = Video{Site: Xigua, ID: segs[0]}, true
		} else if len(segs) == 2 && segs[0] == "iframe" && reDigits.MatchString(segs[1]) {
			v, ok = Video{Site: Xigua, ID: segs[1]}, true
		}
	case "douyin.com", "iesdouyin.com":
		v, ok = douyin(segs, q)
	case "acfun.cn":
		if len(segs) == 2 && segs[0] == "v" {
			if m := reAcFun.FindStringSubmatch(segs[1]); m != nil {
				v, ok = Video{Site: AcFun, ID: m[1]}, true
			}
		}
	case "vimeo.com":
		v, ok = vimeo(segs)
	case "player.vimeo.com":
		if len(segs) == 2 && segs[0] == "video" && reDigits.MatchString(segs[1]) {
			v, ok = Video{Site: Vimeo, ID: segs[1]}, true
			if h := q.Get("h"); reVimeoH.MatchString(h) {
				v.Hash = h
			}
		}
	case "dailymotion.com":
		if len(segs) >= 2 && segs[0] == "video" && reDM.MatchString(segs[1]) {
			v, ok = Video{Site: Dailymotion, ID: segs[1], Start: seconds(q.Get("start"))}, true
		}
	case "dai.ly":
		if len(segs) == 1 && reDM.MatchString(segs[0]) {
			v, ok = Video{Site: Dailymotion, ID: segs[0]}, true
		}
	case "nicovideo.jp", "sp.nicovideo.jp":
		if len(segs) == 2 && segs[0] == "watch" && reNico.MatchString(segs[1]) {
			v, ok = Video{Site: Niconico, ID: segs[1], Start: seconds(q.Get("from"))}, true
		}
	case "nico.ms":
		if len(segs) == 1 && reNico.MatchString(segs[0]) {
			v, ok = Video{Site: Niconico, ID: segs[0]}, true
		}
	case "tiktok.com":
		v, ok = tiktok(segs)
	}
	if !ok {
		// 直链只认 https：站点开了 HTTPS 时浏览器不放 http 的视频，CSP 也只放行 https。
		if u.Scheme == "https" && u.RawQuery == "" && reFileExt.MatchString(u.Path) {
			u.Fragment = ""
			return Video{Site: File, URL: u.String()}, true
		}
		return Video{}, false
	}
	v.URL = v.watchURL()
	return v, true
}

// trimHost 去掉域名前面的一个前缀，比如 www. 或 m.。
func trimHost(host string, prefixes ...string) string {
	for _, p := range prefixes {
		if s, ok := strings.CutPrefix(host, p); ok {
			return s
		}
	}
	return host
}

func bilibili(segs []string, q url.Values) (Video, bool) {
	if len(segs) < 2 || segs[0] != "video" {
		return Video{}, false
	}
	id := segs[1]
	switch {
	case reBV.MatchString(id):
	case reAV.MatchString(strings.ToLower(id)):
		id = strings.ToLower(id)
	default:
		return Video{}, false
	}
	v := Video{Site: Bilibili, ID: id, Start: seconds(q.Get("t"))}
	if p, err := strconv.Atoi(q.Get("p")); err == nil && p > 1 && p < 10000 {
		v.Page = p
	}
	return v, true
}

func youtube(segs []string, q url.Values) (Video, bool) {
	start := seconds(q.Get("t"))
	if start == 0 {
		start = seconds(q.Get("start"))
	}
	switch {
	case len(segs) == 1 && segs[0] == "watch" && reYouTube.MatchString(q.Get("v")):
		return Video{Site: YouTube, ID: q.Get("v"), Start: start}, true
	case len(segs) == 2 && segs[0] == "shorts" && reYouTube.MatchString(segs[1]):
		return Video{Site: YouTube, ID: segs[1], Tall: true}, true
	case len(segs) == 2 && (segs[0] == "live" || segs[0] == "embed" || segs[0] == "v") && reYouTube.MatchString(segs[1]):
		return Video{Site: YouTube, ID: segs[1], Start: start}, true
	}
	return Video{}, false
}

func tencent(segs []string, q url.Values) (Video, bool) {
	// v.qq.com/x/page/<vid>.html、v.qq.com/x/cover/<cid>/<vid>.html、v.qq.com/x/cover/<cid>.html?vid=<vid>
	if vid := q.Get("vid"); reQQVid.MatchString(vid) {
		return Video{Site: TencentV, ID: vid}, true
	}
	if len(segs) >= 3 && segs[0] == "x" && (segs[1] == "page" || segs[1] == "cover") {
		if m := reQQPage.FindStringSubmatch(segs[len(segs)-1]); m != nil && (segs[1] == "page" || len(segs) == 4) {
			return Video{Site: TencentV, ID: m[1]}, true
		}
	}
	return Video{}, false
}

func douyin(segs []string, q url.Values) (Video, bool) {
	// www.douyin.com/video/<id>；在个人主页、搜索页里点开的视频是 ?modal_id=<id>
	if len(segs) == 2 && segs[0] == "video" && reDigits.MatchString(segs[1]) {
		return Video{Site: Douyin, ID: segs[1], Tall: true}, true
	}
	if len(segs) == 3 && segs[0] == "share" && segs[1] == "video" && reDigits.MatchString(segs[2]) {
		return Video{Site: Douyin, ID: segs[2], Tall: true}, true
	}
	if id := q.Get("modal_id"); reDigits.MatchString(id) {
		return Video{Site: Douyin, ID: id, Tall: true}, true
	}
	return Video{}, false
}

func vimeo(segs []string) (Video, bool) {
	// vimeo.com/<id>、vimeo.com/<id>/<hash>、vimeo.com/channels/<名字>/<id>
	if len(segs) >= 1 && reDigits.MatchString(segs[0]) {
		v := Video{Site: Vimeo, ID: segs[0]}
		if len(segs) == 2 && reVimeoH.MatchString(segs[1]) {
			v.Hash = segs[1]
		} else if len(segs) > 1 {
			return Video{}, false
		}
		return v, true
	}
	if len(segs) == 3 && segs[0] == "channels" && reDigits.MatchString(segs[2]) {
		return Video{Site: Vimeo, ID: segs[2]}, true
	}
	return Video{}, false
}

func tiktok(segs []string) (Video, bool) {
	// www.tiktok.com/@<用户>/video/<id>
	if len(segs) == 3 && reTTUser.MatchString(segs[0]) && segs[1] == "video" && reDigits.MatchString(segs[2]) {
		return Video{Site: TikTok, ID: segs[2], Owner: segs[0][1:], Tall: true}, true
	}
	if len(segs) == 3 && segs[0] == "embed" && segs[1] == "v2" && reDigits.MatchString(segs[2]) {
		return Video{Site: TikTok, ID: segs[2], Tall: true}, true
	}
	if len(segs) == 3 && segs[0] == "player" && segs[1] == "v1" && reDigits.MatchString(segs[2]) {
		return Video{Site: TikTok, ID: segs[2], Tall: true}, true
	}
	return Video{}, false
}

// watchURL 是规范化以后的观看地址，只带视频编号、分 P 和开始时间。
func (v Video) watchURL() string {
	t := ""
	switch v.Site {
	case Bilibili:
		q := url.Values{}
		if v.Page > 1 {
			q.Set("p", strconv.Itoa(v.Page))
		}
		if v.Start > 0 {
			q.Set("t", strconv.Itoa(v.Start))
		}
		s := "https://www.bilibili.com/video/" + v.ID
		if len(q) > 0 {
			s += "?" + q.Encode()
		}
		return s
	case YouTube:
		if v.Tall {
			return "https://www.youtube.com/shorts/" + v.ID
		}
		if v.Start > 0 {
			t = "&t=" + strconv.Itoa(v.Start) + "s"
		}
		return "https://www.youtube.com/watch?v=" + v.ID + t
	case Youku:
		return "https://v.youku.com/v_show/id_" + v.ID + ".html"
	case TencentV:
		return "https://v.qq.com/x/page/" + v.ID + ".html"
	case Xigua:
		return "https://www.ixigua.com/" + v.ID
	case Douyin:
		return "https://www.douyin.com/video/" + v.ID
	case AcFun:
		return "https://www.acfun.cn/v/ac" + v.ID
	case Vimeo:
		s := "https://vimeo.com/" + v.ID
		if v.Hash != "" {
			s += "/" + v.Hash
		}
		if v.Start > 0 {
			s += "#t=" + strconv.Itoa(v.Start) + "s"
		}
		return s
	case Dailymotion:
		if v.Start > 0 {
			t = "?start=" + strconv.Itoa(v.Start)
		}
		return "https://www.dailymotion.com/video/" + v.ID + t
	case Niconico:
		if v.Start > 0 {
			t = "?from=" + strconv.Itoa(v.Start)
		}
		return "https://www.nicovideo.jp/watch/" + v.ID + t
	case TikTok:
		if v.Owner != "" {
			return "https://www.tiktok.com/@" + v.Owner + "/video/" + v.ID
		}
		return "https://www.tiktok.com/embed/v2/" + v.ID
	}
	return v.URL
}

// seconds 把开始时间换成秒："90"、"90s"、"1m30s"、"1h2m3s" 都认；认不出来时是 0。最多 24 小时。
func seconds(s string) int {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return 0
	}
	if i := strings.IndexByte(s, '.'); i >= 0 { // B 站有时写成 t=12.5
		s = s[:i]
	}
	m := reHMS.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	n := 0
	for i, mul := range []int{3600, 60, 1} {
		if m[i+1] == "" {
			continue
		}
		x, err := strconv.Atoi(m[i+1])
		if err != nil || x > 86400 {
			return 0
		}
		n += x * mul
	}
	return min(n, 86400)
}
