package web

import (
	"net/http"

	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// notifications 是"我的通知"页。打开这一页不会把通知标为已读：点进楼层、或者点"全部标为已读"才算。
func (s *Server) notifications(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	q := r.URL.Query()
	d := views.NotificationsData{Page: min(max(atoi(q.Get("page"), 1), 1), 10000), Unread: q.Get("filter") == "unread"}
	list := s.svc.Notifications
	if d.Unread {
		list = s.svc.UnreadNotifications
	}
	var err error
	if d.Items, d.HasMore, err = list(ctx, u.ID, d.Page); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.NotificationsPage(s.page(r, i18n.T(ctx, "notif.heading")), d))
}

// readAllNotifications 把通知全部标为已读。
func (s *Server) readAllNotifications(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if _, err := s.svc.MarkAllRead(ctx, currentUser(ctx).ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	redirect(w, r, "/notifications")
}

// bell 是页头铃铛的片段，htmx 定时来取。没登录（比如会话过期）时返回 204，页面上的铃铛不变。
func (s *Server) bell(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	if u == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	n, err := s.svc.UnreadCount(ctx, u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, views.Bell(n))
}
