package web

import (
	"errors"
	"net/http"

	"github.com/a-h/templ"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// preview 是 POST /preview：把还没发出去的正文渲染成发出去以后的样子，返回一段 HTML 给编辑框的"预览"。
// post 是正在改的那层楼（要用它掷好的骰子），新写的不带。发不出去的正文返回 422 和一句为什么。
// 带着 edit=1 时是普通模式的编辑器来要的：返回它能接着改的 HTML（见 forum.EditorHTML），外面不套 div。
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
	edit := r.PostFormValue("edit") == "1"
	var html string
	var err error
	if edit {
		html, err = s.svc.EditorHTML(ctx, r.PostFormValue("body"))
	} else {
		html, err = s.svc.Preview(ctx, currentUser(ctx), atoi(r.PostFormValue("post"), 0), r.PostFormValue("body"))
	}
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		fail(http.StatusUnprocessableEntity, fe["body"])
	case err != nil:
		s.handleErr(w, r, err)
	case edit:
		s.render(w, r, http.StatusOK, templ.Raw(html))
	default:
		s.render(w, r, http.StatusOK, views.PreviewBody(html))
	}
}
