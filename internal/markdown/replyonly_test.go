package markdown

import (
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
