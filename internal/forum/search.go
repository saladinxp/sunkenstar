package forum

import (
	"context"
	"html"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/markdown"
)

// 搜索：在楼层内容和主题标题里找关键词。
//
// 用的是不区分大小写的子串匹配（PostgreSQL 的 ILIKE，SQLite 的 LIKE），中文不用分词，
// 搜"快递"就能找到"快递站"。SQLite 每次都要扫一遍楼层表，几十万楼以内都很快；
// PostgreSQL 有索引（见 search_index.go），上千万楼也不用从头扫。用不用索引，找到的结果都一样。
//
// 规则：关键词按空格分开，最多 5 个，每个都要出现（可以一个在标题里、一个在 1 楼的内容里）；
// 已删除的楼层和主题、回复可见的内容不算；最新的在前，每页 20 条，最多翻到第 SearchPages 页。

const (
	SearchPerPage  = 20
	SearchPages    = 50
	maxSearchTerms = 5
	maxSearchRunes = 100
)

// SearchOptions 是一次搜索的条件。
type SearchOptions struct {
	Query     string
	BoardID   int  // 0 表示所有版块
	TitleOnly bool // 只搜主题标题（结果是各主题的 1 楼）
	Tag       int  // 只要这个标签的主题，标签是 BoardID 那个版块的，0 是不限
	// Author 是只要谁发的，0 是不限。有它时可以没有关键词，列的是他发过的。
	// 匿名主题里的一律不算，连他自己也搜不出来：不然挨个名字试，就知道匿名的是谁了。
	Author int
	Page   int
	Viewer int // 谁在搜（游客是 0）：他看不到的版块不搜
	// 只要这段时间里发的（含 After，不含 Before），零值是不限。只搜标题时看主题是什么时候发的。
	After, Before time.Time
}

// SearchSpan 是搜索页上能选的时间范围，也是地址里 when 的值，空的是不限。
type SearchSpan string

const (
	SpanWeek  SearchSpan = "week"
	SpanMonth SearchSpan = "month"
	SpanHalf  SearchSpan = "half" // 半年
	SpanYear  SearchSpan = "year"
	SpanOld   SearchSpan = "old" // 一年以前：结果是新的在前，不这样选，老帖子要翻很多页
)

// SearchSpans 是页面上的顺序。
var SearchSpans = []SearchSpan{SpanWeek, SpanMonth, SpanHalf, SpanYear, SpanOld}

// ParseSpan 解析时间范围，不认识的当作不限。
func ParseSpan(s string) SearchSpan {
	if slices.Contains(SearchSpans, SearchSpan(s)) {
		return SearchSpan(s)
	}
	return ""
}

// Range 是从哪时到哪时，填进 SearchOptions。
func (p SearchSpan) Range(now time.Time) (after, before time.Time) {
	ago := func(days int) time.Time { return now.AddDate(0, 0, -days) }
	switch p {
	case SpanWeek:
		after = ago(7)
	case SpanMonth:
		after = ago(30)
	case SpanHalf:
		after = ago(182)
	case SpanYear:
		after = ago(365)
	case SpanOld:
		before = ago(365)
	}
	return after, before
}

// SearchTerms 把搜索词拆成关键词：按空白分开，去掉重复的（不分大小写），最多 5 个，总长最多 100 个字。
func SearchTerms(q string) []string {
	if r := []rune(q); len(r) > maxSearchRunes {
		q = string(r[:maxSearchRunes])
	}
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.Fields(q) {
		k := lowerRunes(f)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, f)
		if len(out) == maxSearchTerms {
			break
		}
	}
	return out
}

// searchTurn 排队等着搜索，搜完调用 done。搜一个很少见的词可能要把所有帖子翻一遍，占着一条数据库连接好几秒；
// 同时最多让一半左右的连接去搜，剩下的留给看帖、发帖的人，不然几个人一起搜就把整个站拖住了。
func (s *Service) searchTurn(ctx context.Context) (done func(), err error) {
	select {
	case s.searching <- struct{}{}:
		return func() { <-s.searching }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Search 返回匹配的楼层（带主题、版块和作者）和拆出来的关键词。第三个值表示后面还有没有。
func (s *Service) Search(ctx context.Context, o SearchOptions) ([]*ent.Post, []string, bool, error) {
	terms := SearchTerms(o.Query)
	if len(terms) == 0 && o.Author == 0 {
		return nil, nil, false, nil
	}
	done, err := s.searchTurn(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	defer done()
	hidden, err := s.hiddenFrom(ctx, o.Viewer)
	if err != nil {
		return nil, nil, false, err
	}
	page := min(max(o.Page, 1), SearchPages)
	skip := (page - 1) * SearchPerPage
	q := s.db.Post.Query().
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).
		WithAuthor()
	if o.TitleOnly {
		q = q.Order(newestThreadFirst) // 和 newestThread 一样的顺序
	} else {
		q = q.Order(post.ByCreatedAt(entsql.OrderDesc()), post.ByID(entsql.OrderDesc()))
	}
	ids, err := s.visibleHits(ctx, terms, o, hidden, skip+SearchPerPage+1)
	if err != nil {
		return nil, nil, false, err
	}
	if len(ids) <= skip {
		return nil, terms, false, nil
	}
	more := len(ids) > skip+SearchPerPage
	ps, err := q.Where(post.IDIn(ids[skip:min(len(ids), skip+SearchPerPage)]...)).All(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	return ps, terms, more && page < SearchPages, nil
}

// searchScanMax 是一次搜索最多翻多少个命中。
const searchScanMax = 20000

// visibleHits 是匹配的楼层，最新的在前，最多 n 个。只在回复可见的内容里才有那个词的不算（见 replyonly.go），
// 拿掉了就往后补：不然会翻到空的一页，也看得出藏起来的内容里有没有某个词。
func (s *Service) visibleHits(ctx context.Context, terms []string, o SearchOptions, hidden []int, n int) ([]int, error) {
	for want := n; ; want *= 2 {
		ids, indexed, err := s.searchIDs(ctx, terms, o, hidden, want)
		if err == nil && !indexed {
			q := s.db.Post.Query().Where(searchWhere(terms, o, hidden)...).Limit(want)
			if o.TitleOnly {
				q = q.Order(newestThreadFirst)
			} else {
				q = q.Order(post.ByCreatedAt(entsql.OrderDesc()), post.ByID(entsql.OrderDesc()))
			}
			ids, err = q.IDs(ctx)
		}
		if err != nil {
			return nil, err
		}
		all := len(ids) < want
		if ids, err = s.dropHiddenHits(ctx, terms, ids); err != nil {
			return nil, err
		}
		if len(ids) >= n || all || want > searchScanMax {
			return ids[:min(len(ids), n)], nil
		}
	}
}

// newestThreadFirst 让只搜标题的结果按主题的发布时间排，新的在前。
func newestThreadFirst(s *entsql.Selector) {
	t := entsql.Table(thread.Table)
	s.Join(t).On(s.C(post.FieldThreadID), t.C(thread.FieldID))
	s.OrderBy(entsql.Desc(t.C(thread.FieldCreatedAt)), entsql.Desc(t.C(thread.FieldID)))
}

// searchWhere 是搜索的条件，不靠索引，从头扫时用。
func searchWhere(terms []string, o SearchOptions, hidden []int) []predicate.Post {
	where := []predicate.Post{post.DeletedAtIsNil()}
	live := append(outside(hidden), thread.DeletedAtIsNil())
	if o.BoardID > 0 {
		live = append(live, thread.BoardID(o.BoardID))
	}
	if o.Tag > 0 {
		live = append(live, thread.Tag(o.Tag))
	}
	if o.Author > 0 {
		where = append(where, post.AuthorID(o.Author))
		live = append(live, thread.Anonymous(false))
	}
	if o.TitleOnly {
		where = append(where, post.Floor(1))
		if o.Author > 0 {
			live = append(live, thread.AuthorID(o.Author)) // 1 楼的作者就是主题的作者，多写一句好用上索引
		}
		if !o.After.IsZero() {
			live = append(live, thread.CreatedAtGTE(o.After))
		}
		if !o.Before.IsZero() {
			live = append(live, thread.CreatedAtLT(o.Before))
		}
	} else {
		if !o.After.IsZero() {
			where = append(where, post.CreatedAtGTE(o.After))
		}
		if !o.Before.IsZero() {
			where = append(where, post.CreatedAtLT(o.Before))
		}
	}
	where = append(where, post.HasThreadWith(live...))
	for _, t := range terms {
		inTitle := post.And(post.Floor(1), post.HasThreadWith(predicate.Thread(containsFold(thread.FieldTitle, t))))
		if o.TitleOnly {
			where = append(where, inTitle)
		} else {
			where = append(where, post.Or(predicate.Post(containsFold(post.FieldBody, t)), inTitle))
		}
	}
	return where
}

// containsFold 是 field 里有没有 sub，不分大小写。
//
// SQLite 的 LIKE 和 LOWER 只管英文字母，关键词却是按全部文字转的小写：帖子里写着 ＡＢＣ、ПРИВЕТ，原样去搜也搜不到。
// 关键词里有这种字母时换成 GLOB，把每个字母的大小写都列出来（*[Ａａ][Ｂｂ][Ｃｃ]*）；没有的（几乎都是）照旧。
func containsFold(field, sub string) func(*entsql.Selector) {
	return func(s *entsql.Selector) {
		if glob := foldGlob(sub); glob != "" && s.Dialect() == dialect.SQLite {
			s.Where(entsql.P(func(b *entsql.Builder) { b.Ident(s.C(field)).WriteString(" GLOB ").Arg(glob) }))
			return
		}
		s.Where(entsql.ContainsFold(s.C(field), sub))
	}
}

// foldGlob 把 sub 写成不分大小写的 GLOB。里面没有英文以外分大小写的字母时返回空字符串。
func foldGlob(sub string) string {
	var b strings.Builder
	wide := false
	b.WriteByte('*')
	for _, r := range sub {
		set := []rune{r}
		if low := unicode.ToLower(r); low != r { // İ 的小写是 i，下面那一圈里没有它
			set = append(set, low)
		}
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if unicode.ToLower(f) == unicode.ToLower(r) && !slices.Contains(set, f) { // 和高亮时比的一样
				set = append(set, f)
			}
		}
		wide = wide || r > unicode.MaxASCII && len(set) > 1
		if len(set) == 1 && !strings.ContainsRune("*?[", r) {
			b.WriteRune(r)
			continue
		}
		b.WriteString("[" + string(set) + "]")
	}
	if !wide {
		return ""
	}
	return b.String() + "*"
}

// Seg 是一段文字，Hit 表示它是命中的关键词（页面上高亮）。
type Seg struct {
	Text string
	Hit  bool
}

// Highlight 把 text 按关键词切成几段，命中的段 Hit 为 true。不分大小写。
func Highlight(text string, terms []string) []Seg {
	return highlight([]rune(text), terms)
}

// SearchExcerpt 从渲染好的楼层 HTML 里取一段纯文字：从第一个命中的关键词前面一点开始，最多 140 个字，
// 前后被截掉时加"…"，关键词高亮。内容里没有关键词（只是标题命中）时取开头。
func SearchExcerpt(bodyHTML string, terms []string) []Seg {
	const before, width = 30, 140
	text := []rune(PlainText(bodyHTML))
	lower := []rune(lowerRunes(string(text)))
	start := 0
	if i, _ := firstHit(lower, lowerTerms(terms), 0); i > before {
		start = i - before
	}
	end := min(len(text), start+width)
	segs := highlight(text[start:end], terms)
	if start > 0 {
		segs = append([]Seg{{Text: "…"}}, segs...)
	}
	if end < len(text) {
		segs = append(segs, Seg{Text: "…"})
	}
	return segs
}

// PlainText 把渲染好的 HTML 变成一行纯文字：去掉标签（段落、换行、列表项之间留一个空格），还原实体，压缩空白。
// 剧透和回复可见的内容换成 markdown.SpoilerMask：摘要、搜索结果、分享卡片这些地方点不开。
func PlainText(h string) string { return stripTags(markdown.HideSpoilers(h)) }

// stripTags 去掉标签变成一行纯文字，剧透也照样留着，不能拿去给人看。
func stripTags(h string) string {
	var b strings.Builder
	for len(h) > 0 {
		i := strings.IndexByte(h, '<')
		if i < 0 {
			b.WriteString(h)
			break
		}
		b.WriteString(h[:i])
		j := strings.IndexByte(h[i:], '>')
		if j < 0 {
			break
		}
		if blockTag(h[i+1 : i+j]) {
			b.WriteByte(' ')
		}
		h = h[i+j+1:]
	}
	return strings.Join(strings.Fields(html.UnescapeString(b.String())), " ")
}

// blockTag 表示标签前后应该留空格（块级元素和换行）。
func blockTag(tag string) bool {
	tag = strings.TrimPrefix(tag, "/")
	if i := strings.IndexAny(tag, " \t\n/"); i >= 0 {
		tag = tag[:i]
	}
	switch strings.ToLower(tag) {
	case "p", "br", "li", "ul", "ol", "div", "blockquote", "pre", "h1", "h2", "h3", "h4", "h5", "h6",
		"table", "tr", "td", "th", "hr":
		return true
	}
	return false
}

func highlight(text []rune, terms []string) []Seg {
	lower := []rune(lowerRunes(string(text)))
	lt := lowerTerms(terms)
	var segs []Seg
	pos := 0
	for pos < len(text) {
		i, n := firstHit(lower, lt, pos)
		if i < 0 {
			break
		}
		if i > pos {
			segs = append(segs, Seg{Text: string(text[pos:i])})
		}
		segs = append(segs, Seg{Text: string(text[i : i+n]), Hit: true})
		pos = i + n
	}
	if pos < len(text) {
		segs = append(segs, Seg{Text: string(text[pos:])})
	}
	return segs
}

// firstHit 返回从 from 开始第一个命中的位置和长度（同一位置命中几个时取最长的），没有时返回 -1。
func firstHit(lower []rune, terms [][]rune, from int) (int, int) {
	for i := from; i < len(lower); i++ {
		n := 0
		for _, t := range terms {
			if len(t) > n && i+len(t) <= len(lower) && equalRunes(lower[i:i+len(t)], t) {
				n = len(t)
			}
		}
		if n > 0 {
			return i, n
		}
	}
	return -1, 0
}

func equalRunes(a, b []rune) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// lowerRunes 逐个字符转小写，字符数不变（strings.ToLower 对个别字符会改变长度，位置就对不上了）。
func lowerRunes(s string) string {
	return strings.Map(unicode.ToLower, s)
}

func lowerTerms(terms []string) [][]rune {
	out := make([][]rune, 0, len(terms))
	for _, t := range terms {
		if t != "" {
			out = append(out, []rune(lowerRunes(t)))
		}
	}
	return out
}

// SearchUsers 按用户名找人，返回这一页和后面还有没有。名字一样的在最前面，然后是以它开头的，再按经验从多到少。
// 注销了的不算。
func (s *Service) SearchUsers(ctx context.Context, query string, page, limit int) ([]*ent.User, bool, error) {
	key := strings.ToLower(strings.TrimSpace(query))
	if key == "" || utf8.RuneCountInString(key) > maxSearchRunes {
		return nil, false, nil
	}
	page = min(max(page, 1), SearchPages)
	n := utf8.RuneCountInString(key)
	done, err := s.searchTurn(ctx)
	if err != nil {
		return nil, false, err
	}
	defer done()
	if s.namesIndexed.Load() && n >= 2 {
		return s.usersByIndex(ctx, key, page, limit)
	}
	us, err := s.db.User.Query().Where(user.UsernameKeyContains(key), user.DeletedAtIsNil()).
		Order(func(q *entsql.Selector) {
			name := q.C(user.FieldUsernameKey)
			q.OrderExpr(entsql.ExprFunc(func(b *entsql.Builder) {
				b.WriteString("CASE WHEN ").Ident(name).WriteString(" = ").Arg(key).
					WriteString(" THEN 0 WHEN substr(").Ident(name).WriteString(", 1, " + strconv.Itoa(n) + ") = ").Arg(key).
					WriteString(" THEN 1 ELSE 2 END")
			}))
		}, user.ByExp(entsql.OrderDesc()), user.ByID()).
		Offset((page - 1) * limit).Limit(limit + 1).All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(us) > limit
	return us[:min(len(us), limit)], more && page < SearchPages, nil
}
