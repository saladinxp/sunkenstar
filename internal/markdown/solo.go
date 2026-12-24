package markdown

import (
	"html"
	"regexp"
	"strings"
)

// 单独一行的网址。正文最外层的段落里，一个直接贴的网址单独占一行时，帖子页可以把这一行换成一张卡片
// （标题、简介和图，见 web 包 linkcards.go）。和视频一样：写成 [文字](地址) 的、夹在句子里的、引用和列表里的还是链接。
//
// 是在显示的时候从渲染好的 HTML 里找的，不改存下来的正文：以前的帖子、导入的帖子也认得，
// 卡片抓不到、站长关掉了的时候原样还是链接。只认这个包自己写出来的 HTML。

// soloLink 是单独一行的网址渲染出来的样子。显示的字是网址本身才算（[点这里](地址) 不算）。
var soloLink = regexp.MustCompile(`^\s*<a href="(https?://[^"]+)" rel="` + linkRel + `">(?:https?://|www\.)[^<]*</a>\s*$`)

// 里面还能装段落的几种标签：在它们里面的段落不算最外层。
var holds = map[string]bool{"blockquote": true, "ul": true, "ol": true, "li": true, "div": true, "details": true, "table": true, "figure": true, "pre": true, "section": true}

// SoloLinks 按顺序返回渲染好的正文 h 里单独一行的网址。
func SoloLinks(h string) []string {
	var out []string
	MapSoloLinks(h, func(u string) (string, bool) {
		out = append(out, u)
		return "", false
	})
	return out
}

// MapSoloLinks 把单独一行的网址换成 f 给的 HTML（一个块）。f 第二个值是 false 的那行不动。
// 网址前后的文字各成一段。
func MapSoloLinks(h string, f func(url string) (string, bool)) string {
	if !strings.Contains(h, `<a href="http`) {
		return h
	}
	var b strings.Builder
	depth, done := 0, 0 // 在几层容器里；h[:done] 已经写进 b 了
	for i := 0; i < len(h); {
		j := strings.IndexByte(h[i:], '<')
		if j < 0 {
			break
		}
		i += j
		name, end := tagAt(h, i)
		switch {
		case name == "p" && depth == 0:
			k := strings.Index(h[end:], "</p>")
			if k < 0 {
				i = len(h)
				continue
			}
			inner, after := h[end:end+k], end+k+len("</p>")
			if out, ok := soloLines(inner, h[i:end], f); ok {
				b.WriteString(h[done:i])
				b.WriteString(out)
				done = after
			}
			i = after
		case strings.HasPrefix(name, "/") && holds[name[1:]]:
			depth--
			i = end
		case holds[name]:
			depth++
			i = end
		default:
			i = end
		}
	}
	if done == 0 {
		return h
	}
	b.WriteString(h[done:])
	return b.String()
}

// tagAt 是 h[i] 这个 < 开头的标签：名字（关的带着 /）和它后面的位置。属性里的 > 已经转义过。
func tagAt(h string, i int) (string, int) {
	j := strings.IndexByte(h[i:], '>')
	if j < 0 {
		return "", len(h)
	}
	name := h[i+1 : i+j]
	if k := strings.IndexAny(name, " \n"); k >= 0 {
		name = name[:k]
	}
	return name, i + j + 1
}

// soloLines 看一个段落里的每一行，open 是这一段的开头标签。一行都没换时返回 false。
func soloLines(inner, open string, f func(string) (string, bool)) (string, bool) {
	if !strings.Contains(inner, `<a href="http`) {
		return "", false
	}
	var b strings.Builder
	var text []string
	flush := func() {
		if s := strings.Join(text, "<br>\n"); strings.TrimSpace(s) != "" {
			b.WriteString(open + s + "</p>\n")
		}
		text = nil
	}
	changed, nest := false, 0
	for _, l := range strings.Split(inner, "<br>\n") {
		// 粗体、文字效果这些能跨着几行：在它们里面的不能单独拿出来
		if m := soloLink.FindStringSubmatch(l); m != nil && nest == 0 {
			if card, ok := f(html.UnescapeString(m[1])); ok {
				flush()
				b.WriteString(card + "\n")
				changed = true
				continue
			}
		}
		nest += openTags(l)
		text = append(text, l)
	}
	if !changed {
		return "", false
	}
	flush()
	return strings.TrimSuffix(b.String(), "\n"), true
}

// openTags 是一行里开了还没关的标签有几个。
func openTags(l string) int {
	n := 0
	for i := 0; i < len(l); {
		j := strings.IndexByte(l[i:], '<')
		if j < 0 {
			break
		}
		name, end := tagAt(l, i+j)
		switch {
		case name == "br" || name == "img" || name == "":
		case name[0] == '/':
			n--
		default:
			n++
		}
		i = end
	}
	return n
}
