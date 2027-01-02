package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 改用户名，见 forum 包 rename.go。

// oldName 把改过名的人的老地址转到现在的名字上，转了返回 true。浏览器每次都来问一下再转：
// 他可能又改回去了，记住的话两个地址会转来转去。
func oldName(w http.ResponseWriter, r *http.Request, u *ent.User, suffix string) bool {
	if strings.EqualFold(u.Username, r.PathValue("name")) {
		return false
	}
	to := views.UserURL(u.Username) + suffix
	if r.URL.RawQuery != "" {
		to += "?" + r.URL.RawQuery
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.Redirect(w, r, to, http.StatusMovedPermanently)
	return true
}

// renameData 是改用户名那一页要用的；站长没开改名的时候回 404，返回 false。
func (s *Server) renameData(w http.ResponseWriter, r *http.Request) (views.RenameData, bool) {
	rule, err := s.svc.RenameRule(r.Context(), currentUser(r.Context()))
	if err != nil {
		s.serverError(w, r, err)
		return views.RenameData{}, false
	}
	if rule.Off {
		s.errorMsg(w, r, http.StatusNotFound, "err.rename_off")
		return views.RenameData{}, false
	}
	return views.RenameData{Rule: rule, Now: s.svc.Now(), Loc: s.svc.Zone()}, true
}

// renamePage 是 GET /settings/username。
func (s *Server) renamePage(w http.ResponseWriter, r *http.Request) {
	d, ok := s.renameData(w, r)
	if !ok {
		return
	}
	d.Done = r.URL.Query().Get("done") == "1"
	s.render(w, r, http.StatusOK, views.RenamePage(s.page(r, i18n.T(r.Context(), "rename.heading")), d))
}

// renameCheck 是 GET /settings/username/check：边填边看能不能用。
func (s *Server) renameCheck(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := views.RenameData{Name: strings.TrimSpace(r.URL.Query().Get("username"))}
	if d.Name != "" {
		if !s.allowMe(s.similarLimit, r) {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		err := s.svc.CheckRename(ctx, currentUser(ctx), d.Name)
		var fe forum.FormError
		switch {
		case errors.As(err, &fe):
			d.Err = fe["username"]
		case err != nil:
			s.serverError(w, r, err)
			return
		default:
			d.OK = true
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, views.RenameCheck(d))
}

// renameSelf 是 POST /settings/username。
func (s *Server) renameSelf(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	d, ok := s.renameData(w, r)
	if !ok {
		return
	}
	d.Name = r.PostFormValue("username")
	_, err := s.svc.Rename(ctx, currentUser(ctx), d.Name)
	var fe forum.FormError
	if errors.As(err, &fe) {
		d.Err = fe["username"]
		s.render(w, r, http.StatusUnprocessableEntity, views.RenamePage(s.page(r, i18n.T(ctx, "rename.heading")), d))
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetNames()
	redirect(w, r, "/settings/username?done=1")
}

// adminRename 是个人主页版务卡里的"用户名" POST /u/{name}/rename。
func (s *Server) adminRename(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	name := r.PostFormValue("username")
	now, err := s.svc.AdminRename(ctx, currentUser(ctx), u.ID, name)
	var fe forum.FormError
	if errors.As(err, &fe) {
		d, err := s.userData(r, u)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.NameErr, d.NameValue = fe["username"], name
		s.render(w, r, http.StatusUnprocessableEntity, views.UserPage(s.page(r, u.Username), d))
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetNames()
	redirect(w, r, "/u/"+url.PathEscape(now.Username)+"#ban")
}
