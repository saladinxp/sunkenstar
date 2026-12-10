package markdown

import (
	"strings"

	"github.com/yuin/goldmark/ast"
)

// 回复可见：单独一行 :::hide 标题（也认 :::回复可见），结束时单独一行 :::，里面的内容回过帖的人才看得到。标题可以不写，
// 没回过帖的人也看得到标题。
//
// 渲染时不管谁在看，存进数据库的 HTML 里内容都在，圈在 <section class="reply-only"> 里。显示的时候再看：
// 看不到的人，用 SplitReplyOnly 把整段换掉，内容不会发给浏览器；摘要、搜索结果、订阅这些地方一律用 HideSpoilers 盖住。
// 只有这里会输出 section 和 header，用户写的尖括号、引号都转义过，所以按标签找不会认错。

const replyOnlyTag = `<section class="reply-only">`

// ReplyOnlyOpen 是渲染好的一段回复可见的开头，后面接着标题（转义过的）和 </header>。
const ReplyOnlyOpen = replyOnlyTag + `<header>`

// HasReplyOnly 表示渲染好的 HTML 里有没有回复可见的内容。
func HasReplyOnly(h string) bool { return strings.Contains(h, replyOnlyTag) }

// WritesReplyOnly 表示这段 Markdown 里有没有回复可见的内容。
func WritesReplyOnly(src string) bool {
	return strings.Contains(src, ":::") && hasNode(src, func(n ast.Node) bool {
		b, ok := n.(*SpoilerBlock)
		return ok && b.ReplyOnly
	})
}

// HTMLPart 是 SplitReplyOnly 切出来的一段：普通的 HTML，或者一段拿掉了的回复可见（只剩标题）。
type HTMLPart struct {
	HTML   string
	Hidden bool
	Title  string // 转义过的 HTML
}

// SplitReplyOnly 把渲染好的 HTML 按回复可见切开，里面的内容拿掉，只留标题。套着的跟着外面那层一起拿掉。
// 没有结束标签时后面的全部不要，宁可少显示。
func SplitReplyOnly(h string) []HTMLPart {
	var out []HTMLPart
	for {
		i := strings.Index(h, replyOnlyTag)
		if i < 0 {
			return append(out, HTMLPart{HTML: h})
		}
		title, _, _ := strings.Cut(strings.TrimPrefix(h[i:], ReplyOnlyOpen), "</header>")
		out = append(out, HTMLPart{HTML: h[:i]}, HTMLPart{Hidden: true, Title: title})
		h = skipElement(h[i:], "section")
	}
}

// replyOnlyMasked 把回复可见的内容换成 SpoilerMask，留下标题。
func replyOnlyMasked(h string) string {
	if !HasReplyOnly(h) {
		return h
	}
	var b strings.Builder
	for _, p := range SplitReplyOnly(h) {
		if p.Hidden {
			b.WriteString("<p>" + strings.TrimSpace(p.Title+" "+SpoilerMask) + "</p>")
		} else {
			b.WriteString(p.HTML)
		}
	}
	return b.String()
}
