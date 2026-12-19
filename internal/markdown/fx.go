package markdown

import (
	"slices"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// 文字效果：[文字]{red big}，花括号里写颜色、大小、特效的名字，空格隔开，中文名也认（[文字]{红 大}）。
// 发帖框的普通模式里点按钮出来的就是它，见 static/editor.js；会 Markdown 的人也能手写。
//
//   - 名字只有 fxNames 里这些，渲染成固定的 class（fx-red、fx-big），颜色在 CSS 里，跟着白天黑夜变。
//     不能写任意的颜色和字号：黑夜里看不清，页面的 CSP 也不让用内联样式。有一个不认得的，整段按原样显示；
//   - 只认一行里的，里面可以有粗体、链接、表情、剧透这些行内格式，也能套着用；
//   - 还认 b、i、s、u。粗体、斜体、删除线平时写 **、*、~~ 就行，但它们靠两边的字判断开头和结尾，
//     挨着英文标点时会认不出来，编辑器碰到这种情况就换成 [文字]{b}，出来的 HTML 一样。下划线只有这一种写法。
//
// 居中：单独一行 :::center，结束时单独一行 :::，和剧透的折叠块是同一个解析（spoiler.go）。
//
// 引用、通知这些直接拿原文做摘要的地方用 StripFX 去掉记号；敏感词用 FXMarks 跳过花括号，
// 不然 [代]{red}[开]{blue} 就能绕过去。

// 名字分成几组，同一组写了几个时最后一个算数。
const (
	fxColor = iota
	fxSize
	fxLook // 荧光笔和特效
	fxBold
	fxItalic
	fxStrike
	fxUnder
	fxGroups
)

// fxNames 是花括号里能写的名字：写法 → 组和正式的名字（也是 class 去掉 fx- 的部分）。
var fxNames = func() map[string]struct {
	group int
	name  string
} {
	m := map[string]struct {
		group int
		name  string
	}{}
	add := func(group int, name string, aliases ...string) {
		for _, a := range append(aliases, name) {
			m[a] = struct {
				group int
				name  string
			}{group, name}
		}
	}
	add(fxColor, "red", "红", "红色", "紅", "紅色")
	add(fxColor, "orange", "橙", "橙色")
	add(fxColor, "yellow", "黄", "黄色", "黃", "黃色")
	add(fxColor, "green", "绿", "绿色", "綠", "綠色")
	add(fxColor, "cyan", "青", "青色")
	add(fxColor, "blue", "蓝", "蓝色", "藍", "藍色")
	add(fxColor, "purple", "紫", "紫色")
	add(fxColor, "pink", "粉", "粉色")
	add(fxColor, "gray", "灰", "灰色", "grey")
	add(fxSize, "small", "小")
	add(fxSize, "big", "大")
	add(fxSize, "huge", "特大")
	add(fxLook, "mark", "荧光笔", "高亮", "螢光筆")
	add(fxLook, "mark-green")
	add(fxLook, "mark-blue")
	add(fxLook, "mark-pink")
	add(fxLook, "rainbow", "彩虹")
	add(fxLook, "glow", "发光", "發光")
	add(fxLook, "shake", "抖动", "抖動")
	add(fxBold, "b", "粗体", "粗體")
	add(fxItalic, "i", "斜体", "斜體")
	add(fxStrike, "s", "删除线", "刪除線")
	add(fxUnder, "u", "下划线", "底線")
	return m
}()

const maxFXDepth = 8 // 最多套几层，再多的不认，和折叠块一样

// KindFX 是文字效果在语法树里的节点类型。
var KindFX = ast.NewNodeKind("FX")

type fxSet [fxGroups]string

// FX 是一段带效果的文字。
type FX struct {
	ast.BaseInline
	set fxSet
}

func (n *FX) Kind() ast.NodeKind { return KindFX }

func (n *FX) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"FX": strings.Join(n.set[:], " ")}, nil)
}

// fxSpec 解析 b 开头的 {名字 名字}，返回它的字节数。
func fxSpec(b []byte) (set fxSet, n int, ok bool) {
	if len(b) < 3 || b[0] != '{' {
		return set, 0, false
	}
	n = slices.Index(b[:min(len(b), 80)], '}')
	if n < 0 {
		return set, 0, false
	}
	for _, w := range strings.Fields(string(b[1:n])) {
		f, known := fxNames[strings.ToLower(w)]
		if !known {
			return set, 0, false
		}
		set[f.group] = f.name
		ok = true
	}
	return set, n + 1, ok
}

// fxPair 是一行里配好对的一段：'[' 和 ']' 的位置，花括号结束的位置。
type fxPair struct {
	open, close, end int
	set              fxSet
}

// fxPairs 找出一行里所有的 [文字]{名字}。方括号要配对，反斜杠转义的、行内代码里的不算；套得太深的不要。
// 每行只扫一遍，写满一屏的方括号也不会变慢。
func fxPairs(line []byte) []fxPair {
	if !strings.Contains(string(line), "]{") {
		return nil
	}
	var out []fxPair
	var opens []int
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++
		case '`':
			n := 1
			for i+n < len(line) && line[i+n] == '`' {
				n++
			}
			if j := codeSpanEnd(line, i+n, n); j > 0 {
				i = j - 1
			} else {
				i += n - 1
			}
		case '[':
			opens = append(opens, i)
		case ']':
			if len(opens) == 0 {
				continue
			}
			open := opens[len(opens)-1]
			opens = opens[:len(opens)-1]
			if set, n, ok := fxSpec(line[i+1:]); ok && open+1 < i {
				out = append(out, fxPair{open, i, i + 1 + n, set})
			}
		}
	}
	slices.SortFunc(out, func(a, b fxPair) int { return a.open - b.open })
	// 套得太深的从里面开始不要。
	var ends []int
	return slices.DeleteFunc(out, func(p fxPair) bool {
		for len(ends) > 0 && ends[len(ends)-1] < p.open {
			ends = ends[:len(ends)-1]
		}
		if len(ends) >= maxFXDepth {
			return true
		}
		ends = append(ends, p.close)
		return false
	})
}

// codeSpanEnd 从 i 往后找正好 n 个连着的反引号，返回它们后面的位置；没有时返回 0。
func codeSpanEnd(line []byte, i, n int) int {
	for i < len(line) {
		if line[i] != '`' {
			i++
			continue
		}
		j := i
		for j < len(line) && line[j] == '`' {
			j++
		}
		if j-i == n {
			return j
		}
		i = j
	}
	return 0
}

// fxOpen 是还没配上对的 '['，占着位置。块结束时还留着的换回文字。
type fxOpen struct {
	ast.BaseInline
	pair   fxPair // 位置换成了整篇里的
	bottom ast.Node
}

var kindFXOpen = ast.NewNodeKind("FXOpen")

func (n *fxOpen) Kind() ast.NodeKind { return kindFXOpen }

func (n *fxOpen) Dump(src []byte, level int) { ast.DumpHelper(n, src, level, nil, nil) }

type fxState struct {
	stop  int // 找过的是哪一行（这行结束的位置）
	pairs []fxPair
	open  []*fxOpen
}

var fxKey = parser.NewContextKey()

// fxParser 认 [文字]{名字}，排在链接前面：配得上对的 '[' 归它，别的照样留给链接。
type fxParser struct{}

func (fxParser) Trigger() []byte { return []byte{'[', ']'} }

func (fxParser) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, seg := block.PeekLine()
	st, _ := pc.Get(fxKey).(*fxState)
	if st == nil {
		st = &fxState{stop: -1}
		pc.Set(fxKey, st)
	}
	if line[0] == '[' {
		if st.stop != seg.Stop {
			st.stop, st.pairs = seg.Stop, fxPairs(line)
			for i := range st.pairs {
				p := &st.pairs[i]
				p.open, p.close, p.end = p.open+seg.Start, p.close+seg.Start, p.end+seg.Start
			}
		}
		i, ok := slices.BinarySearchFunc(st.pairs, seg.Start, func(p fxPair, at int) int { return p.open - at })
		if !ok {
			return nil
		}
		n := &fxOpen{pair: st.pairs[i]}
		if d := pc.LastDelimiter(); d != nil {
			n.bottom = d
		}
		st.open = append(st.open, n)
		block.Advance(1)
		return n
	}
	for i := len(st.open) - 1; i >= 0; i-- {
		o := st.open[i]
		if o.pair.close != seg.Start {
			continue
		}
		if o.Parent() != parent {
			return nil
		}
		// 里面没配上对的（对不上的话）变回文字，再把粗体这些收拢，整段搬进来。
		for _, in := range st.open[i+1:] {
			in.toText()
		}
		st.open = st.open[:i]
		parser.ProcessDelimiters(o.bottom, pc)
		n := &FX{set: o.pair.set}
		for c := o.NextSibling(); c != nil; {
			next := c.NextSibling()
			parent.RemoveChild(parent, c)
			n.AppendChild(n, c)
			c = next
		}
		parent.RemoveChild(parent, o)
		block.Advance(o.pair.end - o.pair.close)
		return n
	}
	return nil
}

func (n *fxOpen) toText() {
	if p := n.Parent(); p != nil {
		p.ReplaceChild(p, n, ast.NewTextSegment(text.NewSegment(n.pair.open, n.pair.open+1)))
	}
}

func (fxParser) CloseBlock(_ ast.Node, _ text.Reader, pc parser.Context) {
	if st, _ := pc.Get(fxKey).(*fxState); st != nil {
		for _, n := range st.open {
			n.toText()
		}
		pc.Set(fxKey, nil)
	}
}

type fxRenderer struct{}

func (fxRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(KindFX, func(w util.BufWriter, _ []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
		open, end := node.(*FX).set.tags()
		if entering {
			_, _ = w.WriteString(open)
		} else {
			_, _ = w.WriteString(end)
		}
		return ast.WalkContinue, nil
	})
	reg.Register(KindCenter, func(w util.BufWriter, _ []byte, _ ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			_, _ = w.WriteString("<div class=\"fx-center\">\n")
		} else {
			_, _ = w.WriteString("</div>\n")
		}
		return ast.WalkContinue, nil
	})
}

func (s fxSet) tags() (open, end string) {
	var class []string
	for _, g := range []int{fxColor, fxSize, fxLook} {
		if s[g] != "" {
			class = append(class, "fx-"+s[g])
		}
	}
	if class != nil {
		open, end = `<span class="`+strings.Join(class, " ")+`">`, "</span>"
	}
	for _, t := range []struct {
		group int
		tag   string
	}{{fxUnder, "u"}, {fxStrike, "del"}, {fxBold, "strong"}, {fxItalic, "em"}} {
		if s[t.group] != "" {
			open, end = open+"<"+t.tag+">", "</"+t.tag+">"+end
		}
	}
	return open, end
}

// FXMarks 返回原文里效果的花括号在哪（[start, end)，按先后）。找敏感词时要跳过它们。
func FXMarks(src string) [][2]int {
	if !strings.Contains(src, "]{") {
		return nil
	}
	var out [][2]int
	at := 0
	for line := range strings.Lines(src) {
		from := len(out)
		for _, p := range fxPairs([]byte(line)) {
			out = append(out, [2]int{at + p.close + 1, at + p.end})
		}
		slices.SortFunc(out[from:], func(a, b [2]int) int { return a[0] - b[0] })
		at += len(line)
	}
	return out
}

// StripFX 去掉原文里效果的记号（[ ]{red}），留下里面的字。给直接拿原文做摘要的地方用。
func StripFX(src string) string {
	if !strings.Contains(src, "]{") {
		return src
	}
	var b strings.Builder
	for line := range strings.Lines(src) {
		drop := map[int]int{} // 从哪里开始丢几个字节
		for _, p := range fxPairs([]byte(line)) {
			drop[p.open], drop[p.close] = 1, p.end-p.close
		}
		for i := 0; i < len(line); {
			if n := drop[i]; n > 0 {
				i += n
				continue
			}
			b.WriteByte(line[i])
			i++
		}
	}
	return b.String()
}
