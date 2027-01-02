package markdown

import (
	"html"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// @ 提及。用户名可以是中文，中文里 @ 后面经常直接接着别的字（"@阿猫你看"），
// 所以没法只靠字符判断名字在哪里结束。做法分两步：
//  1. Mentions 找出所有候选：@ 后面最多 20 个用户名字符；
//  2. 调用方去数据库查这些候选的所有前缀，把存在的名字交给 RenderMentions，渲染时取最长的那个。
//
// 代码块和行内代码里的 @ 不算；链接文字里的 @ 只显示成文字，不再套一层链接；
// 引用块里的 @ 照样显示成链接，但不算提及（不发提醒），免得引用别人的话时把原文里提到的人再提醒一遍。

// ProfilePath 是个人主页的地址前缀，和网页层的路由保持一致。
const ProfilePath = "/u/"

const (
	maxNameRunes  = 20 // 和用户名规则一致
	minNameRunes  = 2
	maxCandidates = 20 // 一层楼最多查这么多个候选，防止有人写满屏的 @
)

// KindMention 是 @ 提及在语法树里的节点类型。
var KindMention = ast.NewNodeKind("Mention")

// Mention 是一个 @ 提及：Typed 是正文里写的样子，Name 是真实的用户名（大小写可能不同）。
type Mention struct {
	ast.BaseInline
	Name, Typed string
}

func (n *Mention) Kind() ast.NodeKind { return KindMention }

func (n *Mention) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, map[string]string{"Name": n.Name, "Typed": n.Typed}, nil)
}

// mentionState 是一次解析里的状态，放在 goldmark 的解析上下文里。
type mentionState struct {
	collect bool              // true：只收集候选，不生成节点
	names   map[string]string // 小写名字 → 用户名
	cands   []string
	found   []string // 真正渲染成链接的用户名，按出现顺序去重
}

var mentionKey = parser.NewContextKey()

func isNameRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == '-'
}

// mentionParser 在 @ 处触发。@ 前面是英文字母、数字或者 ._-+/=@ 时不算（邮箱、网址里的 @），
// 前面是汉字可以（"谢谢@阿猫"）。
type mentionParser struct{}

func (mentionParser) Trigger() []byte { return []byte{'@'} }

func (mentionParser) Parse(_ ast.Node, block text.Reader, pc parser.Context) ast.Node {
	st, _ := pc.Get(mentionKey).(*mentionState)
	if st == nil {
		return nil
	}
	if prev := block.PrecendingCharacter(); prev < utf8.RuneSelf &&
		(prev >= '0' && prev <= '9' || prev >= 'a' && prev <= 'z' || prev >= 'A' && prev <= 'Z' || strings.ContainsRune("._-+/=@", prev)) {
		return nil
	}
	line, _ := block.PeekLine()
	rest := line[1:]
	end, n := 0, 0
	for end < len(rest) && n < maxNameRunes {
		r, size := utf8.DecodeRune(rest[end:])
		if !isNameRune(r) {
			break
		}
		end += size
		n++
	}
	if n < minNameRunes {
		return nil
	}
	cand := string(rest[:end])
	if st.collect {
		if len(st.cands) < maxCandidates {
			st.cands = append(st.cands, cand)
		}
		return nil
	}
	for k, runes := len(cand), n; runes >= minNameRunes; runes-- {
		if name, ok := st.names[strings.ToLower(cand[:k])]; ok {
			block.Advance(1 + k)
			return &Mention{Name: name, Typed: cand[:k]}
		}
		_, size := utf8.DecodeLastRuneInString(cand[:k])
		k -= size
	}
	return nil
}

// mentionTransformer 把链接文字、图片说明里的提及换回普通文字，并记下真正生效的提及（引用块里的不算）。
type mentionTransformer struct{}

func (mentionTransformer) Transform(doc *ast.Document, _ text.Reader, pc parser.Context) {
	st, _ := pc.Get(mentionKey).(*mentionState)
	if st == nil || st.collect {
		return
	}
	var mentions []*Mention
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if m, ok := n.(*Mention); ok && entering {
			mentions = append(mentions, m)
		}
		return ast.WalkContinue, nil
	})
	seen := map[string]bool{}
	for _, m := range mentions {
		if inLink(m) {
			m.Parent().ReplaceChild(m.Parent(), m, ast.NewString([]byte("@"+m.Typed)))
			continue
		}
		if inQuote(m) {
			continue
		}
		if key := strings.ToLower(m.Name); !seen[key] {
			seen[key] = true
			st.found = append(st.found, m.Name)
		}
	}
}

// inLink 表示 n 在链接文字或者图片说明里。
func inLink(n ast.Node) bool {
	for p := n.Parent(); p != nil; p = p.Parent() {
		switch p.(type) {
		case *ast.Link, *ast.AutoLink, *ast.Image:
			return true
		}
	}
	return false
}

func inQuote(n ast.Node) bool {
	for p := n.Parent(); p != nil; p = p.Parent() {
		if _, ok := p.(*ast.Blockquote); ok {
			return true
		}
	}
	return false
}

// mentionRenderer 把提及渲染成 <a class="mention" href="/u/名字">@名字</a>。
type mentionRenderer struct{}

func (mentionRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(KindMention, func(w util.BufWriter, _ []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			m := n.(*Mention)
			_, _ = w.WriteString(`<a class="mention" href="` + ProfilePath + html.EscapeString(url.PathEscape(m.Name)) + `">@`)
			_, _ = w.WriteString(html.EscapeString(m.Typed))
			_, _ = w.WriteString(`</a>`)
		}
		return ast.WalkSkipChildren, nil
	})
}

// Mentions 返回正文里所有 @ 提及的候选（@ 后面最多 20 个用户名字符），按出现顺序，不去重，最多 20 个。
func Mentions(src string) []string {
	if !strings.Contains(src, "@") {
		return nil
	}
	st := &mentionState{collect: true}
	pc := parser.NewContext()
	pc.Set(mentionKey, st)
	md.Parser().Parse(text.NewReader([]byte(src)), parser.WithContext(pc))
	return st.cands
}

// Prefixes 返回候选的所有可能是用户名的前缀（至少 2 个字符），已经转成小写、去重。
// 调用方用它们去查用户名，把查到的交给 RenderMentions。
func Prefixes(cands []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range cands {
		c = strings.ToLower(c)
		n := 0
		for i := range c {
			if n >= minNameRunes && !seen[c[:i]] {
				seen[c[:i]] = true
				out = append(out, c[:i])
			}
			n++
		}
		if n >= minNameRunes && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}
