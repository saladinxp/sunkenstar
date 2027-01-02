package markdown

import (
	"strings"
	"testing"
)

// 列表套得太深的，到 maxLists 层为止，后面的按原样显示；正常的层数不受影响。
func TestListDepth(t *testing.T) {
	for _, c := range []struct {
		mark string
		n    int
		want int
	}{{"- ", 8, 8}, {"1. ", 8, 8}, {"- ", maxLists, maxLists}, {"- ", 5000, maxLists}, {"1. ", 5000, maxLists}, {"> - ", 3000, maxLists}} {
		h, err := Render(strings.Repeat(c.mark, c.n) + "末尾" + strings.Repeat("\n", 5000) + "后面")
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(h, "<ul>") + strings.Count(h, "<ol>"); got != c.want {
			t.Errorf("%q 写 %d 遍：%d 层，应该是 %d 层", c.mark, c.n, got, c.want)
		}
		if !strings.Contains(h, "末尾") || !strings.Contains(h, "<p>后面</p>") {
			t.Errorf("%q 写 %d 遍：字少了", c.mark, c.n)
		}
	}
	// 一层一层往里缩进的也一样
	var b strings.Builder
	for i := range 60 {
		b.WriteString(strings.Repeat("  ", i) + "- 第几层\n")
	}
	h, err := Render(b.String())
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(h, "<ul>"); got != maxLists {
		t.Errorf("缩进的：%d 层", got)
	}
	if got := strings.Count(h, "第几层"); got != 60 {
		t.Errorf("缩进的：字剩 %d 个", got)
	}
}
