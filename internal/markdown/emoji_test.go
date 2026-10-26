package markdown

import (
	"slices"
	"strings"
	"testing"
)

var testEmoji = map[string]Emoji{
	"happy": {Code: "happy", Src: "/static/emoji/happy.svg", Width: 64, Height: 64},
	"吃瓜":    {Code: "吃瓜", Src: "/uploads/2026/12/aa.png", Width: 120, Height: 96},
	"cat":   {Code: "cat", Src: "/uploads/2026/12/cat.gif", Sticker: true},
	"evil":  {Code: "evil", Src: "javascript:alert(1)"},
}

func TestEmojiCodes(t *testing.T) {
	got := EmojiCodes("早 :Happy: 12:30:45 :吃瓜::happy: `:cat:` a:b c: :x-y: :" + strings.Repeat("长", 25) + ": :12: :a_1:")
	// "30" 全是数字，不能当代码；代码块里的也算候选（渲染时不换）。
	want := []string{"happy", "吃瓜", "cat", "a_1"}
	if !slices.Equal(got, want) {
		t.Fatalf("候选 %q，应为 %q", got, want)
	}
	for code, ok := range map[string]bool{"happy": true, "吃瓜": true, "a_1": true, "12": false, "": false, "x-y": false, strings.Repeat("长", 24): true, strings.Repeat("长", 25): false} {
		if EmojiCodeOK(code) != ok {
			t.Fatalf("EmojiCodeOK(%q) 应为 %v", code, ok)
		}
	}
}

func TestEmojiRender(t *testing.T) {
	out, _, err := RenderWith("今天 :happy: 去吃瓜:吃瓜:，12:30:45 :nope: `:happy:`", Options{Emoji: testEmoji})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `<img class="emoji" src="/static/emoji/happy.svg" alt=":happy:" title=":happy:" width="64" height="64" loading="lazy" decoding="async">`) {
		t.Fatalf("表情应换成图片：%s", out)
	}
	if !strings.Contains(out, `src="/uploads/2026/12/aa.png" alt=":吃瓜:"`) || !strings.Contains(out, "12:30:45 :nope:") || !strings.Contains(out, "<code>:happy:</code>") {
		t.Fatalf("中文代码、时间、不存在的代码、行内代码：%s", out)
	}
	if strings.Contains(out, "emoji-only") {
		t.Fatal("有文字的段落不放大")
	}
	// 大小写不分（图片说明用存着的代码）；危险地址不换。
	out, _, _ = RenderWith(":HAPPY: :evil:", Options{Emoji: testEmoji})
	if !strings.Contains(out, `alt=":happy:"`) || !strings.Contains(out, " :evil:") || strings.Contains(out, "javascript") {
		t.Fatalf("大写和危险地址：%s", out)
	}
	// 只有表情的段落放大；贴纸是大图，不算。
	out, _, _ = RenderWith(":happy: :吃瓜:\n:happy:\n\n:cat:\n\n"+strings.Repeat(":happy:", MaxBigEmoji+1), Options{Emoji: testEmoji})
	if strings.Count(out, `<p class="emoji-only">`) != 1 || !strings.Contains(out, `<p class="emoji-only"><img class="emoji"`) {
		t.Fatalf("只有表情的段落放大，超过 %d 个不放大：%s", MaxBigEmoji, out)
	}
	if !strings.Contains(out, `<p><img class="sticker" src="/uploads/2026/12/cat.gif" alt=":cat:" title=":cat:" loading="lazy" decoding="async"></p>`) {
		t.Fatalf("贴纸：%s", out)
	}
	// 链接文字里、引用里也换；没给表情时原样。
	out, _, _ = RenderWith("> 引用 :happy:\n\n[看 :happy:](https://example.com)", Options{Emoji: testEmoji})
	if strings.Count(out, `class="emoji"`) != 2 {
		t.Fatalf("引用和链接里的表情：%s", out)
	}
	out, _, _ = RenderWith(":happy:", Options{})
	if !strings.Contains(out, ":happy:") || strings.Contains(out, "<img") {
		t.Fatal("没给表情时原样")
	}
}

func TestEmojiInline(t *testing.T) {
	out, _, err := RenderInlineWith("哈哈 :happy: :cat: @nobody", Options{Emoji: testEmoji})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "sticker") || strings.Count(out, `<img class="emoji"`) != 2 || strings.HasPrefix(out, "<p") {
		t.Fatalf("楼中楼里贴纸也是小图：%s", out)
	}
}
