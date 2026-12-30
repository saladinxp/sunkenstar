package web

import (
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"

	"sunkenstar/internal/config"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/theme"
	"sunkenstar/internal/version"
	"sunkenstar/internal/web/views"
)

// StartingBody 是 Starting 时 /healthz 的回答：程序活着，论坛还没好。
const StartingBody = "starting\n"

// Starting 在换了新版本、正在备份和迁移数据库时顶替论坛，论坛大的话要几分钟：
// 打开的人看到"正在升级"，页面自己刷新；健康检查照样通过，不然面板、Docker 会以为坏了，备份到一半把它关掉。
type Starting struct {
	handler http.Handler
	next    atomic.Pointer[http.Handler]
}

// NewStarting 准备好这一页，论坛好了用 Handoff 交过去。
func NewStarting(cfg *config.Config, log *slog.Logger) (*Starting, error) {
	a, err := loadAssets()
	if err != nil {
		return nil, err
	}
	views.AssetURL = a.url
	mux := http.NewServeMux()
	mux.Handle("GET /static/", a.handler())
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(StartingBody))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// 503：搜索引擎知道过会儿再来，不会把这一页收进去。
		w.Header().Set("Retry-After", "10")
		ctx := i18n.WithLang(r.Context(), i18n.Detect(r, cfg.Lang))
		if isAPI(r) { // 外接应用、脚本等着的是 JSON
			e := &apiError{status: http.StatusServiceUnavailable, code: "starting", key: "api.err.starting"}
			apiJSON(w, e.status, e.body(ctx))
			return
		}
		w.Header().Set("Refresh", "5") // 不靠脚本，隔几秒自己再打开一次
		w.Header().Set("Cache-Control", "no-store")
		path := "/"
		if r.Method == http.MethodGet {
			path = cfg.BasePath() + r.URL.RequestURI()
		}
		p := views.Page{
			Title: i18n.T(ctx, "starting.title"), SiteName: cfg.SiteName, SiteDesc: cfg.SiteDesc,
			Path: path, Version: version.Version, Skin: cfg.Skin, Theme: cfg.Theme, Mode: modeOf(r),
			Bare: true, NoIndex: true, Base: cfg.BasePath(),
		}
		if c, err := r.Cookie("skin"); err == nil && theme.ValidSkin(c.Value) {
			p.Skin = c.Value
		}
		if p.SiteName == "" {
			p.SiteName = i18n.T(ctx, "site.name")
		}
		var buf strings.Builder
		if err := views.StartingPage(p).Render(ctx, &buf); err != nil {
			log.Error("渲染页面失败", "err", err)
			http.Error(w, "starting, please refresh", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(buf.String()))
	})
	h := withClientInfo(cfg.TrustedProxies, cfg.HTTPS, securityHeaders(mux))
	return &Starting{handler: withCompress(withBasePath(cfg.BasePath(), h))}, nil
}

// Handoff 把以后的请求都交给论坛。
func (s *Starting) Handoff(h http.Handler) { s.next.Store(&h) }

func (s *Starting) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h := s.next.Load(); h != nil {
		(*h).ServeHTTP(w, r)
		return
	}
	s.handler.ServeHTTP(w, r)
}
