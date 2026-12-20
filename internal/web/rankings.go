package web

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 排行榜和每日话题 ----

// rankKey 是哪个时间段的排行榜。since 是这段时间从哪一刻开始：过了零点（或者周一、一号）就换了一份。
type rankKey struct {
	period forum.Period
	since  int64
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

// cachedRankings 是某个时间段的排行榜。
func (s *Server) cachedRankings(ctx context.Context, p forum.Period) (*forum.Rankings, error) {
	return s.ranks.get(ctx, rankKey{p, s.svc.PeriodStart(p).Unix()}, func(ctx context.Context) (*forum.Rankings, error) {
		return s.svc.Rankings(ctx, p)
	})
}

// cachedToday 是首页顶上的"今日看点"：今天的话题（带今天的几个话题帖）、最近 24 小时的最佳楼层和今日沉星。
// 三样都没有时返回 nil，首页不显示这一块。过了零点马上换成新的一天。
func (s *Server) cachedToday(ctx context.Context) (*views.TodayData, error) {
	return s.today.get(ctx, s.svc.PeriodStart(forum.PeriodDay).Unix(), s.loadToday)
}

func (s *Server) loadToday(ctx context.Context) (*views.TodayData, error) {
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
	if d.Best, err = s.best.get(ctx, struct{}{}, s.svc.TodayBest); err != nil {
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
	return d, nil
}

// forgetToday 让"今日看点"下次重算：改了话题、有人发了话题帖时，回首页马上就能看到。
func (s *Server) forgetToday() { s.today.forget() }

// forgetShared 让对谁都一样的几份缓存下次重算：版块的权限改了、主题换了版块时，
// 不是谁都能看的主题马上从首页、排行榜、今日看点、本周热议里消失，社区数字也跟着变。
func (s *Server) forgetShared() {
	s.forgetLists()
	s.stats.forget()
	s.sitemaps.forget()
	s.helped.forget()
	s.forgetGuest()
}

// forgetLists 只让列着标题的那几份下次重算：作者删了自己的主题时用。社区数字要数全表，
// 普通会员反复发了又删也能让它一直重算，晚一分钟变就行。
func (s *Server) forgetLists() {
	s.best.forget() // 要在 today 前面：today 里带着它
	s.today.forget()
	s.ranks.forget()
	s.hot.forget()
	s.more.forget()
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
		s.renderFront(w, r, http.StatusUnprocessableEntity, func(d *views.FrontData) {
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
	http.Redirect(w, r, "/admin/front#topics", http.StatusSeeOther)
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
