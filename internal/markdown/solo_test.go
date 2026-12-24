package markdown

import (
	"slices"
	"strings"
	"testing"
)

func TestSoloLinks(t *testing.T) {
	for _, c := range []struct {
		src  string
		want []string
	}{
		{"https://example.com/a", []string{"https://example.com/a"}},
		{"看这个：\nhttps://example.com/a?x=1&y=2\n不错吧", []string{"https://example.com/a?x=1&y=2"}},
		{"www.example.com/b\n\nhttp://example.org/", []string{"http://www.example.com/b", "http://example.org/"}},
		{"<https://example.com/c>", []string{"https://example.com/c"}},
		{"https://example.com/猫", nil}, // 网址到汉字就断了，这一行不只有它
		{"> https://example.com/a", nil},
		{"> 引用\n>\n> https://example.com/a\n\nhttps://example.com/b", []string{"https://example.com/b"}},
		{"- https://example.com/a\n\n- https://example.com/b", nil},
		{":::spoiler 结局\nhttps://example.com/a\n:::\n\nhttps://example.com/after", []string{"https://example.com/after"}},
		{":::center\nhttps://example.com/a\n:::", nil},
		{"看 https://example.com/a 这个", nil},
		{"[点这里](https://example.com/a)", nil},
		{"[https](https://example.com/a)", nil},
		{"**粗体\nhttps://example.com/a\n还是粗体**", nil},
		{"**粗**体\nhttps://example.com/a", []string{"https://example.com/a"}},
		{"`https://example.com/a`", nil},
		{"```\nhttps://example.com/a\n```", nil},
		{"![](https://example.com/a.png)", nil},
		{"https://www.bilibili.com/video/BV1GJ411x7h7", nil}, // 是播放器
		{"<p><a href=\"https://example.com/x\" rel=\"nofollow ugc noopener\">https://example.com/x</a></p>", nil},
		{"没有链接", nil},
	} {
		h, err := Render(c.src)
		if err != nil {
			t.Fatal(err)
		}
		if got := SoloLinks(h); !slices.Equal(got, c.want) {
			t.Errorf("%q → %q，应为 %q\n%s", c.src, got, c.want, h)
		}
		if out := MapSoloLinks(h, func(string) (string, bool) { return "", false }); out != h {
			t.Errorf("%q 没换也变了：%s", c.src, out)
		}
	}
}

func TestMapSoloLinks(t *testing.T) {
	h, _ := Render("第一行\nhttps://example.com/a\n中间 **粗**\nhttps://example.com/b\n\nhttps://example.com/a\n\n最后")
	n := 0
	out := MapSoloLinks(h, func(u string) (string, bool) {
		n++
		return "[" + strings.TrimPrefix(u, "https://example.com/") + "]", u != "https://example.com/b"
	})
	want := "<p>第一行</p>\n[a]\n<p>中间 <strong>粗</strong><br>\n<a href=\"https://example.com/b\" rel=\"nofollow ugc noopener\">https://example.com/b</a></p>\n[a]\n<p>最后</p>\n"
	if n != 3 || out != want {
		t.Fatalf("%d\n%s", n, out)
	}
}
