package video

import "testing"

func TestParse(t *testing.T) {
	cases := []struct {
		in    string
		site  Site
		id    string
		url   string
		embed string // 不自动播放时的播放器地址
		tall  bool
	}{
		{"https://www.bilibili.com/video/BV1GJ411x7h7", Bilibili, "BV1GJ411x7h7", "https://www.bilibili.com/video/BV1GJ411x7h7", "https://player.bilibili.com/player.html?autoplay=0&bvid=BV1GJ411x7h7&p=1", false},
		{"https://www.bilibili.com/video/BV1GJ411x7h7/?spm_id_from=333.1007&vd_source=abc&p=3&t=95.6", Bilibili, "BV1GJ411x7h7", "https://www.bilibili.com/video/BV1GJ411x7h7?p=3&t=95", "https://player.bilibili.com/player.html?autoplay=0&bvid=BV1GJ411x7h7&p=3&t=95", false},
		{"https://m.bilibili.com/video/av170001", Bilibili, "av170001", "https://www.bilibili.com/video/av170001", "https://player.bilibili.com/player.html?aid=170001&autoplay=0&p=1", false},
		{"https://www.youtube.com/watch?v=dQw4w9WgXcQ&list=PL1&t=1m30s", YouTube, "dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=90s", "https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ?start=90", false},
		{"https://youtu.be/dQw4w9WgXcQ?si=tracking", YouTube, "dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", "https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ", false},
		{"https://m.youtube.com/shorts/abcdefghijk", YouTube, "abcdefghijk", "https://www.youtube.com/shorts/abcdefghijk", "https://www.youtube-nocookie.com/embed/abcdefghijk", true},
		{"https://www.youtube.com/live/abcdefghijk?feature=share", YouTube, "abcdefghijk", "https://www.youtube.com/watch?v=abcdefghijk", "https://www.youtube-nocookie.com/embed/abcdefghijk", false},
		{"https://v.youku.com/v_show/id_XNTk4MDQ5NjQ4OA==.html?spm=a2h0c", Youku, "XNTk4MDQ5NjQ4OA==", "https://v.youku.com/v_show/id_XNTk4MDQ5NjQ4OA==.html", "https://player.youku.com/embed/XNTk4MDQ5NjQ4OA==", false},
		{"https://v.qq.com/x/cover/mzc00200abcd123/k0045abcdef.html", TencentV, "k0045abcdef", "https://v.qq.com/x/page/k0045abcdef.html", "https://v.qq.com/txp/iframe/player.html?vid=k0045abcdef", false},
		{"https://v.qq.com/x/page/k0045abcdef.html", TencentV, "k0045abcdef", "https://v.qq.com/x/page/k0045abcdef.html", "https://v.qq.com/txp/iframe/player.html?vid=k0045abcdef", false},
		{"https://v.qq.com/x/cover/mzc00200abcd123.html?vid=k0045abcdef", TencentV, "k0045abcdef", "https://v.qq.com/x/page/k0045abcdef.html", "https://v.qq.com/txp/iframe/player.html?vid=k0045abcdef", false},
		{"https://www.ixigua.com/7123456789012345678?logTag=x", Xigua, "7123456789012345678", "https://www.ixigua.com/7123456789012345678", "https://www.ixigua.com/iframe/7123456789012345678?autoplay=0", false},
		{"https://www.douyin.com/video/7234567890123456789", Douyin, "7234567890123456789", "https://www.douyin.com/video/7234567890123456789", "https://open.douyin.com/player/video?autoplay=0&vid=7234567890123456789", true},
		{"https://www.douyin.com/user/self?modal_id=7234567890123456789&showTab=like", Douyin, "7234567890123456789", "https://www.douyin.com/video/7234567890123456789", "https://open.douyin.com/player/video?autoplay=0&vid=7234567890123456789", true},
		{"https://www.acfun.cn/v/ac12345678_2", AcFun, "12345678", "https://www.acfun.cn/v/ac12345678", "https://www.acfun.cn/player/ac12345678", false},
		{"https://vimeo.com/76979871", Vimeo, "76979871", "https://vimeo.com/76979871", "https://player.vimeo.com/video/76979871", false},
		{"https://vimeo.com/76979871/0a1b2c3d4e", Vimeo, "76979871", "https://vimeo.com/76979871/0a1b2c3d4e", "https://player.vimeo.com/video/76979871?h=0a1b2c3d4e", false},
		{"https://vimeo.com/channels/staffpicks/76979871", Vimeo, "76979871", "https://vimeo.com/76979871", "https://player.vimeo.com/video/76979871", false},
		{"https://www.dailymotion.com/video/x8abcd1", Dailymotion, "x8abcd1", "https://www.dailymotion.com/video/x8abcd1", "https://geo.dailymotion.com/player.html?video=x8abcd1", false},
		{"https://dai.ly/x8abcd1", Dailymotion, "x8abcd1", "https://www.dailymotion.com/video/x8abcd1", "https://geo.dailymotion.com/player.html?video=x8abcd1", false},
		{"https://www.nicovideo.jp/watch/sm9?from=30", Niconico, "sm9", "https://www.nicovideo.jp/watch/sm9?from=30", "https://embed.nicovideo.jp/watch/sm9?from=30", false},
		{"https://nico.ms/sm9", Niconico, "sm9", "https://www.nicovideo.jp/watch/sm9", "https://embed.nicovideo.jp/watch/sm9", false},
		{"https://www.tiktok.com/@scout2015/video/6718335390845095173?lang=en", TikTok, "6718335390845095173", "https://www.tiktok.com/@scout2015/video/6718335390845095173", "https://www.tiktok.com/player/v1/6718335390845095173", true},
		{"https://cdn.example.com/clips/demo.MP4", File, "", "https://cdn.example.com/clips/demo.MP4", "", false},
	}
	for _, c := range cases {
		v, ok := Parse(c.in)
		if !ok {
			t.Errorf("%s：没认出来", c.in)
			continue
		}
		if v.Site != c.site || v.ID != c.id || v.URL != c.url || v.Tall != c.tall {
			t.Errorf("%s：得到 %+v", c.in, v)
		}
		if got := v.Embed(false); got != c.embed {
			t.Errorf("%s：播放器地址 %q，应该是 %q", c.in, got, c.embed)
		}
		// 规范化以后的地址要能认回同一个视频
		if v2, ok := Parse(v.URL); !ok || v2.Site != v.Site || v2.ID != v.ID || v2.Page != v.Page || v2.Start != v.Start || v2.Tall != v.Tall {
			t.Errorf("%s：规范地址 %s 认回来是 %+v", c.in, v.URL, v2)
		}
	}
}

func TestParseRejects(t *testing.T) {
	for _, in := range []string{
		"",
		"bilibili.com/video/BV1GJ411x7h7", // 没有协议
		"javascript:alert(1)",             // 不是网址
		"ftp://www.bilibili.com/video/BV1GJ411x7h7",           // 协议不对
		"https://user:pw@www.bilibili.com/video/BV1GJ411x7h7", // 带账号
		"https://www.bilibili.com:8443/video/BV1GJ411x7h7",    // 怪端口
		"https://www.bilibili.com/video/BV1GJ411",             // 编号太短
		"https://www.bilibili.com/read/cv123456",              // 专栏
		"https://b23.tv/abcdEFG",                              // 短链接要联网才知道指向哪里
		"https://v.douyin.com/iJabcd/",                        // 同上
		"https://www.youtube.com/watch?v=short",               // 编号不对
		"https://www.youtube.com/@channel",                    // 频道页
		"https://evil.com/www.youtube.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com.evil.com/watch?v=dQw4w9WgXcQ",
		"https://notbilibili.com/video/BV1GJ411x7h7",
		"https://v.qq.com/x/cover/mzc00200abcd123.html", // 只有剧集编号，没有视频编号
		"https://vimeo.com/76979871/extra/segments",
		"https://www.tiktok.com/@user",
		"http://cdn.example.com/a.mp4",        // 直链只认 https
		"https://cdn.example.com/a.mp4?sig=1", // 带签名的临时链接放不了多久
		"https://cdn.example.com/a.mp4.html",
	} {
		if v, ok := Parse(in); ok {
			t.Errorf("%q 不该认出来，得到 %+v", in, v)
		}
	}
}

func TestEmbedAutoplay(t *testing.T) {
	v, _ := Parse("https://www.bilibili.com/video/BV1GJ411x7h7")
	if got := v.Embed(true); got != "https://player.bilibili.com/player.html?autoplay=1&bvid=BV1GJ411x7h7&p=1" {
		t.Errorf("B 站自动播放：%s", got)
	}
	v, _ = Parse("https://youtu.be/dQw4w9WgXcQ?t=42")
	if got := v.Embed(true); got != "https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ?autoplay=1&start=42" {
		t.Errorf("YouTube 自动播放：%s", got)
	}
	v, _ = Parse("https://www.dailymotion.com/video/x8abcd1?start=30")
	if got := v.Embed(true); got != "https://geo.dailymotion.com/player.html?startTime=30&video=x8abcd1" {
		t.Errorf("Dailymotion：%s", got)
	}
	v, _ = Parse("https://vimeo.com/76979871#t=10s")
	if got := v.Embed(true); got != "https://player.vimeo.com/video/76979871?autoplay=1" {
		t.Errorf("Vimeo：%s", got)
	}
}

func TestSeconds(t *testing.T) {
	for in, want := range map[string]int{"": 0, "90": 90, "90s": 90, "1m30s": 90, "1h2m3s": 3723, "2m": 120, "12.9": 12, "abc": 0, "-5": 0, "99999999": 0} {
		if got := seconds(in); got != want {
			t.Errorf("seconds(%q) = %d，应该是 %d", in, got, want)
		}
	}
}

func TestHosts(t *testing.T) {
	for _, s := range Sites {
		v := Video{Site: s, ID: "x"}
		if v.Host() == "" {
			t.Errorf("%s 没有域名", s)
		}
	}
	if h := (Video{Site: File, URL: "https://www.example.com/a.mp4"}).Host(); h != "example.com" {
		t.Errorf("直链域名 %q", h)
	}
}
