package web

import (
	"errors"
	"net/http"
	"strconv"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 投票帖的投票卡：GET 取卡片（HTMX 点"改投""取消"时），POST 投票，POST …/close 提前结束。
// HTMX 请求只换掉投票卡；没开 JS 时回到帖子的投票卡那里。

// pollThread 取路径里的主题（看不到的主题当作不存在）。
func (s *Server) pollThread(w http.ResponseWriter, r *http.Request) (*ent.Thread, bool) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return nil, false
	}
	t, err := s.svc.ThreadFor(r.Context(), id, currentUser(r.Context()))
	if err != nil {
		s.handleErr(w, r, err)
		return nil, false
	}
	if !t.IsPoll {
		s.notFound(w, r)
		return nil, false
	}
	return t, true
}

// pollBack 是没开 JS 时投票以后回到的地址：帖子第一页的投票卡。
func pollBack(t *ent.Thread) string { return "/t/" + strconv.Itoa(t.ID) + "#poll" }

// renderPoll 重新读投票，渲染投票卡（HTMX 用）。
func (s *Server) renderPoll(w http.ResponseWriter, r *http.Request, t *ent.Thread, revote bool, errMsg string) {
	ctx := r.Context()
	u := currentUser(ctx)
	pv, err := s.svc.Poll(ctx, t, u)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if pv == nil {
		s.notFound(w, r)
		return
	}
	v := views.Viewer{User: u}
	if u != nil {
		v.Muted = s.svc.CheckWrite(u) != nil
	}
	s.render(w, r, http.StatusOK, views.PollCard(t, pv, v, revote, errMsg))
}

func (s *Server) pollCard(w http.ResponseWriter, r *http.Request) {
	t, ok := s.pollThread(w, r)
	if !ok {
		return
	}
	revote := r.URL.Query().Get("revote") == "1"
	if !isHTMX(r) {
		to := "/t/" + strconv.Itoa(t.ID)
		if revote {
			to += "?revote=1"
		}
		http.Redirect(w, r, to+"#poll", http.StatusSeeOther)
		return
	}
	s.renderPoll(w, r, t, revote, "")
}

func (s *Server) vote(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	t, ok := s.pollThread(w, r)
	if !ok {
		return
	}
	if !s.allowMe(s.reactLimit, r) {
		s.errorPage(w, r, http.StatusTooManyRequests)
		return
	}
	ctx := r.Context()
	var ids []int
	for _, v := range r.PostForm["o"] {
		if id := atoi(v, 0); id > 0 {
			ids = append(ids, id)
		}
	}
	err := s.svc.Vote(ctx, currentUser(ctx), t.ID, ids)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		if isHTMX(r) {
			s.renderPoll(w, r, t, true, i18n.T(ctx, fe["poll"]))
			return
		}
		s.errorMsg(w, r, http.StatusUnprocessableEntity, fe["poll"])
		return
	case errors.Is(err, forum.ErrPollClosed):
		// 投的时候刚好结束了：卡片换成结果。
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	if isHTMX(r) {
		s.renderPoll(w, r, t, false, "")
		return
	}
	http.Redirect(w, r, pollBack(t), http.StatusSeeOther)
}

func (s *Server) closePoll(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	t, ok := s.pollThread(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if err := s.svc.ClosePoll(ctx, currentUser(ctx), t.ID); err != nil {
		s.handleErr(w, r, err)
		return
	}
	if isHTMX(r) {
		s.renderPoll(w, r, t, false, "")
		return
	}
	http.Redirect(w, r, pollBack(t), http.StatusSeeOther)
}
