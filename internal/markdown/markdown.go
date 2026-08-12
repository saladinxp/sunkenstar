// Package markdown 把用户写的 Markdown 渲染成安全的 HTML。
// goldmark 默认不输出原始 HTML，并过滤 javascript: 等危险链接；这里再给链接加上 rel 属性。
package markdown

import (
	"bytes"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var md = goldmark.New(
	goldmark.WithExtensions(extension.Strikethrough, extension.Linkify, extension.Table),
	goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(linkAttrs{}, 100))),
	// 论坛用户习惯回车就换行。
	goldmark.WithRendererOptions(html.WithHardWraps()),
)

// Render 渲染 Markdown。永远不会输出原始 HTML。
func Render(src string) (string, error) {
	var buf bytes.Buffer
	if err := md.Convert([]byte(src), &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// linkAttrs 给所有链接加上 rel="nofollow ugc noopener"，防止被当成刷外链的地方。
type linkAttrs struct{}

func (linkAttrs) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n.(type) {
		case *ast.Link, *ast.AutoLink:
			n.SetAttributeString("rel", []byte("nofollow ugc noopener"))
		case *ast.Image:
			n.SetAttributeString("loading", []byte("lazy"))
		}
		return ast.WalkContinue, nil
	})
}
