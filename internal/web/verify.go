package web

import (
	"errors"
	"net/http"
	"net/url"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 验证邮箱 ----

// sendVerifyMail 给 u 生成验证令牌并在后台发信。不需要验证时什么也不做；
// 一小时内发得太多时返回 forum.ErrMailLimit。
func (s *Server) sendVerifyMail(r *http.Request, u *ent.User) error {
	ctx := r.Context()
	token, err := s.svc.VerifyToken(ctx, u)
	if err != nil || token == "" {
		return err
	}
	m, err := s.verifyMail(ctx, u.Username, u.Email, token)
	if err != nil {
		return err
	}
	s.sendMail("verify", u.Username, m)
	return nil
}

// verifyPage 是"验证邮箱"页：告诉还没验证的人信发到了哪，可以重发，邮箱填错了可以改。
func (s *Server) verifyPage(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r.Context())
	if !s.svc.NeedsVerify(u) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.renderVerify(w, r, views.VerifyData{Email: u.Email, NoPass: u.PasswordHash == "", Sent: r.URL.Query().Get("sent") == "1"}, http.StatusOK)
}

func (s *Server) renderVerify(w http.ResponseWriter, r *http.Request, d views.VerifyData, status int) {
	s.render(w, r, status, views.VerifyPage(s.page(r, i18n.T(r.Context(), "verify.heading")), d))
}

// verifyResend 重发验证邮件。
func (s *Server) verifyResend(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	u := currentUser(r.Context())
	if !s.svc.NeedsVerify(u) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	d := views.VerifyData{Email: u.Email, NoPass: u.PasswordHash == ""}
	if !s.allowMe(s.authLimit, r) {
		d.Errors = map[string]string{"form": "err.rate_limited"}
		s.renderVerify(w, r, d, http.StatusTooManyRequests)
		return
	}
	err := s.sendVerifyMail(r, u)
	switch {
	case errors.Is(err, forum.ErrMailLimit):
		d.Errors = map[string]string{"form": "verify.limit"}
		s.renderVerify(w, r, d, http.StatusTooManyRequests)
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/verify?sent=1", http.StatusSeeOther)
}

// verifyChangeEmail 让还没验证的人改邮箱（注册时填错了），改好以后往新邮箱发验证邮件。
func (s *Server) verifyChangeEmail(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	if !s.svc.NeedsVerify(u) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	d := views.VerifyData{Email: u.Email, NoPass: u.PasswordHash == "", NewEmail: r.PostFormValue("email"), Change: true}
	// 要输入密码，和登录一样限流，免得被人拿来试密码。
	if !s.allowMe(s.authLimit, r) {
		d.Errors = map[string]string{"change": "err.rate_limited"}
		s.renderVerify(w, r, d, http.StatusTooManyRequests)
		return
	}
	nu, err := s.svc.ChangeEmail(ctx, u, d.NewEmail, r.PostFormValue("password"))
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		d.Errors = fe
		s.renderVerify(w, r, d, http.StatusUnprocessableEntity)
		return
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("没验证邮箱的账号改了邮箱", "user", nu.Username, "ip", client(ctx).ip)
	if err := s.sendVerifyMail(r, nu); err != nil && !errors.Is(err, forum.ErrMailLimit) {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/verify?sent=1", http.StatusSeeOther)
}

// verifyForm 是验证邮件里的链接打开的页面。要再点一下按钮才算验证：
// 有的邮箱会自动打开信里的链接做安全检查，光打开不能算本人确认过。
func (s *Server) verifyForm(w http.ResponseWriter, r *http.Request) {
	noTrace(w)
	token := r.PathValue("token")
	u, err := s.svc.VerifyUser(r.Context(), token)
	if err != nil && !errors.Is(err, forum.ErrVerifyInvalid) {
		s.serverError(w, r, err)
		return
	}
	d := views.VerifyConfirmData{Token: token, Invalid: err != nil}
	if u != nil {
		d.Username = u.Username
	}
	s.renderVerifyConfirm(w, r, d)
}

func (s *Server) renderVerifyConfirm(w http.ResponseWriter, r *http.Request, d views.VerifyConfirmData) {
	status := http.StatusOK
	if d.Invalid {
		status = http.StatusNotFound
	}
	s.render(w, r, status, views.VerifyConfirmPage(s.page(r, i18n.T(r.Context(), "verify.heading")), d))
}

// verifyConfirm 用令牌把邮箱标成已验证。不用登录：能打开这封信的人就是邮箱的主人。
func (s *Server) verifyConfirm(w http.ResponseWriter, r *http.Request) {
	noTrace(w)
	ctx := r.Context()
	if !s.allow(s.authLimit, r) {
		s.errorMsg(w, r, http.StatusTooManyRequests, "err.rate_limited")
		return
	}
	u, err := s.svc.ConfirmEmail(ctx, r.PathValue("token"))
	if errors.Is(err, forum.ErrVerifyInvalid) {
		s.renderVerifyConfirm(w, r, views.VerifyConfirmData{Invalid: true})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.log.Info("验证了邮箱", "user", u.Username)
	s.greet(r, u.ID)
	// 跳到新页面再显示结果：这样页头读到的是验证以后的账号，不会还挂着"请验证邮箱"。
	http.Redirect(w, r, "/verify/done", http.StatusSeeOther)
}

func (s *Server) verifyDone(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, views.VerifyDonePage(s.page(r, i18n.T(r.Context(), "verify.done_heading"))))
}

// adminVerify 是管理员在别人的个人主页上把邮箱标成已验证。
func (s *Server) adminVerify(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	target, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	u, err := s.svc.AdminVerify(ctx, currentUser(ctx), target.ID)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.greet(r, u.ID)
	redirect(w, r, "/u/"+url.PathEscape(target.Username)+"#ban")
}
