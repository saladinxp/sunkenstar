package web

import (
	"errors"
	"net/http"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/web/views"
)

// ---- 后台：分区 ----

// readSection 读分区那一行：名字和顺序。顺序空着、填的不是数字时是 0（新建时排在最后）。
func readSection(r *http.Request) (views.SectionForm, int) {
	f := views.SectionForm{Name: r.PostFormValue("name"), Pos: strings.TrimSpace(r.PostFormValue("position"))}
	return f, atoi(f.Pos, 0)
}

// sectionDone 是改完分区以后：出错时带着填过的回到"版块和分区"，成功了回到"分区"。
func (s *Server) sectionDone(w http.ResponseWriter, r *http.Request, f views.SectionForm, err error) {
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		f.Errors = fe
		s.renderBoards(w, r, http.StatusUnprocessableEntity, f)
	case err != nil:
		s.handleErr(w, r, err)
	default:
		http.Redirect(w, r, "/admin/boards#sections", http.StatusSeeOther)
	}
}

func (s *Server) createSection(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	f, pos := readSection(r)
	_, err := s.svc.CreateSection(forum.By(r.Context(), currentUser(r.Context())), f.Name, pos)
	s.sectionDone(w, r, f, err)
}

func (s *Server) updateSection(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	f, pos := readSection(r)
	f.ID = id
	_, err := s.svc.UpdateSection(forum.By(r.Context(), currentUser(r.Context())), id, f.Name, pos)
	s.sectionDone(w, r, f, err)
}

func (s *Server) deleteSection(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	s.sectionDone(w, r, views.SectionForm{}, s.svc.DeleteSection(forum.By(r.Context(), currentUser(r.Context())), id))
}
