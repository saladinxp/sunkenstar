package web

import (
	"context"
	"errors"
	"net/http"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/turnstile"
	"sunkenstar/internal/web/views"
)

// 人机验证（Cloudflare Turnstile）：配置里有 site key 和 secret 时，后台"人机验证"里勾了的地方要先过一下验证。
//
//   - 显示表单时：withCaptcha 给 Page 填上 site key、换上放行 Cloudflare 的 CSP；模板在提交按钮上面放一个验证框，
//     页面最后加载 Cloudflare 的脚本，app.js 把框渲染出来。
//   - 提交时：checkCaptcha 核对表单里的令牌。令牌只能用一次，表单出错重新显示时整页刷新，验证框也重新出来。
//   - 连不上 Cloudflare、secret 配错了，都不放行（提示稍后再试，详情写日志）；站长把配置里的 key 删掉、重启就关掉了。

// captchaOn 说明 place 这个地方现在要不要验证：配好了 key，后台也勾了。
func (s *Server) captchaOn(ctx context.Context, place string) bool {
	if s.captcha == nil {
		return false
	}
	c, err := s.svc.CaptchaSettings(ctx)
	if err != nil {
		s.log.Error("读取人机验证的设置失败", "err", err)
	}
	return c.On(place)
}

// captchaUsed 说明访客现在会不会在哪个页面上遇到人机验证（配好了 key，后台也勾了至少一处）。
func (s *Server) captchaUsed(ctx context.Context) bool {
	if s.captcha == nil {
		return false
	}
	c, err := s.svc.CaptchaSettings(ctx)
	if err != nil {
		s.log.Error("读取人机验证的设置失败", "err", err)
	}
	return c.Any()
}

// captchaExempt 说明 u 发新主题时不用验证：管理员和版主（包括版块版主）。
func captchaExempt(u *ent.User) bool { return forum.CanModerate(u) || forum.IsModerator(u) }

// checkThreadCaptcha 是发新主题时的人机验证，管理员和版主不用。返回值和 checkCaptcha 一样。
func (s *Server) checkThreadCaptcha(r *http.Request, u *ent.User) (string, int) {
	if captchaExempt(u) {
		return "", 0
	}
	return s.checkCaptcha(r, forum.CaptchaThread)
}

// withCaptcha 在要验证的页面上填上 site key，换上放行 Cloudflare 的 CSP。要在写响应之前调用。
func (s *Server) withCaptcha(w http.ResponseWriter, r *http.Request, p *views.Page, place string) {
	if !s.captchaOn(r.Context(), place) {
		return
	}
	p.Captcha = s.cfg.TurnstileSiteKey
	w.Header().Set("Content-Security-Policy", cspCaptcha)
}

// checkCaptcha 核对表单里的令牌。通过（或者这里不用验证）时返回空串；
// 否则返回放进 FormError["captcha"] 的错误和响应的状态码。
func (s *Server) checkCaptcha(r *http.Request, place string) (string, int) {
	if !s.captchaOn(r.Context(), place) {
		return "", 0
	}
	err := s.captcha.Verify(r.Context(), r.PostFormValue(turnstile.Field), place)
	switch {
	case err == nil:
		return "", 0
	case errors.Is(err, turnstile.ErrMissing):
		return "err.captcha_missing", http.StatusUnprocessableEntity
	case errors.Is(err, turnstile.ErrFailed):
		s.log.Info("人机验证没通过", "place", place, "ip", client(r.Context()).ip, "err", err)
		return "err.captcha_failed", http.StatusUnprocessableEntity
	default:
		s.log.Error("人机验证核对不了", "place", place, "err", err)
		return "err.captcha_unavailable", http.StatusServiceUnavailable
	}
}

// ---- 后台 ----

func (s *Server) captchaAdmin(w http.ResponseWriter, r *http.Request) {
	c, err := s.svc.CaptchaSettings(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.renderCaptchaAdmin(w, r, c, r.URL.Query().Get("saved") == "1")
}

func (s *Server) captchaSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	c := forum.CaptchaSettingsOf(r.PostForm["place"])
	if err := s.svc.SetCaptchaSettings(ctx, currentUser(ctx), c); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("改了人机验证的设置", "register", c.Register, "forgot", c.Forgot, "login", c.Login, "thread", c.Thread)
	redirect(w, r, "/admin/captcha?saved=1")
}

func (s *Server) renderCaptchaAdmin(w http.ResponseWriter, r *http.Request, c forum.CaptchaSettings, saved bool) {
	d := views.CaptchaAdminData{
		Configured: s.captcha != nil,
		SiteKey:    s.cfg.TurnstileSiteKey,
		Settings:   c,
		Saved:      saved,
	}
	s.render(w, r, http.StatusOK, views.CaptchaAdminPage(s.page(r, i18n.T(r.Context(), "captcha.heading")), d))
}
