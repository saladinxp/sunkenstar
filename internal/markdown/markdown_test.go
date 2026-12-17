package markdown

import (
	"strings"
	"testing"
)

func TestRenderIsSafe(t *testing.T) {
	cases := map[string]string{
		"<script>alert(1)</script>":      "<script",
		"[x](javascript:alert(1))":       "javascript:",
		`<img src=x onerror="alert(1)">`: "onerror",
		"[x](vbscript:msgbox)":           "vbscript:",
	}
	for in, bad := range cases {
		out, err := Render(in)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, bad) {
			t.Errorf("Render(%q) = %q, should not contain %q", in, out, bad)
		}
	}
}

func TestRenderLinks(t *testing.T) {
	out, _ := Render("看这个 https://example.com 和 [这个](https://example.org)")
	if strings.Count(out, `rel="nofollow ugc noopener"`) != 2 {
		t.Errorf("links should get rel attrs, got %q", out)
	}
}

// 附件的链接带上 class，显示成一块；长得像的不算。
func TestFileLinks(t *testing.T) {
	code := strings.Repeat("a1", 13)
	out, _ := Render(`[资料\_1.zip · 1.2 MB](/files/` + code + `)`)
	if want := `<a href="/files/` + code + `" rel="nofollow ugc noopener" class="file-link">资料_1.zip · 1.2 MB</a>`; !strings.Contains(out, want) {
		t.Errorf("附件：%q 里没有 %q", out, want)
	}
	for _, link := range []string{"https://evil.example/files/" + code, "/files/" + code + "/x", "/files/short", "/uploads/files/" + code} {
		if out, _ := Render("[x](" + link + ")"); strings.Contains(out, "file-link") {
			t.Errorf("%s 不是附件：%q", link, out)
		}
	}
}

func TestImages(t *testing.T) {
	// 单独的图片包一层指向原图的链接，点开看大图。
	out, _ := Render("![猫](/uploads/2026/12/0123456789abcdef0123456789abcdef.jpg)")
	want := `<a href="/uploads/2026/12/0123456789abcdef0123456789abcdef.jpg" class="img-link" target="_blank" rel="nofollow ugc noopener"><img src="/uploads/2026/12/0123456789abcdef0123456789abcdef.jpg" alt="猫" loading="lazy"></a>`
	if !strings.Contains(out, want) {
		t.Errorf("图片应该包一层链接，得到 %q", out)
	}
	// 本来就在链接里的图片不再包。
	out, _ = Render("[![x](https://a.example/b.png)](https://example.com)")
	if strings.Count(out, "<a ") != 1 || strings.Contains(out, "img-link") || !strings.Contains(out, `href="https://example.com"`) {
		t.Errorf("链接里的图片不该再包一层，得到 %q", out)
	}
	// 地址是空的（比如还在上传的占位）或者危险的，不加链接。
	for _, in := range []string{"![上传中 a.png #1]()", "![x](javascript:alert(1))"} {
		if out, _ := Render(in); strings.Contains(out, "<a") || strings.Contains(out, "javascript") {
			t.Errorf("Render(%q) = %q，不该有链接", in, out)
		}
	}
}

func TestHardWraps(t *testing.T) {
	out, _ := Render("第一行\n第二行")
	if !strings.Contains(out, "<br") {
		t.Errorf("newline should become <br>, got %q", out)
	}
}

func TestMentions(t *testing.T) {
	src := "谢谢@阿猫你好，@Mochi 也来\n" +
		"邮箱 me@example.com 不算，abc@阿猫 不算，`@阿猫` 代码里不算\n" +
		"```\n@小狗子\n```\n" +
		"[@吃瓜群众](https://example.com) 链接里的 @路人 也算候选"
	got := Mentions(src)
	want := []string{"阿猫你好", "Mochi", "吃瓜群众", "路人"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Mentions = %q, want %q", got, want)
	}
	if Mentions("没有提及") != nil {
		t.Error("no @ should give nil")
	}

	pre := Prefixes([]string{"阿猫你好", "Mochi"})
	if strings.Join(pre, ",") != "阿猫,阿猫你,阿猫你好,mo,moc,moch,mochi" {
		t.Errorf("Prefixes = %q", pre)
	}

	names := map[string]string{"阿猫": "阿猫", "mochi": "Mochi", "吃瓜群众": "吃瓜群众"}
	out, found, err := RenderMentions(src, names)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{
		`谢谢<a class="mention" href="/u/%E9%98%BF%E7%8C%AB">@阿猫</a>你好`,
		`<a class="mention" href="/u/Mochi">@Mochi</a> 也来`,
		`<code>@阿猫</code>`,
		`>@吃瓜群众</a>`, // 链接文字里只是文字
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output should contain %q, got\n%s", s, out)
		}
	}
	if strings.Count(out, `class="mention"`) != 2 {
		t.Errorf("want 2 mention links, got\n%s", out)
	}
	if strings.Join(found, ",") != "阿猫,Mochi" {
		t.Errorf("found = %q", found)
	}

	// 写的是小写，链接用真实用户名，显示保留原样；同一个人只算一次。
	out, found, _ = RenderMentions("@mochi @MOCHI", names)
	if !strings.Contains(out, `href="/u/Mochi">@mochi</a>`) || len(found) != 1 {
		t.Errorf("case-insensitive mention: %q %q", out, found)
	}
	// 引用块里的 @ 显示成链接，但不算提及；引用块外面再提到同一个人照样算。
	out, found, _ = RenderMentions("> @阿猫 #3\n> @Mochi 说的\n\n回复正文", names)
	if strings.Count(out, `class="mention"`) != 2 || len(found) != 0 {
		t.Errorf("mentions in quotes should render but not count: %q %q", out, found)
	}
	_, found, _ = RenderMentions("> @阿猫 #3\n\n@阿猫 你好", names)
	if strings.Join(found, ",") != "阿猫" {
		t.Errorf("mention outside the quote should count: %q", found)
	}
	// 没有名字时和 Render 一样。
	plain, _ := Render("@阿猫")
	if strings.Contains(plain, "<a") {
		t.Errorf("Render should not link mentions: %q", plain)
	}
}

func TestRenderInline(t *testing.T) {
	names := map[string]string{"阿猫": "阿猫"}
	cases := map[string]string{
		"**粗** _斜_ ~~删~~ `码`":                  "<strong>粗</strong> <em>斜</em> <del>删</del> <code>码</code>",
		"# 不是标题\n- 也不是列表":                      "# 不是标题 - 也不是列表",
		"> 不是引用":                               "&gt; 不是引用",
		"看 https://example.com/a 这里":           `看 <a href="https://example.com/a" rel="nofollow ugc noopener">https://example.com/a</a> 这里`,
		"![猫猫](https://img.example.com/a.png)": `<a href="https://img.example.com/a.png" rel="nofollow ugc noopener">猫猫</a>`,
		"![](https://img.example.com/b.png)":   `<a href="https://img.example.com/b.png" rel="nofollow ugc noopener">https://img.example.com/b.png</a>`,
		"<b>x</b> [点](javascript:alert(1))":    `<!-- raw HTML omitted -->x<!-- raw HTML omitted --> <a href="" rel="nofollow ugc noopener">点</a>`,
	}
	for src, want := range cases {
		got, _, err := RenderInline(src, names)
		if err != nil || got != want {
			t.Errorf("RenderInline(%q)\n got %q\nwant %q", src, got, want)
		}
	}
	got, found, _ := RenderInline("谢谢@阿猫你看", names)
	if got != `谢谢<a class="mention" href="/u/%E9%98%BF%E7%8C%AB">@阿猫</a>你看` || len(found) != 1 {
		t.Errorf("inline mention: %q %q", got, found)
	}
}
