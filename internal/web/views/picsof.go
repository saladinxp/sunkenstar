package views

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// UserWall 是一个人的星图：个人主页上的一栏，顶上一条时间线，下面按月分段。
type UserWall struct {
	Name   string
	Own    bool // 本人在看：放"别人看得到"的开关
	Hidden bool // 别人看不到，只有本人看的时候才会是 true
	Total  int
	First  time.Time // 最早一张是什么时候发的，站点时区
	Now    time.Time
	Months []WallMonth // 有图的月份，新的在前
	Parts  []WallPart
	Next   string // 下一批的地址，没有了是空的
	Back   bool   // 不是从最新的看起：放"回到最新"
	Part   bool   // 只要图块（往下滑时脚本来取）
}

// WallMonth 是一个月有几张图。
type WallMonth struct{ Month, N int } // Month 是年 × 12 + 月 - 1

// WallPart 是墙上的一段：一个月，或者挨着的几个月。N 是这一段一共几张，不只是这一批的。
type WallPart struct {
	From, To int // 最新、最早的一个月
	N        int
	Items    []forum.PicItem
}

const (
	wallMonth = 4  // 不到这么多张的月份和前一个月合成一段
	wallBatch = 30 // 一批大概几张
)

func monthOf(t time.Time) int { return t.Year()*12 + int(t.Month()) - 1 }

// WallAt 是从哪开始看：都空着是从最新的看起。
type WallAt struct {
	After string // 接着哪层楼往下，见 wallMark
	Month string // 从哪个月看起，"2026-03"
}

// wallMark 记着看到哪了：那层楼的时间和编号，那层楼后来删了也接得上。
func wallMark(p forum.UserPic) string {
	return fmt.Sprintf("%d-%d", p.At.UnixMicro(), p.PostID)
}

// NewUserWall 把一个人的图按月分段，挑出这一批要放的（show），取出来以后交给 Fill。all 是新的在前。
func NewUserWall(name string, all []forum.UserPic, at WallAt, now time.Time) (w UserWall, show []forum.UserPic) {
	loc := now.Location()
	w = UserWall{Name: name, Total: len(all), Now: now}
	if len(all) == 0 {
		return w, nil
	}
	w.First = all[len(all)-1].At.In(loc)
	var ends []int // 每一段到第几张为止
	for i, p := range all {
		m := monthOf(p.At.In(loc))
		if n := len(w.Months); n == 0 || w.Months[n-1].Month != m {
			w.Months = append(w.Months, WallMonth{Month: m})
		}
		w.Months[len(w.Months)-1].N++
		if n := len(w.Parts); n == 0 || w.Parts[n-1].To != m && w.Parts[n-1].N >= wallMonth {
			w.Parts = append(w.Parts, WallPart{From: m, To: m})
			ends = append(ends, 0)
		}
		g := &w.Parts[len(w.Parts)-1]
		g.To = m
		g.N++
		ends[len(ends)-1] = i + 1
	}

	from := 0
	if micro, id, ok := strings.Cut(at.After, "-"); ok {
		us, err1 := strconv.ParseInt(micro, 10, 64)
		post, err2 := strconv.Atoi(id)
		if err1 == nil && err2 == nil {
			for from < len(all) && (all[from].At.UnixMicro() > us || all[from].At.UnixMicro() == us && all[from].PostID >= post) {
				from++
			}
		}
	} else if t, err := time.ParseInLocation("2006-01", at.Month, loc); err == nil {
		for i, g := range w.Parts { // 从那个月所在的一段看起
			if from = 0; i > 0 {
				from = ends[i-1]
			}
			if g.To <= monthOf(t) {
				break
			}
		}
	}
	w.Back = from > 0

	// 尽量停在一段的末尾，不拆开一层楼。
	to := min(from+wallBatch, len(all))
	best := 0
	for _, e := range ends {
		if e >= from+wallBatch*2/3 && e <= from+wallBatch*4/3 && (best == 0 || abs(e-to) < abs(best-to)) {
			best = e
		}
	}
	if best > 0 {
		to = best
	}
	for to < len(all) && all[to].PostID == all[to-1].PostID {
		to++
	}
	if to < len(all) {
		w.Next = userWallURL(name, url.Values{"after": {wallMark(all[to-1])}})
	}
	return w, all[from:to]
}

func abs(n int) int { return max(n, -n) }

// Fill 把取出来的图放进各段，没有图的段去掉。
func (w *UserWall) Fill(items []forum.PicItem) {
	var parts []WallPart
	for _, g := range w.Parts {
		for _, it := range items {
			if m := monthOf(it.Post.CreatedAt.In(w.Now.Location())); m <= g.From && m >= g.To {
				g.Items = append(g.Items, it)
			}
		}
		if len(g.Items) > 0 {
			parts = append(parts, g)
		}
	}
	w.Parts = parts
}

// userWallURL 是个人主页上星图那一栏的地址。
func userWallURL(name string, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	q.Set("tab", "pics")
	return userURL(name) + "?" + q.Encode()
}

// UserWallURL 是 name 的个人主页上星图那一栏。
func UserWallURL(name string) string { return userWallURL(name, nil) }

func monthKey(m int) string { return fmt.Sprintf("%04d-%02d", m/12, m%12+1) }

func monthName(ctx context.Context, m int) string {
	return strings.Fields(i18n.T(ctx, "pics.months"))[m%12]
}

// monthYear 写成"2026年3月"。
func monthYear(ctx context.Context, m int) string {
	return i18n.T(ctx, "pics.year_month", m/12, monthName(ctx, m))
}

// monthSpan 是几个月的写法：3月、10–12月、11月–2月（跨年）。from 是新的，to 是旧的。
func monthSpan(ctx context.Context, from, to int) string {
	switch {
	case from == to:
		return monthName(ctx, from)
	case from/12 == to/12 && i18n.Chinese(ctx):
		return strconv.Itoa(to%12+1) + "–" + monthName(ctx, from)
	}
	return monthName(ctx, to) + "–" + monthName(ctx, from)
}

// label 是一段的标题：几月、哪年。
func (g WallPart) label(ctx context.Context) (big, year string) {
	if year = strconv.Itoa(g.From / 12); g.From/12 != g.To/12 {
		year = strconv.Itoa(g.To/12) + "–" + year
	}
	return monthSpan(ctx, g.From, g.To), year
}

// sum 是标题旁边那句：一共几张，从什么时候开始。
func (w UserWall) sum(ctx context.Context) string {
	if first := monthOf(w.First); first != monthOf(w.Now) {
		return i18n.T(ctx, "pics.sum", w.Total, monthYear(ctx, first))
	}
	return i18n.T(ctx, "pics.sum_now", w.Total)
}

// ---- 时间线 ----

// skySize 是时间线画多大。电脑和手机各画一份：缩着用的话，手机上的字就太小了。
type skySize struct {
	Class      string
	W, H       float64
	Top, Base  float64 // 星星最高、最低放在哪
	Left, Tail float64 // 左右留多少
	Star, Grow float64 // 最小的星多大，最大的再大多少
	Halo, Ring float64
	Gap, Year  float64 // 两颗星、两个年份至少隔多远
}

var (
	skyWide = skySize{Class: "sky-wide", W: 780, H: 152, Top: 42, Base: 126, Left: 12, Tail: 38, Star: 4, Grow: 8, Halo: 7, Ring: 88, Gap: 13, Year: 46}
	skySlim = skySize{Class: "sky-slim", W: 330, H: 138, Top: 40, Base: 114, Left: 9, Tail: 20, Star: 3, Grow: 5.5, Halo: 5.5, Ring: 45, Gap: 7.5, Year: 42}
)

// skyStar 是时间线上的一颗星：一个月，或者挨着的几个月。
type skyStar struct {
	X, Y, R  float64
	Hit      float64 // 点得到的范围，不盖住旁边的星
	Hot      bool    // 最新的一颗
	From, To int     // 新的、旧的一个月
	N        int     // 几张
	Path     string  // 四角星的画法
}

type skyYear struct {
	X    float64
	Year int
}

type skyChart struct {
	skySize
	Stars  []skyStar // 旧的在前
	Years  []skyYear
	Line   string
	LabelY float64 // 最新那颗上面的字放多高，不压着旁边的星
}

// newSky 把每个月的张数画成星星，连成一条线：图多的又高又大。月份多得挤不下时，挨着的几个月合成一颗。
func newSky(z skySize, months []WallMonth) skyChart {
	c := skyChart{skySize: z}
	n := len(months)
	if n < 2 {
		return c
	}
	first, last := months[n-1].Month, months[0].Month
	step := (z.W - z.Left - z.Tail) / float64(last-first)
	x := func(m int) float64 { return z.Left + step*float64(m-first) }
	by := 1
	for _, k := range []int{2, 3, 6, 12} {
		if step*float64(by) >= z.Gap {
			break
		}
		by = k
	}
	for i := n - 1; i >= 0; i-- {
		m := months[i]
		if k := len(c.Stars); k > 0 && c.Stars[k-1].From/by == m.Month/by {
			c.Stars[k-1].From = m.Month
			c.Stars[k-1].N += m.N
			continue
		}
		c.Stars = append(c.Stars, skyStar{From: m.Month, To: m.Month, N: m.N})
	}
	most := 1
	for _, s := range c.Stars {
		most = max(most, s.N)
	}
	var line []string
	c.LabelY = z.H
	for i := range c.Stars {
		s := &c.Stars[i]
		s.Hot = i == len(c.Stars)-1
		s.X = x(s.From)
		s.R = z.Star + z.Grow*math.Pow(float64(s.N)/float64(most), .9)
		s.Y = z.Base - 8
		if most > 1 {
			s.Y -= (z.Base - z.Top - 12) * math.Pow(float64(s.N-1)/float64(most-1), .85)
		}
		if s.N < most { // 张数一样的不摆成一条直线
			s.Y = min(z.Base-6, max(z.Top, s.Y+float64((s.From*29)%17-8)*z.H/110-6))
		}
		s.Path = starPath(s.X, s.Y, s.R)
		line = append(line, num1(s.X)+" "+num1(s.Y))
		if s.X > z.W-z.Tail-z.Year {
			c.LabelY = min(c.LabelY, s.Y-s.R)
		}
	}
	for i := range c.Stars {
		near := 22.0
		for _, j := range []int{i - 1, i + 1} {
			if j >= 0 && j < len(c.Stars) {
				near = min(near, math.Hypot(c.Stars[i].X-c.Stars[j].X, c.Stars[i].Y-c.Stars[j].Y))
			}
		}
		c.Stars[i].Hit = near / 2
	}
	c.LabelY -= z.Halo + 6
	c.Line = "M" + strings.Join(line, "L")
	for y, at := last/12, math.Inf(1); y >= first/12; y-- {
		if p := max(x(y*12), z.Left); at-p >= z.Year {
			c.Years = append(c.Years, skyYear{p, y})
			at = p
		}
	}
	return c
}

// starPath 是四个角的星。
func starPath(x, y, r float64) string {
	k := r * .24
	var b strings.Builder
	for i, p := range [][2]float64{{0, -r}, {k, -k}, {r, 0}, {k, k}, {0, r}, {-k, k}, {-r, 0}, {-k, -k}} {
		b.WriteString([]string{"M", "L"}[min(i, 1)] + num1(x+p[0]) + " " + num1(y+p[1]))
	}
	return b.String() + "Z"
}

func (c skyChart) rings() []string {
	var rs []string
	for r := c.Ring; r < c.W*1.05; r += c.Ring {
		rs = append(rs, num1(r))
	}
	return rs
}

func (c skyChart) hot() skyStar { return c.Stars[len(c.Stars)-1] }

func (s skyStar) url(name string) string {
	return userWallURL(name, url.Values{"m": {monthKey(s.From)}}) + "#wall"
}

// tip 是鼠标移到星上写的：2026年3月，5 张。
func (s skyStar) tip(ctx context.Context) string {
	when := monthYear(ctx, s.From)
	if s.From != s.To {
		when = i18n.T(ctx, "pics.year_month", s.From/12, monthSpan(ctx, s.From, s.To))
	}
	return i18n.T(ctx, "pics.star", when, s.N)
}

// ---- 看大图 ----

// PicSideData 是看大图时旁边那一栏。
type PicSideData struct {
	Post      *ent.Post // 带着主题、版块、作者
	Pics      []*ent.Pic
	Reactions []forum.ReactionCount
}

// likes 是表情回应：点得最多的几个表情，和一共几个。
func (d PicSideData) likes() (faces string, n int) {
	rs := slices.Clone(d.Reactions)
	slices.SortStableFunc(rs, func(a, b forum.ReactionCount) int { return b.Count - a.Count })
	for i, r := range rs {
		if n += r.Count; i < 3 {
			faces += r.Emoji
		}
	}
	return faces, n
}

// text 是正文开头几句，不带引用别人的，只发了图的是空的。
func (d PicSideData) text(ctx context.Context) string {
	return forum.Excerpt(forum.ShowRolls(d.Post.Body, d.Post.BodyHTML), forum.QuoteLabels{Code: i18n.T(ctx, "quote.code")})
}

// left 是这层楼没放进星图的还有几张。
func (d PicSideData) left() int { return max(d.Pics[0].Total-len(d.Pics), 0) }
