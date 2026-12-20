package forum

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"
	"unicode"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/thread"
)

// ---- 相似的帖子 ----
//
// 发帖时边写标题边找标题差不多的，免得同一个问题问好几遍。只看标题：
// 中文、日文、韩文按相邻两个字拆，字母和数字按整个词算；两个标题里一样的越多、越少见，就越像。
// 各种数据库都一样：把最近的标题读进内存里比，不用装扩展，也不用建索引。

const (
	// SimilarMax 是最多列几个。
	SimilarMax = 4
	// similarScan 是最多拿最近的多少个主题来比。两万个标题在内存里占十来 MB，比一次一毫秒左右。
	similarScan = 20000
	// similarMin 是至少要多像（两个标题的夹角余弦，1 是一模一样）。
	similarMin = 0.25
)

// commonGrams 是问问题时谁都会写的字，光这些一样不算像。
var commonGrams = func() map[string]bool {
	m := map[string]bool{}
	for _, g := range strings.Fields(`怎么 么办 么样 什么 如何 请问 大家 有没 没有 一下 一个 可以 求助 分享 推荐 关于 为什 为啥 这个 那个 哪个 哪些 了吗
		是不 不是 有人 人知 知道 应该 能不 不能 求推 新人 问题 帖子 各位 你们 我的 自己 觉得 感觉 时候 现在 今天 最近
		问怎 问下 问一 家有 有什 有谁 谁知 有办 办法 法吗 怎样 可不 能吗 以吗
		怎麼 麼辦 麼樣 什麼 請問 沒有 可以 關於 為什 這個 那個 哪個 了嗎 不是 應該 問題 各位 覺得 感覺 時候 現在
		the a an of to in on for and or is are my your how what why with can do i it any help please`) {
		m[g] = true
	}
	return m
}()

// splitTitle 把标题拆成用来比的小段，重复的只留一个。
func splitTitle(title string) []string {
	var out []string
	add := func(g string) {
		if !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	rs := []rune(lowerRunes(title))
	for i := 0; i < len(rs); {
		j := i
		switch {
		case cjk(rs[i]):
			for j < len(rs) && cjk(rs[j]) {
				j++
			}
			for k := i; k+1 < j; k++ {
				add(string(rs[k : k+2]))
			}
		case unicode.IsLetter(rs[i]) || unicode.IsDigit(rs[i]):
			for j < len(rs) && !cjk(rs[j]) && (unicode.IsLetter(rs[j]) || unicode.IsDigit(rs[j])) {
				j++
			}
			add(string(rs[i:j]))
		default:
			j++
		}
		i = j
	}
	return out
}

// cjk 是不用空格分词的文字。
func cjk(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// TitleIndex 是最近的主题标题，拿来找相似的。建好以后不再改，几个人可以一起用。
type TitleIndex struct {
	ids  []int              // 第几个 → 主题 ID，新的在前
	norm []float64          // 第几个 → 向量的长度
	in   map[string][]int32 // 小段 → 哪几个标题里有
}

// TitleIndex 读最近的主题标题。谁能看、有没有删，找的时候再查一遍。
func (s *Service) TitleIndex(ctx context.Context) (*TitleIndex, error) {
	ts, err := s.db.Thread.Query().Where(thread.DeletedAtIsNil()).
		Order(thread.ByID(entsql.OrderDesc())).Limit(similarScan).
		Select(thread.FieldID, thread.FieldTitle).All(ctx)
	if err != nil {
		return nil, err
	}
	ix := &TitleIndex{ids: make([]int, len(ts)), norm: make([]float64, len(ts)), in: map[string][]int32{}}
	for i, t := range ts {
		ix.ids[i] = t.ID
		for _, g := range splitTitle(t.Title) {
			ix.in[g] = append(ix.in[g], int32(i))
		}
	}
	for g, at := range ix.in {
		w := ix.weight(g)
		for _, i := range at {
			ix.norm[i] += w * w
		}
	}
	for i := range ix.norm {
		ix.norm[i] = math.Sqrt(ix.norm[i])
	}
	return ix, nil
}

// weight 是一个小段有多要紧：越少见越要紧。
func (ix *TitleIndex) weight(g string) float64 {
	w := math.Log(1 + float64(len(ix.ids)+1)/float64(len(ix.in[g])+1))
	if commonGrams[g] {
		w *= .2
	}
	return w
}

// like 是标题和 title 像的主题，最像的在前，最多 n 个。
func (ix *TitleIndex) like(title string, n int) []int {
	type hit struct {
		at     int32
		score  float64
		shared int // 有几段一样，常见的不算
	}
	hits := map[int32]*hit{}
	var norm float64
	real := 0
	for _, g := range splitTitle(title) {
		w := ix.weight(g)
		norm += w * w
		if !commonGrams[g] {
			real++
		}
		for _, i := range ix.in[g] {
			h := hits[i]
			if h == nil {
				h = &hit{at: i}
				hits[i] = h
			}
			h.score += w * w
			if !commonGrams[g] {
				h.shared++
			}
		}
	}
	var out []*hit
	for _, h := range hits {
		h.score /= math.Sqrt(norm) * ix.norm[h.at]
		// 只有一段一样的多半是碰巧，除非这个标题里要紧的就这一段（比如只写了一个软件名）
		if h.score >= similarMin && (h.shared >= 2 || h.shared == 1 && real == 1) {
			out = append(out, h)
		}
	}
	slices.SortFunc(out, func(a, b *hit) int { return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.at, b.at)) })
	ids := make([]int, 0, n)
	for _, h := range out[:min(len(out), n)] {
		ids = append(ids, ix.ids[h.at])
	}
	return ids
}

// Similar 是标题和 title 像的主题，最像的在前，最多 SimilarMax 个，带着版块。
// viewer 看不到的版块、删掉的、他屏蔽的人发的（匿名的除外）不算。
func (s *Service) Similar(ctx context.Context, ix *TitleIndex, title string, viewer int) ([]*ent.Thread, error) {
	ids := ix.like(title, 10*SimilarMax)
	if len(ids) == 0 {
		return nil, nil
	}
	hidden, err := s.hiddenFrom(ctx, viewer)
	if err != nil {
		return nil, err
	}
	blocked, err := s.BlockedIDs(ctx, viewer)
	if err != nil {
		return nil, err
	}
	q := s.db.Thread.Query().Where(append(outside(hidden), thread.IDIn(ids...), thread.DeletedAtIsNil())...).WithBoard()
	if len(blocked) > 0 {
		q = q.Where(notBy(blocked))
	}
	ts, err := q.All(ctx)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(ts, func(a, b *ent.Thread) int { return slices.Index(ids, a.ID) - slices.Index(ids, b.ID) })
	return ts[:min(len(ts), SimilarMax)], nil
}
