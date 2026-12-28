package web

import (
	"errors"
	"net/http"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 后台：外接应用 ----

func (s *Server) appsAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderApps(w, r, http.StatusOK, func(d *views.AppsData) {
		q := r.URL.Query()
		if k := map[string]string{"save": "rules.saved", "toggle": "rules.saved", "deleted": "app.deleted", "face_ok": "face.saved_ok", "face_down": "face.saved_down"}[q.Get("done")]; k != "" {
			d.At, d.Msg = atoi(q.Get("app"), 0), i18n.T(r.Context(), k)
		}
	})
}

func (s *Server) renderApps(w http.ResponseWriter, r *http.Request, status int, fill func(*views.AppsData)) {
	ctx := r.Context()
	rows, err := s.svc.Apps(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	badges, err := s.svc.SiteBadges(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	site, https := s.siteURL(r)
	d := views.AppsData{Rows: rows, Badges: badges, Site: strings.TrimRight(site, "/"), HTTPS: https}
	if d.Faces, err = s.appFaces(ctx, rows); err != nil {
		s.serverError(w, r, err)
		return
	}
	fill(&d)
	s.render(w, r, status, views.AppsPage(s.page(r, i18n.T(ctx, "app.heading")), d))
}

// appInput 是表单里填的。
func appInput(r *http.Request) forum.AppInput {
	f := r.PostForm
	in := forum.AppInput{
		Name: f.Get("name"), About: f.Get("about"), HomeURL: f.Get("home"), Callbacks: strings.ReplaceAll(f.Get("callbacks"), "\r\n", "\n"),
		Scopes: f["scope"], CoinCap: atoi(f.Get("cap"), 0), VIPCap: atoi(f.Get("vip_cap"), 0),
	}
	for _, x := range f["badge"] {
		if id := atoi(x, 0); id > 0 {
			in.Badges = append(in.Badges, id)
		}
	}
	return in
}

// appSave 接一个新的，或者改一个。密钥只在接上的那一次页面上显示，所以新的不跳转，也不让浏览器存。
func (s *Server) appSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, id, in := currentUser(ctx), 0, appInput(r)
	if r.PathValue("id") != "" {
		var ok bool
		if id, ok = pathID(r); !ok {
			s.notFound(w, r)
			return
		}
	}
	var key string
	var a *ent.App
	var err error
	if id == 0 {
		key, a, err = s.svc.CreateApp(ctx, u, in)
	} else {
		a, err = s.svc.UpdateApp(ctx, u, id, in)
	}
	if err == nil {
		s.forgetApps()
	}
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.renderApps(w, r, http.StatusUnprocessableEntity, func(d *views.AppsData) { d.At, d.In, d.Errors = id, in, fe })
	case err != nil:
		s.handleErr(w, r, err)
	case id == 0:
		s.log.Info("管理员接了一个外接应用", "user", u.Username, "app", a.Name, "scopes", a.Scopes, "coin_cap", a.CoinCap, "vip_cap", a.VipCap)
		s.noted(r, "apps", did("apps.add", a.Name))
		s.appKeyPage(w, r, key, a)
	default:
		s.log.Info("管理员改了外接应用", "user", u.Username, "app", a.Name, "scopes", a.Scopes, "coin_cap", a.CoinCap, "vip_cap", a.VipCap)
		s.noted(r, "apps", did("apps.edit", a.Name))
		redirect(w, r, "/admin/apps?done=save&app="+r.PathValue("id")+"#app-"+r.PathValue("id"))
	}
}

func (s *Server) appKeyPage(w http.ResponseWriter, r *http.Request, key string, a *ent.App) {
	w.Header().Set("Cache-Control", "no-store")
	s.renderApps(w, r, http.StatusOK, func(d *views.AppsData) { d.At, d.Key = a.ID, key })
}

// appDo 是对一个应用做一件事的那几个按钮。
func (s *Server) appDo(f func(w http.ResponseWriter, r *http.Request, a *ent.App)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r)
		if !ok {
			s.notFound(w, r)
			return
		}
		a, err := s.svc.App(r.Context(), id)
		if err != nil {
			s.handleErr(w, r, err)
			return
		}
		f(w, r, a)
	}
}

func (s *Server) appKey(w http.ResponseWriter, r *http.Request, a *ent.App) {
	u := currentUser(r.Context())
	key, a, err := s.svc.RotateApp(r.Context(), u, a.ID)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetApps()
	s.log.Info("管理员给外接应用换了密钥", "user", u.Username, "app", a.Name)
	s.noted(r, "apps", did("apps.key", a.Name))
	s.appKeyPage(w, r, key, a)
}

func (s *Server) appToggle(w http.ResponseWriter, r *http.Request, a *ent.App) {
	u := currentUser(r.Context())
	if _, err := s.svc.SetAppOff(r.Context(), u, a.ID, !a.Disabled); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetApps()
	s.log.Info("管理员停用或者启用了外接应用", "user", u.Username, "app", a.Name, "off", !a.Disabled)
	c := forum.OnOff("apps.on", !a.Disabled, a.Disabled)
	c.Of = a.Name
	s.noted(r, "apps", c)
	redirect(w, r, "/admin/apps?done=toggle&app="+r.PathValue("id")+"#app-"+r.PathValue("id"))
}

func (s *Server) appDelete(w http.ResponseWriter, r *http.Request, a *ent.App) {
	u := currentUser(r.Context())
	if _, err := s.svc.DeleteApp(r.Context(), u, a.ID); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetApps()
	s.log.Info("管理员删了外接应用", "user", u.Username, "app", a.Name)
	s.noted(r, "apps", undid("apps.delete", a.Name))
	redirect(w, r, "/admin/apps?done=deleted")
}

// grantDrop 是用户在设置里取消对应用的同意 POST /settings/apps/{id}/delete。
func (s *Server) grantDrop(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	// 找不到的是已经取消过了，目的达到了，不用报错。
	if err := s.svc.DropGrant(r.Context(), currentUser(r.Context()).ID, id); err != nil && !errors.Is(err, forum.ErrNotFound) {
		s.handleErr(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/security?app=out#apps", http.StatusSeeOther)
}
