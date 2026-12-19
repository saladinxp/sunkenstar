package markdown

import (
	"strings"
	"testing"
	"time"
)

func TestFX(t *testing.T) {
	link := ` rel="nofollow ugc noopener">`
	for _, c := range []struct{ in, want string }{
		{"看[这里]{red}！", `看<span class="fx-red">这里</span>！`},
		{"[大]{big red}", `<span class="fx-red fx-big">大</span>`},
		{"[大]{ 红 特大 彩虹 }", `<span class="fx-red fx-huge fx-rainbow">大</span>`},
		{"[x]{RED}", `<span class="fx-red">x</span>`},
		{"[大]{ 紅色 特大 發光 }[粗]{粗體}[線]{底線}", `<span class="fx-red fx-huge fx-glow">大</span><strong>粗</strong><u>線</u>`},
		{"[x]{red blue}", `<span class="fx-blue">x</span>`}, // 同一组后面的算数
		{"[**粗** *斜* `a]{red}` ||x||]{blue}", `<span class="fx-blue"><strong>粗</strong> <em>斜</em> <code>a]{red}</code> ` + sp + `x</span></span>`},
		{"**[x]{red}**", `<strong><span class="fx-red">x</span></strong>`},
		{"[红[大]{big}红]{red}", `<span class="fx-red">红<span class="fx-big">大</span>红</span>`},
		{"[去[这里](https://a.com)]{red}", `<span class="fx-red">去<a href="https://a.com"` + link + `这里</a></span>`},
		{"[[x]{red}](https://a.com)", `<a href="https://a.com"` + link + `<span class="fx-red">x</span></a>`},
		{"[[公告]]{green}", `<span class="fx-green">[公告]</span>`},
		{"[下]{u}[(粗)]{b}[斜]{i}[删]{s}", `<u>下</u><strong>(粗)</strong><em>斜</em><del>删</del>`},
		{"[x]{red b u}", `<span class="fx-red"><u><strong>x</strong></u></span>`},
		{`[a\]b]{red}`, `<span class="fx-red">a]b</span>`},
		{"*a [b* c]{red}", `*a <span class="fx-red">b* c</span>`},
		{"~~[a]{red}~~", `<del><span class="fx-red">a</span></del>`},
		// 不算的，原样显示
		{"[x]{}", "[x]{}"},
		{"[x]{ }", "[x]{ }"},
		{"[x]{nope}", "[x]{nope}"},
		{"[x]{red nope}", "[x]{red nope}"},
		{"[]{red}", "[]{red}"},
		{"[x] {red}", "[x] {red}"},
		{"x]{red}", "x]{red}"},
		{`\[x]{red}`, "[x]{red}"},
		{"`[x]{red}`", "<code>[x]{red}</code>"},
		{"[x](https://a.com){red}", `<a href="https://a.com"` + link + `x</a>{red}`},
		{"[a <https://a.com/]{red}>", `[a <a href="https://a.com/%5D%7Bred%7D"` + link + `https://a.com/]{red}</a>`},
		{`[x]{red" onclick="a}`, `[x]{red&quot; onclick=&quot;a}`},
	} {
		got, err := Render(c.in)
		if want := "<p>" + c.want + "</p>"; err != nil || strings.TrimSpace(got) != want {
			t.Errorf("Render(%q)\n得到 %s\n应为 %s", c.in, got, want)
		}
		if got, _, err := RenderInline(c.in, nil); err != nil || got != c.want {
			t.Errorf("RenderInline(%q)\n得到 %s\n应为 %s", c.in, got, c.want)
		}
	}
	// 图片不受影响；一行一行地认，跨行的不算。
	if got, _ := Render("![x]{red}"); strings.TrimSpace(got) != "<p>![x]{red}</p>" {
		t.Errorf("图片：%s", got)
	}
	if got, _ := Render("[a\nb]{red}"); strings.Contains(got, "fx-") {
		t.Errorf("跨行：%s", got)
	}
	// 每一行各找各的，列表和引用里也认。
	got, _ := Render("[a]{red}\n[b]{blue}\n\n- [c]{big}\n\n> [d]{u}")
	for _, want := range []string{`<span class="fx-red">a</span><br>`, `<span class="fx-blue">b</span>`, `<li><span class="fx-big">c</span></li>`, "<u>d</u>"} {
		if !strings.Contains(got, want) {
			t.Errorf("几行：%s\n里没有 %s", got, want)
		}
	}
}

func TestFXDepth(t *testing.T) {
	got, _ := Render(strings.Repeat("[", 30) + "x" + strings.Repeat("]{red}", 30))
	if n := strings.Count(got, "fx-red"); n != maxFXDepth {
		t.Errorf("套了 %d 层：%s", n, got)
	}
	// 写满方括号也不慢。
	for _, src := range []string{
		strings.Repeat("[", 20000), strings.Repeat("[", 10000) + strings.Repeat("]{red}", 1600),
		strings.Repeat("[x]{red}", 2500), strings.Repeat("[`]{red}", 2500), strings.Repeat("**[a", 5000) + "]{red}",
	} {
		at := time.Now()
		if _, err := Render(src); err != nil || time.Since(at) > 3*time.Second {
			t.Errorf("%.20s… 用了 %v，%v", src, time.Since(at), err)
		}
	}
}

func TestCenter(t *testing.T) {
	got, err := Render(":::center\n# 标题\n[红]{red}\n:::\n后面")
	want := "<div class=\"fx-center\">\n<h1>标题</h1>\n<p><span class=\"fx-red\">红</span></p>\n</div>\n<p>后面</p>\n"
	if err != nil || got != want {
		t.Errorf("得到 %s\n应为 %s", got, want)
	}
	if tw, _ := Render(":::置中\n# 标题\n[红]{紅}\n:::\n后面"); tw != want {
		t.Errorf("繁体写法得到 %s", tw)
	}
	if HasSpoiler(":::居中\nx\n:::") || WritesReplyOnly(":::center\nx\n:::") {
		t.Error("居中不是剧透，也不是回复可见")
	}
	got, _ = Render("::::spoiler 结局\n:::center\n管家\n:::\n||x||\n::::\n完")
	if !strings.Contains(got, "<div class=\"fx-center\">\n<p>管家</p>\n</div>\n<p>"+sp) || !strings.HasSuffix(got, "</details>\n<p>完</p>\n") {
		t.Errorf("套在剧透里：%s", got)
	}
	if h := HideSpoilers(got); strings.Contains(h, "管家") || !strings.Contains(h, "结局") {
		t.Errorf("盖住以后：%s", h)
	}
}

func TestStripFX(t *testing.T) {
	for in, want := range map[string]string{
		"看[这里]{red}和[[大]{big}字]{blue}\n[x]{nope}": "看这里和大字\n[x]{nope}",
		"[链接](https://a.com) [**粗**]{red}":        "[链接](https://a.com) **粗**",
		"没有":                                      "没有",
	} {
		if got := StripFX(in); got != want {
			t.Errorf("StripFX(%q) = %q，应为 %q", in, got, want)
		}
	}
	src := "甲[乙]{red}\n[[丙]{big}]{blue}丁"
	var cut strings.Builder
	at := 0
	for _, m := range FXMarks(src) {
		cut.WriteString(src[at:m[0]])
		at = m[1]
	}
	if got := cut.String() + src[at:]; got != "甲[乙]\n[[丙]]丁" {
		t.Errorf("FXMarks 去掉以后：%q", got)
	}
}
