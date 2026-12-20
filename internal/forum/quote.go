package forum

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"sunkenstar/internal/markdown"
)

// 引用回复：点某一楼的"引用"，回复框里放进一段 Markdown 引用块，第一行是"@作者 #楼层"（楼层号链接到那一楼），
// 下面是原文的摘要。摘要只取开头几行、去掉格式，免得回复里堆着长长的原文。
// 引用块里的 @ 只显示成链接，不发提醒（见 markdown 包），被引用的人由 reply_to 通知。

const (
	quoteMaxLines = 3
	quoteMaxRunes = 120
)

// QuoteLabels 是摘要里替换掉的内容显示成什么（跟着界面语言）。
type QuoteLabels struct {
	Image string // 图片，比如"[图片]"
	Code  string // 代码块，比如"[代码]"
}

var (
	quoteImageRe   = regexp.MustCompile(`!\[[^\]\n]*\]\([^)\n]*\)`)
	quoteLinkRe    = regexp.MustCompile(`\[([^\]\n]*)\]\([^)\n]*\)`)
	quoteHeadingRe = regexp.MustCompile(`^#{1,6}\s+`)
	quoteFenceRe   = regexp.MustCompile(`^:{3,}\s*(?i:center|居中|置中)?$`) // 居中的一段的头尾（剧透的在 maskedBody 里就没有了）
	quoteRuleRe    = regexp.MustCompile(`^(?:[-*_=]\s*){3,}$|^=+$`)
	quoteTableRe   = regexp.MustCompile(`^\|?\s*:?-+:?\s*(?:\|\s*:?-+:?\s*)*\|?$`)
)

// QuoteText 生成引用某一楼的 Markdown，结尾空一行，接着就能写回复。
// link 是楼层的地址，为空时楼层号不加链接。
func QuoteText(name string, floor int, link, body string, l QuoteLabels) string {
	return quoteText("@"+name, floor, link, body, l)
}

// QuoteTextAnon 和 QuoteText 一样，只是第一行写的是匿名代号（"**匿名海獭** #3"）：不带 @，
// 免得代号碰巧和某个用户名一样时变成提到他。
func QuoteTextAnon(alias string, floor int, link, body string, l QuoteLabels) string {
	return quoteText("**"+strings.NewReplacer("*", "", "_", "", "[", "", "]", "").Replace(alias)+"**", floor, link, body, l)
}

func quoteText(who string, floor int, link, body string, l QuoteLabels) string {
	head := "#" + strconv.Itoa(floor)
	if link != "" {
		head = "[" + head + "](" + link + ")"
	}
	var b strings.Builder
	b.WriteString("> " + who + " " + head + "\n")
	// 作者和楼层单独一段，页面上显示成引用块的小标题。
	lines := quoteExcerpt(body, l)
	if len(lines) > 0 {
		b.WriteString(">\n")
	}
	for _, line := range lines {
		b.WriteString("> " + line + "\n")
	}
	b.WriteString("\n")
	return b.String()
}

// Excerpt 是一层楼的一行摘要（个人主页的"回复"列表用）：取法和引用摘要一样，跳过别人的引用，
// 图片、代码块换成标记，几行用空格连起来，最多 120 个字。
func Excerpt(body string, l QuoteLabels) string {
	return strings.Join(excerptLines(plainBody(body, l), l), " ")
}

// quoteExcerpt 返回摘要的几行：跳过空行、别人的引用、分隔线和表格分隔行，代码块换成一个标记，
// 图片换成标记，链接只留文字。最多 3 行、120 个字，截断时末尾加"…"。
// 剧透盖住（见 maskedBody），文字的颜色、大小去掉。结果还是 Markdown，要放进回复框里。
func quoteExcerpt(body string, l QuoteLabels) []string {
	return excerptLines(markdown.StripFX(maskedBody(body, l)), l)
}

func excerptLines(body string, l QuoteLabels) []string {
	var lines []string
	fence := ""
	more := false
	for _, raw := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			line = l.Code
		} else {
			if line == "" || strings.HasPrefix(line, ">") || quoteRuleRe.MatchString(line) || quoteTableRe.MatchString(line) || quoteFenceRe.MatchString(line) {
				continue
			}
			line = quoteHeadingRe.ReplaceAllString(line, "")
			line = quoteImageRe.ReplaceAllString(line, l.Image)
			line = strings.TrimSpace(quoteLinkRe.ReplaceAllString(line, "$1"))
		}
		if line == "" {
			continue
		}
		if len(lines) == quoteMaxLines {
			more = true
			break
		}
		lines = append(lines, line)
	}

	left := quoteMaxRunes
	for i, line := range lines {
		n := utf8.RuneCountInString(line)
		if n <= left {
			left -= n
			continue
		}
		lines[i] = cutRunes(line, left)
		lines = lines[:i+1]
		more = true
		break
	}
	if more && len(lines) > 0 {
		lines[len(lines)-1] += "…"
	}
	return lines
}

var (
	quoteDiceRe  = regexp.MustCompile(`<div class="dice[^>]* data-dice="([^"]*)">.*?</div>`)
	quoteVideoRe = regexp.MustCompile(`<figure class="video[^>]*>.*? (?:href|src)="([^"]*)".*?</figure>`)
)

// 渲染好的骰子块里的写法和结果：有总和的是总和，只掷一个的是那一个的点数，还没掷的是问号（对不上）。
var rolledRe = regexp.MustCompile(`<div class="dice" data-dice="([^"]*)">.*?(?:<b class="dice-total">(-?\d+)</b>|<span class="die">(\d+)</span></span></div>)`)

// ShowRolls 把原文里的骰子行换成掷出来的结果（"🎲 2d6 = 9"），给引用、摘要用：别人想看的是几点，不是 /roll 2d6。
// 结果从渲染好的正文里拿，按顺序对；有一个对不上（比如写在列表、代码里的 /roll 只是文字）就整段原样返回。
func ShowRolls(body, bodyHTML string) string {
	rolled := rolledRe.FindAllStringSubmatch(bodyHTML, -1)
	if len(rolled) == 0 {
		return body
	}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	n := 0
	for i, line := range lines {
		d, ok := markdown.RollLine(line)
		if !ok {
			continue
		}
		if n == len(rolled) || html.UnescapeString(rolled[n][1]) != d.String() {
			return body
		}
		lines[i] = "🎲 " + d.String() + " = " + rolled[n][2] + rolled[n][3]
		n++
	}
	if n != len(rolled) {
		return body
	}
	return strings.Join(lines, "\n")
}

// maskedBody 把 Markdown 原文里的剧透盖住，给直接拿原文做摘要的地方用；没有剧透时原样返回。
// 有剧透时不在原文里找（和真正的解析对不上就会漏出来），而是渲染一遍、盖住，再变回一行行的文字：
// 引用去掉，图片、代码块换成标记，骰子还是 /roll 那一行，视频是它的地址，粗体这些格式没有了。
func maskedBody(body string, l QuoteLabels) string {
	if !markdown.HasSpoiler(body) {
		return body
	}
	return renderedBody(body, l)
}

// plainBody 是显示成纯文字的摘要用的：除了盖住剧透，原文里有 Markdown 的记号时也渲染一遍再取文字。
// 用普通模式发帖的人不知道自己写了 **、[文字]{red}、\*，摘要里不该冒出来。
func plainBody(body string, l QuoteLabels) string {
	if strings.Contains(body, "**") || strings.Contains(body, "]{") || strings.Contains(body, "~~") || strings.ContainsRune(body, '\\') {
		return renderedBody(body, l)
	}
	return maskedBody(body, l)
}

func renderedBody(body string, l QuoteLabels) string {
	h, err := markdown.Render(body)
	if err != nil {
		return markdown.SpoilerMask
	}
	h = quoteDiceRe.ReplaceAllString(markdown.HideSpoilers(h), "<p>/roll $1</p>")
	h = quoteVideoRe.ReplaceAllString(h, "<p>$1</p>")
	var b strings.Builder
	quote := 0 // 在几层引用里
	put := func(s string) {
		if quote == 0 {
			b.WriteString(s)
		}
	}
	for len(h) > 0 {
		i := strings.IndexByte(h, '<')
		if i < 0 {
			put(h)
			break
		}
		put(h[:i])
		j := strings.IndexByte(h[i:], '>')
		if j < 0 {
			break
		}
		tag := h[i+1 : i+j]
		h = h[i+j+1:]
		switch {
		case strings.HasPrefix(tag, "blockquote"):
			quote++
		case tag == "/blockquote":
			quote--
		case tag == "pre", strings.HasPrefix(tag, "pre "):
			put("\n" + l.Code + "\n")
			_, h, _ = strings.Cut(h, "</pre>")
		case strings.HasPrefix(tag, "img "):
			put(l.Image)
		case blockTag(tag):
			put("\n")
		}
	}
	return html.UnescapeString(b.String())
}

// NotifyExcerpt 是通知里的一段原文：压成一行，剧透盖住，最多 n 个字。
func NotifyExcerpt(body string, n int, l QuoteLabels) string {
	return excerpt(strings.Join(strings.Fields(plainBody(body, l)), " "), n)
}

// cutRunes 截取前 n 个字。截断处落在网址中间时连网址一起去掉，免得留下一个打不开的半截链接。
func cutRunes(s string, n int) string {
	i := 0
	for pos := range s {
		if i == n {
			s = s[:pos]
			break
		}
		i++
	}
	if sp := strings.LastIndexAny(s, " \t"); strings.Contains(s[sp+1:], "://") || strings.HasPrefix(s[sp+1:], "www.") {
		s = s[:sp+1]
	}
	return strings.TrimRight(s, " \t")
}
