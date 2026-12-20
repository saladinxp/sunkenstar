package markdown

import (
	"bytes"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// maxCells 是一层楼里的表格一共最多多少格。
//
// Markdown 的表格会把每一行补齐到表头那么多列：两千列的表头下面写五千行、每行只有一个 |，正文才两万字，
// 补出来却是一千多万格、上百 MB 的网页，谁打开谁卡，备份里那一行也大得恢复不了。
// 一格至少要写一个字和一个 |，两万字的正文老老实实填满也到不了一万格，所以这个数碰不到正常的表格。
const maxCells = 10000

// tables 是 extension.Table，多一道上面这个限制。
type tables struct{}

func (tables) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(
		parser.WithParagraphTransformers(util.Prioritized(cappedTables{extension.NewTableParagraphTransformer()}, 200)),
		parser.WithASTTransformers(util.Prioritized(extension.NewTableASTTransformer(), 0)),
	)
	m.Renderer().AddOptions(renderer.WithNodeRenderers(util.Prioritized(extension.NewTableHTMLRenderer(), 500)))
}

// cellsKey 记着这一层楼已经有多少格。
var cellsKey = parser.NewContextKey()

// cappedTables 在做成表格以前数一数会有多少格，超过 maxCells 的不做，照原样显示成文字。
type cappedTables struct{ parser.ParagraphTransformer }

func (c cappedTables) Transform(node *ast.Paragraph, reader text.Reader, pc parser.Context) {
	lines, src := node.Lines(), reader.Source()
	most := 0
	for i := 1; i < lines.Len(); i++ {
		line := lines.At(i)
		if n := delimiterCols(line.Value(src)); n > 0 {
			most = max(most, n*(lines.Len()-i)) // 表头加上分隔行下面的每一行
		}
	}
	if most > 0 {
		used, _ := pc.Get(cellsKey).(int)
		if used+most > maxCells {
			return
		}
		pc.Set(cellsKey, used+most)
	}
	c.ParagraphTransformer.Transform(node, reader, pc)
}

// delimiterCols 是表头下面那行分隔行（|---|:--:|）最多有几列，两头的 | 不算。不是分隔行时是 0。
func delimiterCols(line []byte) int {
	if len(bytes.Trim(line, "-:| \t\r\n\f\v")) > 0 || !bytes.ContainsRune(line, '-') {
		return 0
	}
	line = bytes.TrimSuffix(bytes.TrimPrefix(bytes.TrimSpace(line), []byte{'|'}), []byte{'|'})
	return bytes.Count(line, []byte{'|'}) + 1
}
