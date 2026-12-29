package views

import (
	"context"
	"fmt"
	"math"
	"strconv"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// ---- 数据统计的图 ----
//
// 图是服务器画好的 SVG，没有脚本也看得到；指到一根柱子时的浮层见 app.js。

// chartBox 是图有多大，单位和屏幕上的像素差不多。四边留出来的地方：左边写刻度，下面写日期。
type chartBox struct{ W, H, Left, Top, Right, Bot, Bar int } // Bar 是柱子最宽多少

var (
	statsBox = chartBox{W: 360, H: 134, Left: 34, Top: 10, Right: 348, Bot: 114, Bar: 24} // 统计页，几张并排
	wideBox  = chartBox{W: 840, H: 178, Left: 40, Top: 10, Right: 838, Bot: 154, Bar: 34} // 概况，一整行
)

func (b chartBox) view() string { return "0 0 " + strconv.Itoa(b.W) + " " + strconv.Itoa(b.H) }

// chart 是一张柱状图。
type chart struct {
	Box       chartBox
	Key, Chip string // 标题的 i18n 键和旁边的英文小字
	Total     string // 最上面的大数字
	Note      string // 大数字旁边的说明，比如"平均每天"
	Delta     string // 和上一段比
	Empty     bool   // 这段时间没有记录（只有访问会这样）
	Aria      string
	Cols      []chartCol
	Ticks     []chartTick
}

type chartCol struct {
	HitX, HitW string // 整条都能指到，不用对准柱子
	Path       string // 柱子的形状，0 是空的
	When, Val  string
	Open       bool   // 还没过完
	Label      string // 下面的日期，隔几根写一个
	LabelX     string
	Mid        string // 中间在图上的百分之几，浮层用
}

type chartTick struct{ Y, TextY, Label string }

// tickStep 是刻度隔多少一条：1、2、5 乘 10 的几次方，最多四条。
func tickStep(top int) int {
	for unit := 1; ; unit *= 10 {
		for _, k := range []int{1, 2, 5} {
			if s := k * unit; (top+s-1)/s <= 4 {
				return s
			}
		}
	}
}

func num1(v float64) string { return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64) }

// barPath 是一根柱子：上面两个角是圆的，下面贴着底线。
func barPath(x, y, w, h float64) string {
	r := min(3, w/2, h)
	n := num1
	return "M" + n(x) + " " + n(y+h) + "V" + n(y+r) + "Q" + n(x) + " " + n(y) + " " + n(x+r) + " " + n(y) +
		"H" + n(x+w-r) + "Q" + n(x+w) + " " + n(y) + " " + n(x+w) + " " + n(y+r) + "V" + n(y+h) + "Z"
}

// labelEvery 是隔几根写一个日期，从最后一根往前数。
func labelEvery(span string) int {
	switch span {
	case forum.Span7Days:
		return 1
	case forum.Span30Days:
		return 5
	}
	return 2
}

// bucketTick 是写在柱子下面的日期。
func bucketTick(ctx context.Context, span string, b forum.Bucket) string {
	if span == forum.Span12Months {
		return i18n.T(ctx, "stats.month_"+strconv.Itoa(int(b.From.Month())))
	}
	return b.From.Format("01-02")
}

// bucketName 是浮层和表格里的完整写法。
func bucketName(ctx context.Context, span string, b forum.Bucket) string {
	switch span {
	case forum.Span12Months:
		return b.From.Format("2006-01")
	case forum.Span13Weeks:
		return b.From.Format("01-02") + " – " + b.To.AddDate(0, 0, -1).Format("01-02")
	}
	return b.From.Format("01-02") + " " + i18n.T(ctx, fmt.Sprintf("hours.day_%ds", int(b.From.Weekday())))
}

func newChart(ctx context.Context, box chartBox, st *forum.Statistics, key, chip string, val func(forum.Bucket) (int, bool)) chart {
	c := chart{Box: box, Key: key, Chip: chip}
	top := 0
	for _, b := range st.Buckets {
		if v, ok := val(b); ok {
			top = max(top, v)
		}
	}
	step := tickStep(top)
	top = max((top+step-1)/step, 1) * step
	y := func(v int) float64 { return float64(box.Bot) - float64(v)/float64(top)*float64(box.Bot-box.Top) }
	for v := 0; v <= top; v += step {
		c.Ticks = append(c.Ticks, chartTick{Y: num1(math.Round(y(v)) + 0.5), TextY: num1(math.Round(y(v)) + 3.5), Label: fmtNum(ctx, v)})
	}
	slot := float64(box.Right-box.Left) / float64(len(st.Buckets))
	w := min(float64(box.Bar), slot-2)
	for i, b := range st.Buckets {
		left := float64(box.Left) + float64(i)*slot
		mid := left + slot/2
		col := chartCol{
			HitX: num1(left), HitW: num1(slot), Open: b.Open, When: bucketName(ctx, st.Span, b),
			LabelX: num1(mid), Mid: num1(mid / float64(box.W) * 100),
		}
		if b.Open {
			col.When += i18n.T(ctx, "stats.open")
		}
		if v, ok := val(b); ok {
			col.Val = i18n.T(ctx, key+"_n", fmtExact(v))
			if v > 0 {
				h := max(float64(box.Bot)-y(v), 1.5) // 再少也要看得见
				col.Path = barPath(mid-w/2, float64(box.Bot)-h, w, h)
			}
		} else {
			col.Val = i18n.T(ctx, "stats.none")
		}
		if (len(st.Buckets)-1-i)%labelEvery(st.Span) == 0 {
			col.Label = bucketTick(ctx, st.Span, b)
		}
		c.Cols = append(c.Cols, col)
	}
	return c
}

func spanName(ctx context.Context, span string) string { return i18n.T(ctx, "stats.span_"+span) }

// deltaText 是和上一段同样长的时间比。以前太少的时候写百分比没意思，直接写那时候是多少。
func deltaText(ctx context.Context, span string, now, before int) string {
	name := spanName(ctx, span)
	pct := 0
	if before > 0 {
		pct = int(math.Round(float64(now-before) / float64(before) * 100))
	}
	switch {
	case before < 10:
		return i18n.T(ctx, "stats.was", name, fmtExact(before))
	case pct > 0:
		return i18n.T(ctx, "stats.more", name, fmtExact(pct))
	case pct < 0:
		return i18n.T(ctx, "stats.less", name, fmtExact(-pct))
	}
	return i18n.T(ctx, "stats.same", name)
}

// statsCharts 是统计页上的六张图。
func statsCharts(ctx context.Context, st *forum.Statistics) []chart {
	var out []chart
	visit := func(key, chip string, avg bool, sum func(forum.Totals) int, val func(forum.DayCount) int) {
		c := newChart(ctx, statsBox, st, key, chip, func(b forum.Bucket) (int, bool) { return val(b.Visit), b.Seen })
		c.Total, c.Empty = fmtExact(sum(st.Sum)), !st.Seen
		if avg {
			c.Note = i18n.T(ctx, "stats.avg")
		}
		if st.VisitPrev {
			c.Delta = deltaText(ctx, st.Span, sum(st.VisitNow), sum(st.VisitOld))
		}
		out = append(out, c)
	}
	made := func(key, chip string, sum func(forum.Totals) int, val func(forum.Bucket) int) {
		c := newChart(ctx, statsBox, st, key, chip, func(b forum.Bucket) (int, bool) { return val(b), true })
		c.Total, c.Delta = fmtExact(sum(st.Sum)), deltaText(ctx, st.Span, sum(st.Sum), sum(st.Prev))
		out = append(out, c)
	}
	visit("stats.visitors", "VISITORS", true, func(t forum.Totals) int { return t.Visitors }, func(d forum.DayCount) int { return d.Visitors })
	visit("stats.views", "PAGE VIEWS", false, func(t forum.Totals) int { return t.Views }, func(d forum.DayCount) int { return d.Views })
	visit("stats.members", "MEMBERS", true, func(t forum.Totals) int { return t.Members }, func(d forum.DayCount) int { return d.Members })
	made("stats.users", "SIGN-UPS", func(t forum.Totals) int { return t.Users }, func(b forum.Bucket) int { return b.Users })
	made("stats.threads", "THREADS", func(t forum.Totals) int { return t.Threads }, func(b forum.Bucket) int { return b.Threads })
	made("stats.replies", "REPLIES", func(t forum.Totals) int { return t.Replies }, func(b forum.Bucket) int { return b.Replies })
	for i := range out {
		c := &out[i]
		c.Aria = i18n.T(ctx, "stats.aria", i18n.T(ctx, c.Key), spanName(ctx, st.Span), c.Total)
	}
	return out
}

// lateStart 说明选的这段时间里，有一截还没开始记访问。
func lateStart(st *forum.Statistics) bool {
	return st.Since == "" || st.Since > st.Buckets[0].From.Format("2006-01-02")
}

// visitCell 是表格里的访问数字，没记过的写一条横线。
func visitCell(b forum.Bucket, n int) string {
	if !b.Seen {
		return "–"
	}
	return fmtExact(n)
}

func boardsTop(bs []forum.BoardCount) string {
	if len(bs) == 0 {
		return "1"
	}
	return strconv.Itoa(max(bs[0].Total(), 1))
}

func statsURL(span string) string { return "/admin/stats?span=" + span }
