// Package markdown 把用户写的 Markdown 渲染成安全的 HTML。
// goldmark 默认不输出原始 HTML，并过滤 javascript: 等危险链接；这里再给链接加上 rel 属性。
package markdown

import (
	"bytes"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"sunkenstar/internal/say"
)

var md = goldmark.New(
	withListLimit(),
	goldmark.WithExtensions(extension.Strikethrough, extension.Linkify, tables{}),
	goldmark.WithParserOptions(
		parser.WithBlockParsers(util.Prioritized(spoilerBlockParser{}, 750)),
		parser.WithInlineParsers(util.Prioritized(fxParser{}, 150), util.Prioritized(markParser{}, 450), util.Prioritized(mentionParser{}, 500), util.Prioritized(emojiParser{}, 600), util.Prioritized(spoilerParser{}, 700)),
		parser.WithASTTransformers(util.Prioritized(videoLines{}, 80), util.Prioritized(diceLines{}, 90), util.Prioritized(linkAttrs{}, 100), util.Prioritized(mentionTransformer{}, 200), util.Prioritized(bigEmoji{}, 300), util.Prioritized(codeBlocks{}, 400)),
	),
	// 论坛用户习惯回车就换行。
	goldmark.WithRendererOptions(
		html.WithHardWraps(),
		renderer.WithNodeRenderers(util.Prioritized(mentionRenderer{}, 500), util.Prioritized(videoRenderer{}, 500), util.Prioritized(diceRenderer{}, 500), util.Prioritized(emojiRenderer{}, 500), util.Prioritized(spoilerRenderer{}, 500), util.Prioritized(fxRenderer{}, 500), util.Prioritized(codeRenderer{}, 500)),
	),
)

// inline 是楼中楼用的：只有一行，只认行内格式（粗体、斜体、删除线、行内代码、链接、一句话的剧透、文字效果）、@ 和表情，
// 标题、列表、引用这些块级写法按原样显示成文字，图片显示成链接（楼中楼里放不下图）。
var inline = goldmark.New(
	goldmark.WithParser(parser.NewParser(
		parser.WithBlockParsers(util.Prioritized(parser.NewParagraphParser(), 1000)),
		parser.WithInlineParsers(parser.DefaultInlineParsers()...),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
	)),
	goldmark.WithExtensions(extension.Strikethrough, extension.Linkify),
	goldmark.WithParserOptions(
		parser.WithInlineParsers(util.Prioritized(fxParser{}, 150), util.Prioritized(markParser{}, 450), util.Prioritized(mentionParser{}, 500), util.Prioritized(emojiParser{}, 600), util.Prioritized(spoilerParser{}, 700)),
		parser.WithASTTransformers(util.Prioritized(noImages{}, 50), util.Prioritized(linkAttrs{}, 100), util.Prioritized(mentionTransformer{}, 200)),
	),
	goldmark.WithRendererOptions(renderer.WithNodeRenderers(util.Prioritized(mentionRenderer{}, 500), util.Prioritized(emojiRenderer{}, 500), util.Prioritized(spoilerRenderer{}, 500), util.Prioritized(fxRenderer{}, 500))),
)

// Options 是渲染时要用到的、得先去数据库查的东西。
type Options struct {
	// Names 是存在的用户名（小写 → 用户名），@ 到它们时变成链接。一般由 Mentions 和 Prefixes 查出来。
	Names map[string]string
	// Rolls 是这层楼掷好的骰子，按顺序填进 /roll 那几行（DiceLines 找出来的那些）。
	Rolls []Roll
	// Emoji 是能用的表情（小写的代码 → 表情），一般由 EmojiCodes 查出来。
	Emoji map[string]Emoji
}

// RenderInline 把一行文字渲染成行内 HTML（不带 <p>），换行当成空格。names 和返回的提及同 RenderMentions。
func RenderInline(src string, names map[string]string) (string, []string, error) {
	return RenderInlineWith(src, Options{Names: names})
}

// RenderInlineWith 和 RenderInline 一样，再把表情换成图片（贴纸也按表情的大小）。
func RenderInlineWith(src string, o Options) (string, []string, error) {
	src = strings.Join(strings.Fields(strings.ReplaceAll(src, "\n", " ")), " ")
	st := &mentionState{names: o.Names}
	pc := parser.NewContext()
	if len(o.Names) > 0 {
		pc.Set(mentionKey, st)
	}
	if len(o.Emoji) > 0 {
		pc.Set(emojiKey, &emojiState{emoji: o.Emoji, small: true})
	}
	var buf bytes.Buffer
	if err := inline.Convert([]byte(src), &buf, parser.WithContext(pc)); err != nil {
		return "", nil, err
	}
	out := strings.TrimSpace(buf.String())
	out = strings.TrimSuffix(strings.TrimPrefix(out, "<p>"), "</p>")
	return out, st.found, nil
}

// noImages 把图片换成指向图片的链接，链接文字是图片的说明（没有说明时是地址）。
type noImages struct{}

func (noImages) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	var imgs []*ast.Image
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if img, ok := n.(*ast.Image); ok && entering {
			imgs = append(imgs, img)
		}
		return ast.WalkContinue, nil
	})
	for _, img := range imgs {
		a := ast.NewLink()
		a.Destination = img.Destination
		a.Title = img.Title
		if img.HasChildren() {
			for c := img.FirstChild(); c != nil; {
				next := c.NextSibling()
				a.AppendChild(a, c)
				c = next
			}
		} else {
			a.AppendChild(a, ast.NewString(img.Destination))
		}
		img.Parent().ReplaceChild(img.Parent(), img, a)
	}
}

// Render 渲染 Markdown。永远不会输出原始 HTML。@ 不会变成链接，要识别提及用 RenderMentions。
func Render(src string) (string, error) {
	out, _, err := RenderMentions(src, nil)
	return out, err
}

// RenderMentions 渲染 Markdown，并把 @ 提及变成指向个人主页的链接。
// names 是存在的用户名（小写 → 用户名），一般由 Mentions 和 Prefixes 查出来。
// 返回的第二个值是真正变成链接的用户名，按出现顺序去重。
func RenderMentions(src string, names map[string]string) (string, []string, error) {
	return RenderPost(src, names, nil)
}

// RenderPost 和 RenderMentions 一样，再把骰子行按顺序换成 rolls 里掷好的结果（DiceLines 找出来的那些）。
// 对不上的骰子（没给结果、写法变了）点数显示成问号。
func RenderPost(src string, names map[string]string, rolls []Roll) (string, []string, error) {
	return RenderWith(src, Options{Names: names, Rolls: rolls})
}

// RenderWith 渲染一层楼的正文：@ 提及、骰子和表情按 o 里给的来。返回的第二个值同 RenderMentions。
func RenderWith(src string, o Options) (string, []string, error) {
	st := &mentionState{names: o.Names}
	pc := parser.NewContext()
	if len(o.Names) > 0 {
		pc.Set(mentionKey, st)
	}
	pc.Set(diceKey, &diceState{rolls: o.Rolls})
	pc.Set(codeKey, true)
	if len(o.Emoji) > 0 {
		pc.Set(emojiKey, &emojiState{emoji: o.Emoji})
	}
	buf := capped{max: maxHTML + 8*len(src)}
	if err := md.Convert([]byte(src), &buf, parser.WithContext(pc)); err != nil {
		if buf.full {
			return asWritten(src), nil, nil
		}
		return "", nil, err
	}
	return buf.String(), st.found, nil
}

// maxHTML 是一层楼渲染出来最多多大（再加上正文的 8 倍，正文本来就长的多给一些）。
//
// 几个字的写法能变成很长的网页：先定义一个很长的链接，后面写几千遍 [b]，两万字的正文能变成几十 MB，
// 打开的人浏览器会卡死，备份也会跟着变大。正常的帖子离这个数很远。
const maxHTML = 1 << 20

// capped 最多收 max 字节，再多就报错，渲染马上停下来。
type capped struct {
	bytes.Buffer
	max  int
	full bool
}

func (c *capped) Write(b []byte) (int, error) {
	if c.Len()+len(b) > c.max {
		c.full = true
		return 0, say.New("markdown: 渲染出来的内容太大了")
	}
	return c.Buffer.Write(b)
}

// asWritten 把原文照原样显示成文字，什么写法都不认。
func asWritten(src string) string {
	return "<p>" + strings.ReplaceAll(string(util.EscapeHTML([]byte(strings.TrimSpace(src)))), "\n", "<br>\n") + "</p>\n"
}

// linkAttrs 给所有链接加上 rel="nofollow ugc noopener"，防止被当成刷外链的地方。
// 图片延迟加载；不在链接里的图片包一层指向图片本身的链接，点开看原图（帖子里的图片会被缩到版面宽度）。
type linkAttrs struct{}

const linkRel = "nofollow ugc noopener"

// fileLink 是附件的地址（forum 包 attachments.go），显示成带小图标的一块。
var fileLink = regexp.MustCompile(`^/files/[0-9a-z]{26}$`)

func (linkAttrs) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	var bare []*ast.Image
	inLink := 0
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		switch n := n.(type) {
		case *ast.Link:
			if entering {
				n.SetAttributeString("rel", []byte(linkRel))
				if fileLink.Match(n.Destination) {
					n.SetAttributeString("class", []byte("file-link"))
				}
				inLink++
			} else {
				inLink--
			}
		case *ast.AutoLink:
			if entering {
				n.SetAttributeString("rel", []byte(linkRel))
			}
		case *ast.Image:
			if entering {
				n.SetAttributeString("loading", []byte("lazy"))
				if inLink == 0 && len(n.Destination) > 0 && !html.IsDangerousURL(n.Destination) {
					bare = append(bare, n)
				}
			}
		}
		return ast.WalkContinue, nil
	})
	// 遍历的时候不能改树，先记下来再包。
	for _, img := range bare {
		parent := img.Parent()
		if parent == nil {
			continue
		}
		a := ast.NewLink()
		a.Destination = img.Destination
		a.SetAttributeString("class", []byte("img-link"))
		a.SetAttributeString("target", []byte("_blank"))
		a.SetAttributeString("rel", []byte(linkRel))
		parent.ReplaceChild(parent, img, a)
		a.AppendChild(a, img)
	}
}

// Images 按顺序返回正文里的图片地址。剧透和回复可见里的不算：列表里点不开，不能替人揭开。
// 自定义表情不是图片语法，也不在里面。
func Images(src string) []string {
	if !strings.Contains(src, "![") {
		return nil
	}
	var out []string
	b := []byte(src)
	doc := md.Parser().Parse(text.NewReader(b))
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n.Kind() {
		case KindSpoiler, KindSpoilerBlock:
			return ast.WalkSkipChildren, nil
		case ast.KindImage:
			if d := n.(*ast.Image).Destination; len(d) > 0 {
				out = append(out, string(d))
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return out
}

// Pics 按顺序返回正文里能放进星图的图片地址。和 Images 比，引用里的不算（那是别人的图）；
// 正文里有回复可见的内容时一张都不算：有限制的帖子，外面的图也不往别处放。
func Pics(src string) []string {
	if !strings.Contains(src, "![") || WritesReplyOnly(src) {
		return nil
	}
	var out []string
	doc := md.Parser().Parse(text.NewReader([]byte(src)))
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n.Kind() {
		case KindSpoiler, KindSpoilerBlock, ast.KindBlockquote:
			return ast.WalkSkipChildren, nil
		case ast.KindImage:
			if d := n.(*ast.Image).Destination; len(d) > 0 {
				out = append(out, string(d))
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	return out
}
