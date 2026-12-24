package video

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeWeb 把请求按 "主机/路径" 交给处理函数，不连外网。记下请求过的地址。
type fakeWeb struct {
	mux  *http.ServeMux
	mu   sync.Mutex
	hits []string
}

func newFakeWeb() *fakeWeb { return &fakeWeb{mux: http.NewServeMux()} }

func (w *fakeWeb) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	w.hits = append(w.hits, r.URL.String())
	w.mu.Unlock()
	r.Host = r.URL.Host
	rec := httptest.NewRecorder()
	w.mux.ServeHTTP(rec, r)
	return rec.Result(), nil
}

func (w *fakeWeb) fetcher() *Fetcher {
	return &Fetcher{Client: &http.Client{Transport: w}, UserAgent: "test"}
}

var jpegBytes = []byte("\xff\xd8\xff\xe0fake-jpeg")

func image(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(body)
	}
}

func text(ct, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", ct)
		fmt.Fprint(w, body)
	}
}

func mustParse(t *testing.T, raw string) Video {
	t.Helper()
	v, ok := Parse(raw)
	if !ok {
		t.Fatalf("Parse(%q) 失败", raw)
	}
	return v
}

func TestCoverBilibili(t *testing.T) {
	web := newFakeWeb()
	web.mux.HandleFunc("api.bilibili.com/x/web-interface/view", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("bvid") != "BV1GJ411x7h7" {
			t.Errorf("bvid = %q", r.URL.Query().Get("bvid"))
		}
		if r.Header.Get("User-Agent") != "test" {
			t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
		text("application/json", `{"code":0,"data":{"title":"  一个\n视频\u200b  ","owner":{"name":"UP 主"},"pic":"http://i2.hdslb.com/bfs/archive/a.jpg","duration":300,"pages":[{"duration":100},{"duration":200}]}}`)(w, r)
	})
	web.mux.HandleFunc("i2.hdslb.com/bfs/archive/a.jpg", image(jpegBytes))

	c, err := web.fetcher().Fetch(context.Background(), mustParse(t, "https://www.bilibili.com/video/BV1GJ411x7h7?p=2"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(c.Image, jpegBytes) || c.Duration != 200 {
		t.Fatalf("封面 %q，时长 %d；要第 2 P 的时长 200", c.Image, c.Duration)
	}
	// 标题里的换行、看不见的字符整理掉。
	if c.Title != "一个 视频" || c.Author != "UP 主" {
		t.Fatalf("标题 %q，作者 %q", c.Title, c.Author)
	}
	// 接口给的是 http://，下载时换成了 https://。
	if got := web.hits[len(web.hits)-1]; got != "https://i2.hdslb.com/bfs/archive/a.jpg" {
		t.Fatalf("下载了 %s", got)
	}
}

func TestCoverBilibiliCodes(t *testing.T) {
	for _, tc := range []struct {
		body      string
		permanent bool
	}{
		{`{"code":-404,"message":"啥都木有"}`, true},
		{`{"code":62002,"message":"稿件不可见"}`, true},
		{`{"code":-412,"message":"请求被拦截"}`, false},
		{`<html>412</html>`, false},
	} {
		web := newFakeWeb()
		web.mux.HandleFunc("api.bilibili.com/x/web-interface/view", text("application/json", tc.body))
		_, err := web.fetcher().Fetch(context.Background(), mustParse(t, "https://www.bilibili.com/video/BV1GJ411x7h7"))
		if err == nil || errors.Is(err, ErrNoCover) != tc.permanent {
			t.Errorf("%s：err = %v，要 permanent=%v", tc.body, err, tc.permanent)
		}
	}
}

// 媒体类型不分大小写："Image/JPEG" 也是图片。
func TestCoverContentTypeCase(t *testing.T) {
	web := newFakeWeb()
	web.mux.HandleFunc("i.ytimg.com/vi/aqz-KE-bpKQ/maxresdefault.jpg", text("Image/JPEG", string(jpegBytes)))
	c, err := web.fetcher().Fetch(context.Background(), mustParse(t, "https://youtu.be/aqz-KE-bpKQ"))
	if err != nil || !bytes.Equal(c.Image, jpegBytes) {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestCoverYouTubeFallback(t *testing.T) {
	web := newFakeWeb()
	web.mux.HandleFunc("www.youtube.com/oembed", func(w http.ResponseWriter, r *http.Request) {
		if u := r.URL.Query().Get("url"); u != "https://www.youtube.com/watch?v=aqz-KE-bpKQ" {
			t.Errorf("YouTube oEmbed url = %q", u)
		}
		text("application/json", `{"title":"Big Buck Bunny 60fps 4K","author_name":"Blender"}`)(w, r)
	})
	// maxresdefault 没有（YouTube 这时返回 404），hq720 也没有，用 mqdefault。
	web.mux.HandleFunc("i.ytimg.com/vi/aqz-KE-bpKQ/mqdefault.jpg", image(jpegBytes))
	c, err := web.fetcher().Fetch(context.Background(), mustParse(t, "https://youtu.be/aqz-KE-bpKQ"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(c.Image, jpegBytes) || c.Duration != 0 || c.Title != "Big Buck Bunny 60fps 4K" || c.Author != "Blender" {
		t.Fatalf("封面 %q，时长 %d，标题 %q，作者 %q", c.Image, c.Duration, c.Title, c.Author)
	}
	want := []string{
		"https://www.youtube.com/oembed?format=json&url=https%3A%2F%2Fwww.youtube.com%2Fwatch%3Fv%3Daqz-KE-bpKQ",
		"https://i.ytimg.com/vi/aqz-KE-bpKQ/maxresdefault.jpg",
		"https://i.ytimg.com/vi/aqz-KE-bpKQ/hq720.jpg",
		"https://i.ytimg.com/vi/aqz-KE-bpKQ/mqdefault.jpg",
	}
	if strings.Join(web.hits, " ") != strings.Join(want, " ") {
		t.Fatalf("请求了 %v", web.hits)
	}

	// 三个尺寸都没有：视频不在了，以后也拿不到。oEmbed 问不到不影响。
	empty := newFakeWeb()
	if c, err := empty.fetcher().Fetch(context.Background(), mustParse(t, "https://youtu.be/aqz-KE-bpKQ")); !errors.Is(err, ErrNoCover) || c == nil || c.Image != nil || c.Title != "" {
		t.Fatalf("err = %v，要 ErrNoCover：%+v", err, c)
	}
	// 没有图片，但 oEmbed 回答了标题：标题和作者照样给出来。
	noPic := newFakeWeb()
	noPic.mux.HandleFunc("www.youtube.com/oembed", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"title":"只有标题","author_name":"某人"}`)
	})
	if c, err := noPic.fetcher().Fetch(context.Background(), mustParse(t, "https://youtu.be/aqz-KE-bpKQ")); !errors.Is(err, ErrNoCover) || c == nil || c.Image != nil || c.Title != "只有标题" || c.Author != "某人" {
		t.Fatalf("err = %v：%+v", err, c)
	}

	// 图片主机出错（5xx）不再试后面的尺寸，以后再试。
	broken := newFakeWeb()
	broken.mux.HandleFunc("i.ytimg.com/", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	_, err = broken.fetcher().Fetch(context.Background(), mustParse(t, "https://youtu.be/aqz-KE-bpKQ"))
	if err == nil || errors.Is(err, ErrNoCover) || len(broken.hits) != 2 { // oEmbed 一次，图片一次
		t.Fatalf("err = %v，请求了 %v", err, broken.hits)
	}
}

func TestCoverOtherSites(t *testing.T) {
	web := newFakeWeb()
	web.mux.HandleFunc("vimeo.com/api/oembed.json", func(w http.ResponseWriter, r *http.Request) {
		if u := r.URL.Query().Get("url"); u != "https://vimeo.com/76979871/abc123" {
			t.Errorf("Vimeo oEmbed url = %q", u)
		}
		text("application/json", `{"title":"Vimeo 短片","author_name":"导演","thumbnail_url":"https://i.vimeocdn.com/video/452001751-8216e0-d_640","duration":62}`)(w, r)
	})
	web.mux.HandleFunc("i.vimeocdn.com/video/452001751-8216e0-d_1280", image(jpegBytes))

	web.mux.HandleFunc("api.dailymotion.com/video/x8abc12", func(w http.ResponseWriter, r *http.Request) {
		if f := r.URL.Query().Get("fields"); !strings.Contains(f, "thumbnail_720_url") {
			t.Errorf("Dailymotion fields = %q", f)
		}
		text("application/json", `{"thumbnail_720_url":"https://s2.dmcdn.net/v/abc/x720","duration":95,"title":"DM 视频","owner.screenname":"频道"}`)(w, r)
	})
	web.mux.HandleFunc("s2.dmcdn.net/v/abc/x720", image(jpegBytes))

	web.mux.HandleFunc("ext.nicovideo.jp/api/getthumbinfo/sm9", text("text/xml", `<?xml version="1.0" encoding="UTF-8"?>
<nicovideo_thumb_response status="ok"><thumb><video_id>sm9</video_id><title>新・豪血寺一族 -煩悩解放 - レッツゴー！陰陽師</title><thumbnail_url>https://nicovideo.cdn.nimg.jp/thumbnails/9/9</thumbnail_url><length>5:19</length><user_nickname>中の</user_nickname></thumb></nicovideo_thumb_response>`))
	web.mux.HandleFunc("nicovideo.cdn.nimg.jp/thumbnails/9/9.M", image(jpegBytes)) // 没有 .L 大图

	web.mux.HandleFunc("www.tiktok.com/oembed", func(w http.ResponseWriter, r *http.Request) {
		if u := r.URL.Query().Get("url"); u != "https://www.tiktok.com/@scout2015/video/6718335390845095173" {
			t.Errorf("TikTok oEmbed url = %q", u)
		}
		text("application/json", `{"title":"抖一抖","author_name":"Scout","thumbnail_url":"https://p16-sign-va.tiktokcdn.com/obj/cover.jpeg?x-expires=1"}`)(w, r)
	})
	web.mux.HandleFunc("p16-sign-va.tiktokcdn.com/obj/cover.jpeg", image(jpegBytes))

	web.mux.HandleFunc("www.acfun.cn/v/ac49088862", text("text/html", `<script>window.pageInfo = window.videoInfo = {"currentVideoInfo":{"title":"分 P 的名字"},"title":"和你恋爱的条件是？","coverUrl":"https:\/\/tx-free-imgs.acfun.cn\/newUpload\/1_9c.jpeg?imageslim","durationMillis":49041,"user":{"id":"1","name":"巫小萤"}};\nwindow.other = {"title":"别的"};</script>`))
	web.mux.HandleFunc("tx-free-imgs.acfun.cn/newUpload/1_9c.jpeg", image(jpegBytes))

	for _, tc := range []struct {
		link          string
		dur           int
		title, author string
	}{
		{"https://vimeo.com/76979871/abc123", 62, "Vimeo 短片", "导演"},
		{"https://www.dailymotion.com/video/x8abc12", 95, "DM 视频", "频道"},
		{"https://www.nicovideo.jp/watch/sm9", 319, "新・豪血寺一族 -煩悩解放 - レッツゴー！陰陽師", "中の"},
		{"https://www.tiktok.com/@scout2015/video/6718335390845095173", 0, "抖一抖", "Scout"},
		{"https://www.acfun.cn/v/ac49088862", 49, "和你恋爱的条件是？", "巫小萤"},
	} {
		c, err := web.fetcher().Fetch(context.Background(), mustParse(t, tc.link))
		if err != nil {
			t.Errorf("%s：%v", tc.link, err)
			continue
		}
		if !bytes.Equal(c.Image, jpegBytes) || c.Duration != tc.dur || c.Title != tc.title || c.Author != tc.author {
			t.Errorf("%s：封面 %q，时长 %d，标题 %q，作者 %q；要 %d %q %q", tc.link, c.Image, c.Duration, c.Title, c.Author, tc.dur, tc.title, tc.author)
		}
	}
}

func TestCoverNiconicoDeleted(t *testing.T) {
	web := newFakeWeb()
	web.mux.HandleFunc("ext.nicovideo.jp/api/getthumbinfo/sm1", text("text/xml", `<nicovideo_thumb_response status="fail"><error><code>DELETED</code></error></nicovideo_thumb_response>`))
	if _, err := web.fetcher().Fetch(context.Background(), mustParse(t, "https://www.nicovideo.jp/watch/sm1")); !errors.Is(err, ErrNoCover) {
		t.Fatalf("err = %v，要 ErrNoCover", err)
	}
}

// 接口返回的封面地址指向别的主机（内网、别的网站）时不去下载。
func TestCoverForeignImageHost(t *testing.T) {
	for _, pic := range []string{
		"https://127.0.0.1/a.jpg",
		"https://169.254.169.254/latest/meta-data",
		"https://evil.example/a.jpg",
		"https://hdslb.com.evil.example/a.jpg",
		"https://i0.hdslb.com:8443/a.jpg",
		"https://user@i0.hdslb.com/a.jpg",
		"ftp://i0.hdslb.com/a.jpg",
	} {
		web := newFakeWeb()
		web.mux.HandleFunc("api.bilibili.com/x/web-interface/view", text("application/json", `{"code":0,"data":{"pic":"`+pic+`"}}`))
		_, err := web.fetcher().Fetch(context.Background(), mustParse(t, "https://www.bilibili.com/video/BV1GJ411x7h7"))
		if !errors.Is(err, ErrNoCover) {
			t.Errorf("%s：err = %v，要 ErrNoCover", pic, err)
		}
		if len(web.hits) != 1 {
			t.Errorf("%s：请求了 %v，只应该请求接口", pic, web.hits)
		}
	}
}

// 图片主机跳转到别的主机时不跟过去。
func TestCoverRedirect(t *testing.T) {
	web := newFakeWeb()
	web.mux.HandleFunc("i.ytimg.com/vi/aqz-KE-bpKQ/maxresdefault.jpg", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example/x.jpg", http.StatusFound)
	})
	web.mux.HandleFunc("i.ytimg.com/vi/aqz-KE-bpKQ/hq720.jpg", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://i.ytimg.com/vi/aqz-KE-bpKQ/mqdefault.jpg", http.StatusFound)
	})
	web.mux.HandleFunc("i.ytimg.com/vi/aqz-KE-bpKQ/mqdefault.jpg", image(jpegBytes))
	c, err := web.fetcher().Fetch(context.Background(), mustParse(t, "https://youtu.be/aqz-KE-bpKQ"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(c.Image, jpegBytes) {
		t.Fatalf("封面 %q", c.Image)
	}
	for _, h := range web.hits {
		if strings.Contains(h, "evil.example") {
			t.Fatalf("跟着跳转去了 %s", h)
		}
	}
}

func TestCoverLimits(t *testing.T) {
	web := newFakeWeb()
	web.mux.HandleFunc("i.ytimg.com/vi/aqz-KE-bpKQ/maxresdefault.jpg", image(bytes.Repeat([]byte{0xff}, 2048)))
	web.mux.HandleFunc("i.ytimg.com/vi/aqz-KE-bpKQ/hq720.jpg", text("text/html", "<html>not an image</html>"))
	f := web.fetcher()
	f.MaxBytes = 1024
	if _, err := f.Fetch(context.Background(), mustParse(t, "https://youtu.be/aqz-KE-bpKQ")); !errors.Is(err, ErrNoCover) {
		t.Fatalf("err = %v，要 ErrNoCover（太大、不是图片、没有）", err)
	}
}

func TestCoverUnsupported(t *testing.T) {
	web := newFakeWeb()
	for _, link := range []string{
		"https://v.youku.com/v_show/id_XNTk2MzQ4NDY0OA==.html",
		"https://v.qq.com/x/page/m0912k7v2vb.html",
		"https://www.douyin.com/video/7301234567890123456",
		"https://example.com/a.mp4",
	} {
		v := mustParse(t, link)
		if CoverSupported(v.Site) {
			t.Errorf("%s：不应该抓封面", link)
		}
		if _, err := web.fetcher().Fetch(context.Background(), v); !errors.Is(err, ErrNoCover) {
			t.Errorf("%s：err = %v", link, err)
		}
	}
	if len(web.hits) != 0 {
		t.Fatalf("不支持的网站也发了请求：%v", web.hits)
	}
}

func TestClockAndFormat(t *testing.T) {
	for in, want := range map[string]int{"5:19": 319, "1:02:03": 3723, "0:07": 7, "": 0, "abc": 0, "1:2:3:4": 0} {
		if got := clock(in); got != want {
			t.Errorf("clock(%q) = %d，要 %d", in, got, want)
		}
	}
	for in, want := range map[int]string{0: "", 7: "0:07", 319: "5:19", 3723: "1:02:03", 36000: "10:00:00"} {
		if got := FormatDuration(in); got != want {
			t.Errorf("FormatDuration(%d) = %q，要 %q", in, got, want)
		}
	}
}

func TestCleanText(t *testing.T) {
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"  a  b\tc\n", 10, "a b c"},
		{"零\u200b宽\u202e反转\x00", 10, "零宽反转"},
		{"一二三四五六", 4, "一二三四…"},
		{"ab cd ef", 5, "ab cd…"},
		{"", 5, ""},
	} {
		if got := CleanText(tc.in, tc.n); got != tc.want {
			t.Errorf("CleanText(%q, %d) = %q，要 %q", tc.in, tc.n, got, tc.want)
		}
	}
}
