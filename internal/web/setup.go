package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/time/rate"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/theme"
	"sunkenstar/internal/version"
	"sunkenstar/internal/web/views"
)

// SetupCodeFile 是数据目录里存安装码的文件，装好以后删掉。
const SetupCodeFile = "setup-code.txt"

// Setup 是网页安装向导。论坛还没有任何用户时，main 先用它顶替论坛：所有页面都跳到 /setup。
//
// 装好以后（Done 关闭），main 按新写的配置文件启动论坛，再用 Handoff 把请求交过去；
// 中间这一小会儿进来的请求先等着，不会看到错误页。
//
// 谁先打开网站谁就能装、变成管理员，所以要填安装码：启动日志里有，数据目录的 setup-code.txt 里也有。
type Setup struct {
	cfg      *config.Config
	log      *slog.Logger
	assets   *assets
	code     string // 规范化以后的安装码（12 个字符，没有短横线）
	codeFile string
	dbChoice bool
	inBox    bool // 在容器里跑
	limit    *limiter
	handler  http.Handler

	mu    sync.Mutex // 同一时间只处理一个安装请求
	done  chan struct{}
	ready chan struct{}
	next  atomic.Pointer[http.Handler]
	admin string // 装好以后的管理员用户名（给日志用）
	fresh string // 装好时自动登录的会话（令牌的哈希）：论坛接手以后算刚登录的

	job    *setupJob // 正在从旧站或备份文件恢复数据（受 mu 保护）
	failed *setupJob // 上一次恢复失败了：回到表单时显示原因

	lang atomic.Value // 最近打开安装页的人看的语言
}

// SetupOptions 是安装向导的选项。
type SetupOptions struct {
	// DBChoice 表示能在网页上选数据库。数据库已经用命令行参数、环境变量或配置文件指定过时为 false，
	// 这时只用指定的那个。
	DBChoice bool
	// Container 表示论坛跑在容器里：连 PostgreSQL 时不能填 127.0.0.1，安装的命令也不一样。
	Container bool
}

// NewSetup 创建安装向导，并准备好安装码（沿用数据目录里上次生成的，没有就新生成一个）。
func NewSetup(cfg *config.Config, log *slog.Logger, opt SetupOptions) (*Setup, error) {
	a, err := loadAssets()
	if err != nil {
		return nil, err
	}
	views.AssetURL = a.url
	s := &Setup{
		cfg:      cfg,
		log:      log,
		assets:   a,
		codeFile: filepath.Join(cfg.DataDir, SetupCodeFile),
		dbChoice: opt.DBChoice,
		inBox:    opt.Container,
		limit:    newLimiter(rate.Every(3*time.Second), 10),
		done:     make(chan struct{}),
		ready:    make(chan struct{}),
	}
	s.code = s.loadCode()

	cop := http.NewCrossOriginProtection()
	if o := cfg.Origin(); o != "" {
		if err := cop.AddTrustedOrigin(o); err != nil {
			return nil, err
		}
	}
	mux := http.NewServeMux()
	mux.Handle("GET /static/", a.handler())
	mux.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, a.url("favicon.svg"), http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("User-agent: *\nDisallow: /\n"))
	})
	// 安装期间 Docker 的健康检查也要通过，不然容器会被当成坏了重启。
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("setup\n"))
	})
	mux.HandleFunc("GET /lang/{code}", s.setLang)
	mux.HandleFunc("GET /setup", s.form)
	mux.HandleFunc("POST /setup", s.submit)
	mux.HandleFunc("POST /setup/db-test", s.testDB)
	mux.HandleFunc("GET /setup/progress", s.progress)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		http.Error(w, "SunkenStar is not set up yet: open /setup", http.StatusServiceUnavailable)
	})

	var h http.Handler = mux
	h = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lang := i18n.Detect(r, cfg.Lang)
		if strings.HasPrefix(r.URL.Path, "/setup") {
			s.lang.Store(lang)
		}
		mux.ServeHTTP(w, r.WithContext(i18n.WithLang(r.Context(), lang)))
	})
	h = cop.Handler(h)
	h = securityHeaders(h)
	h = logRequests(log, h)
	h = withClientInfo(cfg.TrustedProxies, cfg.HTTPS, h)
	s.handler = withCompress(withBasePath(cfg.BasePath(), h))
	return s, nil
}

// Lang 是最近打开安装页的人看的语言，还没人打开时是 cfg 里的。页面上连不上数据库之类的原因跟着它说。
func (s *Setup) Lang() string {
	if l, ok := s.lang.Load().(string); ok {
		return l
	}
	return s.cfg.Lang
}

// Code 是给人看的安装码，比如 7K3M-Q9TX-4HNP。
func (s *Setup) Code() string { return s.code[:4] + "-" + s.code[4:8] + "-" + s.code[8:] }

// CodeFile 是存安装码的文件；写不进去时安装码只在启动日志里。
func (s *Setup) CodeFile() string { return s.codeFile }

// Done 在安装完成时关闭。
func (s *Setup) Done() <-chan struct{} { return s.done }

// Admin 是安装时建的管理员用户名，Done 关闭以后才有值。
func (s *Setup) Admin() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.admin
}

// Handoff 把以后的请求都交给论坛。
func (s *Setup) Handoff(h http.Handler) {
	s.mu.Lock()
	fresh := s.fresh
	s.mu.Unlock()
	if srv, ok := h.(*Server); ok && fresh != "" {
		srv.proofs.add(fresh, srv.svc.Now())
	}
	s.next.Store(&h)
	close(s.ready)
}

func (s *Setup) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h := s.next.Load(); h != nil {
		(*h).ServeHTTP(w, r)
		return
	}
	select {
	case <-s.done:
	default:
		s.handler.ServeHTTP(w, r)
		return
	}
	// 已经装好，论坛正在启动：等它好了再处理，一般不到一秒。
	t := time.NewTimer(30 * time.Second)
	defer t.Stop()
	select {
	case <-s.ready:
		(*s.next.Load()).ServeHTTP(w, r)
	case <-t.C:
		http.Error(w, "starting, please refresh", http.StatusServiceUnavailable)
	case <-r.Context().Done():
	}
}

// ---- 安装码 ----

// 安装码用的字符：去掉了容易看错的 0、1、I、L、O、U。12 个字符约 59 位，再加上按 IP 限流，猜不出来。
const codeAlphabet = "23456789ABCDEFGHJKMNPQRSTVWXYZ"

// normalizeCode 去掉空格和短横线、转成大写，复制粘贴时多带了什么都不要紧。
func normalizeCode(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func validCode(c string) bool {
	if len(c) != 12 {
		return false
	}
	for i := 0; i < len(c); i++ {
		if !strings.ContainsRune(codeAlphabet, rune(c[i])) {
			return false
		}
	}
	return true
}

func newCode() string {
	b := make([]byte, 12)
	for i := range b {
		// 拒绝采样，每个字符等概率
		for {
			var x [1]byte
			_, _ = rand.Read(x[:])
			if int(x[0]) < 256/len(codeAlphabet)*len(codeAlphabet) {
				b[i] = codeAlphabet[int(x[0])%len(codeAlphabet)]
				break
			}
		}
	}
	return string(b)
}

// loadCode 沿用上次的安装码（重启以后日志里的链接还能用），没有就生成新的写进文件。
func (s *Setup) loadCode() string {
	if b, err := os.ReadFile(s.codeFile); err == nil {
		if c := normalizeCode(string(b)); validCode(c) {
			return c
		}
	}
	c := newCode()
	if err := os.MkdirAll(filepath.Dir(s.codeFile), 0o750); err == nil {
		err = os.WriteFile(s.codeFile, []byte(c[:4]+"-"+c[4:8]+"-"+c[8:]+"\n"), 0o600)
		if err != nil {
			s.log.Warn("安装码写不进数据目录，只能在启动日志里看", "err", err)
		}
	}
	return c
}

func (s *Setup) checkCode(input string) bool {
	return subtle.ConstantTimeCompare([]byte(normalizeCode(input)), []byte(s.code)) == 1
}

// ---- 页面 ----

func (s *Setup) page(r *http.Request) views.Page {
	name := s.cfg.SiteName
	if name == "" {
		name = i18n.T(r.Context(), "site.name")
	}
	return views.Page{
		Title:    i18n.T(r.Context(), "setup.heading"),
		SiteName: name,
		SiteDesc: s.cfg.SiteDesc,
		Path:     r.URL.RequestURI(),
		Version:  version.Version,
		Skin:     s.cfg.Skin,
		Theme:    s.cfg.Theme,
		Mode:     modeOf(r),
		Bare:     true,
		Base:     s.cfg.BasePath(),
	}
}

// 站点设置里，表单字段和配置项的对应关系。
var setupFields = []struct{ field, key string }{
	{"site_name", "SUNKENSTAR_SITE_NAME"},
	{"site_desc", "SUNKENSTAR_SITE_DESC"},
	{"base_url", "SUNKENSTAR_BASE_URL"},
	{"lang", "SUNKENSTAR_LANG"},
	{"skin", "SUNKENSTAR_SKIN"},
	{"theme", "SUNKENSTAR_THEME"},
}

// data 是表单的初始值：配置里已经有的就用配置里的。
// full 表示访客填对了安装码，可以看服务器上的完整路径；没填对时只显示文件名，不把目录结构露给随便来的人。
func (s *Setup) data(r *http.Request, full bool) views.SetupData {
	d := views.SetupData{
		Mode:       setupMode(r.URL.Query().Get("mode")),
		Code:       r.URL.Query().Get("code"),
		DBChoice:   s.dbChoice,
		DB:         "sqlite",
		SQLitePath: filepath.Join(s.cfg.DataDir, "sunkenstar.db"),
		Container:  s.inBox,
		PG:         views.NewSetupPG(s.inBox),
		Site: views.SetupSite{
			Name: s.cfg.SiteName, Desc: s.cfg.SiteDesc, BaseURL: s.cfg.BaseURL,
			Lang: s.cfg.Lang, Skin: s.cfg.Skin, Theme: s.cfg.Theme,
		},
		Locked:     map[string]string{},
		ConfigFile: s.cfg.File,
	}
	d.SQLitePath = s.showPath(r.Context(), d.SQLitePath, full)
	d.ConfigFile = s.showPath(r.Context(), d.ConfigFile, full)
	if !s.dbChoice {
		d.DB = s.cfg.DBDriver
		d.DBFixed = s.dbFixedText(r.Context(), full)
	}
	for _, f := range setupFields {
		switch s.cfg.Source(f.key) {
		case config.FromEnv:
			d.Locked[f.field] = f.key
		case config.FromFlag:
			d.Locked[f.field] = "--" + config.FlagName(f.key)
		}
	}
	// 语言没设置过就用访客现在的语言；对外地址没设置过就按这次访问的地址猜一个。
	if s.cfg.Source("SUNKENSTAR_LANG") == "" {
		d.Site.Lang = i18n.Lang(r.Context())
	}
	if d.Site.BaseURL == "" {
		scheme := "http"
		if client(r.Context()).https {
			scheme = "https"
		}
		d.Site.BaseURL = scheme + "://" + r.Host
	}
	return d
}

// showPath 是页面上显示的文件位置：填对安装码时是绝对路径，否则只有文件名。
func (s *Setup) showPath(ctx context.Context, path string, full bool) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if full {
		return abs
	}
	if dir, err := filepath.Abs(s.cfg.DataDir); err == nil && filepath.Dir(abs) == dir {
		return i18n.T(ctx, "setup.in_data_dir", filepath.Base(abs))
	}
	return filepath.Base(abs)
}

func (s *Setup) dbFixedText(ctx context.Context, full bool) string {
	if s.cfg.DBDriver == "postgres" {
		host := "…"
		if u, err := url.Parse(s.cfg.DBDSN); err == nil && full {
			host = u.Host + u.Path // 不显示用户名和密码
		}
		return i18n.T(ctx, "setup.db_fixed_pg", host)
	}
	path := s.cfg.DBDSN
	if !strings.HasPrefix(path, "file:") {
		path = s.showPath(ctx, path, full)
	} else if !full {
		path = "…"
	}
	return i18n.T(ctx, "setup.db_fixed_sqlite", path)
}

func (s *Setup) render(w http.ResponseWriter, r *http.Request, status int, d views.SetupData) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "same-origin") // 链接里带着安装码，不给别的网站；为什么不是 no-referrer 见 noTrace
	var buf strings.Builder
	if err := views.SetupPage(s.page(r), d).Render(r.Context(), &buf); err != nil {
		s.log.Error("渲染安装页失败", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(buf.String()))
}

func (s *Setup) form(w http.ResponseWriter, r *http.Request) {
	if s.showProgress(w, r) {
		return
	}
	d := s.data(r, s.checkCode(r.URL.Query().Get("code")))
	s.mu.Lock()
	failed := s.failed
	s.mu.Unlock()
	if failed != nil && failed.owns(r) && failed.mode == d.Mode {
		d = failed.form // 上次填的内容放回去，令牌、密码和文件要重新填
		d.Problem = failed.message(r.Context())
	}
	s.render(w, r, http.StatusOK, d)
}

// setupMode 把地址或表单里的安装方式整理成 new、move、file 之一。
func setupMode(m string) string {
	switch m {
	case "move", "file":
		return m
	}
	return "new"
}

func (s *Setup) setLang(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if i18n.Valid(code) {
		http.SetCookie(w, &http.Cookie{
			Name: "lang", Value: code, Path: "/", MaxAge: 365 * 24 * 3600,
			Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
		})
	}
	http.Redirect(w, r, safeNext(r.URL.Query().Get("next")), http.StatusSeeOther)
}

// ---- 提交 ----

// setupForm 是提交上来的表单。
type setupForm struct {
	views.SetupData
	pgPassword string
	password   string
	password2  string
	moveToken  string
}

func (s *Setup) readForm(r *http.Request) setupForm {
	d := s.data(r, s.checkCode(r.PostFormValue("code")))
	f := setupForm{SetupData: d}
	f.Mode = setupMode(r.PostFormValue("mode"))
	f.Code = r.PostFormValue("code")
	if s.dbChoice {
		f.DB = "sqlite"
		if v := r.PostFormValue("db"); v == "postgres" || v == "remote" {
			f.DB = v
		}
		f.PG, f.pgPassword = readPG(r)
	}
	// 锁定的项用配置里的值，提交上来的不算。
	val := func(field, cur string) string {
		if d.Locked[field] != "" {
			return cur
		}
		return strings.TrimSpace(r.PostFormValue(field))
	}
	f.Site = views.SetupSite{
		Name:    val("site_name", d.Site.Name),
		Desc:    val("site_desc", d.Site.Desc),
		BaseURL: val("base_url", d.Site.BaseURL),
		Lang:    val("lang", d.Site.Lang),
		Skin:    val("skin", d.Site.Skin),
		Theme:   val("theme", d.Site.Theme),
	}
	f.Username = strings.TrimSpace(r.PostFormValue("username"))
	f.Email = strings.TrimSpace(r.PostFormValue("email"))
	f.password = r.PostFormValue("password")
	f.password2 = r.PostFormValue("password2")
	f.MoveURL = strings.TrimSpace(r.PostFormValue("move_url"))
	f.moveToken = strings.TrimSpace(r.PostFormValue("move_token"))
	return f
}

// readPG 是表单里填的 PostgreSQL 连接信息和密码，安装向导和后台换数据库都用。
func readPG(r *http.Request) (pg views.SetupPG, password string) {
	val := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	return views.SetupPG{
		Host: val("pg_host"), Port: val("pg_port"), Name: val("pg_name"), User: val("pg_user"), SSLMode: val("pg_sslmode"),
	}, r.PostFormValue("pg_password")
}

// validPG 检查 PostgreSQL 的连接信息，返回连接串。
func validPG(pg views.SetupPG, password string, errs map[string]string) string {
	if pg.Host == "" || strings.ContainsAny(pg.Host, "/?#@ ") {
		errs["pg_host"] = "setup.err_pg_host"
	}
	port, err := strconv.Atoi(pg.Port)
	if err != nil || port < 1 || port > 65535 {
		errs["pg_port"] = "setup.err_pg_port"
	}
	if pg.Name == "" {
		errs["pg_name"] = "setup.err_required"
	}
	if pg.User == "" {
		errs["pg_user"] = "setup.err_required"
	}
	switch pg.SSLMode {
	case "disable", "require", "verify-full":
	default:
		errs["pg_sslmode"] = "setup.err_required"
	}
	if len(errs) > 0 {
		return ""
	}
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(pg.User, password),
		Host:     net.JoinHostPort(pg.Host, strconv.Itoa(port)),
		Path:     "/" + pg.Name,
		RawQuery: "sslmode=" + pg.SSLMode,
	}
	return u.String()
}

// validate 检查整张表单。返回要用的数据库和整理好的对外地址。
func (s *Setup) validate(f *setupForm) (driver, dsn string) {
	errs := map[string]string{}
	driver, dsn = s.cfg.DBDriver, s.cfg.DBDSN
	if s.dbChoice {
		driver, dsn = "sqlite", filepath.Join(s.cfg.DataDir, "sunkenstar.db")
		if f.UsesPG() {
			driver = "postgres"
			dsn = validPG(f.PG, f.pgPassword, errs)
		}
	}
	maps.Copy(errs, siteErrors(f.Site.Name, f.Site.Desc))
	if f.Site.BaseURL != "" {
		// 可以带子路径（比如 https://example.com/forum），和配置文件里的 SUNKENSTAR_BASE_URL 一个规矩。
		base, err := config.ParseBaseURL(f.Site.BaseURL)
		switch {
		case errors.Is(err, config.ErrBasePath):
			errs["base_url"] = "setup.err_base_path"
		case err != nil:
			errs["base_url"] = "setup.err_base_url"
		case s.cfg.BasePath() != "" && (&config.Config{BaseURL: base}).BasePath() != s.cfg.BasePath():
			// 向导已经开在子路径下（配置文件里设的），换成别的子路径或者根上，装好后的跳转和 Cookie 会叠两层前缀，
			// 反向代理也还是按原来的子路径转，论坛就打不开了。要换，先改配置再重启。
			errs["base_url"] = "setup.err_base_fixed"
		default:
			f.Site.BaseURL = base
		}
	}
	if !i18n.Valid(f.Site.Lang) {
		errs["lang"] = "setup.err_required"
	}
	if !theme.ValidSkin(f.Site.Skin) {
		f.Site.Skin = theme.DefaultSkin
	}
	if !theme.Valid(f.Site.Theme) {
		f.Site.Theme = theme.Default
	}
	if f.Mode == "new" { // 搬家和恢复不建管理员，账号都来自旧站
		for k, v := range forum.ValidateRegister(f.Username, f.Email, f.password) {
			errs[k] = v
		}
		if f.password2 != f.password && errs["password"] == "" {
			errs["password2"] = "setup.err_password2"
		}
	}
	f.Errors = errs
	return driver, dsn
}

func hasControl(s string) bool {
	return strings.ContainsFunc(s, unicode.IsControl)
}

func (s *Setup) submit(w http.ResponseWriter, r *http.Request) {
	upload := "" // 上传的备份文件存在这里；交给后台恢复以后由它删，别的情况在这里删
	defer func() {
		if upload != "" {
			_ = os.Remove(upload)
		}
	}()
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		// 上传备份文件：先限流再收文件。
		if !s.limit.allow(ipKey(client(r.Context()).ip)) {
			d := s.data(r, false)
			d.Mode, d.Errors = "file", map[string]string{"form": "err.rate_limited"}
			s.render(w, r, http.StatusTooManyRequests, d)
			return
		}
		var err error
		if upload, err = s.readUpload(w, r); err != nil {
			s.log.Warn("上传备份文件失败", "err", err, "ip", client(r.Context()).ip)
			d := s.data(r, false)
			d.Mode, d.Problem = "file", i18n.T(r.Context(), "setup.err_upload", err.Error())
			s.render(w, r, http.StatusBadRequest, d)
			return
		}
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if !s.limit.allow(ipKey(client(r.Context()).ip)) {
			f := s.readForm(r)
			f.Errors = map[string]string{"form": "err.rate_limited"}
			s.render(w, r, http.StatusTooManyRequests, f.SetupData)
			return
		}
	}
	f := s.readForm(r)
	if !s.checkCode(f.Code) {
		f.Errors = map[string]string{"code": "setup.err_code"}
		s.log.Warn("安装码不对", "ip", client(r.Context()).ip)
		s.render(w, r, http.StatusForbidden, f.SetupData)
		return
	}
	driver, dsn := s.validate(&f)
	var host string
	var open func(context.Context) (io.ReadCloser, error)
	switch f.Mode {
	case "move":
		host, open = s.moveSource(&f)
	case "file":
		if upload == "" {
			f.Errors["backup"] = "setup.err_backup_file"
		}
		path := upload
		open = func(context.Context) (io.ReadCloser, error) { return os.Open(path) }
	}
	if len(f.Errors) > 0 {
		s.render(w, r, http.StatusUnprocessableEntity, f.SetupData)
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.done:
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	default:
	}
	fail := func(status int) { s.render(w, r, status, f.SetupData) }
	if s.job != nil {
		f.Problem = i18n.T(r.Context(), "setup.err_busy")
		fail(http.StatusConflict)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	ec, err := db.Open(driver, dsn)
	if err != nil {
		f.Errors["db"], f.DBResult = "setup.err_db_open", err.Error()
		fail(http.StatusUnprocessableEntity)
		return
	}
	defer ec.Close()
	if err := db.Migrate(ctx, ec); err != nil {
		f.Errors["db"], f.DBResult = "setup.err_db_migrate", err.Error()
		fail(http.StatusUnprocessableEntity)
		return
	}
	svc := forum.New(ec, driver)
	if first, err := svc.IsFirstUser(ctx); err != nil {
		f.Errors["db"], f.DBResult = "setup.err_db_open", err.Error()
		fail(http.StatusUnprocessableEntity)
		return
	} else if !first {
		f.Errors["db"] = "setup.err_db_used"
		fail(http.StatusConflict)
		return
	}

	// 先写配置文件再建管理员：写不进去（目录没有权限）时，数据库里还是空的，改好权限再提交一次就行。
	if err := config.SaveFile(s.cfg.File, s.settings(f, driver, dsn)); err != nil {
		f.Problem = i18n.T(r.Context(), "setup.err_file", err.Error())
		fail(http.StatusInternalServerError)
		return
	}
	if f.Mode != "new" {
		file := upload
		upload = "" // 交给后台恢复，恢复完再删
		s.startJob(w, r, f.SetupData, host, driver, dsn, open, func() {
			if file != "" {
				_ = os.Remove(file)
			}
		})
		// 带上安装方式：后台很快就失败时（比如令牌不对），这个地址直接显示原来的表单和失败原因。
		http.Redirect(w, r, "/setup?mode="+f.Mode, http.StatusSeeOther)
		return
	}
	u, err := svc.Register(ctx, f.Username, f.Email, f.password, "")
	if err != nil {
		var fe forum.FormError
		if errors.As(err, &fe) {
			f.Errors = fe
			fail(http.StatusUnprocessableEntity)
			return
		}
		f.Problem = err.Error()
		fail(http.StatusInternalServerError)
		return
	}
	if err := svc.EnsureDefaultBoards(ctx, f.Site.Lang); err != nil {
		s.log.Error("建默认版块失败", "err", err) // 管理员已经建好了，版块以后在后台建
	}
	// 对外地址带子路径时（比如没事先设好，在 http://服务器:8080/setup 直接装，填的是 https://example.com/forum），
	// 论坛接手以后就装在这个子路径下：登录的 Cookie 和装好后的跳转按它来。论坛也认不带前缀的地址，直接访问照样能用。
	home := (&config.Config{BaseURL: f.Site.BaseURL}).BasePath()
	cookiePath := home
	if cookiePath == "" {
		cookiePath = "/"
	}
	c := client(r.Context())
	token, exp, err := svc.CreateSession(ctx, u.ID, c.ip, r.UserAgent())
	if err != nil {
		s.log.Error("安装好了，但自动登录失败", "err", err)
	} else {
		s.fresh = auth.HashToken(token)
		http.SetCookie(w, &http.Cookie{
			Name: sessionCookie, Value: token, Path: cookiePath, Expires: exp,
			MaxAge: int(forum.SessionTTL.Seconds()), HttpOnly: true, Secure: c.https, SameSite: http.SameSiteLaxMode,
		})
	}
	if err := os.Remove(s.codeFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.log.Warn("删除安装码文件失败", "err", err)
	}
	s.admin = u.Username
	s.log.Info("安装完成", "admin", u.Username, "db", driver, "config", s.cfg.File)
	close(s.done)
	http.Redirect(w, r, home+"/admin?welcome=1", http.StatusSeeOther)
}

// settings 是要写进配置文件的设置。锁定的项（命令行或环境变量设置的）不写，写了也不起作用。
func (s *Setup) settings(f setupForm, driver, dsn string) []config.Setting {
	var out []config.Setting
	if s.dbChoice {
		out = append(out, config.Setting{Key: "SUNKENSTAR_DB_DRIVER", Value: driver})
		if driver == "postgres" {
			out = append(out, config.Setting{Key: "SUNKENSTAR_DB_DSN", Value: dsn})
		} else {
			out = append(out, config.Setting{Key: "SUNKENSTAR_DB_DSN", Value: ""})
		}
	}
	vals := map[string]string{
		"site_name": f.Site.Name, "site_desc": f.Site.Desc, "base_url": f.Site.BaseURL,
		"lang": f.Site.Lang, "skin": f.Site.Skin, "theme": f.Site.Theme,
	}
	for _, x := range setupFields {
		if f.Locked[x.field] == "" {
			out = append(out, config.Setting{Key: x.key, Value: vals[x.field]})
		}
	}
	return out
}

// testDB 是"测试连接"按钮：连一下 PostgreSQL，告诉用户连不连得上、里面有没有数据。
func (s *Setup) testDB(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	show := func(ok bool, msg, raw string) {
		var buf strings.Builder
		_ = views.SetupDBResult(ok, msg, raw).Render(ctx, &buf)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(buf.String()))
	}
	if !s.limit.allow(ipKey(client(ctx).ip)) {
		show(false, i18n.T(ctx, "err.rate_limited"), "")
		return
	}
	// 不填安装码不让连：不然谁都能让服务器去连任意地址。
	if !s.checkCode(r.PostFormValue("code")) {
		show(false, i18n.T(ctx, "setup.err_code"), "")
		return
	}
	if !s.dbChoice {
		show(false, s.dbFixedText(ctx, true), "")
		return
	}
	f := s.readForm(r)
	errs := map[string]string{}
	dsn := validPG(f.PG, f.pgPassword, errs)
	if len(errs) > 0 {
		show(false, i18n.T(ctx, "setup.err_pg_fields"), "")
		return
	}
	sdb, err := db.OpenSQL("postgres", dsn)
	if err != nil {
		show(false, i18n.T(ctx, "setup.pg_fail"), err.Error())
		return
	}
	defer sdb.Close()
	qctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var ver string
	_ = sdb.QueryRowContext(qctx, "SELECT current_setting('server_version')").Scan(&ver)
	var hasUsers bool
	if err := sdb.QueryRowContext(qctx, "SELECT to_regclass('users') IS NOT NULL").Scan(&hasUsers); err != nil {
		show(false, i18n.T(ctx, "setup.pg_fail"), err.Error())
		return
	}
	if hasUsers {
		var n int
		if err := sdb.QueryRowContext(qctx, "SELECT count(*) FROM users").Scan(&n); err == nil && n > 0 {
			show(false, i18n.T(ctx, "setup.pg_used", ver, n), "")
			return
		}
	}
	show(true, i18n.T(ctx, "setup.pg_ok", ver), "")
}

// SetupURL 是日志里给人点的安装链接。
func SetupURL(cfg *config.Config, code string) string {
	base := cfg.BaseURL
	if base == "" {
		host, port, err := net.SplitHostPort(cfg.Addr)
		if err != nil {
			host, port = "127.0.0.1", "8080"
		}
		if host == "" || host == "0.0.0.0" || host == "::" {
			host = "127.0.0.1"
		}
		base = "http://" + net.JoinHostPort(host, port)
	}
	return fmt.Sprintf("%s/setup?code=%s", base, code)
}
