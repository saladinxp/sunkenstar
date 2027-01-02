package markdown

import (
	"strings"
	"testing"
	"time"
)

// 网址后面跟着的方括号、花括号不能连进网址；网址里成对的照旧。
func TestBareURLBrackets(t *testing.T) {
	for in, want := range map[string]string{
		"[看这里 https://a.com/x]{red}":   `<span class="fx-red">看这里 <a href="https://a.com/x"`,
		"[https://a.com/x]{b}":         `<strong><a href="https://a.com/x"`,
		"[见 www.a.com/x]{big}":         `<span class="fx-big">见 <a href="http://www.a.com/x"`,
		"（参考 https://a.com/x] 后面":      `<a href="https://a.com/x"`,
		"https://a.com/?f[a]=1&b[]=2":  `<a href="https://a.com/?f%5Ba%5D=1&amp;b%5B%5D=2"`,
		"https://a.com/{id}/x":         `<a href="https://a.com/%7Bid%7D/x"`,
		"https://a.com/x_(y)?q=a,b;c!": `<a href="https://a.com/x_(y)?q=a,b;c"`,
		"www.a.com/x?y=1#z":            `<a href="http://www.a.com/x?y=1#z"`,
		"https://a.com:8080/x":         `<a href="https://a.com:8080/x"`,
		"**https://a.com/x**":          `<strong><a href="https://a.com/x"`,
		"[甲](https://a.com/x[1]y)":     `<a href="https://a.com/x%5B1%5Dy"`,
	} {
		got, err := Render(in)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(got, want) {
			t.Errorf("%q\n得到 %s\n没有 %s", in, got, want)
		}
	}
}

// 网址、邮箱紧跟在中文和全角标点后面也要变成链接，前后的字一个不少。
func TestBareURLAfterCJK(t *testing.T) {
	const u = `<a href="https://a.com/x" rel="nofollow ugc noopener">https://a.com/x</a>`
	const mail = `<a href="mailto:a.b_c@d.com" rel="nofollow ugc noopener">a.b_c@d.com</a>`
	for in, want := range map[string]string{
		"链接：https://a.com/x":                "链接：" + u,
		"链接:https://a.com/x":                "链接:" + u,
		"看https://a.com/x这里":                "看" + u + "这里",
		"（https://a.com/x）":                 "（" + u + "）",
		"“https://a.com/x”":                 "“" + u + "”",
		"　　https://a.com/x　后面":              "　　" + u + "　后面",
		"甲\u00a0https://a.com/x":            "甲\u00a0" + u,
		"😀https://a.com/x":                  "😀" + u,
		"甲https://a.com/x，https://a.com/x。": "甲" + u + "，" + u + "。",
		"甲*乙https://a.com/x*丙":              "甲<em>乙" + u + "</em>丙",
		"[甲https://a.com/x]{b}":             "<strong>甲" + u + "</strong>",
		"看www.a.com/x吧":                     `看<a href="http://www.a.com/x" rel="nofollow ugc noopener">www.a.com/x</a>吧`,
		"甲ftp://a.com/x":                    `甲<a href="ftp://a.com/x" rel="nofollow ugc noopener">ftp://a.com/x</a>`,
		"邮箱：a.b_c@d.com，":                   "邮箱：" + mail + "，",
		// 下面这些不动
		"[甲https://a.com/x](https://b.com/)": `<a href="https://b.com/" rel="nofollow ugc noopener">甲https://a.com/x</a>`,
		"`甲https://a.com/x`":                 "<code>甲https://a.com/x</code>",
		"xhttps://a.com/x":                   "xhttps://a.com/x",
		"甲git+https://a.com/x":               "甲git+https://a.com/x",
		"甲https：乙http: 丙www. 丁@ 戊https://":   "甲https：乙http: 丙www. 丁@ 戊https://",
		"甲https\\://a.com/x":                 "甲https://a.com/x",
	} {
		got, err := Render(in)
		if err != nil {
			t.Fatal(err)
		}
		if want = "<p>" + want + "</p>"; strings.TrimSpace(got) != want {
			t.Errorf("%q\n得到 %s\n应为 %s", in, got, want)
		}
		// 楼中楼只有一行，几种空格都压成一个
		plain := strings.NewReplacer("\u00a0", " ", "　", " ", "<p>", "", "</p>", "")
		if got, _, err := RenderInline(in, nil); err != nil || got != strings.Join(strings.Fields(plain.Replace(want)), " ") {
			t.Errorf("楼中楼：%q\n得到 %s\n应为 %s（%v）", in, got, want, err)
		}
	}
}

// 方括号里的网址也要认；真在链接文字、图片说明里的还是字。
func TestBareURLInBrackets(t *testing.T) {
	const a = ` rel="nofollow ugc noopener">`
	const u = `<a href="https://a.com/x"` + a + `https://a.com/x</a>`
	for in, want := range map[string]string{
		"[来源 https://a.com/x] 后面":                       "[来源 " + u + "] 后面",
		"[https://a.com/x]":                             "[" + u + "]",
		"没配对的 [ 后面 https://a.com/x":                     "没配对的 [ 后面 " + u,
		"[来源 https://a.com/x] 顺便 :-](笑)":                "[来源 " + u + "] 顺便 :-](笑)", // 后面不相干的 ](
		"[甲 [乙 https://a.com/x] 丙](https://b.com/)":     `<a href="https://b.com/"` + a + `甲 [乙 https://a.com/x] 丙</a>`,
		"【来源：https://a.com/x】":                          "【来源：" + u + "】",
		"[甲 https://a.com/x](https://b.com/)":           `<a href="https://b.com/"` + a + `甲 https://a.com/x</a>`,
		"[**甲** <https://a.com/x>](https://b.com/)":     `<a href="https://b.com/"` + a + `<strong>甲</strong> https://a.com/x</a>`,
		"[外 [甲 https://a.com/x](https://b.com/) a@b.co": `[外 <a href="https://b.com/"` + a + `甲 https://a.com/x</a> <a href="mailto:a@b.co"` + a + `a@b.co</a>`,
		"[https://a.com/`b`**c**\\_d](https://b.com/)":  `<a href="https://b.com/"` + a + `https://a.com/<code>b</code><strong>c</strong>_d</a>`,
		"[甲\nhttps://a.com/`b`\n乙](https://b.com/)":     `<a href="https://b.com/"` + a + "甲<br>\nhttps://a.com/<code>b</code><br>\n乙</a>",
		"[甲 https://a.com/x][乙]\n\n[乙]: https://b.com/": `<a href="https://b.com/"` + a + `甲 https://a.com/x</a>`,
		"[注 https://a.com/x\n[甲](https://b.com/)":       "[注 " + u + "<br>\n" + `<a href="https://b.com/"` + a + `甲</a>`,
		"https://a.com/x\\_b":                           u + "_b",
		"https://a.com/x![](/a.png)":                    u + `<a href="/a.png" class="img-link" target="_blank" rel="nofollow ugc noopener"><img src="/a.png" alt="" loading="lazy"></a>`,
		"https://a.com/x[b](https://b.com/)":            u + `<a href="https://b.com/"` + a + `b</a>`,
		"看www.a.com/x[b]{b}":                            `看<a href="http://www.a.com/x"` + a + `www.a.com/x</a><strong>b</strong>`,
		"![图 https://a.com/x @阿猫](/a.png)":              `<a href="/a.png" class="img-link" target="_blank" rel="nofollow ugc noopener"><img src="/a.png" alt="图 https://a.com/x @阿猫" loading="lazy"></a>`,
	} {
		got, _, err := RenderMentions(in, map[string]string{"阿猫": "阿猫"})
		if err != nil {
			t.Fatal(err)
		}
		if want = "<p>" + want + "</p>"; strings.TrimSpace(got) != want {
			t.Errorf("%q\n得到 %s\n应为 %s", in, got, want)
		}
	}
}

// 方括号里写满网址、空格也不慢：每一处都往后找一遍的话，两万字要几十毫秒，再长是平方地涨。
func TestBareURLInBracketsFast(t *testing.T) {
	for _, one := range []string{"http ", "http://a ", "www.\n", "https://a.com/x "} {
		took := func(n int) time.Duration {
			in := "[" + strings.Repeat(one, n)
			best := time.Hour
			for range 3 {
				start := time.Now()
				if _, err := Render(in); err != nil {
					t.Fatal(err)
				}
				best = min(best, time.Since(start))
			}
			return best
		}
		few, many := took(2000), took(16000)
		if many > 40*few && many > 200*time.Millisecond {
			t.Errorf("%q：2000 遍用了 %v，16000 遍用了 %v", one, few, many)
		}
	}
}
