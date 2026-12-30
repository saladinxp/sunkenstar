package markdown

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestReplyOnly(t *testing.T) {
	for _, tc := range []struct{ name, src, masked string }{
		{"一段", "前面\n\n:::hide\n暗号\n:::\n\n后面", "<p>前面</p>\n<p>███</p>\n<p>后面</p>\n"},
		{"紧挨着上一行", "前面\n:::hide\n暗号\n:::\n后面", "<p>前面</p>\n<p>███</p>\n<p>后面</p>\n"},
		{"中文写法带标题", ":::回复可见 下载 <b>地址</b>\n暗号\n:::", "<p>下载 &lt;b&gt;地址&lt;/b&gt; ███</p>\n"},
		{"繁体写法", ":::回覆可見\n暗号\n:::\n后面", "<p>███</p>\n<p>后面</p>\n"},
		{"没写结束", "前面\n\n:::hide\n暗号\n\n暗号二", "<p>前面</p>\n<p>███</p>\n"},
		{"里面套剧透", ":::hide\n暗号\n:::spoiler 结局\n暗号二\n:::\n暗号三\n:::\n后面", "<p>███</p>\n<p>后面</p>\n"},
		{"套在剧透里", ":::spoiler 结局\n:::hide\n暗号\n:::\n暗号二\n:::\n后面", "<p>结局 ███</p>\n<p>后面</p>\n"},
		{"自己套自己", "::::hide\n暗号\n:::hide\n暗号二\n:::\n暗号三\n::::\n后面", "<p>███</p>\n<p>后面</p>\n"},
		{"列表里", "- 甲\n- :::hide\n  暗号\n  :::\n- 乙", "<ul>\n<li>甲</li>\n<li>\n<p>███</p>\n</li>\n<li>乙</li>\n</ul>\n"},
		{"引用里", "> 甲\n> :::hide\n> 暗号\n> :::\n\n后面", "<blockquote>\n<p>甲</p>\n<p>███</p>\n</blockquote>\n<p>后面</p>\n"},
		{"图片、代码", "::::hide\n![暗号](/uploads/暗号.png)\n\n```\n暗号\n:::\n暗号\n```\n::::\n后面", "<p>███</p>\n<p>后面</p>\n"},
	} {
		h, err := Render(tc.src)
		if err != nil {
			t.Fatal(err)
		}
		if !HasReplyOnly(h) || !WritesReplyOnly(tc.src) || !HasSpoiler(tc.src) {
			t.Errorf("%s：没认出来：%s", tc.name, h)
		}
		if got := HideSpoilers(h); got != tc.masked {
			t.Errorf("%s：盖住以后\n得到 %q\n应为 %q", tc.name, got, tc.masked)
		}
		if !strings.Contains(h, "暗号") {
			t.Errorf("%s：存着的 HTML 里应该有内容：%s", tc.name, h)
		}
		for _, p := range SplitReplyOnly(h) {
			if strings.Contains(p.HTML, "暗号") && !strings.Contains(tc.name, "剧透里") || strings.Contains(p.Title, "暗号") {
				t.Errorf("%s：拿掉以后还有：%+v", tc.name, p)
			}
		}
	}
	// 写在代码里的、别的字开头的、用户自己写的标签都不算。
	for _, src := range []string{
		"```\n:::hide\n暗号\n:::\n```", "`:::hide`", ":::hidden\n暗号\n:::", "看 :::hide 这个写法", ":::spoiler\n暗号\n:::",
		`<section class="reply-only"><header></header>暗号</section>`, "[a](/x '<section class=\"reply-only\">')",
	} {
		h, _ := Render(src)
		if HasReplyOnly(h) || WritesReplyOnly(src) {
			t.Errorf("%q 不该算回复可见：%s", src, h)
		}
	}
	// 标题留着，切出来的几段按顺序接起来。
	h, _ := Render("甲\n\n:::hide 一\n暗号\n:::\n\n乙\n\n:::hide\n暗号\n:::\n")
	ps := SplitReplyOnly(h)
	if len(ps) != 5 || !ps[1].Hidden || ps[1].Title != "一" || !ps[3].Hidden || ps[3].Title != "" || !strings.Contains(ps[2].HTML, "乙") {
		t.Errorf("切成了 %+v", ps)
	}
	if ps := SplitReplyOnly("甲<section class=\"reply-only\"><header></header>暗号"); len(ps) != 3 || ps[2].HTML != "" {
		t.Errorf("没有结束标签时后面的都不要：%+v", ps)
	}
}

// 接口给的是原文：回复可见的内容要从原文里拿掉，外面的一个字不少。
func TestMaskReplyOnly(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"没有", "一\n\n二", "一\n\n二"},
		{"一段", "前\n\n:::hide 下载\n密码 1234\n:::\n\n后", "前\n\n下载 ███\n\n后"},
		{"没标题、没结束", "前\n:::回复可见\n密码\n\n还有", "前\n███\n"},
		{"折叠块不动", ":::spoiler 剧透\n凶手\n:::\n", ":::spoiler 剧透\n凶手\n:::\n"},
		{"折叠块里的", ":::spoiler 甲\n外\n::::hide 乙\n密码\n::::\n外二\n:::\n", ":::spoiler 甲\n外\n乙 ███\n外二\n:::\n"},
		{"里面套着的一起", "::::hide 甲\n一\n:::hide 乙\n二\n:::\n三\n::::\n后", "甲 ███\n后"},
		{"代码里的结束行不算", "::::hide\n```\n:::\n密码\n```\n::::\n后", "███\n后"},
		{"代码里写着的不是", "```\n:::hide\n不是密码\n:::\n```\n", "```\n:::hide\n不是密码\n:::\n```\n"},
		{"引用里省了 >", "> :::hide\n> 密码一\n密码二\n\n后", "> ███\n\n后"},
		{"里面的链接地址", ":::hide\n[x]: https://example.com/密码\n:::\n后", "███\n后"},
		{"清单里", "- :::hide\n  密码\n  :::\n- 后", "- ███\n- 后"},
		{"两段", ":::hide 甲\n一\n:::\n中\n:::hide 乙\n二\n:::", "甲 ███\n中\n乙 ███\n"},
	} {
		if got := MaskReplyOnly(c.in); got != c.want {
			t.Errorf("%s：\n%q\n应该是\n%q", c.name, got, c.want)
		}
	}
}

// 随便拼：网页上没回过帖的人看不到的字，盖过的原文里也不能有；看得到的都还在。
func TestMaskReplyOnlyRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	marks := []string{":::hide", "::::hide 标题", ":::", "::::", ":::spoiler", ":::center", "```", "~~~", "", "", "> ", "> > ", "- ", "  ", "    ", "1. ", "# ", "> :::hide", "> :::", "- :::hide", "  :::", "> - ::::hide", "---", "| a | b |"}
	hid := 0
	for range 20000 {
		var b strings.Builder
		var words []string
		for i := range 3 + r.IntN(12) {
			m := marks[r.IntN(len(marks))]
			if strings.HasSuffix(m, " ") || m == "" && r.IntN(3) > 0 {
				w := fmt.Sprintf("w%dq", i)
				words, m = append(words, w), m+w
			}
			b.WriteString(m + "\n")
		}
		src := b.String()
		h, err := Render(src)
		if err != nil {
			t.Fatal(err)
		}
		out, seen := MaskReplyOnly(src), replyOnlyMasked(h)
		for _, w := range words {
			shown, kept := strings.Contains(seen, w), strings.Contains(out, w)
			if in := strings.Contains(h, w); in && !shown {
				if hid++; kept {
					t.Fatalf("%s 露出来了：\n%s\n盖过以后：\n%s", w, src, out)
				}
			}
			if shown && !kept {
				t.Fatalf("%s 多盖了：\n%s\n盖过以后：\n%s", w, src, out)
			}
		}
	}
	if hid < 5000 {
		t.Errorf("只盖住了 %d 个字，拼出来的不够像", hid)
	}
}
