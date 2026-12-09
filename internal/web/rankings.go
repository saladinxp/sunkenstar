package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 排行榜和每日话题 ----

// rankTTL 是排行榜和"今日看点"缓存多久：和社区数字一样一分钟算一次。
const rankTTL = time.Minute

type rankCache struct {
	r  *forum.Rankings
	at time.Time
}

type todayCache struct {
	d     *views.TodayData
	at    time.Time
	start time.Time // 算的时候"今天"从哪儿开始，过了零点就重算
}

func (s *Server) top(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := forum.ParsePeriod(r.URL.Query().Get("period"))
	rk, err := s.cachedRankings(ctx, p)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	sunk, err := s.svc.RecentSalvaged(ctx, forum.RecentSalvages)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	pg := s.page(r, i18n.T(ctx, "top.title"))
	pg.Canonical = "/top"
	if p != forum.PeriodWeek {
		pg.Canonical += "?period=" + string(p)
	}
	s.render(w, r, http.StatusOK, views.TopPage(pg, views.TopData{R: rk, Sunk: sunk}))
}

// cachedRankings 是某个时间段的排行榜。过了零点（或者周一、一号）时间段换了，缓存跟着作废。
func (s *Server) cachedRankings(ctx context.Context, p forum.Period) (*forum.Rankings, error) {
	s.rankMu.Lock()
	defer s.rankMu.Unlock()
	if c, ok := s.ranks[p]; ok && time.Since(c.at) < rankTTL && c.r.Since.Equal(s.svc.PeriodStart(p)) {
		return c.r, nil
	}
	rk, err := s.svc.Rankings(ctx, p)
	if err != nil {
		return nil, err
	}
	if s.ranks == nil {
		s.ranks = map[forum.Period]rankCache{}
	}
	s.ranks[p] = rankCache{r: rk, at: time.Now()}
	return rk, nil
}

// cachedToday 是首页顶上的"今日看点"：今天的话题（带今天的几个话题帖）、最近 24 小时的最佳楼层和今日沉星。
// 三样都没有时返回 nil，首页不显示这一块。
func (s *Server) cachedToday(ctx context.Context) (*views.TodayData, error) {
	s.todayMu.Lock()
	defer s.todayMu.Unlock()
	start := s.svc.PeriodStart(forum.PeriodDay)
	if c := s.today; !c.at.IsZero() && time.Since(c.at) < rankTTL && c.start.Equal(start) {
		return c.d, nil
	}
	d := &views.TodayData{}
	var err error
	if d.Topic, d.HasTopic, err = s.svc.TodayTopic(ctx); err != nil {
		return nil, err
	}
	if d.HasTopic {
		if d.Threads, d.Count, err = s.svc.TopicThreads(ctx, d.Topic.Day, forum.TopicThreads); err != nil {
			return nil, err
		}
	}
	if d.Best, err = s.svc.TodayBest(ctx); err != nil {
		return nil, err
	}
	// 今日沉星当天第一次打开首页时才挑（要写数据库）；出错时只是不显示这一张，话题和最佳楼层照常。
	if d.Sunk, err = s.svc.TodaySalvage(ctx); err != nil {
		s.log.Warn("挑今日沉星失败", "err", err)
		d.Sunk = nil
	}
	if !d.HasTopic && d.Best == nil && d.Sunk == nil {
		d = nil
	}
	s.today = todayCache{d: d, at: time.Now(), start: start}
	return d, nil
}

// forgetToday 让"今日看点"下次重算：改了话题、有人发了话题帖时，回首页马上就能看到。
func (s *Server) forgetToday() {
	s.todayMu.Lock()
	s.today = todayCache{}
	s.todayMu.Unlock()
}

// forgetShared 让对谁都一样的几份缓存下次重算：版块的权限改了、主题换了版块时，
// 不是谁都能看的主题马上从排行榜、今日看点、本周热议里消失，社区数字也跟着变。
func (s *Server) forgetShared() {
	s.forgetToday()
	s.rankMu.Lock()
	s.ranks = nil
	s.rankMu.Unlock()
	s.hotMu.Lock()
	s.hot, s.hotAt = nil, time.Time{}
	s.hotMu.Unlock()
	s.statsMu.Lock()
	s.stats = nil
	s.statsMu.Unlock()
}

// topicForForm 是发帖页带着的话题：只认今天的，别的（过了零点、乱填的）当作没有。
func (s *Server) topicForForm(ctx context.Context, day string) (forum.Topic, bool) {
	if day == "" {
		return forum.Topic{}, false
	}
	t, ok, err := s.svc.TodayTopic(ctx)
	if err != nil {
		s.log.Warn("读今日话题失败", "err", err)
		return forum.Topic{}, false
	}
	if !ok || t.Day != day {
		return forum.Topic{}, false
	}
	return t, true
}

// topicsSave 保存后台"每日话题"：一行一个。
func (s *Server) topicsSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	text := r.PostFormValue("topics")
	topics := forum.TopicLines(text)
	err := s.svc.SetDailyTopics(ctx, u, topics)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.AdminData) {
			d.Topics.Text, d.Topics.Errors = text, fe
		})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetToday()
	s.log.Info("管理员改了每日话题", "user", u.Username, "count", len(topics))
	http.Redirect(w, r, "/admin#topics", http.StatusSeeOther)
}

// topicsForm 是后台"每日话题"区块的初始内容。
func (s *Server) topicsForm(ctx context.Context) views.TopicsForm {
	var f views.TopicsForm
	ts, err := s.svc.DailyTopics(ctx)
	if err != nil {
		s.log.Error("读每日话题失败", "err", err)
		return f
	}
	f.Text, f.Count = strings.Join(ts, "\n"), len(ts)
	if f.Today, f.HasToday, err = s.svc.TodayTopic(ctx); err != nil {
		s.log.Error("读今日话题失败", "err", err)
	}
	return f
}
