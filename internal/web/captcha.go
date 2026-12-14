package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"sunkenstar/internal/captcha"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/turnstile"
	"sunkenstar/internal/web/views"
)

// 人机验证：后台"人机验证"里勾了的地方要先过一下。有两种：
//
//   - 自带的图形验证码（internal/captcha）：图里几个数字。不用配置，不连外面的服务，没开脚本也能用。
//   - Cloudflare Turnstile：配置里有 site key 和 secret 时用。显示表单时 withCaptcha 给 Page 填上 site key、换上放行
//     Cloudflare 的 CSP，页面最后加载它的脚本，app.js 把验证框渲染出来；令牌由服务器拿去核对。
//
// 配了 Turnstile 时，默认两种一起放：国内有时连不上 Cloudflare，加载不出来的人（和没开脚本的人）换成图形验证码；
// 服务器核对不了时，接下来几分钟都直接用图形验证码。站长也可以只用其中一种。
// 令牌和图都只能用一次，表单出错重新显示时整页刷新，验证也重新出来。

const (
	captchaTokenField  = "captcha_token"  // 图形验证码的令牌
	captchaAnswerField = "captcha_answer" // 填的数字

	// cfDownFor 是 Turnstile 核对不了以后，多久不再放它的验证框。
	cfDownFor = 3 * time.Minute
)

// captchaModes 说明 place 这个地方现在放哪些验证：cf 是 Turnstile，img 是图形验证码，都不放就是不用验证。
func (s *Server) captchaModes(ctx context.Context, place string) (cf, img bool) {
	c, err := s.svc.CaptchaSettings(ctx)
	if err != nil {
		s.log.Error("读取人机验证的设置失败", "err", err)
	}
	if !c.On(place) {
		return false, false
	}
	cf = s.ext().captcha != nil && c.Kind != forum.CaptchaImage
	img = !cf || c.Kind != forum.CaptchaTurnstile
	if cf && img && time.Now().UnixNano() < s.cfDown.Load() {
		cf = false
	}
	return cf, img
}

// turnstileUsed 说明访客现在会不会在哪个页面上遇到 Turnstile（隐私政策里要写明）。
func (s *Server) turnstileUsed(ctx context.Context) bool {
	if s.ext().captcha == nil {
		return false
	}
	c, err := s.svc.CaptchaSettings(ctx)
	if err != nil {
		s.log.Error("读取人机验证的设置失败", "err", err)
	}
	return (c.Any() || s.ext().sms != nil) && c.Kind != forum.CaptchaImage // 发短信验证码总是要验证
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

// withCaptcha 在要验证的页面上放好验证：Turnstile 的 site key（换上放行 Cloudflare 的 CSP）、一张新的图。
// 要在写响应之前调用。
func (s *Server) withCaptcha(w http.ResponseWriter, r *http.Request, p *views.Page, place string) {
	cf, img := s.captchaModes(r.Context(), place)
	if img {
		p.CaptchaImg = s.pics.Issue(place)
		// 刚才填的就是图形验证码，被退回来时还给他图。
		cf = cf && (r.Method != http.MethodPost || r.PostFormValue(captchaTokenField) == "")
	}
	if cf {
		p.Captcha = s.ext().cfg.TurnstileSiteKey
		w.Header().Set("Content-Security-Policy", cspCaptcha)
	}
}

// checkCaptcha 核对表单里的验证。通过（或者这里不用验证）时返回空串；
// 否则返回放进 FormError["captcha"] 的错误和响应的状态码。
func (s *Server) checkCaptcha(r *http.Request, place string) (string, int) {
	cf, img := s.captchaModes(r.Context(), place)
	if !cf && !img {
		return "", 0
	}
	turnstileNow := s.ext().captcha
	if turnstileNow == nil && cf { // 刚好在后台去掉了
		cf, img = false, true
	}
	token := r.PostFormValue(turnstile.Field)
	if cf && (token != "" || !img || r.PostFormValue(captchaTokenField) == "") {
		err := turnstileNow.Verify(r.Context(), token, place)
		switch {
		case err == nil:
			return "", 0
		case errors.Is(err, turnstile.ErrMissing):
			return "err.captcha_missing", http.StatusUnprocessableEntity
		case errors.Is(err, turnstile.ErrFailed):
			s.log.Info("人机验证没通过", "place", place, "ip", client(r.Context()).ip, "err", err)
			return "err.captcha_failed", http.StatusUnprocessableEntity
		}
		s.log.Error("人机验证核对不了", "place", place, "换成图形验证码", img, "err", err)
		if img {
			s.cfDown.Store(time.Now().Add(cfDownFor).UnixNano())
			return "err.captcha_switched", http.StatusServiceUnavailable
		}
		return "err.captcha_unavailable", http.StatusServiceUnavailable
	}
	err := s.pics.Check(r.PostFormValue(captchaTokenField), r.PostFormValue(captchaAnswerField), place)
	if err == nil {
		return "", 0
	}
	if errors.Is(err, captcha.ErrMissing) && token != "" {
		return "err.captcha_switched", http.StatusUnprocessableEntity // 打开页面时还是 Turnstile
	}
	return picErr(err), http.StatusUnprocessableEntity
}

func picErr(err error) string {
	switch {
	case errors.Is(err, captcha.ErrMissing):
		return "err.captcha_img_missing"
	case errors.Is(err, captcha.ErrWrong):
		return "err.captcha_img_wrong"
	}
	return "err.captcha_img_expired"
}

// captchaImage 返回图形验证码的图。同一个地址永远是同一张图，可以缓存。
func (s *Server) captchaImage(w http.ResponseWriter, r *http.Request) {
	if !s.allow(s.picLimit, r) {
		http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
		return
	}
	b, err := s.pics.Image(r.PathValue("token"))
	if err != nil {
		http.NotFound(w, r) // 过期了，或者程序重启过
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=600")
	_, _ = w.Write(b)
}

// captchaCheck 在填完数字、还没交表单时先看一眼对不对（app.js 用）：对了返回 ok，交表单时还会核对一遍；
// 不对就换一张，免得整张表单交上去再退回来、密码重输。没填就是"换一张"。
func (s *Server) captchaCheck(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	var out struct {
		OK    bool   `json:"ok"`
		Token string `json:"token,omitempty"` // 新的一张
		Msg   string `json:"msg,omitempty"`
	}
	place, answer := r.PostFormValue("place"), r.PostFormValue("answer")
	status := http.StatusOK
	switch {
	case !slices.Contains(forum.CaptchaPlaces, place) && place != forum.CaptchaLoginLink && place != forum.CaptchaPhone:
		status = http.StatusBadRequest
	case !s.allow(s.picLimit, r):
		status, out.Msg = http.StatusTooManyRequests, i18n.T(r.Context(), "err.rate_limited")
	default:
		err := s.pics.Peek(r.PostFormValue("token"), answer, place)
		if out.OK = err == nil; !out.OK {
			out.Token = s.pics.Issue(place)
			if captcha.Clean(answer) != "" {
				out.Msg = i18n.T(r.Context(), picErr(err))
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, out)
}

// ---- 后台 ----

func (s *Server) captchaAdmin(w http.ResponseWriter, r *http.Request) {
	s.showCaptchaAdmin(w, r, http.StatusOK, func(d *views.CaptchaAdminData) {
		d.Saved, d.Done = r.URL.Query().Get("saved") == "1", r.URL.Query().Get("done")
	})
}

func (s *Server) captchaSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	c := forum.CaptchaSettingsOf(r.PostForm["place"])
	c.Kind = r.PostFormValue("kind")
	if !r.PostForm.Has("kind") { // 没配 Turnstile 时没得选，以前选的留着
		old, err := s.svc.CaptchaSettings(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		c.Kind = old.Kind
	}
	if err := s.svc.SetCaptchaSettings(ctx, currentUser(ctx), c); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("改了人机验证的设置", "kind", c.Kind, "register", c.Register, "forgot", c.Forgot, "login", c.Login, "thread", c.Thread)
	redirect(w, r, "/admin/captcha?saved=1")
}

// showCaptchaAdmin 重新显示这一页，fill 填上没存成的 Turnstile 那几项。
func (s *Server) showCaptchaAdmin(w http.ResponseWriter, r *http.Request, status int, fill func(*views.CaptchaAdminData)) {
	c, err := s.svc.CaptchaSettings(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.renderCaptchaAdmin(w, r, status, c, fill)
}

func (s *Server) renderCaptchaAdmin(w http.ResponseWriter, r *http.Request, status int, c forum.CaptchaSettings, fill func(*views.CaptchaAdminData)) {
	d := views.CaptchaAdminData{
		Configured: s.ext().captcha != nil,
		SiteKey:    s.ext().cfg.TurnstileSiteKey,
		Settings:   c,
		SMS:        s.ext().sms != nil,
		Turnstile:  s.turnstileForm(),
	}
	fill(&d)
	noStore(w)
	s.render(w, r, status, views.CaptchaAdminPage(s.page(r, i18n.T(r.Context(), "captcha.heading")), d))
}
