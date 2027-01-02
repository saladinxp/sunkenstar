package web

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime/debug"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/turnstile"
	"sunkenstar/internal/video"
	"sunkenstar/internal/web/views"
)

type ctxKey int

const (
	keyUser ctxKey = iota
	keyApp         // 接口：来的是哪个外接应用
	keyClient
	keySession
)

type clientInfo struct {
	ip    string
	https bool
}

func currentUser(ctx context.Context) *ent.User {
	u, _ := ctx.Value(keyUser).(*ent.User)
	return u
}

// currentSession 是这个请求用的登录（"登录设备"里认出哪台是这台）。没登录时是 nil。
func currentSession(ctx context.Context) *ent.Session {
	x, _ := ctx.Value(keySession).(*ent.Session)
	return x
}

func client(ctx context.Context) clientInfo {
	c, _ := ctx.Value(keyClient).(clientInfo)
	return c
}

// recoverPanics 防止一个请求的 panic 让整个程序退出。
func (s *Server) recoverPanics(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.Error("panic", "err", v, "path", logPath(r), "stack", string(debug.Stack()))
				s.errorPage(w, r, http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// Unwrap 让 http.ResponseController（以后做 SSE 时会用到）能拿到底层的 ResponseWriter。
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// logPath 是写进日志的路径：找回密码、验证邮箱、邮件登录、退订链接里的令牌换成省略号，不进日志。
// 登录链接尤其要紧：谁拿到它，15 分钟内就能登录成链接的主人。
func logPath(r *http.Request) string {
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, "/reset/") && p != "/reset/done":
		return "/reset/…"
	case strings.HasPrefix(p, "/verify/") && p != "/verify/done" && p != "/verify/resend" && p != "/verify/email":
		return "/verify/…"
	case strings.HasPrefix(p, "/login/email/"):
		return "/login/email/…"
	case strings.HasPrefix(p, "/mail/off/"):
		return "/mail/off/…"
	}
	return p
}

// logRequests 记录每个请求。静态资源和健康检查太多，不记。
func (s *Server) logRequests(next http.Handler) http.Handler { return logRequests(s.log, next) }

func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/static/") || r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		log.Info("http",
			"method", r.Method,
			"path", logPath(r),
			"status", rec.status,
			"ms", time.Since(start).Milliseconds(),
			"ip", client(r.Context()).ip,
		)
	})
}

// csp 只允许本站的脚本和样式，所以页面里没有内联脚本和内联样式。
// iframe 只能来自支持的视频网站的播放器域名；视频直链可以是任何 https 地址（和图片一样）。
var csp = buildCSP("")

// cspCaptcha 是带人机验证框的页面用的（见 captcha.go）：多放行 Cloudflare Turnstile 的脚本和 iframe，别的页面不放行。
var cspCaptcha = buildCSP(turnstile.Origin)

// buildCSP 拼出 Content-Security-Policy，extra 是脚本和 iframe 都要多放行的地址。
func buildCSP(extra string) string {
	script, frame := "'self'", "https://"+strings.Join(video.FrameHosts, " https://")
	if extra != "" {
		script += " " + extra
		frame += " " + extra
	}
	return "default-src 'self'; img-src 'self' https: data:; media-src 'self' https:; " +
		"frame-src " + frame + "; " +
		"style-src 'self'; script-src " + script + "; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"
}

// securityHeaders 加上安全响应头。
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}

// withClientInfo 算出真实 IP 和是否 HTTPS。
// 只有请求来自信任的代理（默认只有本机）时，才看 X-Forwarded-For 和 X-Forwarded-Proto，
// 否则任何人都能伪造 IP 绕过限流。
func (s *Server) withClientInfo(next http.Handler) http.Handler {
	return withClientInfo(s.cfg.TrustedProxies, func() bool { return s.ext().cfg.HTTPS() }, next)
}

// always 说这个站的对外网址是不是 https：是的话，反向代理没告诉我们访客用的是 HTTPS 也按 HTTPS 算。
func withClientInfo(proxies []netip.Prefix, always func() bool, next http.Handler) http.Handler {
	trusted := func(a netip.Addr) bool {
		for _, p := range proxies {
			if p.Contains(a) {
				return true
			}
		}
		return false
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		remote, _ := netip.ParseAddr(host)
		remote = remote.Unmap()
		ip := remote
		https := r.TLS != nil
		if remote.IsValid() && trusted(remote) {
			// 从右往左找第一个不是代理的地址：最右边是离我们最近的一跳，最难伪造。
			hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
			for i := len(hops) - 1; i >= 0; i-- {
				a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
				if err != nil {
					break
				}
				ip = a.Unmap()
				if !trusted(ip) {
					break
				}
			}
			// 几层代理都往后加时是"https, http"，最前面的是访客用的那个。
			proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
			if strings.EqualFold(strings.TrimSpace(proto), "https") {
				https = true
			}
		}
		if ip.IsValid() {
			ip = behindCloudflare(ip, r.Header)
		}
		ipStr := host
		if ip.IsValid() {
			ipStr = ip.String()
		}
		ctx := context.WithValue(r.Context(), keyClient, clientInfo{ip: ipStr, https: https || always()})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// withLang 选择界面语言，顺便放进渲染时要用的图床地址（见 views/media.go）、盖着的图（见 views/veil.go）、会员叫什么（见 views/vip.go）
// 和统一登录叫什么（见 views/page.go 的 ProviderLabel）。
func (s *Server) withLang(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := i18n.WithLang(r.Context(), i18n.Detect(r, s.ext().cfg.Lang))
		ctx = views.WithImageHosts(ctx, func() map[string]bool { return s.imageHosts(r.Context()) })
		if s.svc.AnyVeiled() {
			ctx = views.WithVeils(ctx, s.svc.Veiled)
		}
		ctx = views.WithVIP(ctx, s.vipLook)
		ctx = views.WithOIDC(ctx, s.ext().cfg.OIDCName)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// withUser 根据会话 Cookie 找到登录用户。数据库出错时按游客处理，不让整个页面挂掉。
func (s *Server) withUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/static/") || isAPI(r) {
			next.ServeHTTP(w, r) // 开放接口只认令牌，不认登录的 Cookie（见 api.go）
			return
		}
		if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
			x, err := s.svc.SessionOf(r.Context(), c.Value)
			if err != nil {
				s.log.Error("读取会话失败", "err", err)
			}
			if x != nil {
				u := x.Edges.User
				ctx := context.WithValue(r.Context(), keyUser, u)
				r = r.WithContext(context.WithValue(ctx, keySession, x))
				touched, err := s.svc.TouchSession(ctx, x, client(ctx).ip, r.UserAgent())
				if err != nil && ctx.Err() == nil {
					s.log.Warn("记录登录设备的上次活动失败", "err", err) // 不影响打开页面
				}
				s.stepNow(w, r, x, touched)
				if forum.IsModerator(u) && r.Method != http.MethodGet && r.Method != http.MethodHead {
					// 删帖、置顶、改版块和设置：没登录的人也马上看到。
					defer s.forgetGuest()
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// requireUser 要求登录。没登录时跳到登录页，登录后回到原来的页面。
func (s *Server) requireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if currentUser(r.Context()) == nil {
			next := r.URL.RequestURI()
			if r.Method != http.MethodGet {
				// POST 之后跳回来是没有意义的，跳回来源页面。
				next = "/"
				if ref := r.Referer(); ref != "" {
					next = refererPath(ref, s.base)
				}
			}
			redirect(w, r, "/login?next="+url.QueryEscape(next))
			return
		}
		next(w, r)
	}
}

// requireMod 要求全站版主或管理员。
func (s *Server) requireMod(next http.HandlerFunc) http.HandlerFunc {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		if !forum.CanModerate(currentUser(r.Context())) {
			s.errorPage(w, r, http.StatusForbidden)
			return
		}
		next(w, r)
	})
}

// requireAnyMod 要求全站版主、管理员或者至少管着一个版块的版块版主；具体能不能动哪个主题，业务层再按版块查。
func (s *Server) requireAnyMod(next http.HandlerFunc) http.HandlerFunc {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		if !forum.IsModerator(currentUser(r.Context())) {
			s.errorPage(w, r, http.StatusForbidden)
			return
		}
		next(w, r)
	})
}

// requireAdmin 要求管理员。
func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		if u := currentUser(r.Context()); u.Role != user.RoleAdmin {
			s.errorPage(w, r, http.StatusForbidden)
			return
		}
		next(w, r)
	})
}

func refererPath(ref, base string) string {
	i := strings.Index(ref, "://")
	if i < 0 {
		return "/"
	}
	rest := ref[i+3:]
	if j := strings.Index(rest, "/"); j >= 0 {
		p := rest[j:]
		// 浏览器地址栏里带着子路径的前缀，站内的 next 一律是根路径的写法。
		if base != "" {
			if p == base {
				p = "/"
			} else if strings.HasPrefix(p, base+"/") || strings.HasPrefix(p, base+"?") {
				p = strings.TrimPrefix(p, base)
				if !strings.HasPrefix(p, "/") {
					p = "/" + p
				}
			}
		}
		return safeNext(p)
	}
	return "/"
}
