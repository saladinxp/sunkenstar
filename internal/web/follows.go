package web

import (
	"errors"
	"net/http"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/web/views"
)

// 关注主题、关注用户、屏蔽用户。业务规则见 internal/forum/follows.go。

// watch 关注或取消关注一个主题（on=1 关注，on=0 取消）。开了 JS 时只换掉按钮，没开时回到原来那一页。
func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	if !s.allowMe(s.reactLimit, r) {
		s.errorPage(w, r, http.StatusTooManyRequests)
		return
	}
	ctx := r.Context()
	on := r.PostFormValue("on") == "1"
	if err := s.svc.SetWatch(ctx, currentUser(ctx), id, on); err != nil {
		s.handleErr(w, r, err)
		return
	}
	page := min(max(atoi(r.PostFormValue("page"), 1), 1), 1000)
	if isHTMX(r) {
		t, err := s.svc.ThreadFor(ctx, id, currentUser(ctx))
		if err != nil {
			s.handleErr(w, r, err)
			return
		}
		s.render(w, r, http.StatusOK, views.WatchButton(t, on, page))
		return
	}
	redirect(w, r, views.ThreadPageURL(id, page))
}

// follow 关注或取消关注一个人。开了 JS 时换掉按钮和人数，没开时回到他的主页。
func (s *Server) follow(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	if !s.allowMe(s.reactLimit, r) {
		s.errorPage(w, r, http.StatusTooManyRequests)
		return
	}
	ctx := r.Context()
	target, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	me := currentUser(ctx)
	on := r.PostFormValue("on") == "1"
	err = s.svc.SetFollow(ctx, me, target, on)
	key := views.FollowErrKey(err)
	switch {
	case errors.Is(err, forum.ErrFollowSelf):
		s.errorPage(w, r, http.StatusBadRequest)
		return
	case err != nil && key == "":
		s.handleErr(w, r, err)
		return
	}
	if !isHTMX(r) {
		if key != "" {
			s.errorMsg(w, r, http.StatusForbidden, key)
			return
		}
		redirect(w, r, views.UserURL(target.Username))
		return
	}
	d := views.FollowData{Profile: target, Err: key}
	if d.Followed, err = s.svc.IsFollowing(ctx, me.ID, target.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Following, d.Followers, err = s.svc.FollowCounts(ctx, target.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.FollowResult(d))
}

// block 屏蔽或取消屏蔽一个人，做完回到他的主页（从设置页取消的回到设置页）。
func (s *Server) block(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	target, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	on := r.PostFormValue("on") == "1"
	if err := s.svc.SetBlock(ctx, currentUser(ctx), target, on); err != nil {
		if key := views.FollowErrKey(err); key != "" {
			s.errorMsg(w, r, http.StatusForbidden, key)
			return
		}
		if errors.Is(err, forum.ErrBlockSelf) {
			s.errorPage(w, r, http.StatusBadRequest)
			return
		}
		s.handleErr(w, r, err)
		return
	}
	if r.PostFormValue("next") == "settings" {
		redirect(w, r, "/settings/privacy?unblocked=1#blocked")
		return
	}
	redirect(w, r, views.UserURL(target.Username))
}
