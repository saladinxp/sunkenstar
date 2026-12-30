package importer

import (
	"encoding/json"
	"html"
	"regexp"
	"strconv"
	"strings"
)

// Discuz! X5 的新编辑器（后台打开了才有）把正文一块一块地存成 JSON，放在楼层表的 content 列，
// message 列里只有一小段摘要，回帖的是空的。这里先把每一块写成 BBCode，再和老帖子走一样的转换。

// dzContent 是 content 列外面那一层。老编辑器发的 type 是 text，正文照旧在 message 里。
type dzContent struct {
	Type    string `json:"type"`
	Editor  string `json:"editor"`
	Content string `json:"content"`
	// Extend 里可能有 quote_default：引用别的楼层时，那一段引用（BBCode）。没有东西时 PHP 写成 []，不是 {}。
	Extend json.RawMessage `json:"extend"`
}

type dzBlock struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
	// Tunes 是给这一块加的限制：回复了才能看、付积分才能看。
	Tunes json.RawMessage `json:"tunes"`
}

type dzItem struct {
	Content string            `json:"content"`
	Text    string            `json:"text"` // 老版的清单
	Checked bool              `json:"checked"`
	Meta    any               `json:"meta"`
	Items   []json.RawMessage `json:"items"`
}

func (it dzItem) checked() bool {
	m, _ := it.Meta.(map[string]any)
	return it.Checked || m["checked"] == true
}

type dzMedia struct {
	URL    string `json:"url"` // 自己站上的是附件目录里的路径
	AID    any    `json:"aid"` // 有时是数字，有时是文字
	Remote any    `json:"remote"`
}

type dzBlockData struct {
	Text    string            `json:"text"`
	Level   int               `json:"level"`
	Style   string            `json:"style"`
	Items   []json.RawMessage `json:"items"`
	Caption string            `json:"caption"`
	Title   string            `json:"title"`
	Code    string            `json:"code"`
	Source  string            `json:"source"`
	Embed   string            `json:"embed"`
	Link    string            `json:"link"`
	File    dzMedia           `json:"file"`
	Files   []dzMedia         `json:"files"`
	Cols    []struct {
		Blocks []dzBlock `json:"blocks"`
	} `json:"cols"`
	Content [][]string `json:"content"` // 表格
}

// 正文里本来就有的方括号先换成这两个字，转完再换回来，不然会被当成 BBCode。
const (
	dzBracket     = "\x01" // 一般的文字：写成 \[
	dzCodeBracket = "\x02" // 代码里的：原样
)

// dzBlocksBBCode 把 content 列变成 BBCode。不是新编辑器发的、认不出的返回 false，用 message。
func dzBlocksBBCode(raw string) (string, bool) {
	var c dzContent
	if raw == "" || json.Unmarshal([]byte(raw), &c) != nil || c.Type != "json" || c.Content == "" {
		return "", false
	}
	var doc struct {
		Blocks []dzBlock `json:"blocks"`
	}
	if json.Unmarshal([]byte(c.Content), &doc) != nil || len(doc.Blocks) == 0 {
		return "", false
	}
	var sb strings.Builder
	var ext struct {
		Quote string `json:"quote_default"`
	}
	if len(c.Extend) > 0 && c.Extend[0] == '{' {
		_ = json.Unmarshal(c.Extend, &ext)
	}
	if q := strings.TrimSpace(ext.Quote); q != "" {
		sb.WriteString(q + "\n\n")
	}
	writeBlocks(&sb, doc.Blocks, 0)
	return sb.String(), true
}

func writeBlocks(sb *strings.Builder, blocks []dzBlock, depth int) {
	if depth > 5 {
		return
	}
	for _, b := range blocks {
		s := strings.TrimSpace(b.bbcode(depth))
		if s == "" {
			continue
		}
		if b.locked() {
			s = "[hide]" + s + "[/hide]"
		}
		sb.WriteString(s + "\n\n")
	}
}

// locked 表示这一块不是谁都能看。要付积分的这边没有，也当成回复可见，免得变成谁都看得到。
// 两样分开看：一样的写法认不出（PHP 会把空的写成 []），不能连累另一样变成谁都看得到。
func (b dzBlock) locked() bool {
	var t map[string]json.RawMessage
	if json.Unmarshal(b.Tunes, &t) != nil {
		return false // 一样都没设：没有这一项，或者是 []
	}
	return dzTune(t["hideTune"], "hide") || dzTune(t["payTune"], "pay")
}

// dzTune 看一样设置 raw 里的 key 开着没有。不是 {"key":…} 的：空的算没开，别的算开着，宁可多藏。
func dzTune(raw json.RawMessage, key string) bool {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return false
	}
	switch x := v.(type) {
	case map[string]any:
		return dzOn(x[key])
	case []any:
		return len(x) > 0
	}
	return dzOn(v)
}

// dzOn 看一个开关开着没有：有的写 true，有的写 1、"1"。
func dzOn(v any) bool { return v != nil && v != false && v != "" && v != "0" && v != 0.0 }

// dzHideCol 和 hideCol 一样，用在 content 列上：有没有 locked 的那几块。JSON 套着 JSON，写成 \"hide\":true。
func dzHideCol(col string) string {
	var or []string
	for _, k := range []string{"hide", "pay"} {
		for _, v := range []string{"true", "1", "__1__"} {
			or = append(or, col+" LIKE '%"+k+"__:"+v+"%'")
		}
	}
	return "CASE WHEN " + strings.Join(or, " OR ") + " THEN '1' ELSE '0' END"
}

func (b dzBlock) bbcode(depth int) string {
	var d dzBlockData
	if json.Unmarshal(b.Data, &d) != nil {
		// 有一项的样子和想的不一样：至少把文字留下
		var any map[string]any
		_ = json.Unmarshal(b.Data, &any)
		d = dzBlockData{}
		d.Text, _ = any["text"].(string)
		d.Code, _ = any["code"].(string)
		d.Caption, _ = any["caption"].(string)
	}
	switch b.Type {
	case "header":
		n := strconv.Itoa(min(max(d.Level, 1), 6))
		return "[h" + n + "]" + dzInline(d.Text) + "[/h" + n + "]"
	case "list", "checklist":
		return dzList(d.Items, d.Style, b.Type == "checklist" || d.Style == "checklist", depth)
	case "quote":
		s := dzInline(d.Text)
		if by := dzInline(d.Caption); strings.TrimSpace(by) != "" {
			s += "\n—— " + by
		}
		return "[quote]" + s + "[/quote]"
	case "delimiter":
		return "[hr]"
	case "code", "codeflask":
		return "[code]" + strings.ReplaceAll(d.Code, "[", dzCodeBracket) + "[/code]"
	case "table":
		var sb strings.Builder
		sb.WriteString("[table]")
		for _, row := range d.Content {
			sb.WriteString("[tr]")
			for _, cell := range row {
				sb.WriteString("[td]" + dzInline(cell) + "[/td]")
			}
			sb.WriteString("[/tr]")
		}
		return sb.String() + "[/table]"
	case "columns":
		var sb strings.Builder
		for _, c := range d.Cols {
			writeBlocks(&sb, c.Blocks, depth+1)
		}
		return sb.String()
	case "embed":
		return dzLink(firstOf(d.Source, d.Embed), d.Caption)
	}
	if len(d.Files) == 0 && (d.File.URL != "" || d.File.AID != nil) {
		d.Files = []dzMedia{d.File}
	}
	var out []string
	for _, f := range d.Files {
		out = append(out, f.bbcode(b.Type, d.Title))
	}
	if d.Link != "" {
		out = append(out, dzLink(d.Link, d.Title))
	}
	for _, s := range []string{d.Text, d.Caption} {
		if s != "" {
			out = append(out, dzInline(s))
		}
	}
	return strings.Join(out, "\n")
}

func (f dzMedia) bbcode(typ, title string) string {
	aid := 0
	switch v := f.AID.(type) {
	case float64:
		aid = int(v)
	case string:
		aid, _ = strconv.Atoi(v)
	}
	outside := strings.Contains(f.URL, "://") || strings.HasPrefix(f.URL, "//")
	switch {
	case aid > 0 && (f.URL == "" || outside):
		return "[attach]" + strconv.Itoa(aid) + "[/attach]"
	case f.URL != "" && !outside && !strings.ContainsAny(f.URL, `[]"`):
		file := f.URL
		if dzOn(f.Remote) {
			file = "remote:" + file
		}
		return "[attach=" + file + "]" + strconv.Itoa(aid) + "[/attach]"
	case f.URL == "":
		return ""
	case strings.HasPrefix(typ, "image"):
		return "[img]" + strings.ReplaceAll(f.URL, "[", "%5B") + "[/img]"
	}
	return dzLink(f.URL, title)
}

func dzList(items []json.RawMessage, style string, check bool, depth int) string {
	if depth > 5 || len(items) == 0 {
		return ""
	}
	var sb strings.Builder
	if style == "ordered" {
		sb.WriteString("[list=1]")
	} else {
		sb.WriteString("[list]")
	}
	for _, raw := range items {
		var it dzItem
		if json.Unmarshal(raw, &it) != nil {
			_ = json.Unmarshal(raw, &it.Content) // 老版的清单里一项就是一句话
		}
		sb.WriteString("[*]")
		if check {
			if it.checked() {
				sb.WriteString("☑ ")
			} else {
				sb.WriteString("☐ ")
			}
		}
		sb.WriteString(dzInline(firstOf(it.Content, it.Text)))
		sb.WriteString(dzList(it.Items, style, check, depth+1))
	}
	return sb.String() + "[/list]"
}

func dzLink(u, text string) string {
	if u = strings.TrimSpace(u); u == "" {
		return ""
	}
	u = strings.NewReplacer("[", "%5B", "]", "%5D").Replace(u)
	if text = strings.TrimSpace(dzInline(text)); text == "" {
		return "[url]" + u + "[/url]"
	}
	return "[url=" + u + "]" + text + "[/url]"
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

var (
	dzTagRe  = regexp.MustCompile(`(?s)<(/?)([A-Za-z][A-Za-z0-9]*)([^>]*)>`)
	dzHrefRe = regexp.MustCompile(`(?i)\bhref\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	dzTags   = map[string]string{"b": "b", "strong": "b", "i": "i", "em": "i", "s": "s", "del": "s", "strike": "s"}
)

// dzInline 把一块里的文字（带着粗体、链接这几样 HTML）变成 BBCode，别的标签去掉，只留文字。
func dzInline(s string) string {
	var sb strings.Builder
	text := func(t string) { sb.WriteString(strings.ReplaceAll(html.UnescapeString(t), "[", dzBracket)) }
	at, links := 0, 0
	for _, m := range dzTagRe.FindAllStringSubmatchIndex(s, -1) {
		text(s[at:m[0]])
		at = m[1]
		end, name, attrs := s[m[2]:m[3]], strings.ToLower(s[m[4]:m[5]]), s[m[6]:m[7]]
		switch {
		case name == "br" || end != "" && (name == "p" || name == "div"):
			sb.WriteString("\n")
		case name == "a" && end == "":
			h := dzHrefRe.FindStringSubmatch(attrs)
			if h == nil {
				continue
			}
			sb.WriteString("[url=" + strings.NewReplacer("[", "%5B", "]", "%5D").Replace(html.UnescapeString(h[1]+h[2])) + "]")
			links++
		case name == "a" && links > 0:
			sb.WriteString("[/url]")
			links--
		case dzTags[name] != "":
			sb.WriteString("[" + end + dzTags[name] + "]")
		}
	}
	text(s[at:])
	return strings.ReplaceAll(sb.String(), "\u00a0", " ")
}
