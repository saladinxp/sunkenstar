package web

import (
	"errors"
	"net/http"

	"sunkenstar/internal/db"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// notifications 是"我的通知"页。打开这一页不会把通知标为已读：点进楼层、或者点"全部标为已读"才算。
// 新勋章、应用和站长发来的不一样：第一页顶上列出来，打开就算看过了（铃铛上的数字随之减掉）。
func (s *Server) notifications(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	q := r.URL.Query()
	d := views.NotificationsData{Page: min(max(atoi(q.Get("page"), 1), 1), 10000), Unread: q.Get("filter") == "unread", Me: u.Username, Loc: s.svc.Zone()}
	list := s.svc.Notifications
	if d.Unread {
		list = s.svc.UnreadNotifications
	}
	var err error
	if d.Items, d.HasMore, err = list(ctx, u.ID, d.Page); err != nil {
		s.serverError(w, r, err)
		return
	}
	if on, err := s.svc.PushOn(ctx); err != nil {
		s.serverError(w, r, err)
		return
	} else if on {
		n, err := s.svc.CountPush(ctx, u.ID)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Push = n == 0
	}
	if !d.Unread {
		if d.SiteOld, err = s.svc.SeenSiteNotes(ctx, u.ID, d.Page, d.Items, d.HasMore); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if d.Page == 1 {
		app, err := s.svc.VIPNoteApp(ctx, u)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.VIP = views.VIPNoteText(ctx, u, app)
		if err := s.svc.MarkVIPSeen(ctx, u); err != nil && !errors.Is(err, db.ErrFrozen) {
			s.serverError(w, r, err)
			return
		}
		bs, err := s.svc.RecentBadges(ctx, u.ID, newBadgesMax)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		for _, b := range bs {
			if !d.Unread || !b.Seen {
				d.Badges = append(d.Badges, b)
			}
		}
		// 正在切换服务器（写入冻结）时记不下"看过了"，不影响看通知。
		if _, err := s.svc.MarkBadgesSeen(ctx, u.ID); err != nil && !errors.Is(err, db.ErrFrozen) {
			s.serverError(w, r, err)
			return
		}
		if d.Apps, err = s.svc.AppNotesOf(ctx, u.ID, d.Unread); err != nil {
			s.serverError(w, r, err)
			return
		}
		if err := s.svc.MarkAppNotesRead(ctx, u.ID); err != nil && !errors.Is(err, db.ErrFrozen) {
			s.serverError(w, r, err)
			return
		}
		if d.Site, err = s.svc.FreshSiteNotes(ctx, u.ID); err != nil {
			s.serverError(w, r, err)
			return
		}
		if err := s.svc.MarkSiteNotesRead(ctx, u.ID); err != nil && !errors.Is(err, db.ErrFrozen) {
			s.serverError(w, r, err)
			return
		}
		if d.Orders, err = s.svc.UnseenShopOrders(ctx, u.ID); err != nil {
			s.serverError(w, r, err)
			return
		}
		if err := s.svc.MarkShopSeen(ctx, u.ID); err != nil && !errors.Is(err, db.ErrFrozen) {
			s.serverError(w, r, err)
			return
		}
	}
	s.render(w, r, http.StatusOK, views.NotificationsPage(s.page(r, i18n.T(ctx, "notif.heading")), d))
}

// newBadgesMax 是通知页顶上最多列几枚新勋章。
const newBadgesMax = 6

// readAllNotifications 把通知全部标为已读。
func (s *Server) readAllNotifications(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if _, err := s.svc.MarkAllRead(ctx, currentUser(ctx).ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := s.svc.MarkAppNotesRead(ctx, currentUser(ctx).ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := s.svc.MarkSiteNotesRead(ctx, currentUser(ctx).ID); err != nil {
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
	n, err := s.svc.BellCount(ctx, u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, views.Bell(n))
}
