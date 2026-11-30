package web

import (
	"errors"
	"net/http"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 邮件登录 ----
//
// 登录页的"用邮件登录"→ /login/email 填用户名或邮箱 → 往注册邮箱发一封带一次性链接的信（15 分钟）→
// 打开链接是一个确认页，写着要登录哪个账号 → 按了按钮（POST）才登录。
// 只有配好了邮件才有；没配邮件时这几个地址都是 404，登录页也没有按钮。

// loginLinkForm 是"用邮件登录"页。
func (s *Server) loginLinkForm(w http.ResponseWriter, r *http.Request) {
	if s.mailer == nil {
		s.notFound(w, r)
		return
	}
	next := safeNext(r.URL.Query().Get("next"))
	if currentUser(r.Context()) != nil {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	d := views.LoginLinkData{Login: strings.TrimSpace(r.URL.Query().Get("login")), Next: next}
	s.renderLoginLink(w, r, http.StatusOK, d)
}

func (s *Server) renderLoginLink(w http.ResponseWriter, r *http.Request, status int, d views.LoginLinkData) {
	p := s.authPage(r, i18n.T(r.Context(), "maillogin.heading"))
	if !d.Sent {
		s.withCaptcha(w, r, &p, forum.CaptchaLoginLink)
	}
	s.render(w, r, status, views.LoginLinkPage(p, d))
}

// loginLinkRequest 发登录链接。和找回密码一样：不管账号存不存在、发没发，对外都说"如果账号存在就发了"，
// 信在后台发，响应快慢也看不出来。
func (s *Server) loginLinkRequest(w http.ResponseWriter, r *http.Request) {
	if s.mailer == nil {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	d := views.LoginLinkData{Login: strings.TrimSpace(r.PostFormValue("login")), Next: safeNext(r.PostFormValue("next"))}
	if !s.allow(s.authLimit, r) {
		d.Errors = map[string]string{"form": "err.rate_limited"}
		s.renderLoginLink(w, r, http.StatusTooManyRequests, d)
		return
	}
	if d.Login == "" {
		d.Errors = map[string]string{"login": "err.reset_login"}
		s.renderLoginLink(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	if msg, status := s.checkCaptcha(r, forum.CaptchaLoginLink); msg != "" {
		d.Errors = map[string]string{"captcha": msg}
		s.renderLoginLink(w, r, status, d)
		return
	}
	u, token, err := s.svc.RequestLoginLink(ctx, d.Login)
	switch {
	case errors.Is(err, forum.ErrMailLimit):
		s.log.Info("登录链接的邮件一小时内发得太多，这次不发", "user", u.Username)
	case err != nil:
		s.serverError(w, r, err)
		return
	case u != nil:
		m, err := s.loginLinkMail(ctx, u.Username, u.Email, token, d.Next)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.sendMail("login_link", u.Username, m)
	}
	d.Sent = true
	s.renderLoginLink(w, r, http.StatusOK, d)
}

// loginLinkConfirm 是邮件里的链接打开的页面：只看令牌对不对，不用掉它。
// 这个浏览器上已经登录着同一个账号时直接过去。
func (s *Server) loginLinkConfirm(w http.ResponseWriter, r *http.Request) {
	noTrace(w)
	if s.mailer == nil {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	d := views.LoginLinkConfirmData{Token: r.PathValue("token"), Next: safeNext(r.URL.Query().Get("next"))}
	u, err := s.svc.LoginLinkUser(ctx, d.Token)
	switch {
	case errors.Is(err, forum.ErrLoginLinkInvalid):
		d.Invalid = true
		s.renderLoginLinkConfirm(w, r, http.StatusNotFound, d)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	if me := currentUser(ctx); me != nil {
		if me.ID == u.ID {
			http.Redirect(w, r, d.Next, http.StatusSeeOther)
			return
		}
		d.Current = me
	}
	d.User = u
	s.renderLoginLinkConfirm(w, r, http.StatusOK, d)
}

func (s *Server) renderLoginLinkConfirm(w http.ResponseWriter, r *http.Request, status int, d views.LoginLinkConfirmData) {
	p := s.page(r, i18n.T(r.Context(), "maillogin.confirm_heading"))
	p.NoIndex = true
	s.render(w, r, status, views.LoginLinkConfirmPage(p, d))
}

// loginLinkUse 是确认页上的按钮：用掉令牌，登录。这个浏览器上原来登录着别的账号时先退掉它。
func (s *Server) loginLinkUse(w http.ResponseWriter, r *http.Request) {
	noTrace(w)
	if s.mailer == nil {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	d := views.LoginLinkConfirmData{Token: r.PathValue("token"), Next: safeNext(r.PostFormValue("next"))}
	if !s.allow(s.authLimit, r) {
		// 令牌留着，页面照旧，按钮上面说一句歇一会儿。
		u, err := s.svc.LoginLinkUser(ctx, d.Token)
		if err == nil {
			d.User, d.Error = u, "err.rate_limited"
		} else {
			d.Invalid = true
		}
		s.renderLoginLinkConfirm(w, r, http.StatusTooManyRequests, d)
		return
	}
	u, err := s.svc.UseLoginLink(ctx, d.Token)
	switch {
	case errors.Is(err, forum.ErrLoginLinkInvalid):
		d.Invalid = true
		s.renderLoginLinkConfirm(w, r, http.StatusNotFound, d)
		return
	case errors.As(err, &d.Banned):
		s.renderLoginLinkConfirm(w, r, http.StatusForbidden, d)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := s.svc.DeleteSession(ctx, c.Value); err != nil {
			s.log.Error("换账号时退出原来的登录失败", "err", err)
		}
	}
	if err := s.startSession(w, r, u); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.log.Info("用邮件里的链接登录了", "user", u.Username, "ip", client(ctx).ip)
	http.Redirect(w, r, d.Next, http.StatusSeeOther)
}
