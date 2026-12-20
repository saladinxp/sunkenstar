package forum

import (
	"strings"
	"testing"

	"sunkenstar/internal/markdown"
)

func TestQuoteText(t *testing.T) {
	l := QuoteLabels{Image: "[图片]", Code: "[代码]"}
	cases := []struct {
		name, body, want string
	}{
		{"plain", "你好\n\n世界", "> @阿猫 [#3](/t/1#f3)\n>\n> 你好\n> 世界\n\n"},
		{
			"skips quotes, rules, headings and tables",
			"> @小狗 #2\n> 原来的话\n\n## 标题\n---\n| a | b |\n|---|:-:|\n| 1 | 2 |",
			"> @阿猫 [#3](/t/1#f3)\n>\n> 标题\n> | a | b |\n> | 1 | 2 |\n\n",
		},
		{
			"images, links and code",
			"看图 ![猫](/uploads/x.webp)\n[官网](https://example.com) 见\n```go\nfmt.Println(1)\n```\n完",
			"> @阿猫 [#3](/t/1#f3)\n>\n> 看图 [图片]\n> 官网 见\n> [代码]…\n\n",
		},
		{"empty body", "```\nonly code\n```", "> @阿猫 [#3](/t/1#f3)\n>\n> [代码]\n\n"},
		{
			"spoilers",
			"> 引用 ||a||\n\n凶手是||管家||，**真的**\n/roll 2d6\n看 ![](/x.png)",
			"> @阿猫 [#3](/t/1#f3)\n>\n> 凶手是███，真的\n> /roll 2d6\n> 看 [图片]\n\n",
		},
		{
			"spoiler block, video and code",
			":::spoiler 结局\n管家\n:::\nhttps://www.bilibili.com/video/BV1GJ411x7h7\n\n```\na < b\n```",
			"> @阿猫 [#3](/t/1#f3)\n>\n> 结局 ███\n> https://www.bilibili.com/video/BV1GJ411x7h7\n> [代码]\n\n",
		},
		{"not a spoiler", "if a || b || c {", "> @阿猫 [#3](/t/1#f3)\n>\n> if a || b || c {\n\n"},
		{"crlf", "一\r\n二\r\n三\r\n四", "> @阿猫 [#3](/t/1#f3)\n>\n> 一\n> 二\n> 三…\n\n"},
	}
	for _, c := range cases {
		if got := QuoteText("阿猫", 3, "/t/1#f3", c.body, l); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}

	// 没有链接时只写楼层号。
	if got := QuoteText("Mochi", 12, "", "hi", l); got != "> @Mochi #12\n>\n> hi\n\n" {
		t.Errorf("no link: %q", got)
	}

	// 超过 120 个字截断，加省略号。
	long := strings.Repeat("字", 200)
	got := QuoteText("阿猫", 3, "", long, l)
	if !strings.Contains(got, "> "+strings.Repeat("字", 120)+"…\n") {
		t.Errorf("long body: %q", got)
	}
	// 截断处在网址中间时整个网址去掉。
	got = QuoteText("阿猫", 3, "", strings.Repeat("字", 110)+" https://example.com/a/very/long/path", l)
	if strings.Contains(got, "http") || !strings.Contains(got, strings.Repeat("字", 110)+"…") {
		t.Errorf("cut url: %q", got)
	}
}

func TestExcerpt(t *testing.T) {
	l := QuoteLabels{Image: "[图片]", Code: "[代码]"}
	cases := []struct{ body, want string }{
		{"> @小狗 [#2](/t/1#f2)\n>\n> 原来的话\n\n同意楼上\n![猫](/u/x.webp)", "同意楼上 [图片]"},
		{"一\n二\n三\n四", "一 二 三…"},
		{"> 只有引用", ""},
		// 用普通模式发帖的人不知道自己写了记号，摘要里不该冒出来。
		{"[红字]{red}和 **粗体** 5\\*3", "红字和 粗体 5*3"},
		{":::center\n居中\n:::\n## 标题", "居中 标题"},
		{":::置中\n一句\n:::", "一句"},
		{"[写错了]{没这个}", "[写错了]{没这个}"},
	}
	for _, c := range cases {
		if got := Excerpt(c.body, l); got != c.want {
			t.Errorf("Excerpt(%q) = %q, want %q", c.body, got, c.want)
		}
	}
}

// 引用别人掷的骰子：引用里写着几点，不是 /roll 那行命令。对不上时原样不动。
func TestShowRolls(t *testing.T) {
	one := markdown.DiceHTML(markdown.Dice{N: 1, Sides: 6}, &markdown.Roll{Dice: markdown.Dice{N: 1, Sides: 6}, Faces: []int{5}})
	d := markdown.Dice{N: 2, Sides: 6, Mod: -9}
	sum := markdown.DiceHTML(d, &markdown.Roll{Dice: d, Faces: []int{1, 3}})
	pending := markdown.DiceHTML(markdown.Dice{N: 1, Sides: 6}, nil)
	for _, c := range []struct{ name, body, html, want string }{
		{"一个", "谁洗杯子：\n/roll 1d6", "<p>谁洗杯子：</p>\n" + one, "谁洗杯子：\n🎲 1d6 = 5"},
		{"加减的总和", "/roll 2d6-9\r\n\r\n输了", sum + "\n<p>输了</p>", "🎲 2d6-9 = -5\n\n输了"},
		{"两个按顺序", "/roll d6\n中间\n/ROLL 2d6-9", one + "\n<p>中间</p>\n" + sum, "🎲 1d6 = 5\n中间\n🎲 2d6-9 = -5"},
		{"代码里的不算，对不上就不动", "```\n/roll 1d6\n```\n/roll 1d6", "<pre>/roll 1d6</pre>" + one, "```\n/roll 1d6\n```\n/roll 1d6"},
		{"还没掷", "/roll 1d6", pending, "/roll 1d6"},
		{"没有骰子", "/roll 是什么", "<p>/roll 是什么</p>", "/roll 是什么"},
	} {
		if got := ShowRolls(c.body, c.html); got != c.want {
			t.Errorf("%s：得到 %q，应为 %q", c.name, got, c.want)
		}
	}
}
