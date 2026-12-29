package dbmove

import "time"

// progress 算复制了几成、还要多久，按行数算：各张表一行的大小差得多，但看着一直在走，也差不太远。
type progress struct {
	count map[string]int64
	total int64
	done  int64 // 已经复制完的表一共几行
	now   func() time.Time
	start time.Time
}

func newProgress(count map[string]int64, now func() time.Time) *progress {
	p := &progress{count: count, now: now}
	for _, n := range count {
		p.total += n
	}
	return p
}

func (p *progress) at(l *Live, table string, rows int64) {
	if p.start.IsZero() {
		p.start = p.now() // 前面做快照的时间不算在速度里
	}
	of := p.count[table]
	l.Table, l.Rows, l.Of = table, rows, max(of, rows)
	if p.total == 0 {
		return
	}
	n := p.done + min(rows, of)
	l.Done = float64(n) / float64(p.total)
	l.Left = 0
	if spent := p.now().Sub(p.start); spent > 3*time.Second && n > 0 {
		l.Left = time.Duration(float64(spent) * float64(p.total-n) / float64(n))
	}
}

func (p *progress) end(l *Live, table string) {
	p.done += p.count[table]
	l.Table, l.Rows, l.Of = "", 0, 0
	if p.total > 0 {
		l.Done = min(float64(p.done)/float64(p.total), 1)
	}
}
