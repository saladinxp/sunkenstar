package views

import (
	"context"
	"math"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// ---- 后台的概况 ----

const sparkDays = 14

// ovMetric 是概况上的一样数字。
type ovMetric struct {
	Name, Today, Yesterday string
	Total                  string // 从建站到现在一共多少，访客没有
	Aria                   string
	Bars                   []sparkBar
}

type sparkBar struct {
	Path string
	Now  bool // 今天的，还没过完
}

// metrics 是概况上那一排数字。
func (d AdminData) metrics(ctx context.Context) []ovMetric {
	days := d.Days.Buckets
	days = days[max(len(days)-sparkDays, 0):]
	one := func(key string, total int, val func(forum.Bucket) int) ovMetric {
		vs, top, said := make([]int, len(days)), 1, make([]string, len(days))
		for i, b := range days {
			vs[i], said[i] = val(b), fmtExact(val(b))
			top = max(top, vs[i])
		}
		m := ovMetric{Name: i18n.T(ctx, "ov."+key), Today: fmtNum(ctx, vs[len(vs)-1])}
		if len(vs) > 1 {
			m.Yesterday = i18n.T(ctx, "ov.yesterday", fmtNum(ctx, vs[len(vs)-2]))
		}
		if total >= 0 {
			m.Total = i18n.T(ctx, "ov.total", fmtNum(ctx, total))
		}
		m.Aria = i18n.T(ctx, "ov.spark", m.Name, strings.Join(said, " "))
		for i, v := range vs {
			h := 1.5 // 没有的那天也留一道底，看得出隔了几天
			if v > 0 {
				h = max(math.Round(float64(v)/float64(top)*320)/10, 3)
			}
			m.Bars = append(m.Bars, sparkBar{Path: barPath(float64(i*8), 34-h, 6, h), Now: i == len(vs)-1})
		}
		return m
	}
	return []ovMetric{
		one("visitors", -1, func(b forum.Bucket) int { return b.Visit.Visitors }),
		one("users", d.Stats.Users, func(b forum.Bucket) int { return b.Users }),
		one("threads", d.Stats.Threads, func(b forum.Bucket) int { return b.Threads }),
		one("replies", max(d.Stats.Posts-d.Stats.Threads, 0), func(b forum.Bucket) int { return b.Replies }),
	}
}

// warnings 是运行状况里要去看看的有几件。
func (d AdminData) warnings() int {
	n := 0
	for _, c := range d.Checks {
		if c.State == "warn" {
			n++
		}
	}
	return n
}
