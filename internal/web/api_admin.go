package web

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 后台：API 令牌 ----

func (s *Server) apiAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderAPIAdmin(w, r, http.StatusOK, func(d *views.APIData) {
		if r.URL.Query().Get("done") == "deleted" {
			d.Msg = i18n.T(r.Context(), "api.deleted")
		}
	})
}

func (s *Server) renderAPIAdmin(w http.ResponseWriter, r *http.Request, status int, fill func(*views.APIData)) {
	ctx := r.Context()
	rows, err := s.svc.APITokens(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	now := s.svc.Now()
	slices.SortStableFunc(rows, func(a, b *ent.APIToken) int { // 过期的排最后
		switch old := forum.APITokenExpired(a, now); {
		case old == forum.APITokenExpired(b, now):
			return 0
		case old:
			return 1
		}
		return -1
	})
	site, https := s.siteURL(r)
	d := views.APIData{
		Rows: rows, Now: now, Site: s.siteName(r), URL: strings.TrimRight(site, "/"), HTTPS: https,
		Form: views.APIForm{Name: i18n.T(ctx, "api.name_default"), Scopes: []string{forum.ScopeBoards, forum.ScopePost}, Days: 7, OwnName: true},
	}
	fill(&d)
	s.render(w, r, status, views.APIAdminPage(s.page(r, i18n.T(ctx, "api.heading")), d))
}

// apiCreate 生成令牌。令牌只在这一次的页面上显示，所以不跳转，也不让浏览器存。
func (s *Server) apiCreate(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	days, err := strconv.Atoi(r.PostForm.Get("days"))
	if err != nil {
		days = -1
	}
	in := forum.APITokenInput{Name: r.PostForm.Get("name"), Scopes: r.PostForm["scope"], Days: days, OwnName: r.PostForm.Get("as") == "own"}
	token, x, err := s.svc.CreateAPIToken(ctx, u, in)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderAPIAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.APIData) {
			d.Errors, d.Form = fe, views.APIForm{Name: in.Name, Scopes: in.Scopes, Days: in.Days, OwnName: in.OwnName}
		})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员生成了 API 令牌", "user", u.Username, "name", x.Name, "scopes", x.Scopes, "days", days, "own_name", x.PosterID != nil)
	s.noted(r, "api", did("api.add", x.Name))
	w.Header().Set("Cache-Control", "no-store")
	s.renderAPIAdmin(w, r, http.StatusOK, func(d *views.APIData) { d.Token, d.Fresh = token, x })
}

func (s *Server) apiDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	x, err := s.svc.DeleteAPIToken(r.Context(), id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员作废了 API 令牌", "user", currentUser(r.Context()).Username, "name", x.Name)
	s.noted(r, "api", undid("api.delete", x.Name))
	redirect(w, r, "/admin/api?done=deleted")
}
