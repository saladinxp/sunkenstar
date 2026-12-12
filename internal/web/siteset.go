package web

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"sunkenstar/internal/config"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/theme"
	"sunkenstar/internal/web/views"
)

// ---- 后台：站点（站名、简介、默认风格和配色） ----
//
// 和邮件设置一样存在 config.env 里，存下来马上换上，不用重启。

// site 是现在的站点设置。
func (s *Server) site() config.SiteSettings { return *s.siteNow.Load() }

func (s *Server) siteAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderSiteAdmin(w, r, http.StatusOK, func(d *views.SiteData) { d.Done = r.URL.Query().Get("done") == "1" })
}

func (s *Server) renderSiteAdmin(w http.ResponseWriter, r *http.Request, status int, fill func(*views.SiteData)) {
	d := views.SiteData{Form: s.site(), Locked: s.cfg.SiteLocked(), File: s.configFile()}
	if fill != nil {
		fill(&d)
	}
	s.render(w, r, status, views.SiteAdminPage(s.page(r, i18n.T(r.Context(), "admin.site_page")), d))
}

func (s *Server) siteSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	locked := s.cfg.SiteLocked()
	next := s.site()
	set := func(field string, to *string) {
		if locked[field] == "" {
			*to = strings.TrimSpace(r.PostForm.Get(field))
		}
	}
	set("site_name", &next.Name)
	set("site_desc", &next.Desc)
	set("skin", &next.Skin)
	set("theme", &next.Theme)
	errs := siteErrors(next.Name, next.Desc)
	if !theme.ValidSkin(next.Skin) || !theme.Valid(next.Theme) { // 页面上选不出来
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if len(errs) > 0 {
		s.renderSiteAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.SiteData) { d.Form, d.Errors = next, errs })
		return
	}
	s.confMu.Lock()
	err := s.cfg.SaveSite(next)
	if err == nil {
		s.siteNow.Store(&next)
		// 发件人没写名字时用的是站名。
		if c, err := s.newMailConn(s.mailNow.Load().set); err == nil {
			s.useMail(c)
		}
	}
	s.confMu.Unlock()
	if err != nil {
		s.log.Error("保存站点设置失败", "err", err)
		s.renderSiteAdmin(w, r, http.StatusInternalServerError, func(d *views.SiteData) { d.Form, d.SaveErr = next, err.Error() })
		return
	}
	s.waCache.Clear() // Passkey 的提示里有站名
	s.forgetGuest()
	// 站长自己在页头选过外观的话，看到的还是他自己选的，会以为没存上。
	for _, name := range []string{"skin", "theme"} {
		if _, err := r.Cookie(name); err == nil {
			http.SetCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode})
		}
	}
	s.log.Info("管理员改了站点设置", "user", currentUser(r.Context()).Username, "name", next.Name, "skin", next.Skin, "theme", next.Theme)
	redirect(w, r, "/admin/site?done=1")
}

// siteErrors 检查站名和简介，安装向导和后台一个规矩。
func siteErrors(name, desc string) forum.FormError {
	errs := forum.FormError{}
	if utf8.RuneCountInString(name) > 40 || hasControl(name) {
		errs["site_name"] = "setup.err_site_name"
	}
	if utf8.RuneCountInString(desc) > 200 || hasControl(desc) {
		errs["site_desc"] = "setup.err_site_desc"
	}
	return errs
}
