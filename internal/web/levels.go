package web

import (
	"errors"
	"net/http"
	"net/url"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/web/views"
)

// checkin 是每日签到 POST /checkin。页头的按钮用 HTMX 提交，回一条几秒后自己消失的提示；
// 没开 JS 时跳到自己的主页，那里显示签到情况。
func (s *Server) checkin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	me := currentUser(ctx)
	res, err := s.svc.Checkin(ctx, me)
	known := err == nil || errors.Is(err, forum.ErrCheckedIn) || errors.Is(err, forum.ErrMuted)
	if !known {
		s.handleErr(w, r, err)
		return
	}
	if isHTMX(r) {
		s.render(w, r, http.StatusOK, views.CheckinToast(res, checkinErrKey(err)))
		return
	}
	redirect(w, r, "/u/"+url.PathEscape(me.Username)+"#checkin")
}

func checkinErrKey(err error) string {
	switch {
	case errors.Is(err, forum.ErrCheckedIn):
		return "checkin.already"
	case errors.Is(err, forum.ErrMuted):
		return "checkin.muted"
	}
	return ""
}

// setTitle 改头衔 POST /u/{name}/title：本人（到了等级）或者管理员。
func (s *Server) setTitle(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	me := currentUser(ctx)
	_, err = s.svc.SetTitle(ctx, me, u.ID, r.PostFormValue("title"))
	var fe forum.FormError
	if errors.As(err, &fe) {
		d, err := s.userData(r, u)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.TitleErr, d.TitleValue = fe["title"], r.PostFormValue("title")
		s.render(w, r, http.StatusUnprocessableEntity, views.UserPage(s.page(r, u.Username), d))
		return
	}
	if errors.Is(err, forum.ErrTitle) {
		s.errorPage(w, r, http.StatusForbidden)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	anchor := "#checkin"
	if me.ID != u.ID {
		anchor = "#ban"
	}
	redirect(w, r, "/u/"+url.PathEscape(u.Username)+anchor)
}
