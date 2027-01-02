package markdown

import (
	"unicode"

	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// 粗体、斜体、删除线挨着中文标点时的判断。
//
// CommonMark 靠记号两边是不是空格、标点来分开头和结尾，这是给单词之间有空格的文字定的：
// "**注意：**这里"的结尾记号前面是标点、后面是字，被当成不能结尾，粗体不生效，两对星号原样露出来。
// 中文里标点后面从来不空格，这样的写法到处都是（选中"注意："点加粗出来的就是它）。
//
// 这里放宽两条，别的不变：中文标点当成普通的字；英文标点（包括中英文共用的“”）挨着中文时，记号照样算数。
// 单词之间有空格的文字、下划线写法（_斜体_）都还是原来的规则。

// isCJK 表示这个字是中日韩文字或者它们的标点（包括全角的字母和标点）。
func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo) ||
		(r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF) || (r >= 0xFE30 && r <= 0xFE4F)
}

// flanking 表示两个字之间的记号能不能当开头（left）、能不能当结尾（right）。
func flanking(before, after rune) (left, right bool) {
	punct := func(r rune) bool { return util.IsPunctRune(r) && !isCJK(r) }
	bSpace, aSpace := util.IsSpaceRune(before), util.IsSpaceRune(after)
	bPunct, aPunct := punct(before), punct(after)
	left = !aSpace && (!aPunct || bSpace || bPunct || isCJK(before))
	right = !bSpace && (!bPunct || aSpace || aPunct || isCJK(after))
	return left, right
}

// MarksFit 表示内容从 first 开始、到 last 结束时，两头的 ** 这样的记号认不认；before、after 是记号外面紧挨着的字，没有时用空格。
// 不认的要写成 [内容]{b}。导入别的论坛的帖子时用。
func MarksFit(before, first, last, after rune) bool {
	left, _ := flanking(before, first)
	_, right := flanking(last, after)
	return left && right
}

type markDelims byte

func (c markDelims) IsDelimiter(b byte) bool { return b == byte(c) }

func (markDelims) CanOpenCloser(opener, closer *parser.Delimiter) bool {
	// 删除线开头和结尾的波浪线要一样多："~~好耶~ 取消了~~"里单独的那个是语气，不能拿来凑一对。
	return opener.Char == closer.Char && (opener.Char != '~' || opener.OriginalLength == closer.OriginalLength)
}

func (c markDelims) OnMatch(consumes int) ast.Node {
	if c == '~' {
		return extast.NewStrikethrough()
	}
	return ast.NewEmphasis(consumes)
}

// markParser 认 * 和 ~，排在 goldmark 自带的前面。
type markParser struct{}

func (markParser) Trigger() []byte { return []byte{'*', '~'} }

func (markParser) Parse(_ ast.Node, block text.Reader, pc parser.Context) ast.Node {
	before := block.PrecendingCharacter()
	line, seg := block.PeekLine()
	c, n := line[0], 0
	for n < len(line) && line[n] == c {
		n++
	}
	if c == '~' && (n > 2 || before == '~') { // 和自带的删除线一样：一条或者两条波浪线
		return nil
	}
	after := ' '
	if n < len(line) {
		after = util.ToRune(line, n)
	}
	left, right := flanking(before, after)
	d := parser.NewDelimiter(left, right, n, c, markDelims(c))
	d.Segment = seg.WithStop(seg.Start + n)
	block.Advance(n)
	pc.PushDelimiter(d)
	return d
}
