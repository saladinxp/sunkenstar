package forum

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/markdown"
)

// 敏感词过滤。站长在后台填三张词表，一行一个：
//
//   - 禁止：发不出去，提示里写着命中了哪些词，改掉再发。
//   - 标记：照常发出去，同时自动进举报队列，等版主看（只有主题和回复能标记，楼中楼和私信不行）。
//   - 替换：保存时换成指定的字（没写就换成同样多的"＊"），以后改词表不影响已经发出去的。
//
// 怎么算命中：
//
//   - 不分大小写、全角半角（"ＡＢＣ"和"abc"一样）。
//   - 带汉字（或者别的非 ASCII 字）的词，忽略中间夹的空格、标点、符号和零宽字符，
//     所以"傻 逼""傻.逼""傻​逼"都算"傻逼"。
//   - 只有 ASCII 的词（英文、数字）要整词出现：spam 不会命中 spammer，ass 不会命中 class；
//     词里的空格可以对上任意多个空白。
//
// 版主和管理员不受限制（他们要能原样引用、编辑违规内容）。词表存在设置表的 words 里。

const (
	wordsKey = "words"
	// MaxWords 是每张词表最多几个词。
	MaxWords = 5000
	// MaxWordRunes 是一个词（和替换成的字）最长几个字。
	MaxWordRunes = 40
	// wordMask 是替换时默认用的字：全角星号，不会被 Markdown 当成加粗。
	wordMask = "＊"
)

// WordRules 是后台填的三张词表，词都是站长写的原样（去掉首尾空白）。
type WordRules struct {
	Block   []string  `json:"block,omitempty"`
	Flag    []string  `json:"flag,omitempty"`
	Replace []WordSub `json:"replace,omitempty"`
}

// WordSub 是替换表里的一行：From 换成 To（To 为空时换成同样多的"＊"）。
type WordSub struct {
	From string `json:"from"`
	To   string `json:"to,omitempty"`
}

// Shown 是 From 换完以后看到的字。
func (s WordSub) Shown() string {
	if s.To == "" {
		return strings.Repeat(wordMask, utf8.RuneCountInString(s.From))
	}
	return s.To
}

// Empty 说明三张表都是空的。
func (r WordRules) Empty() bool { return len(r.Block) == 0 && len(r.Flag) == 0 && len(r.Replace) == 0 }

// WordLines 把"一行一个"的文本拆成词：去掉首尾空白、合并中间的空白，空行和 # 开头的注释行不算，
// 算命中时一样的词（大小写、全角半角、中间的标点不同）只留第一个。
func WordLines(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		w := strings.Join(strings.Fields(line), " ")
		if w == "" || strings.HasPrefix(w, "#") {
			continue
		}
		k := compileWord(w).key
		if k != "" && seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, w)
	}
	return out
}

// WordSubLines 拆替换表：一行一个，"词=换成什么"，没有等号就换成"＊"。
func WordSubLines(text string) []WordSub {
	var out []WordSub
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		from, to, _ := strings.Cut(line, "=")
		from = strings.Join(strings.Fields(from), " ")
		to = strings.Join(strings.Fields(to), " ")
		if from == "" {
			continue
		}
		k := compileWord(from).key
		if k != "" && seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, WordSub{From: from, To: to})
	}
	return out
}

// Text 把一张词表写回"一行一个"的文本，填进后台的输入框。
func WordText(words []string) string { return strings.Join(words, "\n") }

// WordSubText 把替换表写回文本。
func WordSubText(subs []WordSub) string {
	lines := make([]string, len(subs))
	for i, s := range subs {
		lines[i] = s.From
		if s.To != "" {
			lines[i] += "=" + s.To
		}
	}
	return strings.Join(lines, "\n")
}

// WordRules 读词表。存的 JSON 坏了时返回空表和错误。
func (s *Service) WordRules(ctx context.Context) (WordRules, error) {
	raw, err := s.setting(ctx, wordsKey)
	if err != nil || raw == "" {
		return WordRules{}, err
	}
	var r WordRules
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return WordRules{}, err
	}
	return r, nil
}

// SetWordRules 保存词表，只有管理员能改。每个词 1 到 40 个字、不能全是标点，每张表最多 5000 个；
// 错误按表放在 block、flag、replace 里，带着第一个不对的词。
func (s *Service) SetWordRules(ctx context.Context, actor *ent.User, r WordRules) (WordRules, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return r, ErrForbidden
	}
	fe := FormError{}
	checkList := func(field string, words []string) {
		if len(words) > MaxWords {
			fe[field] = "err.words_many"
			return
		}
		for _, w := range words {
			switch {
			case utf8.RuneCountInString(w) > MaxWordRunes:
				fe[field] = i18n.With("err.words_long", w)
				return
			case compileWord(w).key == "":
				fe[field] = i18n.With("err.words_empty", w)
				return
			}
		}
	}
	checkList("block", r.Block)
	checkList("flag", r.Flag)
	from := make([]string, len(r.Replace))
	for i, sub := range r.Replace {
		from[i] = sub.From
	}
	checkList("replace", from)
	if fe["replace"] == "" {
		for _, sub := range r.Replace {
			if utf8.RuneCountInString(sub.To) > MaxWordRunes {
				fe["replace"] = i18n.With("err.words_long", sub.To)
				break
			}
		}
	}
	if len(fe) > 0 {
		return r, fe
	}
	value := ""
	if !r.Empty() {
		b, err := json.Marshal(r)
		if err != nil {
			return r, err
		}
		value = string(b)
	}
	old, _ := s.WordRules(ctx) // 存坏了的当作空的，不挡着重新存
	return r, s.saveSettings(ctx, actor, "words", SetDiff("words", old, r), wordsKey, value)
}

// ---- 匹配 ----

// wordPat 是编译好的一个词。
type wordPat struct {
	raw   string // 站长写的原样
	key   string // 折叠以后拿来找的样子
	ascii bool   // 只有 ASCII：要整词，标点算数
}

// 找词之前先把正文折叠一遍，换个写法也躲不过去：
//
//   - 按 Unicode 的兼容写法归一（NFKC）：全角、数学字体（𝐟𝐮𝐜𝐤）、带圈的字、半角假名、连字都换成平常的字；
//   - 去掉往字上叠的附加符号（f̲u̲c̲k̲）。只去通用的那几段，泰文、阿拉伯文的元音和日文的浊点也是"组合字符"，
//     去掉就成了别的字，留着；
//   - 英文词再把带重音的字母当成不带的（fúck），带汉字的词不这样；
//   - 转小写。

// overlay 是叠在任何字上都行的附加符号：通用的组合符号和变体选择符。
func overlay(r rune) bool {
	switch {
	case r < 0x0300:
		return false
	case r <= 0x036F, // 组合附加符号
		r >= 0x1AB0 && r <= 0x1AFF, r >= 0x1DC0 && r <= 0x1DFF, r >= 0x20D0 && r <= 0x20FF, r >= 0xFE20 && r <= 0xFE2F,
		r >= 0xFE00 && r <= 0xFE0F, r >= 0xE0100 && r <= 0xE01EF: // 变体选择符
		return true
	}
	return false
}

// asciiWord 表示这个词折叠以后只有 ASCII（按整词找，标点算数）。
func asciiWord(w string) bool {
	for _, r := range norm.NFKC.String(w) {
		if r >= utf8.RuneSelf && !overlay(r) && !invisible(r) {
			return false
		}
	}
	return true
}

// invisible 是排版用的看不见的字符（零宽空格、连接符、BOM 这些），哪种词都直接跳过。
func invisible(r rune) bool {
	return unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && !unicode.IsSpace(r)
}

// wordSep 是带汉字的词里可以忽略的字符：空白、标点、符号。
func wordSep(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) }

func compileWord(w string) wordPat {
	p := wordPat{raw: w, ascii: asciiWord(w)}
	p.key = strings.TrimSpace(newWordStream(w, !p.ascii).s)
	if p.ascii && !strings.ContainsFunc(p.key, isASCIIAlnum) {
		p.key = "" // 只有标点的英文词（"!!!"）太宽了，不收
	}
	return p
}

func isASCIIAlnum(r rune) bool {
	return r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r))
}

// wordStream 是折叠以后的正文，每个字节记着它来自原文的哪一段，找到以后能换回原文的位置。
type wordStream struct {
	s          string
	start, end []int
}

// dense：去掉空白、标点、符号，给带汉字的词找；spaced：只把连着的空白并成一个空格，给英文词找。
func newWordStream(text string, dense bool) wordStream {
	var st wordStream
	var b strings.Builder
	var buf [utf8.UTFMax]byte
	push := func(r rune, i, j int) {
		n := utf8.EncodeRune(buf[:], r)
		b.Write(buf[:n])
		for range n {
			st.start = append(st.start, i)
			st.end = append(st.end, j)
		}
	}
	space := false
	form := norm.NFKC
	if !dense {
		form = norm.NFKD // 重音拆出来，下面和别的附加符号一起去掉
	}
	var tmp []byte
	marks := markdown.FXMarks(text) // 颜色、大小的记号不算字：[代]{red}[开] 也是"代开"
	for i, j := 0, 0; i < len(text); i = j {
		if len(marks) > 0 && i >= marks[0][0] {
			j = max(marks[0][1], i)
			marks = marks[1:]
			continue
		}
		// 一次归一一小段（一个字连同叠在它上面的符号），这一段里出来的字都算在原文的 [i, j)。
		// 不用 norm.Iter：它的 Pos 有时会超前或者落后，对不上原文。
		j = i + max(form.NextBoundaryInString(text[i:], true), 1)
		tmp = form.AppendString(tmp[:0], text[i:j])
		for seg := tmp; len(seg) > 0; {
			r, n := utf8.DecodeRune(seg)
			seg = seg[n:]
			r = unicode.ToLower(r)
			switch {
			case invisible(r), overlay(r):
			case dense && wordSep(r):
			case !dense && unicode.IsSpace(r):
				if !space {
					push(' ', i, j)
					space = true
				}
			default:
				push(r, i, j)
				space = false
			}
		}
	}
	st.s = b.String()
	return st
}

// span 是原文里命中的一段 [start, end)。
type span struct{ start, end int }

// find 找一个词在正文里出现的所有位置（原文的位置）。
func (st wordStream) find(p wordPat, all bool) []span {
	var out []span
	for off := 0; off < len(st.s); {
		i := strings.Index(st.s[off:], p.key)
		if i < 0 {
			break
		}
		i += off
		j := i + len(p.key)
		off = i + 1
		if p.ascii && (i > 0 && isASCIIAlnum(rune(st.s[i-1])) || j < len(st.s) && isASCIIAlnum(rune(st.s[j]))) {
			continue
		}
		out = append(out, span{st.start[i], st.end[j-1]})
		if !all {
			break
		}
		off = j
	}
	return out
}

// wordMatcher 是编译好的三张词表。
type wordMatcher struct {
	block, flag []wordPat
	replace     []wordPat
	to          []string // 和 replace 一一对应
}

func newWordMatcher(r WordRules) *wordMatcher {
	m := &wordMatcher{}
	add := func(list *[]wordPat, words []string) {
		for _, w := range words {
			if p := compileWord(w); p.key != "" {
				*list = append(*list, p)
			}
		}
	}
	add(&m.block, r.Block)
	add(&m.flag, r.Flag)
	for _, sub := range r.Replace {
		if p := compileWord(sub.From); p.key != "" {
			m.replace = append(m.replace, p)
			m.to = append(m.to, sub.To)
		}
	}
	return m
}

func (m *wordMatcher) empty() bool {
	return m == nil || len(m.block) == 0 && len(m.flag) == 0 && len(m.replace) == 0
}

// WordResult 是一段文字过了敏感词以后的样子。
type WordResult struct {
	Text    string   // 替换以后的文字
	Block   []string // 命中的禁止词（站长写的原样）
	Flag    []string // 命中的标记词
	Replace []string // 被替换掉的词
	marks   []wordMark
}

// 命中的种类，也是重叠时谁盖过谁的顺序（大的盖过小的）。
const (
	markNone uint8 = iota
	markReplace
	markFlag
	markBlock
)

// wordMark 是替换以后的文字里命中的一段，只有"试一试"记。
type wordMark struct {
	span
	kind uint8
}

// WordSeg 是"试一试"结果里的一段文字。Kind 是 block、flag、replace，没命中的是空的。
type WordSeg struct{ Text, Kind string }

// Segments 把替换以后的文字按命中的地方切成几段，好在页面上标出来；
// 一段字同时命中几种时，禁止盖过标记，标记盖过替换。
func (r WordResult) Segments() []WordSeg {
	if r.Text == "" {
		return nil
	}
	kinds := make([]uint8, len(r.Text))
	for _, m := range r.marks {
		for i := m.start; i < m.end; i++ {
			kinds[i] = max(kinds[i], m.kind)
		}
	}
	names := [...]string{markNone: "", markReplace: "replace", markFlag: "flag", markBlock: "block"}
	var out []WordSeg
	for i := 0; i < len(r.Text); {
		j := i + 1
		for j < len(r.Text) && kinds[j] == kinds[i] {
			j++
		}
		out = append(out, WordSeg{Text: r.Text[i:j], Kind: names[kinds[i]]})
		i = j
	}
	return out
}

// check 过一遍：先替换，再在替换后的文字里找禁止词和标记词。
func (m *wordMatcher) check(text string) WordResult { return m.scan(text, false) }

// scan 是 check；marks 为真时还记下每一处命中的位置（"试一试"用，要找全，慢一点）。
func (m *wordMatcher) scan(text string, marks bool) WordResult {
	res := WordResult{Text: text}
	if m.empty() || text == "" {
		return res
	}
	var dense, spaced *wordStream
	stream := func(p wordPat) *wordStream {
		if p.ascii {
			if spaced == nil {
				st := newWordStream(res.Text, false)
				spaced = &st
			}
			return spaced
		}
		if dense == nil {
			st := newWordStream(res.Text, true)
			dense = &st
		}
		return dense
	}
	if len(m.replace) > 0 {
		type hit struct {
			span
			to string
		}
		var hits []hit
		for k, p := range m.replace {
			spans := stream(p).find(p, true)
			if len(spans) > 0 {
				res.Replace = append(res.Replace, p.raw)
			}
			for _, sp := range spans {
				to := m.to[k]
				if to == "" {
					to = strings.Repeat(wordMask, min(utf8.RuneCountInString(p.key), 8))
				}
				hits = append(hits, hit{sp, to})
			}
		}
		if len(hits) > 0 {
			// 从前往后换，重叠的只换先出现的（一样早时换长的）。
			sort.SliceStable(hits, func(a, b int) bool {
				if hits[a].start != hits[b].start {
					return hits[a].start < hits[b].start
				}
				return hits[a].end > hits[b].end
			})
			var b strings.Builder
			last := 0
			for _, h := range hits {
				if h.start < last {
					continue
				}
				b.WriteString(res.Text[last:h.start])
				if marks {
					res.marks = append(res.marks, wordMark{span{b.Len(), b.Len() + len(h.to)}, markReplace})
				}
				b.WriteString(h.to)
				last = h.end
			}
			b.WriteString(res.Text[last:])
			res.Text = b.String()
			dense, spaced = nil, nil
		}
	}
	look := func(list []wordPat, kind uint8) []string {
		var hit []string
		for _, p := range list {
			spans := stream(p).find(p, marks)
			if len(spans) == 0 {
				continue
			}
			hit = append(hit, p.raw)
			if marks {
				for _, sp := range spans {
					res.marks = append(res.marks, wordMark{sp, kind})
				}
			}
		}
		return hit
	}
	res.Block = look(m.block, markBlock)
	res.Flag = look(m.flag, markFlag)
	return res
}

// wordCache 缓存编译好的词表；设置的原始值变了就重新编译。
type wordCache struct {
	mu  sync.Mutex
	raw string
	m   *wordMatcher
}

func (s *Service) wordMatcher(ctx context.Context) *wordMatcher {
	raw, err := s.setting(ctx, wordsKey)
	if err != nil || raw == "" {
		return nil
	}
	c := &s.words
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m != nil && c.raw == raw {
		return c.m
	}
	var r WordRules
	if json.Unmarshal([]byte(raw), &r) != nil {
		return nil
	}
	c.raw, c.m = raw, newWordMatcher(r)
	return c.m
}

// TestWords 给后台的"试一试"用：按表单里的词表（不用先保存）过一遍一段文字，
// 结果的 Segments 标出了每一处命中。和发帖时一样，先替换、再找禁止词和标记词。
func (s *Service) TestWords(r WordRules, text string) WordResult {
	return newWordMatcher(r).scan(text, true)
}

// wordScreen 是一次发帖（回帖、私信……）过敏感词用的：同一次提交的几个输入框共用，
// 标记词攒在一起，发出去以后一并举报。
type wordScreen struct {
	m    *wordMatcher
	flag []string
}

// screen 准备过敏感词。版主、管理员和没有词表时什么都不做。
func (s *Service) screen(ctx context.Context, u *ent.User) *wordScreen {
	if u != nil && (u.Role == user.RoleAdmin || u.Role == user.RoleModerator) {
		return &wordScreen{}
	}
	return &wordScreen{m: s.wordMatcher(ctx)}
}

// nameBlocked 看注册的用户名里有没有禁止词或者替换词（用户名没法替换，只能不让用）。
func (s *Service) nameBlocked(ctx context.Context, name string) bool {
	m := s.wordMatcher(ctx)
	if m.empty() {
		return false
	}
	res := m.check(name)
	return len(res.Block) > 0 || len(res.Replace) > 0
}

// text 过一个输入框：替换的直接换掉；命中禁止词时 fe[field] 写上是哪些词（这个输入框已经有错误时不盖掉）；
// 标记词记下来。
func (w *wordScreen) text(fe FormError, field string, v *string) {
	if w == nil || w.m.empty() || *v == "" {
		return
	}
	res := w.m.check(*v)
	*v = res.Text
	if len(res.Block) > 0 && fe[field] == "" {
		fe[field] = i18n.With("err.words_blocked", strings.Join(res.Block, ", "))
	}
	for _, f := range res.Flag {
		if !slices.Contains(w.flag, f) {
			w.flag = append(w.flag, f)
		}
	}
}

// lines 过一组短文字（投票、竞猜的选项），错误都记在同一个 field 上。
func (w *wordScreen) lines(fe FormError, field string, vs []string) {
	for i := range vs {
		w.text(fe, field, &vs[i])
	}
}

// flagged 是命中的标记词，用来写自动举报的说明。
func (w *wordScreen) flagged() []string {
	if w == nil {
		return nil
	}
	return w.flag
}
