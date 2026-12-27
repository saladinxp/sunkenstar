package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 邀请链接带来的邀请码 ----

// 打开邀请链接（/register?invite=…）时把邀请码记在 Cookie 里一天：
// 中途去看了看帖子、或者走第三方登录绕了一圈再回来注册，邀请码还在。
const inviteCookie = "invite"

// cleanInvite 整理邀请码，不像邀请码的（太长、有别的字）当作没有。
func cleanInvite(code string) string {
	code = forum.NormalizeInvite(code)
	if len(code) > 32 {
		return ""
	}
	for _, c := range code {
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return ""
		}
	}
	return code
}

// pendingInvite 是这次注册带的邀请码：地址里的优先，其次是 Cookie 里记着的。
// 地址里带了就记进 Cookie。
func pendingInvite(w http.ResponseWriter, r *http.Request) string {
	if code := cleanInvite(r.URL.Query().Get("invite")); code != "" {
		http.SetCookie(w, &http.Cookie{
			Name: inviteCookie, Value: code, Path: "/", MaxAge: 24 * 3600,
			HttpOnly: true, Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
		})
		return code
	}
	if c, err := r.Cookie(inviteCookie); err == nil {
		return cleanInvite(c.Value)
	}
	return ""
}

// postedInvite 是注册表单交上来的邀请码，表单里没有时用 Cookie 里的。
func postedInvite(r *http.Request) string {
	if code := strings.TrimSpace(r.PostFormValue("invite")); code != "" {
		return code
	}
	if c, err := r.Cookie(inviteCookie); err == nil {
		return cleanInvite(c.Value)
	}
	return ""
}

// forgetInvite 注册成功后清掉 Cookie 里的邀请码。
func forgetInvite(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(inviteCookie); err != nil {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: inviteCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
}

// ---- 后台：注册和邀请 ----

func (s *Server) invitesAdmin(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	s.renderInvitesAdmin(w, r, http.StatusOK, max(1, page), func(d *views.InvitesData) {
		ctx := r.Context()
		if n, _ := strconv.Atoi(q.Get("made")); n > 0 && d.Page == 1 {
			d.Fresh = min(n, forum.MaxInviteBatch)
		}
		switch q.Get("done") {
		case "mode":
			d.Msg = i18n.T(ctx, "inv.mode_saved")
		case "revoked":
			d.Msg = i18n.T(ctx, "inv.revoked_msg")
		}
	})
}

func (s *Server) renderInvitesAdmin(w http.ResponseWriter, r *http.Request, status, page int, fill func(*views.InvitesData)) {
	ctx := r.Context()
	u := currentUser(ctx)
	mode, err := s.svc.RegisterMode(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	rows, total, err := s.svc.Invites(ctx, u, page)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	site, _ := s.siteURL(r)
	d := views.InvitesData{
		Mode: mode, Rows: rows, Total: total, Page: page, Now: time.Now(),
		Origin: strings.TrimRight(site, "/"),
	}
	if fill != nil {
		fill(&d)
	}
	s.render(w, r, status, views.InvitesAdminPage(s.page(r, i18n.T(ctx, "inv.heading")), d))
}

func (s *Server) inviteModeSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	mode := r.PostForm.Get("mode")
	err := s.svc.SetRegisterMode(ctx, u, mode)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderInvitesAdmin(w, r, http.StatusUnprocessableEntity, 1, func(d *views.InvitesData) { d.Errors = fe })
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员改了注册方式", "user", u.Username, "mode", mode)
	http.Redirect(w, r, "/admin/invites?done=mode", http.StatusSeeOther)
}

// inviteForm 读生成邀请码的表单。填的不是数字时当作 -1，交给业务层报错。
func inviteForm(r *http.Request) forum.InviteInput {
	num := func(name string) int {
		v := strings.TrimSpace(r.PostForm.Get(name))
		if v == "" {
			return 0
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return -1
		}
		return n
	}
	return forum.InviteInput{
		Count:   num("count"),
		MaxUses: num("max_uses"),
		Days:    num("days"),
		Note:    r.PostForm.Get("note"),
	}
}

func (s *Server) inviteCreate(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	in := inviteForm(r)
	made, err := s.svc.CreateInvites(ctx, u, in)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderInvitesAdmin(w, r, http.StatusUnprocessableEntity, 1, func(d *views.InvitesData) {
			d.Form, d.Errors = r.PostForm, fe
		})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员生成了邀请码", "user", u.Username, "count", len(made))
	s.noted(r, "invites", did("invites.add", strconv.Itoa(len(made))))
	http.Redirect(w, r, "/admin/invites?made="+strconv.Itoa(len(made)), http.StatusSeeOther)
}

func (s *Server) inviteRevoke(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	if err := s.svc.RevokeInvite(ctx, u, id); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员作废了邀请码", "user", u.Username, "invite", id)
	s.noted(r, "invites", undid("invites.delete", "#"+strconv.Itoa(id)))
	to := "/admin/invites?done=revoked"
	if p, _ := strconv.Atoi(r.PostFormValue("page")); p > 1 {
		to += "&page=" + strconv.Itoa(p)
	}
	redirect(w, r, to)
}
