package web_test

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/video"
)

// fakeSites 假装是视频网站：B 站接口和图片、YouTube 的图片。不连外网。
type fakeSites struct {
	mu       sync.Mutex
	biliDown bool // B 站接口返回 412（被限流），以后再试
	hits     []string
}

func (f *fakeSites) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.hits = append(f.hits, r.URL.Host+r.URL.Path)
	down := f.biliDown
	f.mu.Unlock()
	rec := httptest.NewRecorder()
	switch r.URL.Host + r.URL.Path {
	case "api.bilibili.com/x/web-interface/view":
		if down {
			rec.WriteHeader(http.StatusPreconditionFailed)
			break
		}
		fmt.Fprint(rec, `{"code":0,"data":{"title":"猫 & 狗 <第一集>","owner":{"name":"喵喵放映室"},"pic":"http://i0.hdslb.com/bfs/archive/cover.jpg","duration":125,"pages":[{"duration":125}]}}`)
	case "i0.hdslb.com/bfs/archive/cover.jpg", "i.ytimg.com/vi/aqz-KE-bpKQ/maxresdefault.jpg":
		rec.Header().Set("Content-Type", "image/jpeg")
		rec.Write(testCover(1920, 1080))
	default:
		rec.WriteHeader(http.StatusNotFound)
	}
	return rec.Result(), nil
}

func (f *fakeSites) setBiliDown(v bool) {
	f.mu.Lock()
	f.biliDown = v
	f.mu.Unlock()
}

func testCover(w, h int) []byte {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			m.Set(x, y, color.RGBA{uint8(x * 255 / w), 90, uint8(y * 255 / h), 255})
		}
	}
	var b bytes.Buffer
	_ = jpeg.Encode(&b, m, &jpeg.Options{Quality: 80})
	return b.Bytes()
}

// waitThread 等到 ok 对主题成立（后台抓封面是异步的），最多 30 秒：
// race 模式下缩图很慢，5 秒常常不够；正常时一秒多就成立，不会真等这么久。
func waitThread(t *testing.T, e *env, id int, ok func(*ent.Thread) bool) *ent.Thread {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		th, err := e.svc.Thread(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if ok(th) {
			return th
		}
		if time.Now().After(deadline) {
			t.Fatalf("等不到主题 %d 的封面：%+v", id, th)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestVideoCovers(t *testing.T) {
	e := newEnvArgs(t, "--video-covers=true")
	sites := &fakeSites{}
	e.web.SetVideoFetcher(&video.Fetcher{Client: &http.Client{Transport: sites}})
	ctx := context.Background()
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	boards, _ := e.svc.Boards(ctx)
	board := strconv.Itoa(boards[0].ID)

	// 发了 B 站视频帖：后台抓到封面，缩成大小两张存在上传目录里，记下时长、标题和 UP 主。
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"有封面的视频"}, "body": {"https://www.bilibili.com/video/BV1GJ411x7h7"}}, nil)
	expect(t, res, 200)
	threadPath := res.Request.URL.Path
	id, _ := strconv.Atoi(strings.TrimPrefix(threadPath, "/t/"))
	th := waitThread(t, e, id, func(th *ent.Thread) bool { return th.VideoCoverFor != "" })
	if !strings.HasPrefix(th.VideoCover, "/uploads/") || !strings.HasPrefix(th.VideoThumb, "/uploads/") || th.VideoCover == th.VideoThumb || th.VideoDuration != 125 {
		t.Fatalf("封面 %q 小图 %q 时长 %d", th.VideoCover, th.VideoThumb, th.VideoDuration)
	}
	if th.VideoTitle != "猫 & 狗 <第一集>" || th.VideoAuthor != "喵喵放映室" {
		t.Fatalf("标题 %q UP 主 %q", th.VideoTitle, th.VideoAuthor)
	}
	for path, w := range map[string]int{th.VideoCover: 1280, th.VideoThumb: 480} {
		res, body := e.do(alice, "GET", path, nil, nil)
		expect(t, res, 200)
		if ct := res.Header.Get("Content-Type"); ct != "image/jpeg" {
			t.Fatalf("%s 的类型是 %s", path, ct)
		}
		cfg, err := jpeg.DecodeConfig(strings.NewReader(body))
		if err != nil || cfg.Width != w || cfg.Height != w*9/16 {
			t.Fatalf("%s：%v %d×%d，要 %d 宽", path, err, cfg.Width, cfg.Height, w)
		}
	}

	// 四种风格的列表里都有封面小图和时长；帖子页大播放器铺着封面，下面的信息栏写着标题、UP 主和时长。
	thumb := `<a class="v-thumb" href="` + threadPath + `" tabindex="-1" aria-hidden="true"><img src="` + th.VideoThumb + `" alt="" loading="lazy" decoding="async"> <span class="v-dur">2:05</span></a>`
	for _, skin := range []string{"muse", "tide", "nano", "clean"} {
		_, html := e.do(alice, "GET", "/skin/"+skin+"?next=/", nil, nil)
		if !strings.Contains(html, thumb) || !strings.Contains(html, "has-cover") {
			t.Fatalf("%s 风格的列表里应有封面小图", skin)
		}
	}
	_, html := e.do(alice, "GET", threadPath, nil, nil)
	if !strings.Contains(html, `<figure class="video-hero tv-bilibili"><div class="vh-stage"><figure class="video" data-site="bilibili">`) ||
		!strings.Contains(html, `<img class="video-poster" src="`+th.VideoCover+`" alt="" decoding="async"><span class="video-play" aria-hidden="true"></span><span class="video-host">bilibili.com</span></a></figure></div><figcaption class="vh-bar">`) {
		t.Fatal("帖子页大播放器应该铺着封面，下面是信息栏")
	}
	for _, want := range []string{
		`<p class="vh-title" title="猫 &amp; 狗 &lt;第一集&gt;">猫 &amp; 狗 &lt;第一集&gt;</p>`,
		`<span class="vh-site">哔哩哔哩</span>`,
		`<span class="vh-author">喵喵放映室</span>`,
		`<span class="vh-dur"><span class="sr-only">时长</span>2:05</span>`,
		`<a class="vh-open" href="https://www.bilibili.com/video/BV1GJ411x7h7" target="_blank" rel="nofollow ugc noopener">前往哔哩哔哩观看`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("信息栏里缺 %s", want)
		}
	}
	if strings.Contains(html, "video-hero-bg") {
		t.Fatal("横屏视频不用模糊底")
	}

	// 改 1 楼换成优酷：旧封面清掉；优酷不抓封面，记下"拿不到"，列表里只剩视频标记。
	posts, _ := e.svc.Posts(ctx, th, 1)
	opPath := "/p/" + strconv.Itoa(posts[0].ID)
	youku := "https://v.youku.com/v_show/id_XNTk2MzQ4NDY0OA==.html"
	res, html = e.do(alice, "POST", opPath+"/edit", url.Values{"title": {"有封面的视频"}, "body": {youku}}, nil)
	expect(t, res, 200)
	th = waitThread(t, e, id, func(th *ent.Thread) bool { return th.VideoCoverFor == th.VideoURL })
	if th.VideoCover != "" || th.VideoThumb != "" || th.VideoDuration != 0 || th.VideoTitle != "" || th.VideoAuthor != "" || !strings.Contains(th.VideoURL, "youku") {
		t.Fatalf("换成优酷以后：%+v", th)
	}
	if strings.Contains(html, "video-poster") || strings.Contains(html, "vh-title") || strings.Contains(html, "vh-author") || strings.Contains(html, "vh-dur") {
		t.Fatal("换了视频以后不该还铺着旧封面、写着旧标题")
	}
	if !strings.Contains(html, `<span class="vh-site">优酷</span>`) || !strings.Contains(html, `>前往优酷观看`) {
		t.Fatal("拿不到标题时信息栏只写网站名")
	}
	_, html = e.do(alice, "GET", "/", nil, nil)
	if strings.Contains(html, "v-thumb") || !strings.Contains(html, "tv-youku") {
		t.Fatal("优酷视频帖的列表应只有标记，没有封面")
	}

	// B 站被限流：先不记，补抓时（启动和每小时）再试，抓到了就有封面。
	sites.setBiliDown(true)
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"限流的时候发的"}, "body": {"https://www.bilibili.com/video/BV1xx411c7mD"}}, nil)
	expect(t, res, 200)
	id2, _ := strconv.Atoi(strings.TrimPrefix(res.Request.URL.Path, "/t/"))
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	e.web.WaitCovers(wctx)
	cancel()
	if th2, _ := e.svc.Thread(ctx, id2); th2.VideoCoverFor != "" || th2.VideoCover != "" {
		t.Fatalf("限流的时候不该记下结果：%+v", th2)
	}
	todo, err := e.svc.CoverTodo(ctx, 10)
	if err != nil || len(todo) != 1 || todo[0].ID != id2 {
		t.Fatalf("要补抓的应该只有 %d：%v %v", id2, todo, err)
	}
	sites.setBiliDown(false)
	bctx, stop := context.WithCancel(ctx)
	defer stop()
	e.web.StartBackground(bctx)
	th2 := waitThread(t, e, id2, func(th *ent.Thread) bool { return th.VideoThumb != "" })
	if th2.VideoCoverFor != th2.VideoURL {
		t.Fatalf("补抓以后 %+v", th2)
	}
	wctx, cancel = context.WithTimeout(ctx, 5*time.Second)
	e.web.WaitCovers(wctx)
	cancel()
}

// 竖屏视频的帖子页：封面放大模糊以后铺在两边。
func TestVideoCoverTall(t *testing.T) {
	e := newEnvArgs(t, "--video-covers=true")
	ctx := context.Background()
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	boards, _ := e.svc.Boards(ctx)
	// TikTok 的封面：oEmbed 给图片地址，图片是竖的。
	mux := http.NewServeMux()
	mux.HandleFunc("www.tiktok.com/oembed", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"title":"scout 的一天","author_name":"Scout","thumbnail_url":"https://p16-sign.tiktokcdn-us.com/cover.jpeg"}`)
	})
	mux.HandleFunc("p16-sign.tiktokcdn-us.com/cover.jpeg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(testCover(720, 1280))
	})
	rt := roundTrip(func(r *http.Request) (*http.Response, error) {
		r.Host = r.URL.Host
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec.Result(), nil
	})
	e.web.SetVideoFetcher(&video.Fetcher{Client: &http.Client{Transport: rt}})
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"竖屏"}, "body": {"https://www.tiktok.com/@scout2015/video/6718335390845095173"}}, nil)
	expect(t, res, 200)
	id, _ := strconv.Atoi(strings.TrimPrefix(res.Request.URL.Path, "/t/"))
	th := waitThread(t, e, id, func(th *ent.Thread) bool { return th.VideoCover != "" })
	if th.VideoDuration != 0 {
		t.Fatalf("TikTok 不知道时长：%d", th.VideoDuration)
	}
	_, body := e.do(alice, "GET", th.VideoThumb, nil, nil)
	if cfg, err := jpeg.DecodeConfig(strings.NewReader(body)); err != nil || cfg.Width != 270 || cfg.Height != 480 {
		t.Fatalf("竖的小图：%v %+v", err, cfg)
	}
	_, html := e.do(alice, "GET", res.Request.URL.Path, nil, nil)
	if !strings.Contains(html, `<figure class="video-hero tv-tiktok video-hero-tall"><div class="vh-stage"><img class="video-hero-bg" src="`+th.VideoCover+`" alt="" aria-hidden="true" decoding="async">`) {
		t.Fatal("竖屏视频两边应铺着模糊的封面")
	}
	// 不知道时长：信息栏里不写时长。
	if !strings.Contains(html, `<span class="vh-author">Scout</span>`) || strings.Contains(html, "vh-dur") {
		t.Fatal("TikTok 的信息栏应有作者、没有时长")
	}
	// 不知道时长：列表小图角上是播放三角。
	_, html = e.do(alice, "GET", "/", nil, nil)
	if !strings.Contains(html, `<span class="v-dur v-dur-play">`) {
		t.Fatal("不知道时长时角上应是播放三角")
	}
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	e.web.WaitCovers(wctx)
	cancel()
}

// 网站回答了标题和作者，但没给图片：记下"没有封面"，信息栏里照样写着标题和作者。
func TestVideoTitleWithoutCover(t *testing.T) {
	e := newEnvArgs(t, "--video-covers=true")
	ctx := context.Background()
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	boards, _ := e.svc.Boards(ctx)
	rt := roundTrip(func(r *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		if r.URL.Host+r.URL.Path == "www.tiktok.com/oembed" {
			fmt.Fprint(rec, `{"title":"没有封面的视频","author_name":"Scout"}`)
		} else {
			rec.WriteHeader(http.StatusNotFound)
		}
		return rec.Result(), nil
	})
	e.web.SetVideoFetcher(&video.Fetcher{Client: &http.Client{Transport: rt}})
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"只有标题"}, "body": {"https://www.tiktok.com/@scout2015/video/6718335390845095173"}}, nil)
	expect(t, res, 200)
	id, _ := strconv.Atoi(strings.TrimPrefix(res.Request.URL.Path, "/t/"))
	th := waitThread(t, e, id, func(th *ent.Thread) bool { return th.VideoCoverFor != "" })
	if th.VideoCover != "" || th.VideoThumb != "" || th.VideoTitle != "没有封面的视频" || th.VideoAuthor != "Scout" {
		t.Fatalf("%+v", th)
	}
	_, html := e.do(alice, "GET", res.Request.URL.Path, nil, nil)
	if strings.Contains(html, "video-poster") || !strings.Contains(html, `<p class="vh-title" title="没有封面的视频">没有封面的视频</p>`) || !strings.Contains(html, `<span class="vh-author">Scout</span>`) {
		t.Fatal("没有封面时信息栏也该写着标题和作者")
	}
	wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	e.web.WaitCovers(wctx)
	cancel()
}

// 关掉抓封面（测试默认就是关的）：发视频帖不连视频网站。
func TestVideoCoversOff(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	boards, _ := e.svc.Boards(ctx)
	res, _ := e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"不抓"}, "body": {"https://youtu.be/aqz-KE-bpKQ"}}, nil)
	expect(t, res, 200)
	id, _ := strconv.Atoi(strings.TrimPrefix(res.Request.URL.Path, "/t/"))
	time.Sleep(50 * time.Millisecond)
	if th, _ := e.svc.Thread(ctx, id); th.VideoCoverFor != "" || th.VideoCover != "" {
		t.Fatalf("关掉以后不该抓：%+v", th)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
