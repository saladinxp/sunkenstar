package markdown

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// 表情：正文里写 :代码: 换成表情包里的图片。和 @ 一样分两步：EmojiCodes 找出候选，
// 调用方去查哪些代码真的有，交给渲染；查不到的代码原样留着（"12:30:45" 这种不会被误伤）。
// 代码块、行内代码里的不换。表情跟着文字一样大；一段里只有表情（最多 MaxBigEmoji 个）时放大；
// 贴纸是大图。楼中楼只有一行，贴纸也按表情的大小显示。

const (
	// MaxEmojiCode 是代码最多几个字。
	MaxEmojiCode = 24
	// MaxBigEmoji 是一段里只有表情时，最多几个还会放大。
	MaxBigEmoji = 10
	// 一层楼最多查这么多个候选。
	maxEmojiCands = 64
)

// Emoji 是一个能用的表情：Src 是图片地址，Width、Height 是图片的像素大小（不知道时为 0），
// Sticker 表示是贴纸。
type Emoji struct {
	Code          string
	Src           string
	Width, Height int
	Sticker       bool
}

// KindEmoji 是表情在语法树里的节点类型。
var KindEmoji = ast.NewNodeKind("Emoji")

// EmojiNode 是正文里的一个表情。
type EmojiNode struct {
	ast.BaseInline
	Emoji Emoji
	Small bool // 楼中楼里：贴纸也按表情的大小
}

func (n *EmojiNode) Kind() ast.NodeKind { return KindEmoji }

func (n *EmojiNode) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"Code": n.Emoji.Code}, nil)
}

type emojiState struct {
	emoji map[string]Emoji // 小写的代码 → 表情
	small bool
}

var emojiKey = parser.NewContextKey()

func isCodeRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' }

// EmojiCodeOK 判断 code 能不能当表情的代码：字母（可以是中文）、数字、下划线，1 到 MaxEmojiCode 个字，不能全是数字。
func EmojiCodeOK(code string) bool {
	n, letter := 0, false
	for _, r := range code {
		if !isCodeRune(r) {
			return false
		}
		if !unicode.IsNumber(r) {
			letter = true
		}
		n++
	}
	return n >= 1 && n <= MaxEmojiCode && letter
}

// codeAt 看 b（以冒号开头）是不是 :代码: 的样子，是的话返回代码和这一段的字节数。
func codeAt(b []byte) (string, int, bool) {
	end, n := 1, 0
	for end < len(b) && n <= MaxEmojiCode {
		if b[end] == ':' {
			code := string(b[1:end])
			if EmojiCodeOK(code) {
				return code, end + 1, true
			}
			return "", 0, false
		}
		r, size := utf8.DecodeRune(b[end:])
		if !isCodeRune(r) {
			return "", 0, false
		}
		end += size
		n++
	}
	return "", 0, false
}

// EmojiCodes 找出正文里所有像 :代码: 的候选（英文字母转成小写，去重，最多 64 个）。
// 代码块里的也算进来，多查几个没关系，渲染时不会换。
func EmojiCodes(src string) []string {
	var out []string
	seen := map[string]bool{}
	b := []byte(src)
	for i := 0; i < len(b) && len(out) < maxEmojiCands; i++ {
		if b[i] != ':' {
			continue
		}
		if code, _, ok := codeAt(b[i:]); ok {
			code = strings.ToLower(code)
			if !seen[code] {
				seen[code] = true
				out = append(out, code)
			}
		}
	}
	return out
}

// emojiParser 在冒号处触发：后面是存在的代码和另一个冒号时换成表情，不然冒号当普通文字。
type emojiParser struct{}

func (emojiParser) Trigger() []byte { return []byte{':'} }

func (emojiParser) Parse(_ ast.Node, block text.Reader, pc parser.Context) ast.Node {
	st, _ := pc.Get(emojiKey).(*emojiState)
	if st == nil || len(st.emoji) == 0 {
		return nil
	}
	line, _ := block.PeekLine()
	code, n, ok := codeAt(line)
	if !ok {
		return nil
	}
	e, ok := st.emoji[strings.ToLower(code)]
	if !ok || e.Src == "" || html.IsDangerousURL([]byte(e.Src)) {
		return nil
	}
	block.Advance(n)
	return &EmojiNode{Emoji: e, Small: st.small}
}

// bigEmoji 给只有表情的段落加上 class="emoji-only"，表情显示得大一些（贴纸本来就大，不算）。
type bigEmoji struct{}

func (bigEmoji) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	if st, _ := pc.Get(emojiKey).(*emojiState); st == nil || len(st.emoji) == 0 {
		return
	}
	src := reader.Source()
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		p, ok := n.(*ast.Paragraph)
		if !ok || !entering {
			return ast.WalkContinue, nil
		}
		count := 0
		for c := p.FirstChild(); c != nil; c = c.NextSibling() {
			switch c := c.(type) {
			case *EmojiNode:
				if c.Emoji.Sticker {
					return ast.WalkSkipChildren, nil
				}
				count++
			case *ast.Text:
				if len(strings.TrimSpace(string(c.Segment.Value(src)))) > 0 {
					return ast.WalkSkipChildren, nil
				}
			default:
				return ast.WalkSkipChildren, nil
			}
		}
		if count > 0 && count <= MaxBigEmoji {
			p.SetAttributeString("class", []byte("emoji-only"))
		}
		return ast.WalkSkipChildren, nil
	})
}

type emojiRenderer struct{}

func (emojiRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(KindEmoji, func(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		n := node.(*EmojiNode)
		class := "emoji"
		if n.Emoji.Sticker && !n.Small {
			class = "sticker"
		}
		alt := ":" + n.Emoji.Code + ":"
		_, _ = w.WriteString(`<img class="` + class + `" src="`)
		_, _ = w.Write(util.EscapeHTML(util.URLEscape([]byte(n.Emoji.Src), true)))
		_, _ = w.WriteString(`" alt="`)
		_, _ = w.Write(util.EscapeHTML([]byte(alt)))
		_, _ = w.WriteString(`" title="`)
		_, _ = w.Write(util.EscapeHTML([]byte(alt)))
		_, _ = w.WriteString(`"`)
		if n.Emoji.Width > 0 && n.Emoji.Height > 0 {
			_, _ = w.WriteString(` width="` + strconv.Itoa(n.Emoji.Width) + `" height="` + strconv.Itoa(n.Emoji.Height) + `"`)
		}
		_, _ = w.WriteString(` loading="lazy" decoding="async">`)
		return ast.WalkContinue, nil
	})
}
