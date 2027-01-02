package markdown

import (
	"reflect"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// maxLists 是列表最多套几层，再往里的减号、数字按原样显示。
//
// 一行里写几千个"- "就是几千层列表，后面每一个空行都要从外到里问一遍，两万字的正文渲染一次要两秒，
// 连着点预览就能把小服务器拖住。正常的帖子套不到十层。
const maxLists = 50

// listParser 和 goldmark 自带的一样，只是管着层数。
type listParser struct{ parser.BlockParser }

func (p listParser) Open(parent ast.Node, reader text.Reader, pc parser.Context) (ast.Node, parser.State) {
	n, st := p.BlockParser.Open(parent, reader, pc)
	if n == nil {
		return n, st
	}
	depth := 0
	for a := parent; a != nil; a = a.Parent() {
		if a.Kind() == ast.KindList {
			depth++
		}
	}
	if depth >= maxLists {
		return nil, parser.NoChildren
	}
	return n, st
}

// withListLimit 是 goldmark 默认的解析器，列表换成上面这个。
func withListLimit() goldmark.Option {
	blocks := parser.DefaultBlockParsers()
	own := reflect.TypeOf(parser.NewListParser())
	for i, b := range blocks {
		if reflect.TypeOf(b.Value) == own {
			blocks[i].Value = listParser{b.Value.(parser.BlockParser)}
		}
	}
	return goldmark.WithParser(parser.NewParser(
		parser.WithBlockParsers(blocks...),
		parser.WithInlineParsers(parser.DefaultInlineParsers()...),
		parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...),
	))
}
