package importer

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/markdown"
)

// 帖子内容的转换：别的论坛存的是 BBCode（Discuz、phpBB 3.0/3.1）或者 s9e TextFormatter 的 XML
// （phpBB 3.2 以后、Flarum），沉星存的是 Markdown。
//
// s9e 的 XML 里保留着用户原来写的每一个字符（标签里放的是解析结果，原文在文字里），
// 去掉标签、解开实体就是原文（和 s9e 自己的 Unparser 一样）。原文是 BBCode 的再转成 Markdown；
// Flarum 的原文本来就是 Markdown，只把里面的 BBCode 转掉，文字不转义。

// IsXML 判断内容是不是 s9e 的 XML（<r>…</r> 是有格式的，<t>…</t> 是纯文字）。
func IsXML(s string) bool {
	s = strings.TrimSpace(s)
	return (strings.HasPrefix(s, "<r>") || strings.HasPrefix(s, "<r ") || strings.HasPrefix(s, "<t>") || strings.HasPrefix(s, "<t ")) &&
		(strings.HasSuffix(s, "</r>") || strings.HasSuffix(s, "</t>"))
}

var (
	xmlTagRe  = regexp.MustCompile(`<[^>]*>`)
	xmlAttrRe = regexp.MustCompile(`([A-Za-z_][\w-]*)="([^"]*)"`)
)

// Element 是 XML 里一个元素：名字、属性（已经解开实体）和里面的原文。
type Element struct {
	Name  string
	Attrs map[string]string
	Text  string
}

// Unparse 把 s9e 的 XML 还原成原文。elements 里列出的元素交给 fn 换成别的文字
// （比如 Flarum 的 @ 提到，原文里是显示名，要换成用户名），fn 返回 false 时照常还原。
// 这些元素里面不能再套同名元素（@ 提到、表情都是这样）。
func Unparse(xml string, fn func(Element) (string, bool), elements ...string) string {
	if fn != nil {
		for _, name := range elements {
			re := elementRe(name)
			xml = re.ReplaceAllStringFunc(xml, func(m string) string {
				sub := re.FindStringSubmatch(m)
				el := Element{Name: name, Attrs: map[string]string{}, Text: unparseText(sub[2])}
				for _, a := range xmlAttrRe.FindAllStringSubmatch(sub[1], -1) {
					el.Attrs[a[1]] = html.UnescapeString(a[2])
				}
				if s, ok := fn(el); ok {
					// 换上的文字还要经过下面的解实体：先转义回去。
					return html.EscapeString(s)
				}
				return m
			})
		}
	}
	return unparseText(xml)
}

var elementRes sync.Map // 元素名 → *regexp.Regexp

func elementRe(name string) *regexp.Regexp {
	if re, ok := elementRes.Load(name); ok {
		return re.(*regexp.Regexp)
	}
	re := regexp.MustCompile(`(?s)<` + regexp.QuoteMeta(name) + `(\s[^>]*)?>(.*?)</` + regexp.QuoteMeta(name) + `>`)
	elementRes.Store(name, re)
	return re
}

func unparseText(xml string) string { return html.UnescapeString(xmlTagRe.ReplaceAllString(xml, "")) }

// Converter 把 BBCode 转成 Markdown。零值就能用。
type Converter struct {
	// Markdown 为 true 时文字本来就是 Markdown（Flarum），只转 BBCode 标签，文字不转义。
	Markdown bool
	// Link 改写链接地址（比如把旧论坛的帖子地址换成新地址）。为空或者返回空字符串时不改。
	Link func(u string) string
	// Attach 处理附件标签（Discuz 的 [attach]、phpBB 的 [attachment]）：name 是标签名，
	// attr 是等号后面的值，text 是标签里的内容。返回要放进去的 Markdown；为空或者返回空时写成"[附件]"。
	Attach func(name, attr, text string) string
	// Quote 是引用块的第一行（谁说的，链到哪一楼），attrs 是 [quote] 的属性（"" 是等号后面的值）。
	// 为空时有作者就写"@作者"；返回空字符串表示不要这一行。
	Quote func(attrs map[string]string) string
	// Hide 为 true 时整层都要回复了才能看（收费的、有密码的帖子），写在 [free] 里的除外。
	Hide bool
}

// 认得的标签。别的方括号原样留着。
var knownTags = map[string]bool{
	"b": true, "i": true, "u": true, "s": true, "strike": true, "del": true, "em": true, "strong": true,
	"color": true, "size": true, "font": true, "backcolor": true, "bgcolor": true, "sup": true, "sub": true,
	"url": true, "email": true, "img": true, "attach": true, "attachimg": true, "attachment": true,
	"media": true, "flash": true, "video": true, "audio": true, "youtube": true, "swf": true,
	"hide": true, "free": true, "spoiler": true, "code": true, "php": true, "quote": true,
	"list": true, "*": true, "li": true, "hr": true, "table": true, "tr": true, "td": true, "th": true,
	"align": true, "left": true, "center": true, "right": true, "indent": true, "p": true, "float": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"upl-image-preview": true, "upl-file": true,
}

// 里面的内容原样取出、不再解析的标签。
var rawTags = map[string]bool{
	"code": true, "php": true, "img": true, "attach": true, "attachimg": true, "attachment": true,
	"media": true, "flash": true, "video": true, "audio": true, "youtube": true, "swf": true, "upl-file": true,
}

// 自己就是完整的、没有结束标签的。
var voidTags = map[string]bool{"hr": true, "upl-image-preview": true}

// 单独成行的标签：前后各换一行。
var lineTags = map[string]bool{"align": true, "left": true, "center": true, "right": true, "indent": true, "p": true}

type node struct {
	tag    string
	attr   string            // 等号后面的值
	attrs  map[string]string // 全部属性，"" 是 attr
	text   string            // 文字节点的内容，或者原样标签里的内容
	kids   []*node
	hides  bool // 里面有 [hide]，见 markHides
	blocky bool // 自己或者里面有占整块的，见 simplify
}

var tagRe = regexp.MustCompile(`^\[(/?)([A-Za-z*][A-Za-z0-9*-]*)((?:=|\s)[^\]\n]*)?\]`)

// parse 把 BBCode 解析成树。没配对的结束标签当文字；到结尾还没结束的标签就算到结尾。
func parse(src string) *node {
	root := &node{}
	stack := []*node{root}
	top := func() *node { return stack[len(stack)-1] }
	text := func(s string) {
		p := top()
		if n := len(p.kids); n > 0 && p.kids[n-1].tag == "" {
			p.kids[n-1].text += s
			return
		}
		p.kids = append(p.kids, &node{text: s})
	}
	find := func(tag string) int {
		for i := len(stack) - 1; i > 0; i-- {
			if stack[i].tag == tag {
				return i
			}
		}
		return -1
	}
	for i := 0; i < len(src); {
		j := strings.IndexByte(src[i:], '[')
		if j < 0 {
			text(src[i:])
			break
		}
		if j > 0 {
			text(src[i : i+j])
			i += j
		}
		m := tagRe.FindStringSubmatch(src[i:])
		name := ""
		if m != nil {
			name = strings.ToLower(m[2])
		}
		if m == nil || !knownTags[name] || notAttrs(m[3]) {
			text("[")
			i++
			continue
		}
		whole, closing := m[0], m[1] == "/"
		if name == "li" {
			name = "*"
		}
		switch {
		case closing:
			k := find(name)
			if k < 0 {
				text(whole)
			} else {
				stack = stack[:k]
			}
			i += len(whole)
		case name == "*":
			k := find("list")
			if k < 0 {
				text(whole)
				i += len(whole)
				continue
			}
			stack = stack[:k+1]
			li := &node{tag: "*"}
			top().kids = append(top().kids, li)
			stack = append(stack, li)
			i += len(whole)
		case rawTags[name]:
			rest := src[i+len(whole):]
			end := strings.Index(strings.ToLower(rest), "[/"+name+"]")
			if end < 0 {
				text(whole)
				i += len(whole)
				continue
			}
			n := newNode(name, m[3])
			n.text = rest[:end]
			top().kids = append(top().kids, n)
			i += len(whole) + end + len("[/"+name+"]")
		case voidTags[name]:
			top().kids = append(top().kids, newNode(name, m[3]))
			i += len(whole)
		default:
			n := newNode(name, m[3])
			top().kids = append(top().kids, n)
			stack = append(stack, n)
			i += len(whole)
		}
	}
	return root
}

// notAttrs 表示标签名后面是普通的字，不是属性：英文里写的 [i think]、[s 版] 不是标签。
func notAttrs(s string) bool {
	return !strings.Contains(s, "=") && strings.TrimSpace(s) != ""
}

var (
	attrPairRe = regexp.MustCompile(`([A-Za-z_][\w-]*)=(?:"([^"]*)"|'([^']*)'|(\S*))`)
	nextAttrRe = regexp.MustCompile(`\s+[A-Za-z_][\w-]*=`)
	langRe     = regexp.MustCompile(`^[a-z0-9+#_-]{1,20}$`)
	parasRe    = regexp.MustCompile(`\n{2,}`)
)

// newNode 解析标签的属性：[tag=值]、[tag="值" key=值 key2="值"]、[tag key=值]。
func newNode(tag, raw string) *node {
	n := &node{tag: tag, attrs: map[string]string{}}
	rest := raw
	if strings.HasPrefix(raw, "=") {
		v := raw[1:]
		if len(v) > 0 && (v[0] == '"' || v[0] == '\'') {
			if end := strings.IndexByte(v[1:], v[0]); end >= 0 {
				n.attr, rest = v[1:end+1], v[end+2:]
			} else {
				n.attr, rest = strings.Trim(v, `"'`), ""
			}
		} else if loc := nextAttrRe.FindStringIndex(v); loc != nil {
			n.attr, rest = v[:loc[0]], v[loc[0]:]
		} else {
			n.attr, rest = v, ""
		}
		n.attrs[""] = strings.TrimSpace(n.attr)
		n.attr = strings.TrimSpace(n.attr)
	}
	for _, p := range attrPairRe.FindAllStringSubmatch(rest, -1) {
		n.attrs[strings.ToLower(p[1])] = p[2] + p[3] + p[4]
	}
	return n
}

// ToMarkdown 把 BBCode 转成 Markdown。
func (c *Converter) ToMarkdown(src string) string {
	src = strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\r", "\n")
	b := &builder{conv: c, lineStart: true, before: ' ', after: ' '}
	root := parse(src)
	if c.Hide {
		root.kids = hideAll(root.kids)
	}
	simplify(root, map[string]bool{})
	spread(root)
	markHides(root)
	b.children(root.kids)
	return tidy(b.String())
}

// builder 是写 Markdown 的地方。lineStart 表示一开始就在行首（决定行首的 # > - 要不要转义）。
// before、after 是写完以后紧挨着它两头的字，next 是正在写的这个节点后面的字：粗体的记号认不认要看它们。
type builder struct {
	strings.Builder
	conv                *Converter
	lineStart           bool
	before, after, next rune
}

func (b *builder) sub(lineStart bool) *builder {
	return &builder{conv: b.conv, lineStart: lineStart, before: ' ', after: ' '}
}

func (b *builder) atLineStart() bool {
	s := b.String()
	if s == "" {
		return b.lineStart
	}
	return s[len(s)-1] == '\n'
}

// block 让接下来的内容另起一段。
func (b *builder) block() {
	s := b.String()
	switch {
	case s == "":
	case strings.HasSuffix(s, "\n\n"):
	case strings.HasSuffix(s, "\n"):
		b.WriteString("\n")
	default:
		b.WriteString("\n\n")
	}
}

// newline 让接下来的内容另起一行。
func (b *builder) newline() {
	if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") {
		b.WriteString("\n")
	}
}

func (b *builder) children(kids []*node) {
	for i, k := range kids {
		b.next = b.follow(kids[i+1:])
		b.node(k)
	}
}

// follow 是 kids 写出来的第一个字，里面没有字时是这一段后面的字。
func (b *builder) follow(kids []*node) rune {
	for _, k := range kids {
		switch {
		case k.tag == "" && k.text == "":
			continue
		case k.tag == "":
			r, _ := utf8.DecodeRuneInString(k.text)
			return r
		case k.blocky || lineTags[k.tag] || voidTags[k.tag]:
			return '\n'
		case marks[k.tag] != "":
			t := plain(k.kids)
			if t == "" {
				return '['
			}
			if r, _ := utf8.DecodeRuneInString(t); unicode.IsSpace(r) { // 空格会挪到记号外面
				return ' '
			}
			return rune(marks[k.tag][0])
		}
		return '[' // 链接、图片、附件
	}
	return b.after
}

// inline 把子节点写成一段行内内容（不能有换段的东西）。
func (b *builder) inline(kids []*node, before, after rune) string {
	s := b.sub(false)
	s.before, s.after = before, after
	s.children(kids)
	return s.String()
}

// oneLine 是里面只能放一行的标签，放不下回复可见那样的一整段。
var oneLine = map[string]bool{
	"url": true, "email": true, "table": true, "tr": true, "td": true, "th": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
}

// hideAll 把 kids 都放进 [hide]，[free] 留在外面。[free] 套在别的标签里的跟着藏起来：宁可多藏。
func hideAll(kids []*node) []*node {
	var out []*node
	var in *node
	for _, k := range kids {
		if k.tag == "free" {
			out, in = append(out, k), nil
			continue
		}
		if in == nil {
			if k.tag == "" && strings.TrimSpace(k.text) == "" {
				continue
			}
			in = &node{tag: "hide"}
			out = append(out, in)
		}
		in.kids = append(in.kids, k)
	}
	return out
}

// markHides 给里面有 [hide] 的标签都做上记号，返回 n 自己或者里面有没有。只走一遍，套很多层也不慢。
func markHides(n *node) bool {
	for _, k := range n.kids {
		if markHides(k) {
			n.hides = true
		}
	}
	return n.hides || n.tag == "hide"
}

// hide 把 [hide]（要多少积分、几天以内这些条件都不管）写成回复可见，所在的版块跟着打开这个功能（见 hideCol）。里面还套着的 [hide] 去掉，跟着外面这层一起藏。
// 里面有单独一行冒号时，外面多写几个，免得提前结束。
func (b *builder) hide(kids []*node) {
	in := b.sub(true)
	in.children(unhide(&node{kids: kids}).kids)
	body := tidy(in.String())
	if body == "" {
		return
	}
	fence := ":::"
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if n := len(line) - len(strings.TrimLeft(line, ":")); n >= len(fence) {
			fence = strings.Repeat(":", n+1)
		}
	}
	b.block()
	b.WriteString(fence + "hide\n" + body + "\n" + fence)
	b.block()
}

func (b *builder) node(n *node) {
	c := b.conv
	if n.hides {
		// 链接、表格、标题里面放不下一整段，整个藏起来，宁可多藏，不能漏。粗体、斜体已经挪到里面去了（见 spread）。
		if oneLine[n.tag] {
			b.hide([]*node{n})
			return
		}
	}
	switch n.tag {
	case "hide":
		b.hide(n.kids)
	case "":
		if c.Markdown {
			b.WriteString(n.text)
		} else {
			b.WriteString(c.text(n.text, b.atLineStart()))
		}
	case "b", "strong":
		b.mark(n.kids, "**", "b")
	case "i", "em":
		b.mark(n.kids, "*", "i")
	case "s", "strike", "del":
		b.mark(n.kids, "~~", "s")
	case "url":
		b.link(n)
	case "email":
		addr := strings.TrimSpace(n.attr)
		label := b.inline(n.kids, '[', ']')
		if addr == "" {
			addr = strings.TrimSpace(plain(n.kids))
			label = ""
		}
		if !strings.Contains(addr, "@") || strings.ContainsAny(addr, " <>()") {
			if label == "" {
				label = escapeText(addr, b.atLineStart())
			}
			b.WriteString(label)
			return
		}
		if label == "" || label == escapeText(addr, false) {
			b.WriteString("<" + addr + ">")
		} else {
			b.bracket()
			b.WriteString("[" + label + "](mailto:" + addr + ")")
		}
	case "img":
		if u := c.url(strings.TrimSpace(n.text)); u != "" {
			b.WriteString("![](" + u + ")")
		}
	case "upl-image-preview":
		if u := c.url(n.attrs["url"]); u != "" {
			b.WriteString("![](" + u + ")")
		}
	case "attach", "attachimg", "attachment", "upl-file":
		md := ""
		if c.Attach != nil {
			md = c.Attach(n.tag, n.attr, n.text)
		}
		if md == "" {
			md = "\\[附件\\]"
		}
		if md[0] == '[' {
			b.bracket()
		}
		b.WriteString(md)
	case "media", "flash", "video", "audio", "youtube", "swf":
		u := strings.TrimSpace(n.text)
		if n.tag == "youtube" && !strings.Contains(u, "/") {
			u = "https://www.youtube.com/watch?v=" + u
		}
		if u = c.url(u); u == "" {
			return
		}
		b.block()
		b.bareLink(u, strings.TrimSpace(n.text))
		b.block()
	case "code", "php":
		code := strings.Trim(n.text, "\n")
		if strings.TrimSpace(code) == "" {
			return
		}
		fence := "```"
		for strings.Contains(code, fence) {
			fence += "`"
		}
		lang := strings.ToLower(n.attr)
		if n.tag == "php" {
			lang = "php"
		}
		if !langRe.MatchString(lang) {
			lang = ""
		}
		b.block()
		b.WriteString(fence + lang + "\n" + code + "\n" + fence)
		b.block()
	case "quote":
		b.quote(n)
	case "list":
		b.list(n)
	case "*":
		// 不在列表里的 [*]（解析时已经处理掉了），保险起见当成一行。
		b.newline()
		b.WriteString("- " + strings.TrimSpace(b.inline(n.kids, ' ', ' ')))
		b.newline()
	case "hr":
		b.block()
		b.WriteString("---")
		b.block()
	case "table":
		b.table(n)
	case "tr", "td", "th":
		// 不在表格里的单元格：当普通文字。
		b.children(n.kids)
		b.WriteString(" ")
	case "h1", "h2", "h3", "h4", "h5", "h6":
		t := strings.TrimSpace(strings.ReplaceAll(b.inline(n.kids, ' ', ' '), "\n", " "))
		if t == "" {
			return
		}
		b.block()
		b.WriteString(strings.Repeat("#", int(n.tag[1]-'0')) + " " + t)
		b.block()
	default:
		// 颜色、字号、字体、对齐这些：只留里面的内容。对齐、段落另起一行。
		if lineTags[n.tag] {
			b.newline()
			b.children(n.kids)
			b.newline()
			return
		}
		b.children(n.kids)
	}
}

// unhide 复制一份 n，去掉里面的 [hide]，内容留着。
func unhide(n *node) *node {
	cp := *n
	cp.kids, cp.hides = nil, false
	for _, k := range n.kids {
		k = unhide(k)
		if k.tag == "hide" {
			cp.kids = append(cp.kids, k.kids...)
		} else {
			cp.kids = append(cp.kids, k)
		}
	}
	return &cp
}

func (b *builder) link(n *node) {
	c := b.conv
	raw := strings.TrimSpace(n.attr)
	if raw == "" {
		raw = strings.TrimSpace(plain(n.kids))
		if u := c.url(raw); u != "" {
			b.bareLink(u, raw)
		} else {
			b.WriteString(escapeText(raw, b.atLineStart()))
		}
		return
	}
	label := strings.TrimSpace(b.inline(n.kids, '[', ']'))
	u := c.url(raw)
	switch {
	case u == "":
		b.WriteString(label)
	case label == "" || plain(n.kids) == raw:
		b.bareLink(u, raw)
	default:
		b.bracket()
		b.WriteString("[" + strings.ReplaceAll(label, "\n", " ") + "](" + u + ")")
	}
}

// bareLink 写一个显示的字就是地址的链接。站内的地址（旧站的帖子换成的 /t/12）不能写成 <地址>，那样不是链接，
// 显示的字还用原来的 raw。
func (b *builder) bareLink(u, raw string) {
	if !strings.HasPrefix(u, "/") {
		b.WriteString("<" + u + ">")
		return
	}
	b.bracket()
	b.WriteString("[" + escapePlain(raw, false) + "](" + u + ")")
}

// bracket 在写链接的 [ 以前调用：紧挨着的叹号要转义，不然 ![文字](地址) 成了图片。
func (b *builder) bracket() {
	s := b.String()
	if !strings.HasSuffix(s, "!") || strings.HasSuffix(s, "\\!") {
		return
	}
	b.Reset()
	b.WriteString(s[:len(s)-1] + "\\!")
}

// url 检查并改写地址：只要 http、https、ftp、mailto 和站内的相对地址，转义 Markdown 里会出问题的字符。
func (c *Converter) url(raw string) string {
	raw = strings.TrimSpace(html.UnescapeString(raw))
	if raw == "" {
		return ""
	}
	if c.Link != nil {
		if u := c.Link(raw); u != "" {
			raw = u
		}
	}
	if strings.HasPrefix(raw, "www.") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "ftp", "mailto":
		if u.Scheme != "mailto" && u.Host == "" {
			return ""
		}
	case "":
		// 只要站内的绝对路径。省掉协议的 //host/ 不知道是 http 还是 https，不要。
		if u.Host != "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
			return ""
		}
	default:
		return "" // javascript: 之类
	}
	return strings.NewReplacer(" ", "%20", "<", "%3C", ">", "%3E", "(", "%28", ")", "%29", "\n", "", "\t", "").Replace(raw)
}

func (b *builder) quote(n *node) {
	c := b.conv
	head := ""
	if c.Quote != nil {
		head = c.Quote(n.attrs)
	} else if a := strings.TrimSpace(n.attr); a != "" {
		head = "@" + a
	}
	in := b.sub(true)
	in.children(n.kids)
	body := tidy(in.String())
	if body == "" && head == "" {
		return
	}
	b.block()
	var out []string
	if head != "" {
		out = append(out, "> "+head)
		if body != "" {
			out = append(out, ">")
		}
	}
	for _, line := range strings.Split(body, "\n") {
		if line == "" {
			out = append(out, ">")
		} else {
			out = append(out, "> "+line)
		}
	}
	b.WriteString(strings.Join(out, "\n"))
	b.block()
}

func (b *builder) list(n *node) {
	ordered := n.attr != "" && n.attr != "disc" && n.attr != "circle" && n.attr != "square"
	var items []string
	for _, k := range n.kids {
		if k.tag != "*" {
			// [list] 和第一个 [*] 之间的东西（一般是换行），有字的话算一项。
			if t := strings.TrimSpace(plain([]*node{k})); t != "" {
				s := b.sub(true)
				s.node(k)
				items = append(items, strings.TrimLeft(tidy(s.String()), " \t"))
			}
			continue
		}
		s := b.sub(true)
		s.children(k.kids)
		items = append(items, strings.TrimLeft(tidy(s.String()), " \t"))
	}
	if len(items) == 0 {
		return
	}
	b.block()
	for i, it := range items {
		marker := "- "
		if ordered {
			marker = itoa(i+1) + ". "
		}
		pad := strings.Repeat(" ", len(marker))
		lines := strings.Split(it, "\n")
		for j, line := range lines {
			switch {
			case j == 0:
				b.WriteString(marker + line)
			case line == "":
			default:
				b.WriteString(pad + line)
			}
			b.WriteString("\n")
		}
	}
	b.block()
}

func (b *builder) table(n *node) {
	var rows [][]string
	width := 0
	if text := plain(n.kids); len(n.kids) == 1 && n.kids[0].tag == "" && strings.Contains(text, "|") {
		// Discuz 的简写：一行一行写，格子中间是竖线。
		for _, l := range strings.Split(strings.TrimSpace(text), "\n") {
			var row []string
			for _, cell := range strings.Split(l, "|") {
				row = append(row, escapeText(strings.TrimSpace(cell), false))
			}
			rows = append(rows, row)
			width = max(width, len(row))
		}
		n = &node{}
	}
	for _, tr := range n.kids {
		if tr.tag != "tr" { // 不在哪一行里的字：放在表格前面，别丢了
			if strings.TrimSpace(plain([]*node{tr})) != "" {
				b.newline()
				b.node(tr)
			}
			continue
		}
		var row []string
		for _, td := range tr.kids {
			if td.tag != "td" && td.tag != "th" {
				if strings.TrimSpace(plain([]*node{td})) == "" {
					continue
				}
				td = &node{kids: []*node{td}} // 直接写在行里的字：自己算一格
			}
			cell := strings.TrimSpace(b.inline(td.kids, ' ', ' '))
			cell = strings.Join(strings.Fields(strings.ReplaceAll(cell, "\n", " ")), " ")
			if b.conv.Markdown {
				cell = strings.ReplaceAll(cell, "|", "\\|")
			}
			row = append(row, cell)
		}
		if len(row) > 0 {
			rows = append(rows, row)
			width = max(width, len(row))
		}
	}
	if len(rows) == 0 {
		return
	}
	b.block()
	line := func(cells []string) {
		for len(cells) < width {
			cells = append(cells, "")
		}
		b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
	}
	line(rows[0])
	sep := make([]string, width)
	for i := range sep {
		sep[i] = "---"
	}
	line(sep)
	for _, r := range rows[1:] {
		line(r)
	}
	b.block()
}

// mark 用一对记号把内容包起来。首尾的空白挪到外面（不然 Markdown 不认），空段落分开包。
// "QQ:"后面紧跟着数字这样的，记号不认，写成 [QQ:]{b}。编辑框的普通模式也是这样写的。
func (b *builder) mark(kids []*node, mark, name string) {
	paras := parasRe.Split(b.inline(kids, rune(mark[0]), rune(mark[0])), -1)
	before, after := b.before, b.next
	if s := b.String(); s != "" {
		before, _ = utf8.DecodeLastRuneInString(s)
	}
	for i, p := range paras {
		t := strings.TrimSpace(p)
		if t == "" {
			continue
		}
		lead := p[:strings.Index(p, t)]
		trail := p[len(lead)+len(t):]
		if i > 0 || b.atLineStart() || strings.Contains(lead, "\n") { // 行首的空格不要：四个就成了代码块
			lead = lead[:strings.LastIndexByte(lead, '\n')+1]
		}
		out, in := before, after
		if i > 0 || lead != "" {
			out = ' '
		}
		if i < len(paras)-1 || trail != "" {
			in = ' '
		}
		first, _ := utf8.DecodeRuneInString(t)
		last, _ := utf8.DecodeLastRuneInString(t)
		// 紧挨着另一段同样的记号，几个星号连成一串就分不清是谁的了
		c := rune(mark[0])
		clear := out != c && in != c && first != c && (last != c || strings.HasSuffix(t, "\\"+mark[:1]))
		if clear && markdown.MarksFit(out, first, last, in) || b.conv.Markdown && strings.ContainsAny(t, "[]") {
			paras[i] = lead + mark + t + mark + trail
		} else {
			paras[i] = lead + "[" + t + "]{" + name + "}" + trail
		}
	}
	b.WriteString(strings.Join(paras, "\n\n"))
}

// plain 是节点里的纯文字（不带格式）。
func plain(kids []*node) string {
	var b strings.Builder
	for _, k := range kids {
		if k.tag == "" || rawTags[k.tag] {
			b.WriteString(k.text)
			continue
		}
		b.WriteString(plain(k.kids))
	}
	return b.String()
}

var (
	urlInTextRe = regexp.MustCompile(`(?:https?|ftp)://[^\s<>"\[\]{}|\\^` + "`" + `]+|www\.[A-Za-z0-9-]+\.[^\s<>"\[\]{}|\\^` + "`" + `]+`)
	entityRe    = regexp.MustCompile(`^&(?:[A-Za-z][A-Za-z0-9]{1,31}|#[0-9]{1,7}|#[xX][0-9A-Fa-f]{1,6});`)
	orderedRe   = regexp.MustCompile(`^([0-9]{1,9})([.)])`)
)

// escapeText 转义文字里在 Markdown 里有意思的字符，让它照原样显示。atStart 表示开头在行首。
// 文字里的网址写成 <网址>，里面不转义（不然下划线前面的反斜杠会进到链接里）。
func escapeText(s string, atStart bool) string { return (*Converter)(nil).text(s, atStart) }

// text 和 escapeText 一样，文字里的网址要是 Link 改写了（指向旧站的帖子），写成 [原网址](新地址)。
func (c *Converter) text(s string, atStart bool) string {
	var b strings.Builder
	last := 0
	for _, loc := range urlInTextRe.FindAllStringIndex(s, -1) {
		if loc[0] < last {
			continue
		}
		// 网址后面的标点一般不是网址的一部分。
		u := strings.TrimRight(s[loc[0]:loc[1]], ".,;:!?'")
		b.WriteString(escapePlain(s[last:loc[0]], atStart && last == 0))
		if c != nil && c.Link != nil {
			if to := c.url(u); to != "" && c.Link(u) != "" {
				if out := b.String(); strings.HasSuffix(out, "!") { // 不然成了图片
					b.Reset()
					b.WriteString(out[:len(out)-1] + "\\!")
				}
				b.WriteString("[" + escapePlain(u, false) + "](" + to + ")")
				last = loc[0] + len(u)
				continue
			}
		}
		if strings.HasPrefix(u, "www.") {
			b.WriteString("<http://" + u + ">")
		} else {
			b.WriteString("<" + u + ">")
		}
		last = loc[0] + len(u)
	}
	b.WriteString(escapePlain(s[last:], atStart && last == 0))
	return b.String()
}

func escapePlain(s string, atStart bool) string {
	var b strings.Builder
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		if i > 0 || atStart {
			// 行首：去掉空格（四个空格开头会变成代码块），转义会变成标题、列表、分隔线的字符（> 下面统一转义）。
			line = strings.TrimLeft(line, " \t")
			if line != "" && strings.ContainsRune("#+-=/", rune(line[0])) {
				// / 是为了 /roll（单独一行会变成骰子）
				b.WriteByte('\\')
			} else if m := orderedRe.FindStringSubmatchIndex(line); m != nil {
				b.WriteString(line[:m[3]] + "\\")
				line = line[m[3]:]
			}
		}
		for j := 0; j < len(line); j++ {
			ch := line[j]
			switch ch {
			case '\\', '`', '*', '_', '[', ']', '<', '>', '~', '|':
				b.WriteByte('\\')
			case '&':
				if entityRe.MatchString(line[j:]) {
					b.WriteByte('\\')
				}
			}
			b.WriteByte(ch)
		}
	}
	return b.String()
}

// 代码块的头尾前面可以有引用的 > 和列表的记号。
var fenceRe = regexp.MustCompile("^(?:[\\s>]|[-*+] |\\d{1,9}[.)] )*(`{3,}|~{3,})")

// tidy 去掉首尾空白、行尾空格，代码块外面连续的空行压成一个。
func tidy(s string) string {
	lines := strings.Split(s, "\n")
	var out []string
	fence := ""
	blank := 0
	for _, line := range lines {
		if fence != "" {
			out = append(out, line)
			if l := strings.Trim(line, " \t>"); strings.HasPrefix(l, fence) && strings.Trim(l, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if m := fenceRe.FindStringSubmatch(line); m != nil {
			fence = m[1]
		}
		line = strings.TrimRight(line, " \t")
		if line == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, line)
	}
	return strings.Trim(strings.Join(out, "\n"), "\n")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
