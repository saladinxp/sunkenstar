// Package diff 比较两段文字（编辑历史里的新旧两版），按行列出哪些没变、哪些删了、哪些加了；
// 改动的行配上对，再标出行里具体改了哪几个字。
//
// 用的是最长公共子序列（先去掉两头相同的部分），帖子最多两万字，够用了。
// 两边差得太多、表格太大时不再细比，整段当成删掉旧的、加上新的。
package diff

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Op 是一行（或一段字）的变化。
type Op int8

const (
	Same Op = iota // 两边一样
	Del            // 旧版有、新版没有
	Add            // 新版加的
	Skip           // 折叠起来的一段没变的行（只在 Fold 的结果里出现）
)

// Part 是一行里的一段字：Same 是没变的，Del/Add 是这一行里被删掉、加上的字。
type Part struct {
	Op   Op
	Text string
}

// Line 是比较结果里的一行。
type Line struct {
	Op   Op
	Text string
	// Parts 是改动行里哪些字变了。删掉的一行和紧跟着加上的一行配成对、而且大体相似时才有；否则为空，整行算改动。
	Parts []Part
	// Skipped 是 Skip 行折叠了多少行没变的。
	Skipped int
}

// 表格最多多少格（行数乘行数、字数乘字数）。超过了就不细比。
const (
	maxLineCells = 2 << 20
	maxWordCells = 1 << 18
)

// Lines 按行比较 a 和 b。
func Lines(a, b string) []Line {
	al, bl := splitLines(a), splitLines(b)
	ops := script(al, bl, maxLineCells)
	out := make([]Line, 0, len(ops))
	ai, bi := 0, 0
	for _, op := range ops {
		switch op {
		case Same:
			out = append(out, Line{Op: Same, Text: al[ai]})
			ai++
			bi++
		case Del:
			out = append(out, Line{Op: Del, Text: al[ai]})
			ai++
		case Add:
			out = append(out, Line{Op: Add, Text: bl[bi]})
			bi++
		}
	}
	pairLines(out)
	return out
}

// Words 逐字比较一行（标题）：英文和数字按词，中文按字。返回旧的一行和新的一行各自的分段。
// 两边差得太多时返回 nil，整行算改动。
func Words(a, b string) (old, new []Part) {
	return inline(a, b)
}

// Stat 数一数加了几行、删了几行。
func Stat(lines []Line) (add, del int) {
	for _, l := range lines {
		switch l.Op {
		case Add:
			add++
		case Del:
			del++
		}
	}
	return add, del
}

// Fold 把离改动超过 context 行的没变的行折叠成一条 Skip。
func Fold(lines []Line, context int) []Line {
	keep := make([]bool, len(lines))
	for i, l := range lines {
		if l.Op == Same {
			continue
		}
		for j := max(0, i-context); j <= min(len(lines)-1, i+context); j++ {
			keep[j] = true
		}
	}
	var out []Line
	for i := 0; i < len(lines); {
		if keep[i] {
			out = append(out, lines[i])
			i++
			continue
		}
		j := i
		for j < len(lines) && !keep[j] {
			j++
		}
		// 只省一行时不值得折叠，直接显示。
		if j-i == 1 {
			out = append(out, lines[i])
		} else {
			out = append(out, Line{Op: Skip, Skipped: j - i})
		}
		i = j
	}
	return out
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// script 是把 a 变成 b 的步骤：Same 两边各走一步，Del 走 a，Add 走 b。
// 先去掉两头相同的部分，中间用最长公共子序列；表格超过 limit 格时中间整段先删后加。
func script(a, b []string, limit int) []Op {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	ops := make([]Op, 0, len(a)+len(b))
	for range pre {
		ops = append(ops, Same)
	}
	n, m := len(ma), len(mb)
	if (n+1)*(m+1) > limit {
		for range n {
			ops = append(ops, Del)
		}
		for range m {
			ops = append(ops, Add)
		}
	} else {
		// t[i*(m+1)+j] 是 ma[i:] 和 mb[j:] 的最长公共子序列长度。
		w := m + 1
		t := make([]uint16, (n+1)*w)
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				switch {
				case ma[i] == mb[j]:
					t[i*w+j] = t[(i+1)*w+j+1] + 1
				case t[(i+1)*w+j] >= t[i*w+j+1]:
					t[i*w+j] = t[(i+1)*w+j]
				default:
					t[i*w+j] = t[i*w+j+1]
				}
			}
		}
		i, j := 0, 0
		for i < n || j < m {
			switch {
			case i < n && j < m && ma[i] == mb[j]:
				ops = append(ops, Same)
				i++
				j++
			case j == m || (i < n && t[(i+1)*w+j] >= t[i*w+j+1]):
				ops = append(ops, Del)
				i++
			default:
				ops = append(ops, Add)
				j++
			}
		}
	}
	for range suf {
		ops = append(ops, Same)
	}
	return ops
}

// pairLines 给连在一起的"删几行、加几行"按顺序配对，相似的标出行里改了哪些字。
func pairLines(lines []Line) {
	for i := 0; i < len(lines); {
		if lines[i].Op != Del {
			i++
			continue
		}
		d := i
		for i < len(lines) && lines[i].Op == Del {
			i++
		}
		a := i
		for i < len(lines) && lines[i].Op == Add {
			i++
		}
		for k := 0; k < a-d && k < i-a; k++ {
			o, n := inline(lines[d+k].Text, lines[a+k].Text)
			if o != nil {
				lines[d+k].Parts, lines[a+k].Parts = o, n
			}
		}
	}
}

// inline 逐词比较两行；相同的字不到一小半时返回 nil。
func inline(a, b string) (old, new []Part) {
	at, bt := tokens(a), tokens(b)
	if len(at) == 0 || len(bt) == 0 {
		return nil, nil
	}
	ops := script(at, bt, maxWordCells)
	same := 0
	ai, bi := 0, 0
	for _, op := range ops {
		switch op {
		case Same:
			same += utf8.RuneCountInString(at[ai])
			old = appendPart(old, Same, at[ai])
			new = appendPart(new, Same, bt[bi])
			ai++
			bi++
		case Del:
			old = appendPart(old, Del, at[ai])
			ai++
		case Add:
			new = appendPart(new, Add, bt[bi])
			bi++
		}
	}
	total := utf8.RuneCountInString(a) + utf8.RuneCountInString(b)
	if same*2*10 < total*4 { // 相同的字占两边总字数不到四成
		return nil, nil
	}
	return old, new
}

func appendPart(ps []Part, op Op, s string) []Part {
	if n := len(ps); n > 0 && ps[n-1].Op == op {
		ps[n-1].Text += s
		return ps
	}
	return append(ps, Part{Op: op, Text: s})
}

// tokens 把一行切成比较的单位：连着的字母数字算一个词，连着的空白算一段，其他字（中文、标点）一个字一个。
func tokens(s string) []string {
	var out []string
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		j := i + size
		switch {
		case isWord(r):
			for j < len(s) {
				r2, n := utf8.DecodeRuneInString(s[j:])
				if !isWord(r2) {
					break
				}
				j += n
			}
		case unicode.IsSpace(r):
			for j < len(s) {
				r2, n := utf8.DecodeRuneInString(s[j:])
				if !unicode.IsSpace(r2) {
					break
				}
				j += n
			}
		}
		out = append(out, s[i:j])
		i = j
	}
	return out
}

func isWord(r rune) bool {
	return r < utf8.RuneSelf && (r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r))
}
