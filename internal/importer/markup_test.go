package importer

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"sunkenstar/internal/markdown"
)

// s9e.json 是用 s9e/text-formatter（phpBB、Flarum 用的那个库）生成的：原文、XML、PHP 版 Unparser 的结果。
func TestUnparse(t *testing.T) {
	raw, err := os.ReadFile("testdata/s9e.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx map[string][]struct{ Text, XML, Unparse string }
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	n := 0
	for bundle, cases := range fx {
		for _, c := range cases {
			n++
			if !IsXML(c.XML) {
				t.Errorf("%s: 认不出 XML：%q", bundle, c.XML)
			}
			if got := Unparse(c.XML, nil); got != c.Unparse || got != c.Text {
				t.Errorf("%s: Unparse(%q)\n得到 %q\n应为 %q", bundle, c.XML, got, c.Text)
			}
		}
	}
	if n < 10 {
		t.Fatalf("只有 %d 个样例", n)
	}
	for _, s := range []string{"", "普通文字", "<b>旧的 HTML</b>", "<r>没结束", "[b]x[/b]"} {
		if IsXML(s) {
			t.Errorf("%q 不是 XML", s)
		}
	}

	// Flarum 的 @ 提到：原文里是显示名，换成用户名。
	xml := `<r><USERMENTION displayname="猫猫 &amp; 狗" id="5">@"猫猫 &amp; 狗"#5</USERMENTION> 你好 <POSTMENTION discussionid="3" displayname="x" id="12" number="4">@"x"#p12</POSTMENTION> &lt;b&gt;</r>`
	got := Unparse(xml, func(e Element) (string, bool) {
		switch e.Name {
		case "USERMENTION":
			if e.Attrs["id"] == "5" && e.Attrs["displayname"] == "猫猫 & 狗" {
				return "@阿猫", true
			}
		case "POSTMENTION":
			return "@路人甲 #" + e.Attrs["number"], true
		}
		return "", false
	}, "USERMENTION", "POSTMENTION")
	if want := "@阿猫 你好 @路人甲 #4 <b>"; got != want {
		t.Errorf("提到：得到 %q，应为 %q", got, want)
	}
	got = Unparse(xml, func(Element) (string, bool) { return "", false }, "USERMENTION")
	if want := `@"猫猫 & 狗"#5 你好 @"x"#p12 <b>`; got != want {
		t.Errorf("不换：得到 %q，应为 %q", got, want)
	}
}

func TestToMarkdown(t *testing.T) {
	c := &Converter{}
	for _, tc := range []struct{ in, want string }{
		{"[b]粗体[/b] [i]斜体[/i] [u]下划线[/u] [s]删除[/s]", "**粗体** *斜体* 下划线 ~~删除~~"},
		{"[B] 前后有空格 [/B]字", "**前后有空格** 字"},
		{"[b][/b]空的", "空的"},
		{"[url=https://example.com/a?b=1&c=2]链接[/url] 和 [url]https://example.org[/url]", "[链接](https://example.com/a?b=1&c=2) 和 <https://example.org>"},
		{"[url=https://example.com/a b(c)]x[/url]", "[x](https://example.com/a%20b%28c%29)"},
		{"[url=javascript:alert(1)]点我[/url]", "点我"},
		{"[url=www.example.com]网站[/url]", "[网站](http://www.example.com)"},
		{"[url]不是网址[/url]", "不是网址"},
		{"[img]https://example.com/a.png[/img]", "![](https://example.com/a.png)"},
		{"[img=100,200]https://example.com/a.png[/img]", "![](https://example.com/a.png)"},
		{"[img]javascript:x[/img]", ""},
		{"[email]a@example.com[/email] [email=b@example.com]写信[/email]", "<a@example.com> [写信](mailto:b@example.com)"},
		{"[quote=\"阿猫\"]被引用的话\n第二行[/quote]\n回复的正文 <b>不是标签</b> & 符号", "> @阿猫\n>\n> 被引用的话\n> 第二行\n\n回复的正文 \\<b\\>不是标签\\</b\\> & 符号"},
		{"[quote]没有作者[/quote]后面", "> 没有作者\n\n后面"},
		{"[quote=a][quote=b]里面[/quote]外面[/quote]", "> @a\n>\n> > @b\n> >\n> > 里面\n>\n> 外面"},
		{"[code]if a < b && c > d {\n\treturn\n}[/code]", "```\nif a < b && c > d {\n\treturn\n}\n```"},
		{"[code=Go]x := `a`\n```[/code]", "````go\nx := `a`\n```\n````"},
		{"[code]没结束", "\\[code\\]没结束"},
		{"[list]\n[*]第一\n[*]第二\n[/list]\n[list=1][*]一[*]二[/list]", "- 第一\n- 第二\n\n1. 一\n2. 二"},
		{"[list][*]第一行\n续行[*][b]粗[/b][/list]", "- 第一行\n  续行\n- **粗**"},
		{"[list][*]外[list][*]里[/list][/list]", "- 外\n\n  - 里"},
		{"[*]不在列表里", "\\[\\*\\]不在列表里"},
		{"笑 :) [color=red]红字[/color] [size=150]大字[/size] [font=宋体]字体[/font]", "笑 :) 红字 大字 字体"},
		{"第一段\n\n\n\n第二段\n第二段第二行", "第一段\n\n第二段\n第二段第二行"},
		{"[align=center]居中[/align]后面", "居中\n后面"},
		{"[hr]下面", "---\n\n下面"},
		{"前面[hide]藏着[/hide]后面", "前面\n\n:::hide\n藏着\n:::\n\n后面"},
		{"[hide=d7,100]\n[b]藏着[/b]\n:::\n第二行\n[/hide]", "::::hide\n**藏着**\n:::\n第二行\n::::"},
		{"[hide][/hide]空的", "空的"},
		{"[hide]甲[hide=20]乙[/hide]丙[/hide]丁", ":::hide\n甲乙丙\n:::\n\n丁"},
		{"[hide]甲[b]粗[hide]乙[/hide][/b][/hide]", ":::hide\n甲**粗乙**\n:::"},
		{strings.Repeat("[hide]", 3000) + "藏着" + strings.Repeat("[/hide]", 3000), ":::hide\n藏着\n:::"},
		{"[b]粗[hide]藏着[/hide][/b]", "**粗**\n\n:::hide\n**藏着**\n:::"},
		{"[size=5][color=red][hide]藏着[/hide][/color][/size]", ":::hide\n藏着\n:::"},
		{"[url=https://example.com/x][hide]藏着[/hide][/url]", ":::hide\n[藏着](https://example.com/x)\n:::"},
		{"[table][tr][td]甲[/td][td][hide]藏着[/hide][/td][/tr][/table]", ":::hide\n| 甲 | 藏着 |\n| --- | --- |\n:::"},
		{"[list][*]甲[*][hide]藏着[/hide][/list]", "- 甲\n- :::hide\n  藏着\n  :::"},
		{"[quote]引[hide]藏着[/hide][/quote]", "> 引\n>\n> :::hide\n> 藏着\n> :::"},
		{"[h2]标题[/h2]正文", "## 标题\n\n正文"},
		{"[table][tr][td]甲[/td][td]乙[/td][/tr][tr][td]1[/td][td]2|3[/td][/tr][/table]", "| 甲 | 乙 |\n| --- | --- |\n| 1 | 2\\|3 |"},
		{"[media]https://www.bilibili.com/video/BV1xx411c7mD[/media]", "<https://www.bilibili.com/video/BV1xx411c7mD>"},
		{"看[media=x]https://youtu.be/abc[/media]这个", "看\n\n<https://youtu.be/abc>\n\n这个"},
		{"[youtube]dQw4w9WgXcQ[/youtube]", "<https://www.youtube.com/watch?v=dQw4w9WgXcQ>"},
		{"[attach]12[/attach]", "\\[附件\\]"},
		{"[unknown]x[/unknown] [b]没结束", "\\[unknown\\]x\\[/unknown\\] **没结束**"},
		{"[/b]多余的结束", "\\[/b\\]多余的结束"},
		{"[b]交[i]叉[/b]的[/i]", "**交[叉]{i}**的\\[/i\\]"},
		// 文字里的 Markdown 字符原样显示。
		{"# 不是标题\n> 不是引用\n- 不是列表\n1. 不是编号\n2) 也不是\n    不是代码\n===\n/roll d6", "\\# 不是标题\n\\> 不是引用\n\\- 不是列表\n1\\. 不是编号\n2\\) 也不是\n不是代码\n\\===\n\\/roll d6"},
		{"a*b*c _d_ `e` [f](g) ~h~ |i| \\j &amp; &", "a\\*b\\*c \\_d\\_ \\`e\\` \\[f\\](g) \\~h\\~ \\|i\\| \\\\j \\&amp; &"},
		{"网址 https://example.com/a_b_c*d。后面 www.example.org/x_y, 完", "网址 <https://example.com/a_b_c*d。后面> <http://www.example.org/x_y>, 完"},
	} {
		if got := c.ToMarkdown(tc.in); got != tc.want {
			t.Errorf("ToMarkdown(%q)\n得到 %q\n应为 %q", tc.in, got, tc.want)
		}
	}
}

// 标签怎么套、怎么挨着都行，写出来的记号都要认。
func TestToMarkdownMarks(t *testing.T) {
	c := &Converter{}
	for _, x := range []struct{ in, want, shows string }{
		{"[b]标题[/b][b]内容[/b]", "**标题内容**", "<strong>标题内容</strong>"},
		{"[color=red][b]甲[/b][/color][b][size=5]乙[/size][/b]", "**甲乙**", "<strong>甲乙</strong>"},
		{"[b][b]甲[/b][/b]", "**甲**", "<strong>甲</strong>"},
		{"[s][s]甲[/s][/s]", "~~甲~~", "<del>甲</del>"},
		{"[b]QQ:[/b]123456", "[QQ:]{b}123456", "<strong>QQ:</strong>123456"},
		{"[b]注意：[/b]这里", "**注意：**这里", "<strong>注意：</strong>这里"},
		{"[b]甲[/b][i](乙)[/i]", "[甲]{b}*(乙)*", "<strong>甲</strong><em>(乙)</em>"},
		{"[b]QQ:\n微信:[/b]1", "**QQ:**\n[微信:]{b}1", "<strong>微信:</strong>1"},
		{"[b]甲[list][*]乙[*]丙[/list][/b]", "**甲**\n\n- **乙**\n- **丙**", "<li><strong>乙</strong></li>"},
		{"[b][quote]甲[/quote]乙[/b]", "> **甲**\n\n**乙**", "<p><strong>甲</strong></p>\n</blockquote>"},
		{"[b][code]x[/code][/b]", "```\nx\n```", "<pre><code>x\n</code></pre>"},
		{"[b][table][tr][td]甲[/td][/tr][/table][/b]", "| **甲** |\n| --- |", "<th><strong>甲</strong></th>"},
		{"[b]    标题[/b]", "**标题**", "<p><strong>标题</strong></p>"},
		{"[list][*] [b]甲[/b][code]x[/code][/list]", "- **甲**\n\n  ```\n  x\n  ```", "<pre><code>x\n</code></pre>\n</li>"},
		{"[list][*][code]a\n\n\nb[/code][/list]", "- ```\n  a\n\n\n  b\n  ```", "<code>a\n\n\nb\n</code>"},
		{"[url=https://a.com/]甲[url=https://b.com/]乙[/url][/url]", "[甲乙](https://a.com/)", ">甲乙</a>"},
		{"看![url=https://a.com/]这里[/url]", "看\\![这里](https://a.com/)", "看!<a "},
		{"[table]甲|乙\n1|2*[/table]", "| 甲 | 乙 |\n| --- | --- |\n| 1 | 2\\* |", "<td>2*</td>"},
		{"[table]说明[tr][td]甲[/td]乙[/tr][/table]", "说明\n\n| 甲 | 乙 |\n| --- | --- |", "<p>说明</p>"},
		{"[email]没写对[/email]", "没写对", "没写对"},
		{"[i think] so, [s 版]", "\\[i think\\] so, \\[s 版\\]", "[i think] so, [s 版]"},
		{"[i=s] 本帖最后由 甲 编辑 [/i]", "*本帖最后由 甲 编辑*", "<em>本帖最后由 甲 编辑</em>"},
	} {
		got := c.ToMarkdown(x.in)
		if got != x.want {
			t.Errorf("ToMarkdown(%q)\n得到 %q\n应为 %q", x.in, got, x.want)
		}
		h, _, err := markdown.RenderWith(got, markdown.Options{})
		if err != nil || !strings.Contains(h, x.shows) {
			t.Errorf("%q 显示成 %q，没有 %q（%v）", x.in, h, x.shows, err)
		}
	}
	// 旧站的帖子换成了站内地址：还是链接，显示原来的网址
	c.Link = func(u string) string {
		if strings.HasPrefix(u, "http://old/") {
			return "/t/12"
		}
		return ""
	}
	for _, in := range []string{"[url]http://old/thread-5_1.html[/url]", "[url=http://old/thread-5_1.html]http://old/thread-5_1.html[/url]", "[url=http://old/thread-5_1.html][/url]", "!http://old/thread-5_1.html"} {
		h, _, _ := markdown.RenderWith(c.ToMarkdown(in), markdown.Options{})
		if !strings.Contains(h, `<a href="/t/12" rel="nofollow ugc noopener">http://old/thread-5_1.html</a>`) {
			t.Errorf("%q 显示成 %q", in, h)
		}
	}
}

func TestToMarkdownHooks(t *testing.T) {
	c := &Converter{
		Link: func(u string) string {
			if strings.HasPrefix(u, "forum.php?mod=viewthread&tid=") {
				return "/t/" + strings.TrimPrefix(u, "forum.php?mod=viewthread&tid=")
			}
			return ""
		},
		Attach: func(name, attr, text string) string {
			if name == "attach" && text == "12" {
				return "![](/uploads/a.png)"
			}
			return ""
		},
		Quote: func(a map[string]string) string {
			if a[""] == "" {
				return ""
			}
			return "@" + a[""] + " [#" + a["post_id"] + "](/p/" + a["post_id"] + ")"
		},
	}
	got := c.ToMarkdown("[url=forum.php?mod=viewthread&tid=7]老帖子[/url] [url=/relative]站内[/url] [url=//cdn.example.com/x]省协议[/url]\n[attach]12[/attach][attach]13[/attach]\n[quote=\"阿猫\" post_id=34 time=1 user_id=2]引用[/quote]")
	want := "[老帖子](/t/7) [站内](/relative) 省协议\n![](/uploads/a.png)\\[附件\\]\n\n> @阿猫 [#34](/p/34)\n>\n> 引用"
	if got != want {
		t.Errorf("得到 %q\n应为 %q", got, want)
	}

	// Flarum：文字本来就是 Markdown，只转 BBCode。
	md := (&Converter{Markdown: true}).ToMarkdown("**已经是 Markdown** [b]和 BBCode[/b]\n> 引用\n[upl-image-preview url=https://example.com/a.png]\n[center]居中[/center]")
	if want := "**已经是 Markdown** **和 BBCode**\n> 引用\n![](https://example.com/a.png)\n居中"; md != want {
		t.Errorf("Markdown 模式：得到 %q\n应为 %q", md, want)
	}
}

// 转出来的 Markdown 经过沉星的渲染器，得到想要的 HTML。
func TestToMarkdownRendered(t *testing.T) {
	c := &Converter{}
	for _, tc := range []struct{ in, has, not string }{
		{"[b]粗体[/b]", "<strong>粗体</strong>", ""},
		{"[code]<script>alert(1)</script>[/code]", "&lt;script&gt;", "<script>"},
		{"<script>alert(1)</script>", "&lt;script&gt;", "<script>"},
		{"a*b*c", "a*b*c", "<em>"},
		{"https://example.com/a_b_c_d", `href="https://example.com/a_b_c_d"`, "<em>"},
		{"[quote=阿猫]引用[/quote]", "<blockquote>", ""},
		{"[list][*]一[*]二[/list]", "<li>二</li>", ""},
		{"[table][tr][td]甲[/td][/tr][tr][td]乙[/td][/tr][/table]", "<td>乙</td>", ""},
		{"[url=https://example.com]链[/url]", `href="https://example.com"`, ""},
		{"# 不是标题", "# 不是标题", "<h1>"},
		{"/roll d6", "/roll d6", "dice"},
		{"1. 不是列表", "1. 不是列表", "<ol>"},
		{"&lt; 原样", "&amp;lt; 原样", ""},
		{"[media]https://www.bilibili.com/video/BV1xx411c7mD[/media]", `data-site="bilibili"`, ""},
	} {
		md := c.ToMarkdown(tc.in)
		html, err := markdown.Render(md)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(html, tc.has) || tc.not != "" && strings.Contains(html, tc.not) {
			t.Errorf("%q → %q → %s\n应含 %q，不含 %q", tc.in, md, html, tc.has, tc.not)
		}
	}
}
