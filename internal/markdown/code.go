package markdown

import (
	"bytes"
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// 代码块：第一行 ``` 后面写了认得的语言名就按语法上色，左上角标出语言。
// 颜色在 CSS 里（.hl-*，跟着配色和深浅变），这里只输出类名。没写、不认得、太长的按原样显示。

const (
	maxCodeHighlight  = 16 << 10               // 更长的代码不上色
	codeHighlightTime = 250 * time.Millisecond // 一篇里所有代码块加起来最多用这么久：有的语言碰上古怪的内容会很慢，到时间后面的就不上了
)

// codeKey 在渲染时设成 true。只为找 @ 和骰子解析一遍的时候不用上色。
var codeKey = parser.NewContextKey()

// codeBlocks 在渲染之前给写了语言名的代码块上好色，存在节点的属性里。放在这一步是因为要一篇一起算时间。
type codeBlocks struct{}

func (codeBlocks) Transform(doc *ast.Document, r text.Reader, pc parser.Context) {
	if pc.Get(codeKey) == nil {
		return
	}
	end := time.Now().Add(codeHighlightTime)
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		n, ok := node.(*ast.FencedCodeBlock)
		if !ok || !entering {
			return ast.WalkContinue, nil
		}
		if lang := n.Language(r.Source()); len(lang) > 0 {
			if name, out := highlight(string(lang), string(codeText(n, r.Source())), end); name != "" {
				n.SetAttributeString("lang", name)
				n.SetAttributeString("html", out)
			}
		}
		return ast.WalkContinue, nil
	})
}

func codeText(n *ast.FencedCodeBlock, src []byte) []byte {
	var b bytes.Buffer
	for i := range n.Lines().Len() {
		line := n.Lines().At(i)
		b.Write(line.Value(src))
	}
	return b.Bytes()
}

type codeRenderer struct{}

func (r codeRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindFencedCodeBlock, r.render)
}

func (codeRenderer) render(w util.BufWriter, src []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.FencedCodeBlock)
	if name, ok := n.AttributeString("lang"); ok {
		out, _ := n.AttributeString("html")
		_, _ = w.WriteString(`<pre data-lang="`)
		_, _ = w.Write(util.EscapeHTML([]byte(name.(string))))
		_, _ = w.WriteString(`"><code>`)
		_, _ = w.WriteString(out.(string))
	} else {
		_, _ = w.WriteString("<pre><code>")
		_, _ = w.Write(util.EscapeHTML(codeText(n, src)))
	}
	_, _ = w.WriteString("</code></pre>\n")
	return ast.WalkSkipChildren, nil
}

// highlight 给代码上色，最晚到 end。返回语言的正式名字和 HTML；不认得这种语言或者上不了色时名字是空的。
func highlight(lang, code string, end time.Time) (name, out string) {
	if len(code) > maxCodeHighlight || len(lang) > 30 || time.Now().After(end) {
		return "", ""
	}
	lexer := lexers.Get(lang)
	if lexer == nil || lexer == lexers.Fallback || lexer.Config().Name == "plaintext" {
		return "", ""
	}
	// 词法分析半路出错会 panic（chroma 的约定），那就不上色。
	defer func() {
		if recover() != nil {
			name, out = "", ""
		}
	}()
	next, err := lexer.Tokenise(nil, code)
	if err != nil {
		return "", ""
	}
	var b strings.Builder
	class, size := "", 0
	for t := next(); t != chroma.EOF; t = next() {
		if time.Now().After(end) {
			return "", ""
		}
		size += len(t.Value)
		c := codeClass(t.Type)
		if strings.TrimSpace(t.Value) == "" {
			c = class // 空白没有颜色，跟着前面的，少切几段
		}
		if c != class {
			if class != "" {
				b.WriteString("</span>")
			}
			if c != "" {
				b.WriteString(`<span class="hl-` + c + `">`)
			}
			class = c
		}
		b.Write(util.EscapeHTML([]byte(t.Value)))
	}
	if class != "" {
		b.WriteString("</span>")
	}
	if size < len(strings.TrimRight(code, "\n")) { // 少了内容，宁可不上色
		return "", ""
	}
	return lexer.Config().Name, b.String()
}

// codeClass 把几十种词归成七类：关键字、字符串、注释、数字、名字、标签和类型、增删的行。普通的返回空。
func codeClass(t chroma.TokenType) string {
	switch {
	case t == chroma.GenericInserted:
		return "add"
	case t == chroma.GenericDeleted:
		return "del"
	case t == chroma.GenericHeading, t == chroma.GenericSubheading:
		return "k"
	case t == chroma.KeywordType, t == chroma.NameClass, t == chroma.NameTag, t == chroma.NameNamespace, t == chroma.NameException, t == chroma.NameDecorator:
		return "t"
	case t == chroma.KeywordConstant:
		return "n"
	case t.InCategory(chroma.Keyword), t == chroma.OperatorWord:
		return "k"
	case t.InSubCategory(chroma.LiteralString):
		return "s"
	case t.InSubCategory(chroma.LiteralNumber):
		return "n"
	case t.InSubCategory(chroma.CommentPreproc):
		return "k"
	case t.InCategory(chroma.Comment):
		return "c"
	case t.InSubCategory(chroma.NameFunction), t.InSubCategory(chroma.NameBuiltin), t == chroma.NameAttribute, t == chroma.NameProperty, t.InSubCategory(chroma.NameVariable):
		return "f"
	}
	return ""
}
