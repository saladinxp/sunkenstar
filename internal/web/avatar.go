package web

import (
	"io"
	"net/http"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// avatarUser 找到地址里的人，看现在登录的人能不能对他做 can。不行时已经回好了错误页，返回 nil。
func (s *Server) avatarUser(w http.ResponseWriter, r *http.Request, can func(actor, target *ent.User) bool) *ent.User {
	ctx := r.Context()
	u, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return nil
	}
	if !can(currentUser(ctx), u) {
		s.errorPage(w, r, http.StatusForbidden)
		return nil
	}
	return u
}

// avatarPage 是换头像的页面 GET /u/{name}/avatar：自己的，或者（管理员）机器人账号的。
func (s *Server) avatarPage(w http.ResponseWriter, r *http.Request) {
	if u := s.avatarUser(w, r, forum.CanSetAvatar); u != nil && !oldName(w, r, u, "/avatar") {
		s.renderAvatar(w, r, http.StatusOK, u, "")
	}
}

func (s *Server) renderAvatar(w http.ResponseWriter, r *http.Request, status int, u *ent.User, fail string) {
	ctx := r.Context()
	d := views.AvatarData{
		User: u, Self: currentUser(ctx).ID == u.ID, Upload: s.uploadEnabled(), MaxMB: s.ext().cfg.UploadMaxMB,
		Done: fail == "" && r.URL.Query().Get("done") == "1", Err: fail,
	}
	s.render(w, r, status, views.AvatarPage(s.page(r, i18n.T(ctx, "avatar.heading")), d))
}

// avatarSave 换头像 POST /u/{name}/avatar：裁成小正方形存好，记在这个人名下。
func (s *Server) avatarSave(w http.ResponseWriter, r *http.Request) {
	u := s.avatarUser(w, r, forum.CanSetAvatar)
	if u == nil {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	fail := func(status int, key string, args ...any) {
		s.renderAvatar(w, r, status, u, i18n.T(ctx, key, args...))
	}
	if !s.uploadEnabled() {
		fail(http.StatusNotFound, "upload.disabled")
		return
	}
	if !s.allowMe(s.uploadLimit, r) {
		fail(http.StatusTooManyRequests, "upload.rate")
		return
	}
	if uerr := s.checkUpload(ctx, me, 0); uerr != nil {
		fail(uerr.status, uerr.key)
		return
	}
	slowBody(w, uploadTime)
	r.Body = http.MaxBytesReader(w, r.Body, s.uploadMax()+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var file io.Reader
	for range 8 {
		p, err := mr.NextPart()
		if err != nil {
			break
		}
		if p.FormName() == "file" && p.FileName() != "" {
			file = p
			break
		}
	}
	if file == nil {
		fail(http.StatusUnprocessableEntity, "avatar.no_file")
		return
	}
	img, uerr := s.saveImageAs(ctx, me, file, upload.Avatar)
	if uerr != nil {
		if uerr.status != 0 {
			fail(uerr.status, uerr.key, uerr.args...)
		}
		return
	}
	if err := s.svc.SetAvatar(ctx, me, u.ID, img.URL); err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, views.AvatarURL(u.Username)+"?done=1")
}

// avatarRemove 去掉头像 POST /u/{name}/avatar/remove：换回名字的第一个字。版主也能去掉别人违规的头像。
func (s *Server) avatarRemove(w http.ResponseWriter, r *http.Request) {
	u := s.avatarUser(w, r, forum.CanClearAvatar)
	if u == nil {
		return
	}
	me := currentUser(r.Context())
	if err := s.svc.SetAvatar(r.Context(), me, u.ID, ""); err != nil {
		s.handleErr(w, r, err)
		return
	}
	if forum.CanSetAvatar(me, u) {
		redirect(w, r, views.AvatarURL(u.Username)+"?done=1")
		return
	}
	redirect(w, r, views.UserURL(u.Username)+"#ban")
}
