package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/a-h/templ"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/web/views"
)

// checkin 是每日签到 POST /checkin。页头的按钮用 HTMX 提交，回一条几秒后自己消失的提示；
// 潮汐风格侧栏的签到卡也用 HTMX 提交，回一张新的卡，顺便拿掉页头的按钮。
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
	if !isHTMX(r) {
		redirect(w, r, "/u/"+url.PathEscape(me.Username)+"#checkin")
		return
	}
	errKey := checkinErrKey(err)
	st, can := s.svc.CheckinStateOf(me), s.svc.CanCheckin(me)
	if r.Header.Get("HX-Target") == "tide-checkin" {
		note := views.CheckinNote{Done: err == nil, Result: res, ErrKey: errKey}
		s.render(w, r, http.StatusOK, templ.Join(views.TideCheckin(me, st, can, note, false), views.CheckinSlotGone()))
		return
	}
	toast := views.CheckinToast(res, errKey)
	if s.skinOf(r) == "tide" && s.fromListPage(r) {
		// 页头签到时侧栏的卡也跟着变（不带刚签到的提示，页头已经有了）。
		toast = templ.Join(toast, views.TideCheckin(me, st, can, views.CheckinNote{}, true))
	}
	s.render(w, r, http.StatusOK, toast)
}

// fromListPage 表示 HTMX 请求是从首页或者版块页发出来的（潮汐风格这两页的侧栏有签到卡）。
func (s *Server) fromListPage(r *http.Request) bool {
	u, err := url.Parse(r.Header.Get("HX-Current-URL"))
	if err != nil {
		return false
	}
	p := strings.TrimPrefix(u.Path, s.base) // 装在子路径下时，浏览器地址栏里带着前缀
	return p == "" && s.base != "" || p == "/" || strings.HasPrefix(p, "/b/")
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
