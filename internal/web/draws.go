package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 抽楼层：GET /t/{id}/draw 是填条件的页面（楼主和版主才能打开），POST 抽，抽完回到帖子 1 楼下面的抽楼结果。
// 抽楼不常用，就是一个普通的表单页，不用 HTMX。

// drawThread 取路径里的主题，看的人要能在里面抽楼。
func (s *Server) drawThread(w http.ResponseWriter, r *http.Request) (*ent.Thread, bool) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return nil, false
	}
	ctx := r.Context()
	u := currentUser(ctx)
	t, err := s.svc.ThreadFor(ctx, id, u)
	if err != nil {
		s.handleErr(w, r, err)
		return nil, false
	}
	if t.DeletedAt != nil {
		s.notFound(w, r)
		return nil, false
	}
	if !forum.CanDraw(u, t) {
		s.errorPage(w, r, http.StatusForbidden)
		return nil, false
	}
	return t, true
}

func (s *Server) renderDraw(w http.ResponseWriter, r *http.Request, status int, d views.DrawData) {
	ctx := r.Context()
	var err error
	if d.Draws, err = s.svc.Draws(ctx, d.Thread.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	u := currentUser(ctx)
	d.Viewer = views.Viewer{User: u, Muted: s.svc.CheckWrite(u) != nil}
	s.render(w, r, status, views.DrawPage(s.page(r, i18n.T(ctx, "draw.heading")+" · "+d.Thread.Title), d))
}

func (s *Server) drawPage(w http.ResponseWriter, r *http.Request) {
	t, ok := s.drawThread(w, r)
	if !ok {
		return
	}
	s.renderDraw(w, r, http.StatusOK, views.DrawData{Thread: t, Count: "1", OnePerUser: true, SkipAuthor: true})
}

func (s *Server) draw(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	t, ok := s.drawThread(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	d := views.DrawData{
		Thread:     t,
		Count:      strings.TrimSpace(r.PostFormValue("count")),
		MaxFloor:   strings.TrimSpace(r.PostFormValue("max_floor")),
		OnePerUser: r.PostFormValue("one_per_user") == "1",
		SkipAuthor: r.PostFormValue("skip_author") == "1",
	}
	in := forum.DrawInput{
		Count:      atoi(d.Count, 0),
		MaxFloor:   atoi(d.MaxFloor, 0),
		OnePerUser: d.OnePerUser,
		SkipAuthor: d.SkipAuthor,
	}
	// 截止楼层填了但不是数字（或者是负数）时也算填错，不能悄悄当成"到最新"。
	if d.MaxFloor != "" && in.MaxFloor <= 0 {
		in.MaxFloor = 1
	}
	status := http.StatusUnprocessableEntity
	var err error
	if !s.allowMe(s.reactLimit, r) {
		err, status = forum.FormError{"draw": "err.rate_limited"}, http.StatusTooManyRequests
	} else {
		_, err = s.svc.Draw(ctx, currentUser(ctx), t.ID, in)
	}
	var fe forum.FormError
	if errors.As(err, &fe) {
		d.Errors = fe
		s.renderDraw(w, r, status, d)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	http.Redirect(w, r, "/t/"+strconv.Itoa(t.ID)+"#draws", http.StatusSeeOther)
}
