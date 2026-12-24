package forum

import (
	"context"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/reaction"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
)

// 排行榜：今日、本周、本月三个榜，按站点时区的自然日、自然周（周一开始）、自然月算，到点清零重来。
// 每个榜三张：热帖（这段时间新回复最多的主题）、达人（这段时间经验涨得最多的人）、
// 最佳楼层（这段时间收到别人回应最多的楼层）。首页的"今日最佳"是最近 24 小时里的最佳楼层。

// Period 是排行榜的时间段。
type Period string

const (
	PeriodDay   Period = "day"
	PeriodWeek  Period = "week"
	PeriodMonth Period = "month"
)

// Periods 是排行榜上标签的顺序。
var Periods = []Period{PeriodDay, PeriodWeek, PeriodMonth}

// ParsePeriod 把地址里的 period 转成 Period，不认识的当作本周。
func ParsePeriod(s string) Period {
	switch Period(s) {
	case PeriodDay, PeriodMonth:
		return Period(s)
	}
	return PeriodWeek
}

// 每张榜列几个。
const (
	RankHot     = 10
	RankExperts = 10
	RankBest    = 5
)

// PeriodStart 是这个时间段从什么时候开始算（站点时区的零点）。
func (s *Service) PeriodStart(p Period) time.Time {
	now := s.Now().In(s.loc())
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch p {
	case PeriodDay:
		return day
	case PeriodMonth:
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	}
	back := (int(day.Weekday()) + 6) % 7 // 周一是 0
	return day.AddDate(0, 0, -back)
}

// HotEntry 是热帖榜上的一行：主题（带版块和作者），这段时间新添了几条回复。
type HotEntry struct {
	Thread  *ent.Thread
	Replies int
}

// ExpertEntry 是达人榜上的一行：这段时间涨了多少经验。
type ExpertEntry struct {
	User *ent.User
	Exp  int
}

// BestPost 是最佳楼层：楼层（带主题和作者），这段时间收到了几个别人点的回应。
type BestPost struct {
	Post      *ent.Post
	Reactions int
	Days      int // 首页的今日最佳用：是最近几天里最好的
}

// Rankings 是一个时间段的排行榜。
type Rankings struct {
	Period  Period
	Since   time.Time
	Hot     []HotEntry
	Experts []ExpertEntry
	Best    []BestPost
}

// Rankings 算一个时间段的三张榜。榜对谁都是同一份，热帖和最佳楼层只算谁都能看的版块。
func (s *Service) Rankings(ctx context.Context, p Period) (*Rankings, error) {
	since := s.PeriodStart(p)
	r := &Rankings{Period: p, Since: since}
	var err error
	if r.Hot, err = s.hotSince(ctx, since, RankHot); err != nil {
		return nil, err
	}
	if r.Experts, err = s.expertsSince(ctx, s.day(since), RankExperts); err != nil {
		return nil, err
	}
	if r.Best, err = s.BestSince(ctx, since, RankBest); err != nil {
		return nil, err
	}
	return r, nil
}

// 三张榜都在数据库里数好、排好，只取前几名：一段时间里有人回的主题、有人点回应的楼层可能有几万个，
// 不把它们的编号读出来再放进 IN 里查（一条语句的参数有上限，SQLite 32766 个，PostgreSQL 65535 个）。

// openThreads 把查询连到主题表上，只留没删的主题、不在 hidden 这些版块里的。threadID 是查询里主题编号那一列。
func openThreads(sel *entsql.Selector, threadID string, hidden []int) *entsql.SelectTable {
	t := entsql.Table(thread.Table)
	sel.Join(t).On(threadID, t.C(thread.FieldID))
	sel.Where(entsql.IsNull(t.C(thread.FieldDeletedAt)))
	if len(hidden) > 0 {
		ids := make([]any, len(hidden))
		for i, id := range hidden {
			ids[i] = id
		}
		sel.Where(entsql.NotIn(t.C(thread.FieldBoardID), ids...))
	}
	return t
}

// hotSince 是 since 以后新回复最多的主题（没删的回复、没删的主题），一样多时最近有人回的在前。
func (s *Service) hotSince(ctx context.Context, since time.Time, limit int) ([]HotEntry, error) {
	hidden, err := s.hiddenFrom(ctx, 0)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ThreadID int `json:"thread_id"`
		Count    int `json:"count"`
	}
	if err := s.db.Post.Query().
		Where(post.CreatedAtGTE(since), post.FloorGT(1), post.DeletedAtIsNil(), func(sel *entsql.Selector) {
			t := openThreads(sel, sel.C(post.FieldThreadID), hidden)
			sel.OrderExpr(entsql.Expr("COUNT(*) DESC"), entsql.Expr("MAX("+t.C(thread.FieldLastPostAt)+") DESC"), entsql.Expr(sel.C(post.FieldThreadID)+" DESC"))
		}).
		Limit(limit).
		GroupBy(post.FieldThreadID).Aggregate(ent.Count()).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	ids := make([]int, len(rows))
	for i, r := range rows {
		ids[i] = r.ThreadID
	}
	ts, err := s.db.Thread.Query().Where(thread.IDIn(ids...)).WithBoard().WithAuthor().All(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int]*ent.Thread, len(ts))
	for _, t := range ts {
		byID[t.ID] = t
	}
	out := make([]HotEntry, 0, len(rows))
	for _, r := range rows {
		if t := byID[r.ThreadID]; t != nil {
			out = append(out, HotEntry{Thread: t, Replies: r.Count})
		}
	}
	return out, nil
}

// expertsSince 是从 day 那天起经验涨得最多的人（删帖扣回的也算进去，涨了 0 或者倒扣的不上榜）。
func (s *Service) expertsSince(ctx context.Context, day string, limit int) ([]ExpertEntry, error) {
	var rows []struct {
		UserID int `json:"user_id"`
		Sum    int `json:"sum"`
	}
	if err := s.db.ExpLog.Query().
		Where(explog.DayGTE(day), func(sel *entsql.Selector) {
			sum := "SUM(" + sel.C(explog.FieldAmount) + ")"
			sel.Having(entsql.ExprP(sum + " > 0"))
			sel.OrderExpr(entsql.Expr(sum+" DESC"), entsql.Expr(sel.C(explog.FieldUserID)))
		}).
		Limit(limit).
		GroupBy(explog.FieldUserID).Aggregate(ent.Sum(explog.FieldAmount)).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	ids := make([]int, len(rows))
	for i, r := range rows {
		ids[i] = r.UserID
	}
	us, err := s.db.User.Query().Where(user.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int]*ent.User, len(us))
	for _, u := range us {
		byID[u.ID] = u
	}
	out := make([]ExpertEntry, 0, len(rows))
	for _, r := range rows {
		if u := byID[r.UserID]; u != nil {
			out = append(out, ExpertEntry{User: u, Exp: r.Sum})
		}
	}
	return out, nil
}

// BestSince 是 since 以后收到别人回应最多的楼层（自己点的不算，删了的楼层和主题不算），
// 一样多时先收到的在前。
func (s *Service) BestSince(ctx context.Context, since time.Time, limit int) ([]BestPost, error) {
	hidden, err := s.hiddenFrom(ctx, 0)
	if err != nil {
		return nil, err
	}
	// 先只看回应表，挑出点得最多的一批，再连到楼层和主题上细数。一个月里被点过的楼层可能有几十万个，
	// 都连过去的话，几千万层楼的站要把楼层表整个翻一遍，十几秒。
	var top []postCount
	if err := s.db.Reaction.Query().
		Where(reaction.CreatedAtGTE(since), func(sel *entsql.Selector) {
			mostFirst(sel)
		}).
		Limit(bestPick).
		GroupBy(reaction.FieldPostID).Aggregate(ent.Count()).Scan(ctx, &top); err != nil || len(top) == 0 {
		return nil, err
	}
	picked, all := make([]int, len(top)), make(map[int]int, len(top))
	for i, x := range top {
		picked[i], all[x.PostID] = x.PostID, x.Count
	}
	rows, err := s.countBest(ctx, since, limit, hidden, reaction.PostIDIn(picked...))
	if err != nil {
		return nil, err
	}
	// 会不会漏：细数时去掉自己点的、删了的，名次只会往后掉，没挑进来的不会跑到挑进来的最后一个前面。
	// 所以够数、而且榜上最后一个还在那一个前面（比它多，或者一个都没去掉、名次没动过）就不会漏。
	// 不然老老实实全数一遍，很少走到这里。
	if len(top) == bestPick {
		sure := len(rows) == limit
		if sure {
			last := rows[limit-1]
			sure = last.Count > top[len(top)-1].Count || last.Count == all[last.PostID]
		}
		if !sure {
			if rows, err = s.countBest(ctx, since, limit, hidden); err != nil {
				return nil, err
			}
		}
	}
	ids := make([]int, len(rows))
	for i, r := range rows {
		ids[i] = r.PostID
	}
	ps, err := s.db.Post.Query().Where(post.IDIn(ids...)).WithAuthor().WithThread().All(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int]*ent.Post, len(ps))
	for _, p := range ps {
		byID[p.ID] = p
	}
	out := make([]BestPost, 0, len(rows))
	for _, r := range rows {
		if p := byID[r.PostID]; p != nil {
			out = append(out, BestPost{Post: p, Reactions: r.Count})
		}
	}
	return out, nil
}

// bestPick 是最佳楼层先挑多少个出来细数。
var bestPick = 200 // 测试里会改小

type postCount struct {
	PostID int `json:"post_id"`
	Count  int `json:"count"`
}

// mostFirst 让回应多的在前，一样多的先收到的在前。
func mostFirst(sel *entsql.Selector) {
	sel.OrderExpr(entsql.Expr("COUNT(*) DESC"), entsql.Expr("MIN("+sel.C(reaction.FieldCreatedAt)+")"), entsql.Expr(sel.C(reaction.FieldPostID)))
}

// countBest 数 since 以后每层楼收到几个别人点的回应，最多的在前。only 是只数哪些。
func (s *Service) countBest(ctx context.Context, since time.Time, limit int, hidden []int, only ...predicate.Reaction) (rows []postCount, err error) {
	err = s.db.Reaction.Query().Where(only...).
		Where(reaction.CreatedAtGTE(since), func(sel *entsql.Selector) {
			p := entsql.Table(post.Table)
			sel.Join(p).On(sel.C(reaction.FieldPostID), p.C(post.FieldID))
			openThreads(sel, p.C(post.FieldThreadID), hidden)
			sel.Where(entsql.IsNull(p.C(post.FieldDeletedAt))).
				Where(entsql.ColumnsNEQ(p.C(post.FieldAuthorID), sel.C(reaction.FieldUserID)))
			mostFirst(sel)
		}).
		Limit(limit).
		GroupBy(reaction.FieldPostID).Aggregate(ent.Count()).Scan(ctx, &rows)
	return rows, err
}

// bestDays 是首页的今日最佳往前找几天：人少的站一天里常常没人点回应，往前找，找到了就停。
var bestDays = []int{1, 7, 30}

// TodayBest 是首页的"今日最佳"：最近 24 小时里收到别人回应最多的一层楼。24 小时里没有就看最近一周、
// 一个月的（Days 写着是几天的），都没有时返回 nil。
func (s *Service) TodayBest(ctx context.Context) (*BestPost, error) {
	for _, days := range bestDays {
		best, err := s.BestSince(ctx, s.Now().Add(-time.Duration(days)*24*time.Hour), 1)
		if err != nil {
			return nil, err
		}
		if len(best) > 0 {
			best[0].Days = days
			return &best[0], nil
		}
	}
	return nil, nil
}
