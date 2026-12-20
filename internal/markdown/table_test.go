package markdown

import (
	"strings"
	"testing"
	"time"
)

// 正常的表格照样是表格；靠补齐空格子撑大网页的照原样显示成文字。
func TestTableCells(t *testing.T) {
	table := func(cols int, row string, rows int) string {
		return "|" + strings.Repeat("a|", cols) + "\n|" + strings.Repeat("-|", cols) + "\n" + strings.Repeat(row+"\n", rows)
	}
	for name, c := range map[string]struct {
		src  string
		want bool
	}{
		"小表格":        {"| 名字 | 分数 |\n| --- | :-: |\n| 阿猫 | 3 |\n| 阿狗 |\n", true},
		"填满两万字":      {table(10, "|"+strings.Repeat("b|", 10), 940), true},
		"两列很长":       {table(2, "|b|c|", 3900), true},
		"前面有字":       {"先说一句\n" + table(3, "|b|", 5), true},
		"补出六十万格":     {table(300, "|", 2000), false},
		"表头两千列":      {table(2400, "|", 5000), false},
		"藏在引用里":      {"> " + strings.ReplaceAll(strings.TrimSpace(table(1000, "|", 1000)), "\n", "\n> "), false},
		"分隔行不带开头的竖线": {strings.Repeat("a|", 999) + "a\n" + strings.Repeat("-|", 999) + "-\n" + strings.Repeat("|\n", 2000), false},
	} {
		start := time.Now()
		html, err := Render(c.src)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(html, "<table>"); got != c.want {
			t.Errorf("%s：是不是表格 %v，应该 %v", name, got, c.want)
		}
		if len(html) > 40*len(c.src)+1000 || time.Since(start) > 5*time.Second {
			t.Errorf("%s：%d 字节的正文变成了 %d 字节，用了 %v", name, len(c.src), len(html), time.Since(start))
		}
	}

	// 一层楼里好几张表格，格子加在一起算。
	html, err := Render(strings.Repeat(table(400, "|", 20)+"\n", 10))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(html, "<table>"); n != 1 {
		t.Errorf("四百列、二十行的表格只该做一张，做了 %d 张", n)
	}
}

// 几个字就能变出一长串的写法，展开到太大时照原文显示成文字，不会变成几十 MB 的网页。
func TestRenderCapped(t *testing.T) {
	long := "[b]: http://a.example/" + strings.Repeat("x", 10000) + "\n\n<b>&\n"
	for name, src := range map[string]string{
		"长链接写很多遍": long + strings.Repeat("[b]", 3300),
		"长图片写很多遍": long + strings.Repeat("![b]", 2400),
		"长标题写很多遍": "[b]: /x \"" + strings.Repeat("&", 9000) + "\"\n\n<b>&\n" + strings.Repeat("[b]", 3600),
	} {
		html, found, err := RenderWith(src, Options{Names: map[string]string{"a": "a"}})
		if err != nil || found != nil {
			t.Fatalf("%s：%v %v", name, found, err)
		}
		if len(html) > maxHTML+8*len(src) || strings.Contains(html, "<a") || !strings.Contains(html, "&lt;b&gt;&amp;<br>\n") {
			t.Errorf("%s：%d 字节的正文变成了 %d 字节：%.200s", name, len(src), len(html), html)
		}
	}
	// 写几十遍的正常链接照样是链接。
	html, err := Render("[b]: http://a.example/" + strings.Repeat("x", 200) + "\n\n" + strings.Repeat("[b] ", 60))
	if err != nil || strings.Count(html, "<a ") != 60 {
		t.Errorf("正常的引用链接：%v %.200s", err, html)
	}
}
