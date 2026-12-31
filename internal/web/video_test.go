package web_test

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestVideoThread(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-1"}}, nil)
	boards, _ := e.svc.Boards(ctx)
	board := strconv.Itoa(boards[0].ID)

	// 1 楼里单独一行的 B 站链接：成了视频帖，分享参数去掉。
	res, html := e.do(alice, "POST", "/new", url.Values{
		"board": {board}, "title": {"一个视频"},
		"body": {"先说两句\nhttps://www.bilibili.com/video/BV1GJ411x7h7?spm_id_from=333.1007&vd_source=abc\n后面的介绍"},
	}, nil)
	expect(t, res, 200)
	threadPath := res.Request.URL.Path
	id, _ := strconv.Atoi(strings.TrimPrefix(threadPath, "/t/"))
	th, err := e.svc.Thread(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if th.VideoURL != "https://www.bilibili.com/video/BV1GJ411x7h7" {
		t.Fatalf("视频地址 %q", th.VideoURL)
	}

	// 帖子页：标题下面一个大播放器，1 楼正文里不再重复，前后的文字还在。
	hero := `<figure class="video-hero tv-bilibili"><div class="vh-stage"><figure class="video" data-site="bilibili"><a class="video-cover" href="https://www.bilibili.com/video/BV1GJ411x7h7" data-embed="https://player.bilibili.com/player.html?autoplay=1&amp;bvid=BV1GJ411x7h7&amp;p=1"`
	if !strings.Contains(html, hero) {
		t.Fatal("帖子页应有大播放器")
	}
	// 没抓封面（测试默认关着）：信息栏只有网站名和去原网站看的链接。
	if !strings.Contains(html, `<span class="vh-site">哔哩哔哩</span>`) || strings.Contains(html, "vh-title") ||
		!strings.Contains(html, `<a class="vh-open" href="https://www.bilibili.com/video/BV1GJ411x7h7" target="_blank" rel="nofollow ugc noopener">前往哔哩哔哩观看`) {
		t.Fatal("信息栏应写着网站名和去原网站看的链接")
	}
	if strings.Count(html, `<figure class="video"`) != 1 || !strings.Contains(html, "<p>先说两句</p>") || !strings.Contains(html, "<p>后面的介绍</p>") {
		t.Fatal("1 楼正文里的视频应该去掉，文字留着")
	}
	if !strings.Contains(html, `data-video-label="播放视频（会连接到 {host}）"`) {
		t.Fatal("缺读屏文字的模板")
	}
	if strings.Contains(html, "<iframe") {
		t.Fatal("没点之前不该有 iframe")
	}

	// 列表里有视频标记。
	_, html = e.do(alice, "GET", "/", nil, nil)
	if !strings.Contains(html, `<span class="tag tag-video tv-bilibili" title="视频帖">`) || !strings.Contains(html, "哔哩哔哩") {
		t.Fatal("列表里应有视频标记")
	}
	for _, skin := range []string{"tide", "nano", "clean"} {
		_, html = e.do(alice, "GET", "/skin/"+skin+"?next=/", nil, nil)
		if !strings.Contains(html, "tag-video tv-bilibili") {
			t.Fatalf("%s 风格的列表里应有视频标记", skin)
		}
	}

	// 回复里的视频照常是正文里的播放器；竖屏的、直链的样子不一样。
	res, html = e.do(alice, "POST", threadPath+"/reply", url.Values{"body": {"https://www.douyin.com/video/7234567890123456789\n\nhttps://cdn.example.com/a.mp4"}}, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `<figure class="video video-tall" data-site="douyin">`) || !strings.Contains(html, `<video controls preload="none" src="https://cdn.example.com/a.mp4">`) {
		t.Fatal("回复里的视频不对")
	}

	// 改 1 楼去掉视频：变回普通帖子，帖子页没有大播放器，列表里没有标记。
	posts, _ := e.svc.Posts(ctx, th, 1)
	opPath := "/p/" + strconv.Itoa(posts[0].ID)
	res, html = e.do(alice, "POST", opPath+"/edit", url.Values{"title": {"一个视频"}, "body": {"视频删了"}}, nil)
	expect(t, res, 200)
	if strings.Contains(html, "video-hero") {
		t.Fatal("去掉视频以后不该有大播放器")
	}
	if th, _ = e.svc.Thread(ctx, id); th.VideoURL != "" {
		t.Fatalf("去掉视频以后还记着 %q", th.VideoURL)
	}
	// 再改回来，换成 YouTube：又是视频帖。
	e.do(alice, "POST", opPath+"/edit", url.Values{"title": {"一个视频"}, "body": {"https://youtu.be/dQw4w9WgXcQ?t=42"}}, nil)
	if th, _ = e.svc.Thread(ctx, id); th.VideoURL != "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=42s" {
		t.Fatalf("改成 YouTube 以后是 %q", th.VideoURL)
	}
	_, html = e.do(alice, "GET", threadPath, nil, nil)
	if !strings.Contains(html, `data-embed="https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ?autoplay=1&amp;start=42"`) {
		t.Fatal("YouTube 的大播放器不对")
	}

	// 在句子中间、写成 [文字](地址) 的链接不算。
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"不是视频帖"}, "body": {"看这个 https://youtu.be/dQw4w9WgXcQ 不错\n\n[链接](https://youtu.be/dQw4w9WgXcQ)"}}, nil)
	id2, _ := strconv.Atoi(strings.TrimPrefix(res.Request.URL.Path, "/t/"))
	if th2, _ := e.svc.Thread(ctx, id2); th2.VideoURL != "" {
		t.Fatalf("不该是视频帖：%q", th2.VideoURL)
	}

	// 直链视频帖：信息栏写视频文件的域名，链接是"打开视频文件"。
	res, html = e.do(alice, "POST", "/new", url.Values{"board": {board}, "title": {"直链"}, "body": {"https://cdn.example.com/clip.mp4"}}, nil)
	expect(t, res, 200)
	if !strings.Contains(html, `<figure class="video-hero tv-file"><div class="vh-stage"><figure class="video video-file">`) ||
		!strings.Contains(html, `<span class="vh-site">cdn.example.com</span>`) || !strings.Contains(html, `>打开视频文件`) {
		t.Fatal("直链视频帖的大播放器不对")
	}
}

func TestVideoCSP(t *testing.T) {
	e := newEnv(t)
	res, _ := e.do(e.client(true), "GET", "/", nil, nil)
	csp := res.Header.Get("Content-Security-Policy")
	for _, want := range []string{"frame-src https://player.bilibili.com https://www.youtube-nocookie.com ", "media-src 'self' https:", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("CSP 缺 %q：%s", want, csp)
		}
	}
	if strings.Contains(csp, "frame-src *") || strings.Contains(csp, "frame-src https:;") {
		t.Fatal("frame-src 不该放行所有网站")
	}
}
