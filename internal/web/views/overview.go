package views

import (
	"context"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// ---- 后台的概况 ----

const chartDays = 14

// ovMetric 是概况上的一样数字：今天的、和昨天比，点了在下面看最近 14 天的图。
type ovMetric struct {
	Name, Today string
	Diff        string // "比昨天多 88"，没多的写昨天是多少
	Up          bool
	Total       string // 从建站到现在一共多少，访客没有
	Chart       chart
}

// metrics 是概况上那一排数字。
func (d AdminData) metrics(ctx context.Context) []ovMetric {
	st := *d.Days
	st.Buckets = st.Buckets[max(len(st.Buckets)-chartDays, 0):]
	st.Span = "" // 图下面隔一天写一个日期
	last := len(st.Buckets) - 1
	one := func(key string, total int, val func(forum.Bucket) int) ovMetric {
		said := make([]string, len(st.Buckets))
		for i, b := range st.Buckets {
			said[i] = fmtExact(val(b))
		}
		now := val(st.Buckets[last])
		m := ovMetric{Name: i18n.T(ctx, "ov."+key), Today: fmtNum(ctx, now)}
		if last > 0 {
			before := val(st.Buckets[last-1])
			m.Diff = i18n.T(ctx, "ov.yesterday", fmtNum(ctx, before))
			if now > before {
				m.Diff, m.Up = i18n.T(ctx, "ov.more", fmtNum(ctx, now-before)), true
			}
		}
		if total >= 0 {
			m.Total = i18n.T(ctx, "ov.total", fmtNum(ctx, total))
		}
		m.Chart = newChart(ctx, wideBox, &st, "stats."+key, "", func(b forum.Bucket) (int, bool) { return val(b), true })
		m.Chart.Aria = i18n.T(ctx, "ov.spark", m.Name, strings.Join(said, " "))
		m.Chart.Cols[last].Label = i18n.T(ctx, "dm.today")
		return m
	}
	return []ovMetric{
		one("visitors", -1, func(b forum.Bucket) int { return b.Visit.Visitors }),
		one("users", d.Stats.Users, func(b forum.Bucket) int { return b.Users }),
		one("threads", d.Stats.Threads, func(b forum.Bucket) int { return b.Threads }),
		one("replies", max(d.Stats.Posts-d.Stats.Threads, 0), func(b forum.Bucket) int { return b.Replies }),
	}
}

// ovTodo 是一样要处理的事。
type ovTodo struct {
	Name, URL string
	N         int
	Hot       bool // 举报，红的
}

// todos 是等着管理员处理的，没有的不列。
func (d AdminData) todos(ctx context.Context, p Page) (out []ovTodo, total int) {
	for _, t := range []ovTodo{
		{Name: i18n.T(ctx, "ov.reports"), URL: "/admin/reports", N: p.OpenReports, Hot: true},
		{Name: i18n.T(ctx, "ov.review"), URL: "/admin/review", N: p.HeldOpen},
		{Name: i18n.T(ctx, "ov.orders"), URL: "/admin/plugins/shop/orders", N: d.Orders},
	} {
		if t.N > 0 && (p.Shop || t.URL != "/admin/plugins/shop/orders") {
			out, total = append(out, t), total+t.N
		}
	}
	return out, total
}

// hello 是横幅上的招呼，按站点的时间。
func (d AdminData) hello(ctx context.Context, name string) string {
	key := "ov.hi_evening"
	switch h := d.Clock.Hour(); {
	case h >= 5 && h < 12:
		key = "ov.hi_morning"
	case h >= 12 && h < 18:
		key = "ov.hi_afternoon"
	}
	return i18n.T(ctx, key, name)
}

// checks 把运行状况分成两份：要去弄一下的，和好着的、没打开的。
func (d AdminData) checks() (warn, fine []AdminCheck) {
	for _, want := range []string{"warn", "ok", "off"} {
		for _, c := range d.Checks {
			switch {
			case c.State != want:
			case want == "warn":
				warn = append(warn, c)
			default:
				fine = append(fine, c)
			}
		}
	}
	return warn, fine
}

// do 是"要留意"右边按钮上的字：只是没设的写去设置，出了问题的写去看看。
func (c AdminCheck) do() string {
	switch c.Key {
	case "images", "mail", "base":
		return "ov.go_set"
	}
	return "ov.go_see"
}

// brief 是概况上一条日志的下半句：是哪几个人、哪几个主题，理由，或者从什么改成了什么。改了好几样的只写第一样和一共几样。
func (r logRow) brief(ctx context.Context, gone map[int]bool) string {
	sep := i18n.T(ctx, "settings.comma")
	if tags := r.tags(gone); len(tags) > 0 {
		names := make([]string, len(tags))
		for i, t := range tags {
			names[i] = t.Name
		}
		return strings.Join(names, sep) // 写不下的，页面上自己省略
	}
	if why := r.why(ctx); why != "" {
		return why
	}
	ch := r.changes(ctx)
	if len(ch) == 0 {
		return r.floors()
	}
	c := ch[0]
	s := c.Name
	if len(c.Old)+len(c.New) > 0 {
		s += i18n.T(ctx, "ov.colon") + strings.Join(c.Old, sep)
		if c.Arrow {
			s += " → "
		}
		s += strings.Join(c.New, sep)
	}
	if len(ch) > 1 {
		s += " · " + i18n.T(ctx, "ov.changes", len(ch))
	}
	return s
}
