package web

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 后台的数据统计 ----

// countVisits 数今天有多少人来、打开了多少次页面（怎么数见 forum 包 visits.go）。
// 只数真的打开了一页的：接口、图片、页面里局部更新的、出错的、后台的、搜索引擎来抓的都不算。
func (s *Server) countVisits(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !byPerson(r) || strings.HasPrefix(r.URL.Path, "/static/") || r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/") {
			next.ServeHTTP(w, r)
			return
		}
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if ct, _, _ := mime.ParseMediaType(w.Header().Get("Content-Type")); rec.status != http.StatusOK || ct != "text/html" {
			return
		}
		s.svc.Visit(visitor(r))
	})
}

// byPerson 看是不是有人打开了一页：页面里局部更新的、浏览器预读的、搜索引擎来抓的都不是。
func byPerson(r *http.Request) bool {
	return r.Method == http.MethodGet && !isHTMX(r) && !strings.Contains(r.Header.Get("Sec-Purpose"), "prefetch") && !isRobot(r.UserAgent())
}

// visitor 是来的人：登录了的账号，和没登录时用来分辨的 IP 加浏览器标识（只算哈希用，不存）。
func visitor(r *http.Request) (id int, who string) {
	if u := currentUser(r.Context()); u != nil {
		id = u.ID
	}
	return id, ipKey(client(r.Context()).ip) + "\n" + r.UserAgent()
}

// see 记一次有人打开了这个主题（怎么数见 forum 包 views.go）。
func (s *Server) see(r *http.Request, t *ent.Thread) {
	if byPerson(r) && t.DeletedAt == nil {
		id, who := visitor(r)
		s.svc.See(t.ID, id, who)
	}
}

// robotMarks 是爬虫的浏览器标识里会有的。"bot" 后面要跟着符号：有个手机牌子叫 CUBOT。
var robotMarks = []string{"bot/", "bot;", "bot)", "spider", "crawl", "slurp", "headless", "http://", "https://"}

// isRobot 看浏览器标识像不像程序。浏览器都是 Mozilla/ 开头的，也不会在里面写网址。
func isRobot(ua string) bool {
	low := strings.ToLower(ua)
	return !strings.HasPrefix(low, "mozilla/") || slices.ContainsFunc(robotMarks, func(m string) bool { return strings.Contains(low, m) })
}

// SaveVisits 把数到的访问、各个主题被看过多少次写进数据库。每分钟一次，关掉之前再来一次。
func (s *Server) SaveVisits(ctx context.Context) {
	for _, save := range []func(context.Context) error{s.svc.SaveVisits, s.svc.SaveViews} {
		if err := save(ctx); err != nil && !errors.Is(err, db.ErrFrozen) && ctx.Err() == nil {
			s.log.Error("保存访问统计失败", "err", err)
		}
	}
}

func (s *Server) saveVisitsLoop(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.SaveVisits(ctx)
		}
	}
}

func (s *Server) statsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	span := r.URL.Query().Get("span")
	if !slices.Contains(forum.Spans, span) {
		span = forum.Span30Days
	}
	st, err := s.figures.get(ctx, span, func(ctx context.Context) (*forum.Statistics, error) { return s.svc.Statistics(ctx, span) })
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.StatsPage(s.page(r, i18n.T(ctx, "stats.heading")), st))
}

// activityToday 是后台概况上今天的数字，读不出来时不显示。
func (s *Server) activityToday(ctx context.Context) *forum.Totals {
	t, err := s.activity.get(ctx, struct{}{}, func(ctx context.Context) (*forum.Totals, error) {
		t, err := s.svc.ActivityToday(ctx)
		return &t, err
	})
	if err != nil {
		s.log.Warn("数今天的新帖失败", "err", err)
		return nil
	}
	return t
}
