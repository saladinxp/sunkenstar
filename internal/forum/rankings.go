package forum

import (
	"context"
	"sort"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/post"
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
		Where(post.CreatedAtGTE(since), post.FloorGT(1), post.DeletedAtIsNil(), post.HasThreadWith(append(outside(hidden), thread.DeletedAtIsNil())...)).
		GroupBy(post.FieldThreadID).Aggregate(ent.Count()).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	ids := make([]int, len(rows))
	count := make(map[int]int, len(rows))
	for i, r := range rows {
		ids[i] = r.ThreadID
		count[r.ThreadID] = r.Count
	}
	// 回复数一样时要按最后回复时间排，主题都读出来再挑（一段时间里有人回的主题不会太多）。
	ts, err := s.db.Thread.Query().Where(thread.IDIn(ids...)).WithBoard().WithAuthor().All(ctx)
	if err != nil {
		return nil, err
	}
	sort.Slice(ts, func(i, j int) bool {
		a, b := ts[i], ts[j]
		if count[a.ID] != count[b.ID] {
			return count[a.ID] > count[b.ID]
		}
		if !a.LastPostAt.Equal(b.LastPostAt) {
			return a.LastPostAt.After(b.LastPostAt)
		}
		return a.ID > b.ID
	})
	if len(ts) > limit {
		ts = ts[:limit]
	}
	out := make([]HotEntry, len(ts))
	for i, t := range ts {
		out[i] = HotEntry{Thread: t, Replies: count[t.ID]}
	}
	return out, nil
}

// expertsSince 是从 day 那天起经验涨得最多的人（删帖扣回的也算进去，涨了 0 或者倒扣的不上榜）。
func (s *Service) expertsSince(ctx context.Context, day string, limit int) ([]ExpertEntry, error) {
	var rows []struct {
		UserID int `json:"user_id"`
		Sum    int `json:"sum"`
	}
	if err := s.db.ExpLog.Query().Where(explog.DayGTE(day)).
		GroupBy(explog.FieldUserID).Aggregate(ent.Sum(explog.FieldAmount)).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	var ids []int
	sum := map[int]int{}
	for _, r := range rows {
		if r.Sum > 0 {
			ids = append(ids, r.UserID)
			sum[r.UserID] = r.Sum
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	sort.Slice(ids, func(i, j int) bool {
		if sum[ids[i]] != sum[ids[j]] {
			return sum[ids[i]] > sum[ids[j]]
		}
		return ids[i] < ids[j]
	})
	if len(ids) > limit {
		ids = ids[:limit]
	}
	us, err := s.db.User.Query().Where(user.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int]*ent.User, len(us))
	for _, u := range us {
		byID[u.ID] = u
	}
	out := make([]ExpertEntry, 0, len(ids))
	for _, id := range ids {
		if u := byID[id]; u != nil {
			out = append(out, ExpertEntry{User: u, Exp: sum[id]})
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
	rs, err := s.db.Reaction.Query().
		Where(reaction.CreatedAtGTE(since)).
		Select(reaction.FieldPostID, reaction.FieldUserID, reaction.FieldCreatedAt).
		All(ctx)
	if err != nil || len(rs) == 0 {
		return nil, err
	}
	seen := map[int]bool{}
	var ids []int
	for _, r := range rs {
		if !seen[r.PostID] {
			seen[r.PostID] = true
			ids = append(ids, r.PostID)
		}
	}
	ps, err := s.db.Post.Query().
		Where(post.IDIn(ids...), post.DeletedAtIsNil(), post.HasThreadWith(append(outside(hidden), thread.DeletedAtIsNil())...)).
		WithAuthor().WithThread().
		All(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int]*ent.Post, len(ps))
	for _, p := range ps {
		byID[p.ID] = p
	}
	count := map[int]int{}
	first := map[int]time.Time{}
	for _, r := range rs {
		p := byID[r.PostID]
		if p == nil || p.AuthorID == r.UserID {
			continue
		}
		count[p.ID]++
		if t, ok := first[p.ID]; !ok || r.CreatedAt.Before(t) {
			first[p.ID] = r.CreatedAt
		}
	}
	out := make([]BestPost, 0, len(count))
	for id, n := range count {
		out = append(out, BestPost{Post: byID[id], Reactions: n})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Reactions != b.Reactions {
			return a.Reactions > b.Reactions
		}
		if fa, fb := first[a.Post.ID], first[b.Post.ID]; !fa.Equal(fb) {
			return fa.Before(fb)
		}
		return a.Post.ID < b.Post.ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// TodayBest 是首页的"今日最佳"：最近 24 小时里收到别人回应最多的一层楼，没有时返回 nil。
func (s *Service) TodayBest(ctx context.Context) (*BestPost, error) {
	best, err := s.BestSince(ctx, s.Now().Add(-24*time.Hour), 1)
	if err != nil || len(best) == 0 {
		return nil, err
	}
	return &best[0], nil
}
