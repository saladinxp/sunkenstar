package web

import (
	"net/http"
	"strconv"
)

// random 是首页的"随便逛逛" GET /random：随机打开一个看得到的主题，一个主题都没有时回首页。
func (s *Server) random(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	viewer, hide := 0, []int(nil)
	if me := currentUser(ctx); me != nil {
		viewer = me.ID
		var err error
		if hide, err = s.svc.BlockedIDs(ctx, me.ID); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	id, err := s.svc.RandomThread(ctx, viewer, hide)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	// 每次都要重新抽，浏览器和中间的缓存都别记住这次跳去了哪。
	w.Header().Set("Cache-Control", "no-store")
	if id == 0 {
		redirect(w, r, "/")
		return
	}
	redirect(w, r, "/t/"+strconv.Itoa(id))
}
