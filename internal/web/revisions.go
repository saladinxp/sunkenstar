package web

import (
	"errors"
	"net/http"
	"strconv"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// postHistory 是一层楼的编辑历史 GET /p/{id}/history。只有作者和管得了这个版块的版主打得开。
func (s *Server) postHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	h, err := s.svc.PostHistory(ctx, me, id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	site, err := s.svc.HoursSettings(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	rules, err := s.svc.Rules(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	restore := !rules.EditLate(me, h.Thread, h.Post, s.svc.Now()) && forum.CanEdit(me, h.Thread, h.Post) && s.svc.CheckWrite(me) == nil && s.svc.EditDenied(me, h.Thread.Edges.Board, site) == nil
	p := s.page(r, i18n.T(ctx, "hist.heading"))
	p.NoIndex = true
	s.render(w, r, http.StatusOK, views.HistoryPage(p, views.NewHistoryData(h, restore)))
}

// restoreRevision 把一层楼改回一个旧版本 POST /p/{id}/history/{rev}/restore，然后回到那层楼。
func (s *Server) restoreRevision(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	rev, err := strconv.Atoi(r.PathValue("rev"))
	if !ok || err != nil || rev <= 0 {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	p, err := s.svc.RestoreRevision(ctx, currentUser(ctx), id, rev)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		// 旧版本是按当时的规矩发的，现在可能过不了（比如骰子行对不上）。
		s.errorMsg(w, r, http.StatusUnprocessableEntity, "hist.restore_invalid")
		return
	case errors.Is(err, forum.ErrLocked):
		s.errorMsg(w, r, http.StatusForbidden, "err.locked_edit")
		return
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, views.FloorURL(p.ThreadID, p.Floor))
}
