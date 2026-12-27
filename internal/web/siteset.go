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
	look := s.look(r.Context())
	d := views.SiteData{
		Form: s.site(), Locked: s.cfg.SiteLocked(), File: s.configFile(),
		Locale: s.localeData(),
		Base:   s.baseData(r),
		Packs:  s.packs(r).Items,
		Look:   look, Color: look.Color, CSS: look.CSS, Upload: s.uploadEnabled(), MaxMB: s.ext().cfg.UploadMaxMB,
	}
	if look.Color != "" {
		d.Form.Theme = theme.Custom
	}
	if p := theme.FindPack(d.Packs, s.packs(r).Default); p != nil && d.Locked["skin"] == "" {
		d.Form.Skin = p.ID
	}
	if fill != nil {
		fill(&d)
	}
	p := s.page(r, i18n.T(r.Context(), "admin.site_page"))
	p.NoStyle = true
	s.render(w, r, status, views.SiteAdminPage(p, d))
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
	// 自选颜色存在数据库里，配置文件里的配色留着原来的：以后不用自选颜色了，还回到那一套。
	look := s.look(r.Context())
	form := next // 出错时填回表单的
	if locked["theme"] == "" {
		look.Color = ""
		if next.Theme == theme.Custom {
			look.Color, next.Theme = strings.TrimSpace(r.PostForm.Get("color")), s.site().Theme
			if _, ok := theme.Color(look.Color); !ok {
				errs["color"] = "err.color"
			}
		}
	}
	// 默认用哪个风格包也存在数据库里；配置文件里写它基于的那一种，删掉这个包以后看着还差不多。
	pack := ""
	if p := theme.FindPack(s.packs(r).Items, next.Skin); p != nil && locked["skin"] == "" {
		pack, next.Skin = p.ID, p.Base
	}
	if !theme.ValidSkin(next.Skin) || !theme.Valid(next.Theme) { // 页面上选不出来
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if len(errs) > 0 {
		s.renderSiteAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.SiteData) { d.Form, d.Color, d.Errors = form, look.Color, errs })
		return
	}
	s.confMu.Lock()
	was := *s.siteNow.Load()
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
		s.renderSiteAdmin(w, r, http.StatusInternalServerError, func(d *views.SiteData) { d.Form, d.Color, d.SaveErr = form, look.Color, err.Error() })
		return
	}
	s.noted(r, "site", forum.SetDiff("site", was, next)...)
	s.lookMu.Lock()
	color := look.Color
	look = s.look(r.Context()) // 重新读一遍：前面检查的时候别人可能刚改了 logo、样式
	look.Color = color
	err = s.svc.SetLook(r.Context(), currentUser(r.Context()), look)
	s.lookMu.Unlock()
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if locked["skin"] == "" {
		if err := s.svc.SetDefaultPack(r.Context(), currentUser(r.Context()), pack); err != nil {
			s.handleErr(w, r, err)
			return
		}
	}
	s.waCache.Clear() // Passkey 的提示里有站名
	s.forgetGuest()
	// 站长自己在页头选过外观的话，看到的还是他自己选的，会以为没存上。
	for _, name := range []string{"skin", "theme"} {
		if _, err := r.Cookie(name); err == nil {
			http.SetCookie(w, &http.Cookie{Name: name, Path: "/", MaxAge: -1, Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode})
		}
	}
	s.log.Info("管理员改了站点设置", "user", currentUser(r.Context()).Username, "name", next.Name, "skin", form.Skin, "theme", form.Theme, "color", look.Color)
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
