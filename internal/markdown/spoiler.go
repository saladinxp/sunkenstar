package markdown

import (
	"regexp"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// 剧透：两种写法，都要读的人自己点开才看得到。
//
//   - 一句话：||凶手是管家||，盖成一条色块，点一下显示。里面可以有粗体、链接、表情这些行内格式；
//     两条竖线要挨着里面的字（"a || b" 不算），写在行内代码里的不算。楼中楼也认；
//   - 一大段：单独一行 :::spoiler 标题，结束时单独一行 :::（或者到帖子结尾），折叠成一块，标题可以不写。
//     里面什么都能放（引用、图片、列表、代码），也能套着用；代码里有单独一行 ::: 时，外面多写一个冒号（::::spoiler … ::::）。
//     视频和骰子只认最外层的段落，写在里面的还是链接和文字。
//
// 回复可见也是单独一行 :::hide 标题 … :::，和折叠块一样的解析，只是渲染成别的元素（见 replyonly.go）。
//
// 渲染出来的 HTML 里没有要翻译的字（正文渲染一次存起来，换界面语言也能用），"剧透"两个字由页面的 CSS、脚本加上。
// 摘要、搜索结果、订阅、分享卡片这些脱离帖子显示的地方点不开，一律用 HideSpoilers 换成 SpoilerMask。

// SpoilerMask 是点不开的地方代替剧透显示的字，不用翻译。
const SpoilerMask = "███"

// KindSpoiler 和 KindSpoilerBlock 是两种剧透在语法树里的节点类型。
var (
	KindSpoiler      = ast.NewNodeKind("Spoiler")
	KindSpoilerBlock = ast.NewNodeKind("SpoilerBlock")
	KindCenter       = ast.NewNodeKind("Center") // :::center，也是 SpoilerBlock，只是居中，不盖住什么（见 fx.go）
)

// Spoiler 是一句话的剧透。
type Spoiler struct{ ast.BaseInline }

func (n *Spoiler) Kind() ast.NodeKind { return KindSpoiler }

func (n *Spoiler) Dump(src []byte, level int) { ast.DumpHelper(n, src, level, nil, nil) }

// SpoilerBlock 是一大段的剧透，或者回复可见的一段（ReplyOnly），或者居中的一段（Center）。
type SpoilerBlock struct {
	ast.BaseBlock
	Title     string
	ReplyOnly bool
	Center    bool
	fence     int // 开头那行有几个冒号，结束那行至少要这么多
	done      bool
	from, to  int // 从开头那行到结束那行，在原文里是哪一段（盖住原文用，见 MaskReplyOnly）
}

// closedBy 表示 n 个冒号的一行结束的是不是这一层。套着写时优先结束里面那层：
// 里外都写三个冒号的话，第一个 ::: 不能把外面那层关掉，不然后面的剧透就露出来了。
func (n *SpoilerBlock) closedBy(colons int) bool {
	if colons < n.fence {
		return false
	}
	for c := n.LastChild(); c != nil; c = c.LastChild() {
		in, ok := c.(*SpoilerBlock)
		if ok && !in.done && (colons == in.fence || (colons > in.fence && colons != n.fence)) {
			return false
		}
	}
	return true
}

func (n *SpoilerBlock) Kind() ast.NodeKind {
	if n.Center {
		return KindCenter
	}
	return KindSpoilerBlock
}

func (n *SpoilerBlock) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"Title": n.Title}, nil)
}

type spoilerDelims struct{}

func (spoilerDelims) IsDelimiter(b byte) bool { return b == '|' }

func (spoilerDelims) CanOpenCloser(opener, closer *parser.Delimiter) bool {
	return opener.Char == closer.Char
}

func (spoilerDelims) OnMatch(int) ast.Node { return &Spoiler{} }

// spoilerParser 认 ||…||。不用 goldmark 自带的左右判断：那是给英文定的，
// 竖线挨着中文引号、括号时（是||“管家”||）会认不出来，这里只看里面那一侧是不是空白。
type spoilerParser struct{}

func (spoilerParser) Trigger() []byte { return []byte{'|'} }

func (spoilerParser) Parse(_ ast.Node, block text.Reader, pc parser.Context) ast.Node {
	before := block.PrecendingCharacter()
	if before == '|' { // 三条以上连着的不算；从中间数起也不算
		return nil
	}
	line, seg := block.PeekLine()
	n := 0
	for n < len(line) && line[n] == '|' {
		n++
	}
	if n != 2 {
		return nil
	}
	after := ' '
	if len(line) > n {
		after = util.ToRune(line, n)
	}
	canOpen, canClose := !util.IsSpaceRune(after), !util.IsSpaceRune(before)
	if !canOpen && !canClose {
		return nil
	}
	d := parser.NewDelimiter(canOpen, canClose, n, '|', spoilerDelims{})
	d.Segment = seg.WithStop(seg.Start + n)
	block.Advance(n)
	pc.PushDelimiter(d)
	return d
}

var spoilerOpen = regexp.MustCompile(`^(:{3,})[ \t]*(?i:(spoiler|剧透|劇透)|(center|居中|置中)|hide|回复可见|回覆可見)(?:[ \t]+(.*))?$`)

const maxSpoilerDepth = 8 // 折叠块最多套几层，再多的不认：正常用不到，套几千层会把服务器拖慢

// spoilerBlockParser 认 :::spoiler 标题 … :::。
type spoilerBlockParser struct{}

func (spoilerBlockParser) Trigger() []byte { return []byte{':'} }

func (spoilerBlockParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	line, seg := reader.PeekLine()
	pos := pc.BlockOffset()
	if pos < 0 || pos >= len(line) {
		return nil, parser.NoChildren
	}
	m := spoilerOpen.FindSubmatch([]byte(strings.TrimSpace(string(line[pos:]))))
	if m == nil {
		return nil, parser.NoChildren
	}
	depth := 0
	for p := parent; p != nil; p = p.Parent() {
		if _, ok := p.(*SpoilerBlock); ok {
			depth++
		}
	}
	if depth >= maxSpoilerDepth {
		return nil, parser.NoChildren
	}
	reader.AdvanceToEOL()
	return &SpoilerBlock{Title: strings.TrimSpace(string(m[4])), ReplyOnly: m[2] == nil && m[3] == nil, Center: m[3] != nil, fence: len(m[1]), from: seg.Start, to: seg.Stop}, parser.HasChildren
}

func (spoilerBlockParser) Continue(node ast.Node, reader text.Reader, _ parser.Context) parser.State {
	line, seg := reader.PeekLine()
	node.(*SpoilerBlock).to = seg.Stop
	if w, pos := util.IndentWidth(line, reader.LineOffset()); w < 4 {
		s := strings.TrimSpace(string(line[pos:]))
		if s != "" && strings.Trim(s, ":") == "" && node.(*SpoilerBlock).closedBy(len(s)) {
			reader.AdvanceToEOL()
			return parser.Close
		}
	}
	return parser.Continue | parser.HasChildren
}

func (spoilerBlockParser) Close(n ast.Node, _ text.Reader, _ parser.Context) {
	n.(*SpoilerBlock).done = true
}

func (spoilerBlockParser) CanInterruptParagraph() bool { return true }

func (spoilerBlockParser) CanAcceptIndentedLine() bool { return false }

const (
	spoilerTag    = `<span class="spoiler" tabindex="0">`
	spoilerBoxTag = `<details class="spoiler-box">`
)

type spoilerRenderer struct{}

func (spoilerRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(KindSpoiler, func(w util.BufWriter, _ []byte, _ ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			_, _ = w.WriteString(spoilerTag)
		} else {
			_, _ = w.WriteString(`</span>`)
		}
		return ast.WalkContinue, nil
	})
	reg.Register(KindSpoilerBlock, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		b := n.(*SpoilerBlock)
		open, mid, end := spoilerBoxTag+`<summary>`, "</summary>\n", "</details>\n"
		if b.ReplyOnly {
			open, mid, end = ReplyOnlyTag+`<header>`, "</header>\n", "</section>\n"
		}
		if entering {
			_, _ = w.WriteString(open)
			_, _ = w.Write(util.EscapeHTML([]byte(b.Title)))
			_, _ = w.WriteString(mid)
		} else {
			_, _ = w.WriteString(end)
		}
		return ast.WalkContinue, nil
	})
}

// HasSpoiler 表示这段正文渲染出来有没有剧透或者回复可见的内容。
func HasSpoiler(src string) bool {
	if !strings.Contains(src, "||") && !strings.Contains(src, ":::") {
		return false
	}
	return hasNode(src, func(n ast.Node) bool { return n.Kind() == KindSpoiler || n.Kind() == KindSpoilerBlock })
}

// hasNode 解析 src，看有没有 is 认的节点。
func hasNode(src string, is func(ast.Node) bool) bool {
	found := false
	doc := md.Parser().Parse(text.NewReader([]byte(src)))
	_ = ast.Walk(doc, func(n ast.Node, _ bool) (ast.WalkStatus, error) {
		if is(n) {
			found = true
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return found
}

// HideSpoilers 把渲染好的 HTML 里的剧透和回复可见的内容换成 SpoilerMask，整段的留下标题。用在点不开的地方。
// 用户写的尖括号在 HTML 里都转义过，这里找到的标签一定是自己输出的；万一对不上，后面的全部不要，宁可少显示。
func HideSpoilers(h string) string {
	h = replyOnlyMasked(h)
	const class = ` class="spoiler` // 两种开始标签共同的部分；正文里的引号会转义，不会碰上
	var b strings.Builder
	for {
		k := strings.Index(h, class)
		if k < 0 {
			b.WriteString(h)
			return b.String()
		}
		if i := k - len("<span"); i >= 0 && strings.HasPrefix(h[i:], spoilerTag) {
			b.WriteString(h[:i] + SpoilerMask)
			h = skipElement(h[i:], "span")
		} else if i := k - len("<details"); i >= 0 && strings.HasPrefix(h[i:], spoilerBoxTag) {
			title, _, _ := strings.Cut(strings.TrimPrefix(h[i+len(spoilerBoxTag):], "<summary>"), "</summary>")
			b.WriteString(h[:i] + "<p>" + strings.TrimSpace(title+" "+SpoilerMask) + "</p>")
			h = skipElement(h[i:], "details")
		} else {
			b.WriteString(h[:k+len(class)])
			h = h[k+len(class):]
		}
	}
}

// skipElement 跳过开头的一个 tag 元素（里面可以套着同样的），返回后面的部分；没有结束标签时返回空。
func skipElement(h, tag string) string {
	open, end := "<"+tag, "</"+tag+">"
	for depth := 0; ; {
		c := strings.Index(h, end)
		if c < 0 {
			return ""
		}
		if o := strings.Index(h[:c], open); o >= 0 {
			depth++
			h = h[o+len(open):]
			continue
		}
		h = h[c+len(end):]
		if depth--; depth <= 0 {
			return h
		}
	}
}
