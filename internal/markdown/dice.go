package markdown

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// 掷骰子：正文最外层的段落里单独一行写 /roll 2d6+3，这一行换成骰子。
// 骰子由服务器在发帖时掷（forum 包），结果存起来，渲染时按顺序交给这里；编辑时骰子行不能加、删、改，
// 所以谁也不能靠改帖子换一个好点数。和视频一样，写在引用、列表、行内代码里的 /roll 只是文字，
// 引用别人的骰子不会再掷一次，也给了"只想写这几个字"的写法。楼中楼不认骰子。
//
// 写法：/roll（1d100，和网游里的 /roll 一样）、/roll 20（1d20）、/roll d6、/roll 3d6、/roll 2d10+5、/roll 1d20-1。

// 骰子的上限。
const (
	MaxDiceCount = 20   // 一次最多掷几个
	MaxDiceSides = 1000 // 每个骰子最多几面
	MaxDiceMod   = 1000 // 加减的数最大多少
)

// Dice 是一次掷骰子：掷 N 个 Sides 面的骰子，总和再加上 Mod。
type Dice struct {
	N, Sides, Mod int
}

// String 是规范的写法，例如 1d100、2d6+3、1d20-1。
func (d Dice) String() string {
	s := strconv.Itoa(d.N) + "d" + strconv.Itoa(d.Sides)
	if d.Mod > 0 {
		s += "+" + strconv.Itoa(d.Mod)
	} else if d.Mod < 0 {
		s += strconv.Itoa(d.Mod)
	}
	return s
}

var diceExpr = regexp.MustCompile(`^(?:(\d{1,4})?[dD])?(\d{1,5})(?:([+-])(\d{1,5}))?$`)

// ParseDice 解析 /roll 后面的写法；空的是 1d100。超出上限或写法不对时返回 false。
func ParseDice(s string) (Dice, bool) {
	if s == "" {
		return Dice{N: 1, Sides: 100}, true
	}
	m := diceExpr.FindStringSubmatch(s)
	if m == nil {
		return Dice{}, false
	}
	d := Dice{N: 1}
	if m[1] != "" {
		d.N, _ = strconv.Atoi(m[1])
	}
	d.Sides, _ = strconv.Atoi(m[2])
	if m[4] != "" {
		d.Mod, _ = strconv.Atoi(m[4])
		if m[3] == "-" {
			d.Mod = -d.Mod
		}
	}
	// 只写一个数（/roll 20）时是掷一个 20 面的骰子；"2+3" 这种没有 d 却带加减的不认。
	if !strings.ContainsAny(s, "dD") && m[3] != "" {
		return Dice{}, false
	}
	if d.N < 1 || d.N > MaxDiceCount || d.Sides < 2 || d.Sides > MaxDiceSides || d.Mod > MaxDiceMod || d.Mod < -MaxDiceMod {
		return Dice{}, false
	}
	return d, true
}

// Roll 是掷出来的结果：每个骰子的点数。
type Roll struct {
	Dice  Dice
	Faces []int
}

// Total 是点数之和加上 Mod。
func (r Roll) Total() int {
	t := r.Dice.Mod
	for _, f := range r.Faces {
		t += f
	}
	return t
}

// KindDice 是骰子块的节点类型。
var KindDice = ast.NewNodeKind("Dice")

// DiceBlock 是单独一行的 /roll 换成的块。Roll 为空表示还没掷（渲染时没给结果）。
type DiceBlock struct {
	ast.BaseBlock
	Dice Dice
	Roll *Roll
}

func (n *DiceBlock) Kind() ast.NodeKind { return KindDice }

func (n *DiceBlock) Dump(src []byte, level int) {
	ast.DumpHelper(n, src, level, map[string]string{"Dice": n.Dice.String()}, nil)
}

// diceState 是一次渲染里骰子的状态，放在 parser.Context 里。
type diceState struct {
	rolls []Roll // 第 i 个骰子行的结果（发帖时掷好的）
	dice  []Dice // 遇到的骰子行，按顺序
	bad   int    // 写法不对的 /roll 行
}

var diceKey = parser.NewContextKey()

var rollLine = regexp.MustCompile(`^/(?i:roll)(?:[ \t]+(\S+))?$`)

// diceLines 把单独一行的 /roll 从段落里拆出来，换成 DiceBlock。
type diceLines struct{}

func (diceLines) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	st, _ := pc.Get(diceKey).(*diceState)
	if st == nil {
		st = &diceState{}
	}
	src := reader.Source()
	for _, p := range topParagraphs(doc) {
		splitLines(doc, p, src, func(nodes []ast.Node) ast.Node {
			arg, ok := lineRoll(nodes, src)
			if !ok {
				return nil
			}
			d, ok := ParseDice(arg)
			if !ok {
				st.bad++
				return nil
			}
			b := &DiceBlock{Dice: d}
			if i := len(st.dice); i < len(st.rolls) && st.rolls[i].Dice == d && len(st.rolls[i].Faces) == d.N {
				b.Roll = &st.rolls[i]
			}
			st.dice = append(st.dice, d)
			return b
		})
	}
}

// lineRoll 看一行是不是 /roll 加写法（只有文字，没有链接、强调、代码这些），返回 /roll 后面的部分。
func lineRoll(nodes []ast.Node, src []byte) (string, bool) {
	var b bytes.Buffer
	for _, n := range nodes {
		t, ok := n.(*ast.Text)
		if !ok {
			return "", false
		}
		b.Write(t.Value(src))
	}
	m := rollLine.FindSubmatch(bytes.TrimSpace(b.Bytes()))
	if m == nil {
		return "", false
	}
	return string(m[1]), true
}

// RollLine 看原文里的一行是不是骰子（单独写着 /roll 2d6），是的话返回掷的是什么。
func RollLine(line string) (Dice, bool) {
	m := rollLine.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return Dice{}, false
	}
	return ParseDice(m[1])
}

// diceRenderer 输出骰子块。
type diceRenderer struct{}

func (diceRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(KindDice, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			b := n.(*DiceBlock)
			_, _ = w.WriteString(DiceHTML(b.Dice, b.Roll))
			_ = w.WriteByte('\n')
		}
		return ast.WalkSkipChildren, nil
	})
}

const diceIcon = `<svg class="dice-icon" viewBox="0 0 24 24" aria-hidden="true"><rect x="3.5" y="3.5" width="17" height="17" rx="4"/><circle cx="8.5" cy="8.5" r="1.4"/><circle cx="15.5" cy="8.5" r="1.4"/><circle cx="12" cy="12" r="1.4"/><circle cx="8.5" cy="15.5" r="1.4"/><circle cx="15.5" cy="15.5" r="1.4"/></svg>`

// DiceHTML 是一个骰子块。里面只有数字和符号，没有要翻译的字（正文渲染一次存起来，换界面语言也能用）。
// 只掷一个骰子、不加减时直接显示点数；否则显示每个骰子的点数和总和。r 为空时点数显示成问号。
func DiceHTML(d Dice, r *Roll) string {
	var b strings.Builder
	cls := "dice"
	if r == nil {
		cls += " dice-pending"
	}
	expr := d.String()
	b.WriteString(`<div class="` + cls + `" data-dice="` + expr + `">` + diceIcon)
	b.WriteString(`<span class="dice-expr">` + expr + `</span>`)
	b.WriteString(`<span class="dice-faces">`)
	for i := range d.N {
		f := "?"
		if r != nil {
			f = strconv.Itoa(r.Faces[i])
		}
		b.WriteString(`<span class="die">` + f + `</span>`)
	}
	b.WriteString(`</span>`)
	if d.N > 1 || d.Mod != 0 {
		if d.Mod > 0 {
			b.WriteString(`<span class="dice-mod">+` + strconv.Itoa(d.Mod) + `</span>`)
		} else if d.Mod < 0 {
			b.WriteString(`<span class="dice-mod">−` + strconv.Itoa(-d.Mod) + `</span>`)
		}
		total := "?"
		if r != nil {
			total = strconv.Itoa(r.Total())
		}
		b.WriteString(`<span class="dice-eq">=</span><b class="dice-total">` + total + `</b>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

// DiceLines 找出正文里的骰子行（按顺序），以及写法不对的 /roll 行有几个。发帖、编辑时用它决定掷什么。
func DiceLines(src string) ([]Dice, int) {
	st := &diceState{}
	pc := parser.NewContext()
	pc.Set(diceKey, st)
	md.Parser().Parse(text.NewReader([]byte(src)), parser.WithContext(pc))
	return st.dice, st.bad
}
