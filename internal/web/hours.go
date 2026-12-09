package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 发言时段（见 forum 包 hours.go）：后台"发言时段"页设全站的，修改版块时设那个版块自己的。
// 休息时间里回复框换成一句说明，发帖页的版块选不了；写着的时候到点了，提交时回 403，写的东西留着。

// viewerHours 给帖子页填上：看的人现在为什么不能回帖，能不能编辑，是不是马上要休息了。
func (s *Server) viewerHours(v *views.Viewer, b *ent.Board, site forum.HoursSettings) {
	v.Denied = s.svc.ReplyDenied(v.User, b, site)
	v.Resting = s.svc.EditDenied(v.User, b, site) != nil
	v.RestAt, v.RestIn = s.svc.RestingAt(v.User, b, site)
}

// readWeek 读表单里的七天：day_0_on、day_0_from、day_0_to，0 是星期日。
func readWeek(r *http.Request) forum.WeekInput {
	var in forum.WeekInput
	for i := range in {
		k := "day_" + strconv.Itoa(i)
		in[i] = forum.DayInput{On: r.PostFormValue(k+"_on") == "1", From: r.PostFormValue(k + "_from"), To: r.PostFormValue(k + "_to")}
	}
	return in
}

func (s *Server) hoursAdmin(w http.ResponseWriter, r *http.Request) {
	h, err := s.svc.HoursSettings(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.renderHoursAdmin(w, r, http.StatusOK, views.HoursAdminData{
		Now: h, On: h.On, Week: forum.WeekText(h.Week), Saved: r.URL.Query().Get("saved") == "1",
	})
}

func (s *Server) hoursSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	on, in := r.PostFormValue("on") == "1", readWeek(r)
	_, err := s.svc.SetHoursSettings(ctx, currentUser(ctx), on, in)
	var fe forum.FormError
	if errors.As(err, &fe) {
		h, err := s.svc.HoursSettings(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.renderHoursAdmin(w, r, http.StatusUnprocessableEntity, views.HoursAdminData{Now: h, On: on, Week: in, Errors: fe})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("改了发言时段", "on", on)
	redirect(w, r, "/admin/hours?saved=1")
}

// renderHoursAdmin 显示后台的"发言时段"，d 里填好现在的设置、表单和出错信息，有自己设置的版块在这里查。
func (s *Server) renderHoursAdmin(w http.ResponseWriter, r *http.Request, status int, d views.HoursAdminData) {
	ctx := r.Context()
	var err error
	if d.Boards, err = s.hoursBoards(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Clock = s.svc.LocalNow()
	s.render(w, r, status, views.HoursAdminPage(s.page(r, i18n.T(ctx, "hours.heading")), d))
}

// hoursBoards 是没有跟全站一样的版块。
func (s *Server) hoursBoards(ctx context.Context) ([]*ent.Board, error) {
	bs, err := s.svc.Boards(ctx)
	if err != nil {
		return nil, err
	}
	var out []*ent.Board
	for _, b := range bs {
		if mode, _ := forum.BoardHours(b); mode != forum.HoursSite {
			out = append(out, b)
		}
	}
	return out, nil
}
