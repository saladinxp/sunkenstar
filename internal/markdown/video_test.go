package markdown

import (
	"strings"
	"testing"
)

const bili = `<figure class="video" data-site="bilibili"><a class="video-cover" href="https://www.bilibili.com/video/BV1GJ411x7h7" data-embed="https://player.bilibili.com/player.html?autoplay=1&amp;bvid=BV1GJ411x7h7&amp;p=1" target="_blank" rel="nofollow ugc noopener"><span class="video-play" aria-hidden="true"></span><span class="video-host">bilibili.com</span></a></figure>`

func TestVideoLines(t *testing.T) {
	cases := []struct{ in, want string }{
		// 单独一段
		{"https://www.bilibili.com/video/BV1GJ411x7h7", bili + "\n"},
		// 夹在两行文字中间：拆成三块，分享参数去掉
		{"看看这个\nhttps://www.bilibili.com/video/BV1GJ411x7h7?spm_id_from=333.1007&vd_source=abc\n不错吧", "<p>看看这个</p>\n" + bili + "\n<p>不错吧</p>\n"},
		// 行尾有空格（强制换行）也算单独一行
		{"https://www.bilibili.com/video/BV1GJ411x7h7  \n第二行", bili + "\n<p>第二行</p>\n"},
		// 尖括号写法也是直接贴的地址
		{"<https://www.bilibili.com/video/BV1GJ411x7h7>", bili + "\n"},
	}
	for _, c := range cases {
		out, err := Render(c.in)
		if err != nil {
			t.Fatal(err)
		}
		if out != c.want {
			t.Errorf("Render(%q)\n得到 %q\n应该 %q", c.in, out, c.want)
		}
	}
}

func TestVideoStaysLink(t *testing.T) {
	for _, in := range []string{
		"前面 https://www.bilibili.com/video/BV1GJ411x7h7 后面",                                       // 在句子里
		"[我的视频](https://www.bilibili.com/video/BV1GJ411x7h7)",                                     // 写成链接
		"> https://www.bilibili.com/video/BV1GJ411x7h7",                                           // 引用里
		"- https://www.bilibili.com/video/BV1GJ411x7h7",                                           // 列表里
		"https://b23.tv/abcdEFG",                                                                  // 短链接
		"https://www.bilibili.com/video/BV1GJ411x7h7 https://www.youtube.com/watch?v=dQw4w9WgXcQ", // 一行两个
		"`https://www.bilibili.com/video/BV1GJ411x7h7`",                                           // 代码
	} {
		out, _ := Render(in)
		if strings.Contains(out, "<figure") {
			t.Errorf("Render(%q) 不该变成播放器：%q", in, out)
		}
	}
}

func TestVideoKinds(t *testing.T) {
	out, _ := Render("https://www.douyin.com/video/7234567890123456789\n\nhttps://cdn.example.com/clips/a.webm")
	for _, want := range []string{
		`<figure class="video video-tall" data-site="douyin">`,
		`data-embed="https://open.douyin.com/player/video?autoplay=1&amp;vid=7234567890123456789"`,
		`<figure class="video video-file"><video controls preload="none" src="https://cdn.example.com/clips/a.webm"></video></figure>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("缺 %q：%q", want, out)
		}
	}
	// 楼中楼只有一行，不放播放器
	if out, _, _ := RenderInline("https://www.bilibili.com/video/BV1GJ411x7h7", nil); strings.Contains(out, "<figure") {
		t.Errorf("楼中楼不该有播放器：%q", out)
	}
}

func TestFirstVideo(t *testing.T) {
	cases := map[string]string{
		"没有视频":                            "",
		"前面 https://youtu.be/dQw4w9WgXcQ": "",
		"介绍一下\nhttps://youtu.be/dQw4w9WgXcQ?t=30\n\nhttps://www.bilibili.com/video/BV1GJ411x7h7": "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=30s",
		"> https://youtu.be/dQw4w9WgXcQ\n\nhttps://vimeo.com/76979871":                           "https://vimeo.com/76979871",
	}
	for in, want := range cases {
		if got := FirstVideo(in); got != want {
			t.Errorf("FirstVideo(%q) = %q，应该是 %q", in, got, want)
		}
	}
}
