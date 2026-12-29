package web

import (
	"net/http"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/web/views"
)

// mentionPicks 是写 @ 时提示的几个人 GET /mentions?q=打了的字&t=主题&p=楼中楼在哪一层（脚本在 app.js 的"写 @ 时提示名字"）。
// 只是帮着补全，不行就不提示：没登录、太快、数据库忙，都回 204，页面上什么也不弹。
func (s *Server) mentionPicks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	me := currentUser(ctx)
	if me == nil || !s.allowMe(s.mentionLimit, r) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	q := r.URL.Query()
	var t *ent.Thread
	if id := atoi(q.Get("t"), 0); id != 0 {
		var err error
		if t, err = s.svc.ThreadFor(ctx, id, me); err != nil { // 看不到的主题，不说里面有谁
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	typed := q.Get("q")
	ps, err := s.svc.MentionPicks(ctx, me, t, atoi(q.Get("p"), 0), typed)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("写 @ 时找人失败", "err", err)
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.render(w, r, http.StatusOK, views.MentionPicks(ps, typed))
}
