package web

import (
	"errors"
	"net/http"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// preview 是 POST /preview：把还没发出去的正文渲染成发出去以后的样子，返回一段 HTML 给编辑框的"预览"。
// post 是正在改的那层楼（要用它掷好的骰子），新写的不带。发不出去的正文返回 422 和一句为什么。
func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	fail := func(status int, key string) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(i18n.T(ctx, key)))
	}
	if !s.allowMe(s.previewLimit, r) {
		fail(http.StatusTooManyRequests, "err.rate_limited")
		return
	}
	html, err := s.svc.Preview(ctx, currentUser(ctx), atoi(r.PostFormValue("post"), 0), r.PostFormValue("body"))
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		fail(http.StatusUnprocessableEntity, fe["body"])
	case err != nil:
		s.handleErr(w, r, err)
	default:
		s.render(w, r, http.StatusOK, views.PreviewBody(html))
	}
}
