package views

import (
	"context"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/markdown"
)

func TestOwnImage(t *testing.T) {
	for src, want := range map[string]bool{
		"/uploads/2026/12/a.jpg": true, "/": true, "data:image/png;base64,AA": true,
		"//evil.com/a.png": false, `/\evil.com/a.png`: false, "/\t/evil.com/a.png": false,
		"https://evil.com/a.png": false, "HTTP://evil.com/a.png": false, "a.png": false,
	} {
		if got := ownImage(src); got != want {
			t.Errorf("ownImage(%q) = %v", src, got)
		}
	}
}

func TestHoldImages(t *testing.T) {
	ctx := i18n.WithLang(context.Background(), "zh-CN")
	src := "![我的猫](/uploads/2026/12/a.jpg)\n\n![a\"b src=\"x\"](https://img.example.com/x.png?a=1&b=2 \"标题\")\n\n" +
		"![](//evil.example/x.gif) ![](/\\evil.example/y.gif)\n\n[![图](https://img.example.com/z.png)](https://example.com/) ||![](https://img.example.com/s.png)||"
	h, err := markdown.Render(src)
	if err != nil {
		t.Fatal(err)
	}
	out := holdImages(ctx, h)
	if n := strings.Count(out, "<img "); n != strings.Count(out, `<img src="/`) || n == 0 {
		t.Errorf("还有会自动加载的外链图片：%s", out)
	}
	if strings.Contains(out, `src="//`) && !strings.Contains(out, `data-held-src="//evil.example/x.gif"`) {
		t.Errorf("//evil.example 没拦住：%s", out)
	}
	for _, want := range []string{
		`<img src="/uploads/2026/12/a.jpg" alt="我的猫"`,
		`data-held-src="https://img.example.com/x.png?a=1&amp;b=2"`, "外链图片 · img.example.com", "外链图片 · evil.example",
		`data-held-src="https://img.example.com/s.png"`, `href="https://example.com/"`, `data-held-alt="a&#34;b src=&#34;x&#34;"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("没有 %q：%s", want, out)
		}
	}
	// 平常的主题照旧，匿名主题才换；订阅里只留文字。
	if bodyHTML(ctx, &ent.Thread{}, &ent.Post{ID: 1}, h, nil) != h || feedBody(ctx, &ent.Thread{}, h) != h {
		t.Error("平常的主题不该动")
	}
	if bodyHTML(ctx, &ent.Thread{Anonymous: true}, &ent.Post{ID: 1}, h, nil) != out {
		t.Error("匿名主题应该换")
	}
	if f := feedBody(ctx, &ent.Thread{Anonymous: true}, h); strings.Contains(f, `<img src="https`) || strings.Contains(f, `<img src="//`) || !strings.Contains(f, "[外链图片 · img.example.com · 图]") {
		t.Errorf("订阅：%s", f)
	}
}

// 站长设了外部图床时，传图按钮传的图就在图床上，照常显示；只认 https 和一样的域名。
func TestHoldImagesOwnHost(t *testing.T) {
	calls := 0
	ctx := WithImageHosts(i18n.WithLang(context.Background(), "zh-CN"), func() map[string]bool {
		calls++
		return map[string]bool{"img.example.com": true}
	})
	for src, want := range map[string]bool{
		"https://img.example.com/a.png": true, "http://img.example.com/a.png": false,
		"https://img.example.com.evil.example/a.png": false, "https://img.example.com@evil.example/a.png": false, "https://evil.example/a.png": false,
	} {
		h, err := markdown.Render("![](" + src + ")")
		if err != nil {
			t.Fatal(err)
		}
		if got := !strings.Contains(holdImages(ctx, h), "img-held"); got != want {
			t.Errorf("%s 照常显示：%v", src, got)
		}
	}
	calls = 0
	if holdImages(ctx, "<p>没有外链图片</p>"); calls != 0 {
		t.Error("没有外链图片时不用查")
	}
}
