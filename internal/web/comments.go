package web

import (
	"context"
	"errors"
	"html"
	"net/http"
	"strconv"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 楼中楼 ----

// commentBlocks 是帖子页上每层楼的楼中楼：默认是最早的几条，o 里指定的那一层展开到某一页、评论框打开。
// held 是看的人自己在各层楼下面等审核的（按楼层的 ID 分好，可以是 nil）。
func (s *Server) commentBlocks(ctx context.Context, posts []*ent.Post, o threadOpts, held map[int][]views.HeldView) (map[int]views.CommentBlock, error) {
	var ids []int
	for _, p := range posts {
		if p.DeletedAt == nil {
			ids = append(ids, p.ID)
		}
	}
	pre, counts, err := s.svc.CommentPreviews(ctx, ids)
	if err != nil {
		return nil, err
	}
	m := make(map[int]views.CommentBlock, len(ids))
	for _, id := range ids {
		m[id] = views.CommentBlock{Comments: pre[id], Total: counts[id]}
	}
	if b, ok := m[o.open]; ok && b.Total > forum.CommentsPreview {
		if m[o.open], err = s.commentBlock(ctx, o.open, o.cpage); err != nil {
			return nil, err
		}
	}
	if b, ok := m[o.cmForm]; ok {
		b.FormOpen, b.Body, b.Err = true, o.cmBody, o.cmErr
		if o.cmReplyTo > 0 {
			c, err := s.svc.Comment(ctx, o.cmReplyTo)
			if err != nil && !errors.Is(err, forum.ErrNotFound) {
				return nil, err
			}
			if c != nil && c.PostID == o.cmForm {
				b.ReplyTo = c
			}
		}
		m[o.cmForm] = b
	}
	for id, hs := range held {
		if b, ok := m[id]; ok {
			b.Held = hs
			m[id] = b
		}
	}
	return m, nil
}

// commentBlock 是一层楼的楼中楼：page 为 0 时是最早的几条，否则是展开以后的第 page 页。
func (s *Server) commentBlock(ctx context.Context, postID, page int) (views.CommentBlock, error) {
	if page <= 0 {
		pre, counts, err := s.svc.CommentPreviews(ctx, []int{postID})
		return views.CommentBlock{Comments: pre[postID], Total: counts[postID]}, err
	}
	cs, total, page, err := s.svc.Comments(ctx, postID, page)
	return views.CommentBlock{Comments: cs, Total: total, Page: page}, err
}

// renderComments 返回一层楼的楼中楼（HTMX 片段），后面接着看的人自己在这层楼下面等审核的。
func (s *Server) renderComments(w http.ResponseWriter, r *http.Request, t *ent.Thread, p *ent.Post, b views.CommentBlock) {
	ctx := r.Context()
	_, held, err := s.heldIn(ctx, t.ID, false)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	b.Held = held[p.ID]
	v := s.commentViewer(ctx, t)
	if b.NewID == 0 && b.NewHeld == 0 {
		s.render(w, r, http.StatusOK, views.CommentBox(t, p, b, v))
		return
	}
	// 刚发了一条：慢速模式的帖子里，回复框上面写的"还要等多久"跟着换。
	if v.Pace, err = s.svc.PaceOf(ctx, v.User, t); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.NewComment(t, p, b, v))
}

// commentHeld 是评论被压下来等审核以后：HTMX 请求换掉这层楼的楼中楼（原来展开到哪一页还是哪一页），
// 后面多出自己等审核的那条；否则整页跳到那条上。
func (s *Server) commentHeld(w http.ResponseWriter, r *http.Request, t *ent.Thread, p *ent.Post, h *ent.HeldPost) {
	if !isHTMX(r) {
		redirect(w, r, views.HeldCommentURL(t.ID, p.Floor, h.ID))
		return
	}
	b, err := s.commentBlock(r.Context(), p.ID, atoi(r.PostFormValue("page"), 0))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	b.NewHeld = h.ID
	s.renderComments(w, r, t, p, b)
}

// commentViewer 是 HTMX 片段用的 Viewer：只需要知道是谁、能不能发言、屏蔽了谁。
// 屏蔽名单读不出来时照常显示（只是不折起来）。t 是评论所在的主题，带着版块。
func (s *Server) commentViewer(ctx context.Context, t *ent.Thread) views.Viewer {
	v := views.Viewer{User: currentUser(ctx)}
	site, err := s.svc.HoursSettings(ctx)
	if err != nil {
		s.log.Warn("读发言时段失败", "err", err)
	}
	s.viewerHours(&v, t.Edges.Board, site)
	if v.User != nil {
		v.Muted = s.svc.CheckWrite(v.User) != nil
		if v.Blocked, err = s.blockedSet(ctx, v.User.ID); err != nil {
			s.log.Warn("读屏蔽名单失败", "err", err)
		}
	}
	return v
}

// blockedSet 是 userID 屏蔽的人（集合）。
func (s *Server) blockedSet(ctx context.Context, userID int) (map[int]bool, error) {
	ids, err := s.svc.BlockedIDs(ctx, userID)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	set := make(map[int]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set, nil
}

// livePost 返回没删除的楼层和它的主题。
func (s *Server) livePost(w http.ResponseWriter, r *http.Request) (*ent.Post, *ent.Thread, bool) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return nil, nil, false
	}
	p, t, err := s.svc.PostFor(r.Context(), id, currentUser(r.Context()))
	if err != nil {
		s.handleErr(w, r, err)
		return nil, nil, false
	}
	if p.DeletedAt != nil || t.DeletedAt != nil {
		s.notFound(w, r)
		return nil, nil, false
	}
	return p, t, true
}

// comments 返回一层楼的楼中楼（HTMX 片段）。普通请求跳到帖子页上展开的那一层。
func (s *Server) comments(w http.ResponseWriter, r *http.Request) {
	p, t, ok := s.livePost(w, r)
	if !ok {
		return
	}
	page := atoi(r.URL.Query().Get("page"), 0)
	if !isHTMX(r) {
		http.Redirect(w, r, views.CommentsURL(t.ID, p, page), http.StatusSeeOther)
		return
	}
	b, err := s.commentBlock(r.Context(), p.ID, page)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.renderComments(w, r, t, p, b)
}

func (s *Server) addComment(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	p, t, ok := s.livePost(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	body := r.PostFormValue("body")
	replyTo := atoi(r.PostFormValue("reply_to"), 0)
	if !s.allowMe(s.postLimit, r) {
		s.commentFailed(w, r, t, p, body, replyTo, "err.rate_limited", http.StatusTooManyRequests)
		return
	}
	c, err := s.svc.AddComment(ctx, currentUser(ctx), p.ID, body, replyTo)
	var fe forum.FormError
	var denied *forum.BoardDenied
	var held *forum.HeldError
	switch {
	case errors.As(err, &held):
		s.commentHeld(w, r, t, p, held.Item)
		return
	case errors.As(err, &denied):
		s.commentFailed(w, r, t, p, body, replyTo, views.DeniedText(ctx, denied), http.StatusForbidden)
		return
	case errors.As(err, &fe):
		s.commentFailed(w, r, t, p, body, replyTo, fe["body"], http.StatusUnprocessableEntity)
		return
	case errors.Is(err, forum.ErrLocked):
		s.commentFailed(w, r, t, p, body, replyTo, "err.locked", http.StatusForbidden)
		return
	case errors.Is(err, forum.ErrMuted):
		s.commentFailed(w, r, t, p, body, replyTo, "err.muted", http.StatusForbidden)
		return
	case errors.Is(err, forum.ErrUnverified):
		s.commentFailed(w, r, t, p, body, replyTo, "err.unverified", http.StatusForbidden)
		return
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	if !isHTMX(r) {
		redirect(w, r, views.CommentURL(t.ID, p.Floor, c.ID))
		return
	}
	// 新评论不在最早的几条里时，展开到它所在的那一页。
	b, err := s.commentBlock(ctx, p.ID, 0)
	if err == nil && b.Total > forum.CommentsPreview {
		var page int
		if page, err = s.svc.CommentPage(ctx, c); err == nil {
			b, err = s.commentBlock(ctx, p.ID, page)
		}
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	b.NewID = c.ID
	s.renderComments(w, r, t, p, b)
}

// commentFailed 显示评论错误：HTMX 请求只把错误文字放进评论框下面，普通请求重新渲染整页，评论框打开、内容保留。
func (s *Server) commentFailed(w http.ResponseWriter, r *http.Request, t *ent.Thread, p *ent.Post, body string, replyTo int, key string, status int) {
	msg := i18n.T(r.Context(), key)
	if isHTMX(r) {
		w.Header().Set("HX-Retarget", "#cerr"+strconv.Itoa(p.ID))
		w.Header().Set("HX-Reswap", "innerHTML")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(html.EscapeString(msg)))
		return
	}
	s.renderThread(w, r, t, forum.PageOfFloor(p.Floor), threadOpts{cmForm: p.ID, cmBody: body, cmErr: msg, cmReplyTo: replyTo}, status)
}

func (s *Server) deleteComment(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	c, err := s.svc.DeleteComment(ctx, currentUser(ctx), id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	p := c.Edges.Post
	t := p.Edges.Thread
	page := atoi(r.PostFormValue("page"), 0)
	if !isHTMX(r) {
		redirect(w, r, views.CommentsURL(t.ID, p, page))
		return
	}
	b, err := s.commentBlock(ctx, p.ID, page)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.renderComments(w, r, t, p, b)
}
