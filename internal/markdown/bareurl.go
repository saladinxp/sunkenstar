package markdown

import (
	"bytes"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// 直接贴在正文里的网址。和 goldmark 自带的规则差三处：
//   - 方括号、花括号成对的才算在网址里（?f[a]=1、/{id}/），单个的不算，
//     不然 [看这里 https://a.com/x]{red} 里的 ]{red} 也会被连进网址。编辑框的普通模式（editor.js 的 TOKEN）是同一套。
//   - 紧跟在中文、全角标点、全角空格后面的也认（见 gluedURL）。自带的只认行首、空格和 *_~( 后面的。
//   - 方括号里的也认：[来源 https://a.com/x]。自带的怕它是 [文字](网址) 里的文字，只要前面有个没配对的 [ 就都不认；
//     这里看它所在的方括号关上以后是不是紧跟着 (，是的才不认（见 labelsOf）。
const urlTail = `(?:[/#?](?:[-a-zA-Z0-9@:%_+.~#$!?&/=();,'">\^` + "`" + `]|\[[\w%.-]*\]|\{[\w%.-]*\})*)?`

type bareURLs struct{}

func (bareURLs) Extend(m goldmark.Markdown) {
	p := anyURL{extension.NewLinkifyParser(
		extension.WithLinkifyURLRegexp(regexp.MustCompile(`^(?:http|https|ftp)://[-a-zA-Z0-9@:%._+~#=]{1,256}\.[a-z]+(?::\d+)?`+urlTail)),
		extension.WithLinkifyWWWRegexp(regexp.MustCompile(`^www\.[-a-zA-Z0-9@:%._+~#=]{1,256}\.[a-z]+`+urlTail)),
	)}
	m.Parser().AddOptions(
		parser.WithInlineParsers(util.Prioritized(p, 999), util.Prioritized(gluedURL{p}, 490)),
		parser.WithASTTransformers(util.Prioritized(labelURLs{}, 60)),
	)
}

// anyURL 是 goldmark 认网址的解析器，不是链接文字的方括号里的也认。
type anyURL struct{ parser.InlineParser }

func (a anyURL) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	if pc.IsInLinkLabel() {
		if _, pos := block.Position(); labelsOf(parent, block.Source(), pc).has(pos.Start) {
			return nil
		}
		pc = notInLabel{pc}
	}
	link, ok := a.InlineParser.Parse(parent, block, pc).(*ast.AutoLink)
	if !ok {
		return nil
	}
	// 网址后面紧跟着图片、链接、颜色（https://a.com/x![](/b.png)）：到那儿为止
	label := link.Label(block.Source())
	if at := marksAfterURL.FindIndex(label); at != nil {
		l, pos := block.Position()
		start := pos.Start - len(label)
		cut := ast.NewAutoLink(link.AutoLinkType, ast.NewTextSegment(text.NewSegment(start, start+at[0])))
		cut.Protocol = link.Protocol
		pos.Start = start + at[0]
		block.SetPosition(l, pos)
		return cut
	}
	return link
}

var marksAfterURL = regexp.MustCompile(`!?\[[^\[\]]*\][({]`)

type notInLabel struct{ parser.Context }

func (notInLabel) IsInLinkLabel() bool { return false }

// labels 是一段里哪些地方是链接文字、图片说明：从 [ 到和它配对的 ]，后面紧跟着 ( 的。从前到后排，套在里面的不另外记。
type labels struct {
	block ast.Node
	in    []text.Segment
}

var labelsKey = parser.NewContextKey()

// labelsOf 整段只看一遍，记在 pc 里：方括号里每个空格都会问到这里，每次都往后找的话，写满网址的长帖子会很慢。
func labelsOf(block ast.Node, src []byte, pc parser.Context) *labels {
	if l, ok := pc.Get(labelsKey).(*labels); ok && l.block == block {
		return l
	}
	l := &labels{block: block}
	pc.Set(labelsKey, l)
	var open []int // 还没配对的 [ 在哪儿
	lines := block.Lines()
	for i := range lines.Len() {
		for p, end := lines.At(i).Start, lines.At(i).Stop; p < end; p++ {
			switch src[p] {
			case '\\':
				p++
			case '[':
				open = append(open, p)
			case ']':
				if len(open) == 0 {
					continue
				}
				from := open[len(open)-1]
				open = open[:len(open)-1]
				if p+1 >= end || src[p+1] != '(' {
					continue
				}
				for len(l.in) > 0 && l.in[len(l.in)-1].Start > from {
					l.in = l.in[:len(l.in)-1]
				}
				l.in = append(l.in, text.NewSegment(from, p))
			}
		}
	}
	return l
}

func (l *labels) has(at int) bool {
	i := sort.Search(len(l.in), func(i int) bool { return l.in[i].Stop > at })
	return i < len(l.in) && l.in[i].Start < at
}

// labelURLs 把链接文字、图片说明里剩下的网址（<网址>、[文字][名字] 这种写法里的）换回普通的字：
// 链接里不能再套链接，图片说明里只能有字。
type labelURLs struct{}

func (labelURLs) Transform(doc *ast.Document, r text.Reader, _ parser.Context) {
	var in []*ast.AutoLink
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if a, ok := n.(*ast.AutoLink); ok && entering && inLink(a) {
			in = append(in, a)
		}
		return ast.WalkContinue, nil
	})
	for _, a := range in {
		a.Parent().ReplaceChild(a.Parent(), a, ast.NewString(a.Label(r.Source())))
	}
}

// gluedURL 认前面没有空格的网址、邮箱：链接：https://a.com、看www.a.com、邮箱：a@b.com。
// 中文里没有空格隔开，goldmark 又只在标点上停下来问，所以等到网址里的第一个标点（https 后面的冒号、www 后面的点、
// 邮箱的 @ 或者下划线）再往回看，把已经当成文字的那几个字母要回来，剩下的交给原来的解析器。
type gluedURL struct{ parser.InlineParser }

func (gluedURL) Trigger() []byte { return []byte{':', '.', '@', '_'} }

func (g gluedURL) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	last, ok := parent.LastChild().(*ast.Text)
	line, pos := block.Position()
	if !ok || last.Segment.Stop != pos.Start || last.SoftLineBreak() || last.HardLineBreak() {
		return nil
	}
	word := block.Source()[last.Segment.Start:last.Segment.Stop]
	n := 0 // 要回来几个字母
	switch block.Source()[pos.Start] {
	case ':':
		for _, s := range []string{"https", "http", "ftp"} {
			if bytes.HasSuffix(word, []byte(s)) {
				n = len(s)
				break
			}
		}
	case '.':
		if bytes.HasSuffix(word, []byte("www")) {
			n = 3
		}
	case '@', '_': // 下划线排在斜体前面看，不然 a_b@c.com 会从 b 开始认
		for n < len(word) && n < 64 && (isASCIIAlnum(word[len(word)-1-n]) || strings.IndexByte("._+-", word[len(word)-1-n]) >= 0) {
			n++
		}
	}
	// 前面要有字（在最前面的，原来的解析器已经看过了），而且不是英文字母、斜杠这些：那多半是别的地址里的一截
	prev, size := utf8.DecodeLastRune(word[:len(word)-n])
	if n == 0 || size == 0 || prev < utf8.RuneSelf && !strings.ContainsRune(`:,;"`, prev) {
		return nil
	}
	start := pos
	start.Start -= n
	block.SetPosition(line, start)
	link := g.InlineParser.Parse(parent, block, pc)
	if link == nil {
		return nil // 位置由 goldmark 放回去
	}
	last.Segment = last.Segment.WithStop(start.Start)
	return link
}

func isASCIIAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
