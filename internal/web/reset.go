package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/mail"
	"sunkenstar/internal/web/views"
)

// ---- 找回密码 ----

func (s *Server) mailFrom() string { return s.mailFromText }

// sendMail 在后台发信：访客不用等邮件服务器，"账号存不存在"也不会从响应快慢里看出来。
// 结果记日志（记用户名，不记邮箱）。
func (s *Server) sendMail(kind, username string, m mail.Message) {
	s.mailWG.Add(1)
	go func() {
		defer s.mailWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := s.mailer.Send(ctx, m); err != nil {
			s.log.Error("发邮件失败", "kind", kind, "user", username, "err", err)
			return
		}
		s.log.Info("发了邮件", "kind", kind, "user", username)
	}()
}

// WaitMail 等后台还没发完的信，最多等到 ctx 结束（退出程序前调用）。
func (s *Server) WaitMail(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		s.mailWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// noTrace 用在带令牌的页面上：不缓存，也不把地址（里面有令牌）通过 Referer 带给别的网站。
// 不能用 no-referrer：那样页面上的表单提交时 Origin 是 null，网站没有 HTTPS 时浏览器又不发
// Sec-Fetch-Site，会被跨站防护当成别的网站拦下。
func noTrace(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "same-origin")
}

func (s *Server) forgotForm(w http.ResponseWriter, r *http.Request) {
	d := views.ForgotData{Login: r.URL.Query().Get("login"), Mail: s.mailer != nil}
	p := s.authPage(r, i18n.T(r.Context(), "forgot.heading"))
	if d.Mail {
		s.withCaptcha(w, r, &p, forum.CaptchaForgot)
	}
	s.render(w, r, http.StatusOK, views.ForgotPage(p, d))
}

func (s *Server) forgot(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	d := views.ForgotData{Login: strings.TrimSpace(r.PostFormValue("login")), Mail: s.mailer != nil}
	show := func(status int) {
		p := s.authPage(r, i18n.T(ctx, "forgot.heading"))
		if d.Mail && !d.Sent {
			s.withCaptcha(w, r, &p, forum.CaptchaForgot)
		}
		s.render(w, r, status, views.ForgotPage(p, d))
	}
	if s.mailer == nil {
		show(http.StatusOK)
		return
	}
	if !s.allow(s.authLimit, r) {
		d.Errors = map[string]string{"form": "err.rate_limited"}
		show(http.StatusTooManyRequests)
		return
	}
	if d.Login == "" {
		d.Errors = map[string]string{"login": "err.reset_login"}
		show(http.StatusUnprocessableEntity)
		return
	}
	if msg, status := s.checkCaptcha(r, forum.CaptchaForgot); msg != "" {
		d.Errors = map[string]string{"captcha": msg}
		show(status)
		return
	}
	u, token, err := s.svc.RequestReset(ctx, d.Login)
	switch {
	case errors.Is(err, forum.ErrMailLimit):
		// 对外照样说"发了"，不然就能试出账号存在。
		s.log.Info("找回密码的邮件一小时内发得太多，这次不发", "user", u.Username)
	case err != nil:
		s.serverError(w, r, err)
		return
	case u != nil:
		m, err := s.resetMail(ctx, u.Username, u.Email, token)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.sendMail("reset", u.Username, m)
	}
	d.Sent = true
	show(http.StatusOK)
}

func (s *Server) resetForm(w http.ResponseWriter, r *http.Request) {
	noTrace(w)
	token := r.PathValue("token")
	u, err := s.svc.ResetUser(r.Context(), token)
	s.renderReset(w, r, token, u, err, nil)
}

// renderReset 显示设置新密码页；err 是 ErrResetInvalid 时显示"链接无效"。
func (s *Server) renderReset(w http.ResponseWriter, r *http.Request, token string, u *ent.User, err error, errs map[string]string) {
	d := views.ResetData{Token: token, Errors: errs}
	status := http.StatusOK
	switch {
	case errors.Is(err, forum.ErrResetInvalid):
		d.Invalid, status = true, http.StatusNotFound
	case err != nil:
		s.serverError(w, r, err)
		return
	default:
		d.Username = u.Username
		if len(errs) > 0 {
			status = http.StatusUnprocessableEntity
			if errs["form"] == "err.rate_limited" {
				status = http.StatusTooManyRequests
			}
		}
	}
	s.render(w, r, status, views.ResetPage(s.page(r, i18n.T(r.Context(), "reset.heading")), d))
}

func (s *Server) reset(w http.ResponseWriter, r *http.Request) {
	noTrace(w)
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	token := r.PathValue("token")
	if !s.allow(s.authLimit, r) {
		u, err := s.svc.ResetUser(ctx, token)
		s.renderReset(w, r, token, u, err, map[string]string{"form": "err.rate_limited"})
		return
	}
	u, err := s.svc.ResetPassword(ctx, token, r.PostFormValue("password"))
	var fe forum.FormError
	if errors.As(err, &fe) {
		u, err := s.svc.ResetUser(ctx, token)
		s.renderReset(w, r, token, u, err, fe)
		return
	}
	if err != nil {
		s.renderReset(w, r, token, nil, err, nil)
		return
	}
	s.log.Info("通过找回密码设置了新密码", "user", u.Username, "ip", client(ctx).ip)
	if s.mailer != nil {
		if m, err := s.passwordChangedMail(ctx, u.Username, u.Email, client(ctx).ip, s.svc.Now()); err == nil {
			s.sendMail("password_changed", u.Username, m)
		} else {
			s.log.Error("生成密码已修改的提醒邮件失败", "err", err)
		}
	}
	// 被封禁的人改了密码也不能登录（一般到不了这里：被封禁的不发找回密码的邮件）。
	// 打开了两步验证的人还要填验证码：能收到邮件不等于拿着手机。
	to := "/reset/done"
	if !s.svc.Restriction(u).Ban() {
		if to, err = s.signIn(w, r, u, to, "2fa.after_reset"); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (s *Server) resetDone(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, views.ResetDonePage(s.page(r, i18n.T(r.Context(), "reset.done_heading"))))
}

// resetLink 是管理员在别人的个人主页上生成重置密码的链接（没配邮件的站用它）。
func (s *Server) resetLink(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	target, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	u, token, err := s.svc.AdminResetToken(ctx, currentUser(ctx), target.ID)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	site, _ := s.siteURL(r)
	link := site + "/reset/" + url.PathEscape(token)
	w.Header().Set("Cache-Control", "no-store")
	if isHTMX(r) {
		s.render(w, r, http.StatusOK, views.ResetLink(link))
		return
	}
	s.render(w, r, http.StatusOK, views.ResetLinkPage(s.page(r, i18n.T(ctx, "reset.admin_title")), u.Username, link))
}

// mailData 是管理页"邮件"区块的数据。
func (s *Server) mailData(r *http.Request) views.MailData {
	d := views.MailData{On: s.mailer != nil, Verify: s.svc.VerifyEmail}
	if d.On {
		d.Server, d.From = s.mailer.Name(), s.mailFrom()
	}
	if u := currentUser(r.Context()); u != nil {
		d.To = u.Email
	}
	return d
}

// mailTest 给管理员自己发一封测试邮件。这里要当场知道结果，所以不在后台发。
func (s *Server) mailTest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	errMsg := ""
	if s.mailer == nil {
		errMsg = i18n.T(ctx, "admin.mail_off")
	} else if m, err := s.testMail(ctx, u.Username, u.Email); err != nil {
		errMsg = err.Error()
	} else {
		sctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		err := s.mailer.Send(sctx, m)
		cancel()
		if err != nil {
			s.log.Warn("测试邮件发送失败", "err", err)
			errMsg = err.Error()
		} else {
			s.log.Info("发了测试邮件", "user", u.Username)
		}
	}
	if !isHTMX(r) {
		http.Redirect(w, r, "/admin#mail", http.StatusSeeOther)
		return
	}
	s.render(w, r, http.StatusOK, views.MailTestResult(u.Email, errMsg))
}
