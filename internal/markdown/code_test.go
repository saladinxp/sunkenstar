package markdown

import (
	"html"
	"regexp"
	"strings"
	"testing"
	"time"
)

var tagRe = regexp.MustCompile(`<[^>]*>`)

func TestCodeHighlight(t *testing.T) {
	for src, want := range map[string]string{
		"```python\ndef f(x):\n    return \"a\"  # 注释\n```":  `<pre data-lang="Python"><code><span class="hl-k">def </span><span class="hl-f">f</span>`,
		"```css\n.a { height: 1px; }\n```":                   `<pre data-lang="CSS"><code>`,
		"```bash\napt update && apt install -y ufw\n```":     `<pre data-lang="Bash"><code>`,
		"```diff\n-old\n+new\n```":                           `<span class="hl-del">-old`,
		"```\n<b>没写语言</b>\n```":                              "<pre><code>&lt;b&gt;没写语言&lt;/b&gt;\n</code></pre>",
		"```没有这种语言\n<b>\n```":                                "<pre><code>&lt;b&gt;\n</code></pre>",
		"```text\na < b\n```":                                "<pre><code>a &lt; b\n</code></pre>",
		"```html\"><script>\nx\n```":                         "<pre><code>x\n</code></pre>",
		"```" + strings.Repeat("a", 5000) + "\nx\n```":       "<pre><code>x\n</code></pre>",
		"```go\n" + strings.Repeat("x := 1\n", 6000) + "```": "<pre><code>x := 1\n", // 太长的不上色
	} {
		got, err := Render(src)
		if err != nil || !strings.Contains(got, want) {
			t.Errorf("%.40q：\n%.300s\n里面要有 %s", src, got, want)
		}
	}
}

// TestCodeHighlightKeepsText：上色不能改、不能丢代码里的字，也不能放出标签。
func TestCodeHighlightKeepsText(t *testing.T) {
	codes := []string{
		"<script>alert(1)</script>\n<a href=\"x\" onclick='y'>&amp;</a>\n", "a\tb\n\n\n  c\n", "\"没有结尾的字符串\n下一行\n", "/* 没关的注释\n", "\u200b中文 🍉 \\ ` $(x) ${y}\n", "\n\n开头空两行\n", "key: [1, 2\n- : ::\n", "\x00\x01\n",
	}
	for _, lang := range []string{"html", "js", "ts", "python", "go", "bash", "yaml", "json", "css", "sql", "php", "c", "java", "rust", "xml", "diff", "ini", "toml", "docker", "nginx", "lua", "markdown", "caddyfile", "http", "console", "powershell"} {
		for _, code := range codes {
			got, err := Render("```" + lang + "\n" + code + "```")
			if err != nil {
				t.Fatal(err)
			}
			for _, tag := range tagRe.FindAllString(got, -1) {
				if !regexp.MustCompile(`^</?(pre|code|span)( data-lang="[^"<>]*"| class="hl-[a-z]+")?>$`).MatchString(tag) {
					t.Errorf("%s：冒出了标签 %s", lang, tag)
				}
			}
			plain, _ := Render("```\n" + code + "```")
			if a, b := html.UnescapeString(tagRe.ReplaceAllString(got, "")), html.UnescapeString(tagRe.ReplaceAllString(plain, "")); a != b {
				t.Errorf("%s：字变了\n%q\n%q", lang, a, b)
			}
		}
	}
}

// TestCodeHighlightTime：故意写得很难分析的代码、塞满代码块的帖子，都不能把服务器拖住。
func TestCodeHighlightTime(t *testing.T) {
	check := func(name, src string) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			if _, err := Render(src); err != nil {
				t.Fatal(err)
			}
			if d := time.Since(start); d > 3*time.Second { // 平时一两百毫秒，机器忙的时候留点余地
				t.Errorf("用了 %v", d)
			}
		})
	}
	for lang, s := range map[string]string{"yaml": "[", "json": "/", "perl": "<", "sql": "/", "ruby": "(", "js": "/", "markdown": "*_", "php": "\"\\", "html": "<"} {
		check(lang, "```"+lang+"\n"+strings.Repeat(s, 16000/len(s))+"\n```")
	}
	check("很多块", strings.Repeat("```json\n"+strings.Repeat("/", 400)+"\n```\n", 200))
}
