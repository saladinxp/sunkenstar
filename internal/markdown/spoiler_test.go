package markdown

import (
	"strings"
	"testing"
	"time"
)

const sp = `<span class="spoiler" tabindex="0">`

func TestSpoilerInline(t *testing.T) {
	link := ` rel="nofollow ugc noopener">`
	for _, c := range []struct{ in, want, comment string }{
		{"凶手是||管家||！", "<p>凶手是" + sp + "管家</span>！</p>", ""},
		{"是||“管家”||。", "<p>是" + sp + "“管家”</span>。</p>", ""}, // 挨着中文标点也认
		{"||**粗** `||c||`||", "<p>" + sp + "<strong>粗</strong> <code>||c||</code></span></p>", ""},
		{"**||x||**", "<p><strong>" + sp + "x</span></strong></p>", ""},
		{"||a||b||c||", "<p>" + sp + "a</span>b" + sp + "c</span></p>", ""},
		{"||a\nb||", "<p>" + sp + "a<br>\nb</span></p>", sp + "a b</span>"},
		{"[||x||](https://a.com)", `<p><a href="https://a.com"` + link + sp + "x</span></a></p>", ""},
		{"||https://a.com||", "<p>" + sp + `<a href="https://a.com"` + link + "https://a.com</a></span></p>", ""},
		// 盖住的视频链接不变成播放器，封面会露出来
		{"||https://www.bilibili.com/video/BV1GJ411x7h7||", "<p>" + sp + `<a href="https://www.bilibili.com/video/BV1GJ411x7h7"` + link + "https://www.bilibili.com/video/BV1GJ411x7h7</a></span></p>", ""},
		// 不算剧透的
		{"a || b || c", "<p>a || b || c</p>", ""},
		{"`||x||`", "<p><code>||x||</code></p>", ""},
		{"|||x|||", "<p>|||x|||</p>", ""},
		{"||||", "<p>||||</p>", ""},
		{"||没关", "<p>||没关</p>", ""},
		{`\||x||`, "<p>||x||</p>", ""},
	} {
		got, err := Render(c.in)
		if err != nil || strings.TrimSpace(got) != c.want {
			t.Errorf("Render(%q)\n得到 %s\n应为 %s", c.in, got, c.want)
		}
		if c.comment == "" {
			c.comment = strings.TrimSuffix(strings.TrimPrefix(c.want, "<p>"), "</p>")
		}
		if got, _, err := RenderInline(c.in, nil); err != nil || got != c.comment {
			t.Errorf("RenderInline(%q)\n得到 %s\n应为 %s", c.in, got, c.comment)
		}
		if has := strings.Contains(c.want, sp); HasSpoiler(c.in) != has {
			t.Errorf("HasSpoiler(%q) = %v", c.in, !has)
		}
	}
	got, _, _ := RenderMentions("||@demo||", map[string]string{"demo": "demo"})
	if !strings.Contains(got, sp+`<a class="mention" href="/u/demo">@demo</a></span>`) {
		t.Errorf("剧透里的 @：%s", got)
	}
}

func TestSpoilerBlock(t *testing.T) {
	const open = `<details class="spoiler-box"><summary>`
	for _, c := range []struct{ name, in, want string }{
		{"标题和各种内容", "前面\n:::spoiler 第 3 集 <b>\n> 引用\n\n- a\n:::\n后面",
			"<p>前面</p>\n" + open + "第 3 集 &lt;b&gt;</summary>\n<blockquote>\n<p>引用</p>\n</blockquote>\n<ul>\n<li>a</li>\n</ul>\n</details>\n<p>后面</p>"},
		{"没有标题、没有结束", ":::spoiler\nx\n\ny", open + "</summary>\n<p>x</p>\n<p>y</p>\n</details>"},
		{"中文写法", "::: 剧透 结局\nx\n:::", open + "结局</summary>\n<p>x</p>\n</details>"},
		{"繁体写法", ":::劇透 結局\nx\n:::", open + "結局</summary>\n<p>x</p>\n</details>"},
		{"套着写，里外一样多", ":::spoiler 外\n:::spoiler 内\nx\n:::\ny\n:::\nz",
			open + "外</summary>\n" + open + "内</summary>\n<p>x</p>\n</details>\n<p>y</p>\n</details>\n<p>z</p>"},
		{"套着写，里面忘了结束", "::::spoiler 外\n:::spoiler 内\nx\n::::\nz",
			open + "外</summary>\n" + open + "内</summary>\n<p>x</p>\n</details>\n</details>\n<p>z</p>"},
		{"里面有代码", "::::spoiler\n```\n:::\n```\n::::\nz", open + "</summary>\n<pre><code>:::\n</code></pre>\n</details>\n<p>z</p>"},
		{"列表里", "- a\n  :::spoiler\n  x\n  :::\n- b", "<ul>\n<li>a\n" + open + "</summary>\n<p>x</p>\n</details>\n</li>\n<li>b</li>\n</ul>"},
		{"代码块里不认", "```\n:::spoiler\n```", "<pre><code>:::spoiler\n</code></pre>"},
		{"别的词不认", ":::spoilers\nx", "<p>:::spoilers<br>\nx</p>"},
	} {
		got, err := Render(c.in)
		if err != nil || strings.TrimSpace(got) != c.want {
			t.Errorf("%s：\n得到 %s\n应为 %s", c.name, got, c.want)
		}
		if has := strings.Contains(c.want, open); HasSpoiler(c.in) != has {
			t.Errorf("%s：HasSpoiler = %v", c.name, !has)
		}
	}
	// 折叠块里的骰子不掷：掷了的话 1 楼外面看不到，也没有地方存
	if d, bad := DiceLines(":::spoiler\n/roll 1d6\n:::"); len(d) != 0 || bad != 0 {
		t.Errorf("折叠块里的骰子：%v %d", d, bad)
	}
}

func TestHideSpoilers(t *testing.T) {
	for in, want := range map[string]string{
		"凶手是||管家||！和||**厨师**||": "<p>凶手是███！和███</p>",
		"||a ||b|| c||d": "<p>███d</p>",
		"a\n:::spoiler 结局 & 彩蛋\n![](/x.png)\n:::\nb":      "<p>a</p>\n<p>结局 &amp; 彩蛋 ███</p>\n<p>b</p>",
		":::spoiler\n:::spoiler 内\nx\n:::\ny\n||z||\n:::": "<p>███</p>",
		`没有 class="spoiler" 的`:                            "<p>没有 class=&quot;spoiler&quot; 的</p>",
	} {
		h, err := Render(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(HideSpoilers(h)); got != want {
			t.Errorf("HideSpoilers(%q)\n得到 %q\n应为 %q", in, got, want)
		}
	}
	// 标签对不上时，后面的都不要
	if got := HideSpoilers("a" + sp + "b"); got != "a"+SpoilerMask {
		t.Errorf("没有结束标签：%q", got)
	}
}

// TestSpoilerCost 用一层楼能写下的最长、套得最深的正文试一遍，不能把服务器拖住。
func TestSpoilerCost(t *testing.T) {
	for name, src := range map[string]string{
		"折叠块": strings.Repeat(":::spoiler\n", 1300) + strings.Repeat(":::\n", 1300),
		"行内":  strings.Repeat("||a ", 2500) + strings.Repeat("b|| ", 2500),
		"没关的": strings.Repeat("||a ", 5000),
		"竖线":  strings.Repeat("|", 20000),
		"冒号":  strings.Repeat(":::\n", 5000),
	} {
		start := time.Now()
		h, err := Render(src)
		if err != nil {
			t.Fatal(err)
		}
		HideSpoilers(h)
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s：用了 %v", name, d)
		}
	}
}
