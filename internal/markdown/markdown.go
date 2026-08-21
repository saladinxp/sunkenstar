// Package markdown 把用户写的 Markdown 渲染成安全的 HTML。
// goldmark 默认不输出原始 HTML，并过滤 javascript: 等危险链接；这里再给链接加上 rel 属性。
package markdown

import (
	"bytes"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var md = goldmark.New(
	goldmark.WithExtensions(extension.Strikethrough, extension.Linkify, extension.Table),
	goldmark.WithParserOptions(
		parser.WithInlineParsers(util.Prioritized(mentionParser{}, 500)),
		parser.WithASTTransformers(util.Prioritized(linkAttrs{}, 100), util.Prioritized(mentionTransformer{}, 200)),
	),
	// 论坛用户习惯回车就换行。
	goldmark.WithRendererOptions(
		html.WithHardWraps(),
		renderer.WithNodeRenderers(util.Prioritized(mentionRenderer{}, 500)),
	),
)

// Render 渲染 Markdown。永远不会输出原始 HTML。@ 不会变成链接，要识别提及用 RenderMentions。
func Render(src string) (string, error) {
	out, _, err := RenderMentions(src, nil)
	return out, err
}

// RenderMentions 渲染 Markdown，并把 @ 提及变成指向个人主页的链接。
// names 是存在的用户名（小写 → 用户名），一般由 Mentions 和 Prefixes 查出来。
// 返回的第二个值是真正变成链接的用户名，按出现顺序去重。
func RenderMentions(src string, names map[string]string) (string, []string, error) {
	st := &mentionState{names: names}
	pc := parser.NewContext()
	if len(names) > 0 {
		pc.Set(mentionKey, st)
	}
	var buf bytes.Buffer
	if err := md.Convert([]byte(src), &buf, parser.WithContext(pc)); err != nil {
		return "", nil, err
	}
	return buf.String(), st.found, nil
}

// linkAttrs 给所有链接加上 rel="nofollow ugc noopener"，防止被当成刷外链的地方。
// 图片延迟加载；不在链接里的图片包一层指向图片本身的链接，点开看原图（帖子里的图片会被缩到版面宽度）。
type linkAttrs struct{}

const linkRel = "nofollow ugc noopener"

func (linkAttrs) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	var bare []*ast.Image
	inLink := 0
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		switch n := n.(type) {
		case *ast.Link:
			if entering {
				n.SetAttributeString("rel", []byte(linkRel))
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
