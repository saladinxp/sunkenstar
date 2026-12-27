package views

import (
	"context"
	"strconv"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// PicCleanData 是"没用上的图"那张卡，见 web 包 picclean.go。
type PicCleanData struct {
	On    bool
	Busy  bool // 正在数
	Tally forum.PicTally
	Now   time.Time
	Loc   *time.Location
}

// counted 表示打开着、数过了，有数字可以看。
func (d PicCleanData) counted() bool { return d.On && !d.Tally.At.IsZero() }

// barPart 是占硬盘那一条里的一段，都是百分比。
type barPart struct{ Class, X, W string }

const (
	barGap = 0.4 // 两段之间空多少
	barMin = 1.2 // 再小的也画这么宽，不然看不见
)

// bar 把用着的、还没用上的、放一边的按大小画成一条，没有的不画。
func (d PicCleanData) bar() (out []barPart) {
	parts := []struct {
		class string
		n     int64
	}{{"pc-used", d.Tally.Used.Bytes}, {"pc-fresh", d.Tally.Fresh.Bytes}, {"pc-aside", d.Tally.Aside.Bytes}}
	var all int64
	n := 0
	for _, p := range parts {
		if p.n > 0 {
			all += p.n
			n++
		}
	}
	if n == 0 {
		return nil
	}
	room := 100 - barGap*float64(n-1) - barMin*float64(n)
	pct := func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) + "%" }
	x := 0.0
	for _, p := range parts {
		if p.n > 0 {
			w := barMin + room*float64(p.n)/float64(all)
			out = append(out, barPart{p.class, pct(x), pct(w)})
			x += w + barGap
		}
	}
	return out
}

// foot 是底下那一行：上次什么时候数的。
func (d PicCleanData) foot(ctx context.Context) string {
	switch {
	case !d.On:
		return i18n.T(ctx, "picclean.off")
	case d.Busy:
		return i18n.T(ctx, "picclean.busy")
	case d.Tally.At.IsZero():
		return i18n.T(ctx, "picclean.never")
	}
	return i18n.T(ctx, "picclean.last", dmDayLabel(ctx, d.Tally.At, d.Loc), dmClock(d.Tally.At, d.Loc))
}

func wholeDays(d time.Duration) int { return int(d / (24 * time.Hour)) }
