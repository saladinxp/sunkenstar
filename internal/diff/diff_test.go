package diff

import (
	"strconv"
	"strings"
	"testing"
)

// show 把比较结果写成一行一个的 " 行"、"-行"、"+行"，行里的改动用 [-…-]、{+…+} 标出来。
func show(lines []Line) string {
	var b strings.Builder
	for _, l := range lines {
		switch l.Op {
		case Same:
			b.WriteString(" ")
		case Del:
			b.WriteString("-")
		case Add:
			b.WriteString("+")
		case Skip:
			b.WriteString("…" + strconv.Itoa(l.Skipped) + "\n")
			continue
		}
		if l.Parts == nil {
			b.WriteString(l.Text)
		} else {
			b.WriteString(parts(l.Parts))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func parts(ps []Part) string {
	var b strings.Builder
	for _, p := range ps {
		switch p.Op {
		case Del:
			b.WriteString("[-" + p.Text + "-]")
		case Add:
			b.WriteString("{+" + p.Text + "+}")
		default:
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

func TestLines(t *testing.T) {
	cases := []struct {
		name, a, b, want string
	}{
		{"一样", "甲\n乙\n", "甲\n乙", " 甲\n 乙\n"},
		{"空到有", "", "新的一行", "+新的一行\n"},
		{"有到空", "旧的一行", "", "-旧的一行\n"},
		{"加一行", "甲\n丙", "甲\n乙\n丙", " 甲\n+乙\n 丙\n"},
		{"删一行", "甲\n乙\n丙", "甲\n丙", " 甲\n-乙\n 丙\n"},
		{
			"改一个字", "今天天气不错\n出去走走", "今天天气很好\n出去走走",
			"-今天天气[-不错-]\n+今天天气{+很好+}\n 出去走走\n",
		},
		{
			"英文按词", "the quick brown fox", "the slow brown fox",
			"-the [-quick-] brown fox\n+the {+slow+} brown fox\n",
		},
		{
			"整行换掉不标字", "完全不一样的内容", "something else entirely",
			"-完全不一样的内容\n+something else entirely\n",
		},
		{
			"删两行加一行", "一\n二二二二\n三三三三\n四", "一\n二二二三\n四",
			" 一\n-二二二[-二-]\n-三三三三\n+二二二{+三+}\n 四\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := show(Lines(c.a, c.b)); got != c.want {
				t.Errorf("Lines(%q, %q)\n got:\n%s\nwant:\n%s", c.a, c.b, got, c.want)
			}
		})
	}
}

func TestWords(t *testing.T) {
	o, n := Words("周末去爬山吗", "周末去爬香山吗")
	if parts(o) != "周末去爬山吗" || parts(n) != "周末去爬{+香+}山吗" {
		t.Errorf("got %q / %q", parts(o), parts(n))
	}
	if o, n := Words("abc", "xyz"); o != nil || n != nil {
		t.Error("totally different titles should not be marked inline")
	}
}

func TestStatAndFold(t *testing.T) {
	var a, b []string
	for i := range 20 {
		a = append(a, "第"+string(rune('A'+i))+"行")
	}
	b = append(b, a...)
	b[10] = "改过的"
	lines := Lines(strings.Join(a, "\n"), strings.Join(b, "\n"))
	if add, del := Stat(lines); add != 1 || del != 1 {
		t.Fatalf("stat = +%d -%d", add, del)
	}
	f := Fold(lines, 2)
	// 前 8 行折叠，第 9、10 行留着，改动两行，第 12、13 行留着，最后 7 行折叠。
	if len(f) != 8 || f[0].Op != Skip || f[0].Skipped != 8 || f[7].Op != Skip || f[7].Skipped != 7 {
		t.Fatalf("fold:\n%s", show(f))
	}
	// 只隔一行没变的不折叠。
	g := Fold(Lines("甲\n乙\n丙\n丁", "甲\n乙\n丙\n戊"), 2)
	if len(g) != 5 || g[0].Op != Same {
		t.Fatalf("one-line skip folded:\n%s", show(g))
	}
}

func TestTooBig(t *testing.T) {
	// 两边都很长又完全不一样时不细比：整段先删后加，也不会把内存吃光。
	var a, b strings.Builder
	for i := range 3000 {
		a.WriteString("旧" + strings.Repeat("x", i%7) + "\n")
		b.WriteString("新" + strings.Repeat("y", i%5) + "\n")
	}
	lines := Lines(a.String(), b.String())
	add, del := Stat(lines)
	if add != 3000 || del != 3000 || lines[0].Op != Del || lines[len(lines)-1].Op != Add {
		t.Fatalf("too big: +%d -%d", add, del)
	}
}
