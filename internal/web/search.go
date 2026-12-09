package web

import (
	"net/http"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// search 是搜索页 GET /search?q=&board=&in=title&page=。有搜索词时才查，按 IP 限流。
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	d := views.SearchData{
		Query:     strings.TrimSpace(q.Get("q")),
		BoardID:   atoi(q.Get("board"), 0),
		TitleOnly: q.Get("in") == "title",
		Page:      max(atoi(q.Get("page"), 1), 1),
	}
	me := currentUser(ctx)
	viewer := 0
	if me != nil {
		viewer = me.ID
	}
	var err error
	if d.Boards, err = s.svc.ViewableBoards(ctx, me); err != nil {
		s.serverError(w, r, err)
		return
	}
	status := http.StatusOK
	title := i18n.T(ctx, "search.heading")
	if d.Query != "" {
		title = d.Query + " · " + title
		if !s.allow(s.searchLimit, r) {
			status, d.Err = http.StatusTooManyRequests, i18n.T(ctx, "err.rate_limited")
		} else if d.Results, d.Terms, d.HasMore, err = s.svc.Search(ctx, forum.SearchOptions{
			Query: d.Query, BoardID: d.BoardID, TitleOnly: d.TitleOnly, Page: d.Page, Viewer: viewer,
		}); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.render(w, r, status, views.SearchPage(s.page(r, title), d))
}
