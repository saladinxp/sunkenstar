package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 编辑、删除和版务 ----

// editTarget 取要编辑的楼层，并检查当前用户能不能编辑它。不能编辑时已经写好了错误页，返回 ok=false。
func (s *Server) editTarget(w http.ResponseWriter, r *http.Request) (*ent.Post, *ent.Thread, bool) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return nil, nil, false
	}
	me := currentUser(r.Context())
	p, t, err := s.svc.PostWithThread(r.Context(), id)
	if err != nil {
		s.handleErr(w, r, err)
		return nil, nil, false
	}
	switch {
	case forum.CanEdit(me, t, p):
		return p, t, true
	case p.DeletedAt != nil || t.DeletedAt != nil:
		s.notFound(w, r)
	case p.AuthorID == me.ID && t.Locked:
		s.errorMsg(w, r, http.StatusForbidden, "err.locked_edit")
	default:
		s.errorPage(w, r, http.StatusForbidden)
	}
	return nil, nil, false
}

func (s *Server) editForm(w http.ResponseWriter, r *http.Request) {
	p, t, ok := s.editTarget(w, r)
	if !ok {
		return
	}
	s.renderEdit(w, r, views.EditData{Thread: t, Post: p, Title: t.Title, Body: p.Body}, http.StatusOK)
}

func (s *Server) renderEdit(w http.ResponseWriter, r *http.Request, d views.EditData, status int) {
	d.ByMod = currentUser(r.Context()).ID != d.Post.AuthorID
	s.render(w, r, status, views.EditPostPage(s.page(r, i18n.T(r.Context(), "edit.heading")), d))
}

func (s *Server) editPost(w http.ResponseWriter, r *http.Request) {
	p, t, ok := s.editTarget(w, r)
	if !ok || !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	title, body := r.PostFormValue("title"), r.PostFormValue("body")
	_, err := s.svc.EditPost(ctx, currentUser(ctx), p.ID, title, body)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.renderEdit(w, r, views.EditData{Thread: t, Post: p, Title: title, Body: body, Errors: fe}, http.StatusUnprocessableEntity)
		return
	case errors.Is(err, forum.ErrLocked):
		s.errorMsg(w, r, http.StatusForbidden, "err.locked_edit")
		return
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, views.FloorURL(t.ID, p.Floor))
}

func (s *Server) deletePost(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	p, t, err := s.svc.DeletePost(ctx, me, id, r.PostFormValue("reason"))
	switch {
	case errors.Is(err, forum.ErrHasReplies):
		s.errorMsg(w, r, http.StatusConflict, "err.has_replies")
		return
	case errors.Is(err, forum.ErrLocked):
		s.errorMsg(w, r, http.StatusForbidden, "err.locked_edit")
		return
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	if p.Floor == 1 && !forum.CanModerate(me) {
		// 作者删掉了自己的主题，帖子页已经看不到了，回到版块。
		to := "/"
		if b, err := s.svc.DB().Board.Get(ctx, t.BoardID); err == nil {
			to = "/b/" + b.Slug
		}
		redirect(w, r, to)
		return
	}
	redirect(w, r, views.FloorURL(t.ID, p.Floor))
}

func (s *Server) restorePost(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	p, t, err := s.svc.RestorePost(ctx, currentUser(ctx), id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, views.FloorURL(t.ID, p.Floor))
}

// moderateThread 处理帖子页标题区的版务按钮：置顶、锁定、移动，以及恢复已删除的主题。
func (s *Server) moderateThread(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	var err error
	switch r.PostFormValue("action") {
	case "pin":
		_, err = s.svc.SetPinned(ctx, me, id, true)
	case "unpin":
		_, err = s.svc.SetPinned(ctx, me, id, false)
	case "lock":
		_, err = s.svc.SetLocked(ctx, me, id, true)
	case "unlock":
		_, err = s.svc.SetLocked(ctx, me, id, false)
	case "move":
		_, err = s.svc.MoveThread(ctx, me, id, atoi(r.PostFormValue("board"), 0))
	case "restore":
		_, err = s.svc.RestoreThread(ctx, me, id)
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	var fe forum.FormError
	if errors.As(err, &fe) {
		http.Error(w, "bad board", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, "/t/"+strconv.Itoa(id))
}

// setRole 修改用户身份（管理员，在对方的个人主页上）。
func (s *Server) setRole(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	_, err = s.svc.SetRole(ctx, currentUser(ctx), u.ID, user.Role(r.PostFormValue("role")))
	var fe forum.FormError
	if errors.As(err, &fe) {
		http.Error(w, "bad role", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, "/u/"+url.PathEscape(u.Username))
}

// modLog 是管理日志页，版主和管理员都能看。
func (s *Server) modLog(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := views.ModLogData{Page: min(max(atoi(r.URL.Query().Get("page"), 1), 1), 10000)}
	var err error
	if d.Logs, d.HasMore, err = s.svc.ModLogs(ctx, d.Page, forum.ModLogsPerPage); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.ModLogPage(s.page(r, i18n.T(ctx, "log.heading")), d))
}

// viewerFor 准备帖子页的 Viewer：版主还要知道删除楼层的人叫什么。
func (s *Server) viewerFor(r *http.Request, t *ent.Thread, posts []*ent.Post) (views.Viewer, error) {
	v := views.Viewer{User: currentUser(r.Context())}
	if !v.Mod() {
		return v, nil
	}
	var ids []int
	if t.DeletedBy != nil {
		ids = append(ids, *t.DeletedBy)
	}
	for _, p := range posts {
		if p.DeletedBy != nil {
			ids = append(ids, *p.DeletedBy)
		}
	}
	var err error
	v.Names, err = s.svc.UserNames(r.Context(), ids)
	return v, err
}
