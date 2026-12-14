package forum

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// ---- 后台的数据统计 ----

// ErrSpan 表示没有这种时间范围。
var ErrSpan = errors.New("forum: unknown span")

// 数据统计能看的几种范围。每种都是十几到三十根柱子，再多就看不清了。
const (
	Span7Days    = "7d"
	Span30Days   = "30d"
	Span13Weeks  = "13w"
	Span12Months = "12m"
)

// Spans 是从短到长。
var Spans = []string{Span7Days, Span30Days, Span13Weeks, Span12Months}

// Bucket 是图上的一根柱子：[From, To) 这段时间。
type Bucket struct {
	From, To time.Time
	Open     bool // 还没过完（最后一根）

	Users, Threads, Replies int
	Visit                   DayCount // Views 是加起来的；Visitors、Members 是平均每天
	Seen                    bool     // 这段时间记过访问
}

// Totals 是一段时间加起来的，Visitors、Members 是平均每天。
type Totals struct {
	Users, Threads, Replies, Views, Visitors, Members int
}

// Statistics 是数据统计的一页。
type Statistics struct {
	Span    string
	Buckets []Bucket
	Sum     Totals
	Prev    Totals // 上一段同样长的时间，截到和现在一样的钟点
	Seen    bool   // 这段时间记过访问
	// VisitPrev 说明上一段时间每天都记了访问，能比。比的时候两边都不算最后一天：今天还没过完。
	VisitPrev          bool
	VisitNow, VisitOld Totals
	Since              string // 从哪天开始记访问
	Boards             []BoardCount
}

// BoardCount 是一个版块在这段时间里的新帖。
type BoardCount struct {
	Board            *ent.Board
	Threads, Replies int
}

// Total 是主题和回帖加起来。
func (b BoardCount) Total() int { return b.Threads + b.Replies }

// ActivityToday 是今天到现在的数字，后台概况用。
func (s *Service) ActivityToday(ctx context.Context) (Totals, error) {
	now := s.Now().In(s.loc())
	t, err := s.newBetween(ctx, midnight(now), now)
	v := s.VisitsToday()
	t.Views, t.Visitors, t.Members = v.Views, v.Visitors, v.Members
	return t, err
}

func midnight(t time.Time) time.Time { return dayAfter(t, 0) }

// dayAfter 是 t 那天过了 n 天的零点。
func dayAfter(t time.Time, n int) time.Time {
	y, m, d := t.Date()
	return moveDate(time.Date(y, m, d, 12, 0, 0, 0, t.Location()), 0, 0, n, -12)
}

// moveDate 把 t 挪几年、几个月、几天、几小时，日期按日历算。有的地方夏令时从零点跳到一点，那天没有零点，
// time 包会给出前一天的 23 点，这里往后挪到那天开始的时候。
func moveDate(t time.Time, years, months, days, hours int) time.Time {
	y, m, d := t.Date()
	want := time.Date(y+years, m+time.Month(months), d+days, 12, 0, 0, 0, t.Location())
	x := time.Date(y+years, m+time.Month(months), d+days, t.Hour()+hours, t.Minute(), t.Second(), t.Nanosecond(), t.Location())
	if x.YearDay() != want.YearDay() {
		x = x.Add(time.Hour)
	}
	return x
}

// newBetween 数 [from, to) 里新来的人、新主题和回帖（楼中楼也算），不算机器人账号和已经删掉的。
func (s *Service) newBetween(ctx context.Context, from, to time.Time) (Totals, error) {
	from, to = from.UTC(), to.UTC()
	var t Totals
	var err error
	if t.Users, err = s.db.User.Query().Where(user.CreatedAtGTE(from), user.CreatedAtLT(to), user.Bot(false)).Count(ctx); err != nil {
		return t, err
	}
	if t.Threads, err = s.db.Thread.Query().Where(thread.CreatedAtGTE(from), thread.CreatedAtLT(to), thread.DeletedAtIsNil()).Count(ctx); err != nil {
		return t, err
	}
	posts, err := s.db.Post.Query().Where(post.CreatedAtGTE(from), post.CreatedAtLT(to), post.DeletedAtIsNil(), post.FloorGT(1)).Count(ctx)
	if err != nil {
		return t, err
	}
	comments, err := s.db.Comment.Query().Where(comment.CreatedAtGTE(from), comment.CreatedAtLT(to), comment.DeletedAtIsNil()).Count(ctx)
	t.Replies = posts + comments
	return t, err
}

// buckets 把一种范围切成一根根柱子，最后一根到现在为止。back 把时间往回挪一整段，用来和上一段比。
func buckets(span string, now time.Time) (bs []Bucket, back func(time.Time) time.Time, err error) {
	day := midnight(now)
	n, step := 0, 1
	switch span {
	case Span7Days:
		n = 7
	case Span30Days:
		n = 30
	case Span13Weeks: // 每 7 天一根，最后一根到今天
		n, step = 13, 7
	case Span12Months: // 按自然月
		first := time.Date(day.Year(), day.Month(), 1, 12, 0, 0, 0, day.Location())
		for i := 11; i >= 0; i-- {
			bs = append(bs, Bucket{From: moveDate(first, 0, -i, 0, -12), To: moveDate(first, 0, 1-i, 0, -12)})
		}
		back = func(t time.Time) time.Time { return moveDate(t, -1, 0, 0, 0) }
	default:
		return nil, nil, ErrSpan
	}
	if n > 0 {
		for i := n; i > 0; i-- {
			bs = append(bs, Bucket{From: dayAfter(day, 1-i*step), To: dayAfter(day, 1+(1-i)*step)})
		}
		back = func(t time.Time) time.Time { return moveDate(t, 0, 0, -n*step, 0) }
	}
	bs[len(bs)-1].Open = true
	return bs, back, nil
}

// Statistics 数出一种范围的统计。大站要数几秒，用的人自己存一份（见 web 包）。
func (s *Service) Statistics(ctx context.Context, span string) (*Statistics, error) {
	now := s.Now().In(s.loc())
	bs, back, err := buckets(span, now)
	if err != nil {
		return nil, err
	}
	r := &Statistics{Span: span, Buckets: bs}
	from := bs[0].From
	for i := range bs {
		b := &bs[i]
		t, err := s.newBetween(ctx, b.From, b.To)
		if err != nil {
			return nil, err
		}
		b.Users, b.Threads, b.Replies = t.Users, t.Threads, t.Replies
		r.Sum.Users += t.Users
		r.Sum.Threads += t.Threads
		r.Sum.Replies += t.Replies
	}
	if r.Prev, err = s.newBetween(ctx, back(from), back(now)); err != nil {
		return nil, err
	}
	if err := s.reportVisits(ctx, r, now, back); err != nil {
		return nil, err
	}
	r.Boards, err = s.boardCounts(ctx, from.UTC())
	return r, err
}

// visitSum 把几天的访问数字合起来：打开次数加起来，人数是平均每天。从开始记的那天（since）算起，没人来的一天算 0；
// 今天还没过完，不拿来平均，不然每天早上都会被拉低，除非这一段只有今天。
func visitSum(days map[string]DayCount, since string, from, to, today time.Time) (sum DayCount, seen bool) {
	n := 0
	for d := from; d.Before(to) && !d.After(today); d = dayAfter(d, 1) {
		key := d.Format(time.DateOnly)
		if since == "" || key < since {
			continue
		}
		c := days[key]
		sum.Views += c.Views
		if d.Equal(today) && n > 0 {
			break
		}
		sum.Visitors += c.Visitors
		sum.Members += c.Members
		n++
	}
	if n > 0 {
		avg := func(v int) int { return int(math.Round(float64(v) / float64(n))) }
		sum.Visitors, sum.Members = avg(sum.Visitors), avg(sum.Members)
	}
	return sum, n > 0
}

func (s *Service) reportVisits(ctx context.Context, r *Statistics, now time.Time, back func(time.Time) time.Time) error {
	from, today := r.Buckets[0].From, midnight(now)
	days, err := s.visitDays(ctx, back(from).Format(time.DateOnly), today.Format(time.DateOnly))
	if err != nil {
		return err
	}
	if r.Since, err = s.visitsSince(ctx); err != nil {
		return err
	}
	for i := range r.Buckets {
		b := &r.Buckets[i]
		b.Visit, b.Seen = visitSum(days, r.Since, b.From, b.To, today)
		r.Seen = r.Seen || b.Seen
	}
	totals := func(c DayCount) Totals { return Totals{Views: c.Views, Visitors: c.Visitors, Members: c.Members} }
	all, _ := visitSum(days, r.Since, from, dayAfter(today, 1), today)
	r.Sum.Views, r.Sum.Visitors, r.Sum.Members = all.Views, all.Visitors, all.Members
	// 从上一段的第一天起就在记，才能比。
	if r.Since != "" && r.Since <= back(from).Format(time.DateOnly) {
		cur, _ := visitSum(days, r.Since, from, today, today)
		old, _ := visitSum(days, r.Since, back(from), back(today), today)
		r.VisitPrev, r.VisitNow, r.VisitOld = true, totals(cur), totals(old)
	}
	return nil
}

// boardCounts 是从 from 到现在每个版块的新主题和回帖，多的在前，一个都没有的不列。
func (s *Service) boardCounts(ctx context.Context, from time.Time) ([]BoardCount, error) {
	type row struct {
		BoardID int `json:"board_id"`
		N       int `json:"n"`
	}
	var threads, posts, comments []row
	pick := func(sel *entsql.Selector, t *entsql.SelectTable) {
		sel.Select(t.C(thread.FieldBoardID), entsql.As(entsql.Count("*"), "n")).GroupBy(t.C(thread.FieldBoardID))
	}
	if err := s.db.Thread.Query().Where(thread.CreatedAtGTE(from), thread.DeletedAtIsNil()).
		GroupBy(thread.FieldBoardID).Aggregate(ent.As(ent.Count(), "n")).Scan(ctx, &threads); err != nil {
		return nil, err
	}
	if err := s.db.Post.Query().Where(post.CreatedAtGTE(from), post.DeletedAtIsNil(), post.FloorGT(1)).Modify(func(sel *entsql.Selector) {
		t := entsql.Table(thread.Table)
		sel.Join(t).On(sel.C(post.FieldThreadID), t.C(thread.FieldID))
		pick(sel, t)
	}).Scan(ctx, &posts); err != nil {
		return nil, err
	}
	if err := s.db.Comment.Query().Where(comment.CreatedAtGTE(from), comment.DeletedAtIsNil()).Modify(func(sel *entsql.Selector) {
		p, t := entsql.Table(post.Table), entsql.Table(thread.Table)
		sel.Join(p).On(sel.C(comment.FieldPostID), p.C(post.FieldID)).Join(t).On(p.C(post.FieldThreadID), t.C(thread.FieldID))
		pick(sel, t)
	}).Scan(ctx, &comments); err != nil {
		return nil, err
	}
	by := map[int]*BoardCount{}
	at := func(id int) *BoardCount {
		if by[id] == nil {
			by[id] = &BoardCount{}
		}
		return by[id]
	}
	for _, r := range threads {
		at(r.BoardID).Threads = r.N
	}
	for _, r := range slices.Concat(posts, comments) {
		at(r.BoardID).Replies += r.N
	}
	bs, err := s.db.Board.Query().Order(ent.Asc(board.FieldID)).All(ctx)
	if err != nil {
		return nil, err
	}
	var out []BoardCount
	for _, b := range bs {
		if c := by[b.ID]; c != nil {
			c.Board = b
			out = append(out, *c)
		}
	}
	slices.SortStableFunc(out, func(a, b BoardCount) int { return cmp.Compare(b.Total(), a.Total()) })
	return out, nil
}
