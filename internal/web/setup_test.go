package web_test

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/web"
	"sunkenstar/internal/web/views"
)

// setupEnv 是一个还没安装的论坛：只有安装向导。
type setupEnv struct {
	*env
	setup *web.Setup
	dir   string
	args  []string
}

func newSetupEnv(t *testing.T, choice bool, args ...string) *setupEnv {
	t.Helper()
	dir := t.TempDir()
	args = append([]string{"--data-dir", dir}, args...)
	cfg, err := config.Load(args)
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	s, err := web.NewSetup(cfg, slog.New(slog.NewTextHandler(logs, nil)), web.SetupOptions{DBChoice: choice})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return &setupEnv{env: &env{t: t, srv: srv, cfg: cfg, logs: logs}, setup: s, dir: dir, args: args}
}

// form 是一张填好的安装表单。
func (e *setupEnv) form(kv ...string) url.Values {
	f := url.Values{
		"code": {e.setup.Code()}, "db": {"sqlite"},
		"site_name": {"星海茶馆"}, "site_desc": {`一个 "测试" 站 #1`}, "base_url": {"https://forum.example.com/"},
		"lang": {"zh-CN"}, "skin": {"nano"}, "theme": {"ice"},
		"username": {"站长"}, "email": {"Admin@Example.com"}, "password": {"admin-password-1"}, "password2": {"admin-password-1"},
	}
	for i := 0; i+1 < len(kv); i += 2 {
		f.Set(kv[i], kv[i+1])
	}
	return f
}

// boot 模拟 main：按安装向导写好的配置启动论坛，把请求交过去。
func (e *setupEnv) boot() (*config.Config, *forum.Service) {
	e.t.Helper()
	select {
	case <-e.setup.Done():
	case <-time.After(time.Minute): // 搬数据开着竞态检测要三四秒，机器忙的时候十来秒
		e.t.Fatal("安装没有完成")
	}
	cfg, err := config.Load(e.args)
	if err != nil {
		e.t.Fatal(err)
	}
	client, err := db.Open(cfg.DBDriver, cfg.DBDSN)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { client.Close() })
	if err := db.Migrate(context.Background(), client); err != nil {
		e.t.Fatal(err)
	}
	svc := forum.New(client, cfg.DBDriver)
	srv, err := web.New(cfg, svc, slog.New(slog.NewTextHandler(e.logs, nil)), nil, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.setup.Handoff(srv)
	return cfg, svc
}

func TestSetupSQLite(t *testing.T) {
	e := newSetupEnv(t, true)
	c := e.client(false)

	// 安装码写在数据目录里
	b, err := os.ReadFile(filepath.Join(e.dir, web.SetupCodeFile))
	if err != nil || strings.TrimSpace(string(b)) != e.setup.Code() {
		t.Fatalf("安装码文件：%q %v，应为 %q", b, err, e.setup.Code())
	}

	// 所有页面都跳到安装向导；健康检查照样通过
	res, _ := e.do(c, "GET", "/", nil, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/setup" {
		t.Fatalf("跳到 %q", loc)
	}
	res, body := e.do(c, "GET", "/healthz", nil, nil)
	expect(t, res, http.StatusOK)
	res, _ = e.do(c, "POST", "/login", url.Values{"login": {"x"}}, nil)
	expect(t, res, http.StatusServiceUnavailable)

	res, body = e.do(c, "GET", "/setup?code="+e.setup.Code(), nil, map[string]string{"Accept-Language": "zh-CN"})
	expect(t, res, http.StatusOK)
	for _, want := range []string{"安装沉星", `value="` + e.setup.Code() + `"`, `id="db-postgres"`, "sunkenstar.db", "config.env", `value="http://` + strings.TrimPrefix(e.srv.URL, "http://") + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("安装页没有 %q", want)
		}
	}
	if res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Referrer-Policy") != "same-origin" || res.Header.Get("Content-Security-Policy") == "" {
		t.Errorf("响应头：%v", res.Header)
	}
	if strings.Contains(body, `href="/login`) || strings.Contains(body, "theme-menu") {
		t.Error("安装页不该有登录链接和外观菜单")
	}
	// 没带安装码的访客看不到服务器上的路径
	res, body = e.do(c, "GET", "/setup", nil, map[string]string{"Accept-Language": "zh-CN"})
	if strings.Contains(body, e.dir) || !strings.Contains(body, "数据目录里的 sunkenstar.db") || !strings.Contains(body, "数据目录里的 config.env") {
		t.Error("没带安装码也显示了完整路径")
	}
	res, body = e.do(c, "GET", "/setup?code="+e.setup.Code(), nil, nil)
	if !strings.Contains(body, filepath.Join(e.dir, "sunkenstar.db")) {
		t.Error("带了安装码却没显示完整路径")
	}

	// 安装码不对
	res, body = e.do(c, "POST", "/setup", e.form("code", "AAAA-BBBB-CCCC"), nil)
	expect(t, res, http.StatusForbidden)
	if !strings.Contains(body, "安装码不正确") || !strings.Contains(e.logs.String(), "安装码不对") {
		t.Error("没有提示安装码不对")
	}
	// 跨站提交被挡住
	res, _ = e.do(c, "POST", "/setup", e.form(), map[string]string{"Sec-Fetch-Site": "cross-site"})
	expect(t, res, http.StatusForbidden)

	// 表单检查，一次显示所有问题；填过的内容保留
	res, body = e.do(c, "POST", "/setup", e.form("base_url", "https://forum.example.com/my bbs", "username", "a", "password2", "different", "site_name", strings.Repeat("长", 41)), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	for _, want := range []string{"子路径只能由字母、数字", "两次输入的密码不一致", "站名最多 40 个字", "Admin@Example.com"} {
		if !strings.Contains(body, want) {
			t.Errorf("表单检查没有 %q", want)
		}
	}
	res, body = e.do(c, "POST", "/setup", e.form("base_url", "ftp://x"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(body, "须填写完整的地址") {
		t.Error("对外网址格式不对没有提示")
	}
	if _, err := os.Stat(filepath.Join(e.dir, "sunkenstar.db")); !os.IsNotExist(err) {
		t.Error("表单没通过检查就建了数据库")
	}

	// 装好：自动登录，跳到后台
	res, _ = e.do(c, "POST", "/setup", e.form("code", strings.ToLower(strings.ReplaceAll(e.setup.Code(), "-", " "))), nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/admin?welcome=1" {
		t.Fatalf("装好以后跳到 %q", loc)
	}
	if e.setup.Admin() != "站长" {
		t.Errorf("Admin() = %q", e.setup.Admin())
	}
	if _, err := os.Stat(filepath.Join(e.dir, web.SetupCodeFile)); !os.IsNotExist(err) {
		t.Error("安装码文件没删")
	}
	st, err := os.Stat(filepath.Join(e.dir, config.FileName))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("配置文件：%v %v", st, err)
	}
	b, _ = os.ReadFile(filepath.Join(e.dir, config.FileName))
	for _, want := range []string{"SUNKENSTAR_DB_DRIVER=sqlite\n", "SUNKENSTAR_SITE_NAME=星海茶馆\n", "SUNKENSTAR_BASE_URL=https://forum.example.com\n", "SUNKENSTAR_SKIN=nano\n", "SUNKENSTAR_THEME=ice\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("配置文件里没有 %q：\n%s", want, b)
		}
	}
	if strings.Contains(string(b), "DB_DSN") || strings.Contains(string(b), "admin-password") {
		t.Errorf("配置文件里不该有：\n%s", b)
	}

	// 论坛启动起来以后，同一个地址上就是论坛了
	cfg, svc := e.boot()
	if cfg.SiteName != "星海茶馆" || cfg.SiteDesc != `一个 "测试" 站 #1` || cfg.Skin != "nano" || cfg.Source("SUNKENSTAR_SITE_NAME") != config.FromFile {
		t.Errorf("新配置：%q %q %q %q", cfg.SiteName, cfg.SiteDesc, cfg.Skin, cfg.Source("SUNKENSTAR_SITE_NAME"))
	}
	res, body = e.do(c, "GET", "/admin?welcome=1", nil, nil)
	expect(t, res, http.StatusOK)
	for _, want := range []string{"安装完成，欢迎使用", `href="/admin/boards"`, "星海茶馆"} {
		if !strings.Contains(body, want) {
			t.Errorf("后台没有 %q", want)
		}
	}
	res, body = e.do(c, "GET", "/admin", nil, nil)
	if strings.Contains(body, "安装完成，欢迎使用") {
		t.Error("平时打开后台不该有欢迎提示")
	}
	// 刚装好就是刚登录：做要紧的操作不用再输一遍密码
	res, body = e.do(c, "POST", "/admin/api", url.Values{"name": {"助手"}, "scopes": {"boards"}, "days": {"7"}}, nil)
	expect(t, res, http.StatusOK)
	if !strings.Contains(body, forum.APITokenPrefix) || strings.Contains(body, views.ConfirmPassword) {
		t.Error("刚装好论坛，生成 API 令牌还要确认密码")
	}
	res, _ = e.do(c, "GET", "/setup", nil, nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/" {
		t.Errorf("装好后打开 /setup 跳到 %q", loc)
	}
	// 再提交一次也不会多出一个管理员
	e.do(c, "POST", "/setup", e.form("username", "另一个", "email", "b@example.com"), nil)
	u, err := svc.UserByName(context.Background(), "站长")
	if err != nil || u.Role != "admin" || u.Email != "admin@example.com" {
		t.Fatalf("管理员：%v %v", u, err)
	}
	if st, _ := svc.Stats(context.Background()); st.Users != 1 {
		t.Errorf("用户数 %d", st.Users)
	}
	boards, _ := svc.Boards(context.Background())
	if len(boards) == 0 {
		t.Error("没有建默认版块")
	}
}

func TestSetupHandoffWaits(t *testing.T) {
	e := newSetupEnv(t, true)
	c := e.client(false)
	res, _ := e.do(c, "POST", "/setup", e.form(), nil)
	expect(t, res, http.StatusSeeOther)
	// 装好了但论坛还没接手：请求先等着，接手以后由论坛处理
	got := make(chan int, 1)
	go func() {
		r, err := http.Get(e.srv.URL + "/anything")
		if err != nil {
			got <- 0
			return
		}
		r.Body.Close()
		got <- r.StatusCode
	}()
	select {
	case code := <-got:
		t.Fatalf("论坛接手之前就返回了 %d", code)
	case <-time.After(200 * time.Millisecond):
	}
	e.setup.Handoff(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	select {
	case code := <-got:
		if code != http.StatusTeapot {
			t.Errorf("接手以后返回 %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("接手以后请求还在等")
	}
}

func TestSetupLocked(t *testing.T) {
	t.Setenv("SUNKENSTAR_SITE_NAME", "环境变量站")
	dir := t.TempDir()
	e := newSetupEnv(t, false, "--db-dsn", filepath.Join(dir, "fixed.db"), "--theme", "teal")
	c := e.client(false)
	res, body := e.do(c, "GET", "/setup", nil, map[string]string{"Accept-Language": "en"})
	expect(t, res, http.StatusOK)
	for _, want := range []string{"Set up SunkenStar", "SQLite (fixed.db)", "environment variable SUNKENSTAR_SITE_NAME", "command-line flag --theme", `value="环境变量站"`} {
		if !strings.Contains(body, want) {
			t.Errorf("安装页没有 %q", want)
		}
	}
	if strings.Contains(body, `id="db-postgres"`) {
		t.Error("数据库已经指定了，不该让选")
	}
	res, body = e.do(c, "POST", "/setup/db-test", url.Values{"code": {e.setup.Code()}}, map[string]string{"Accept-Language": "en"})
	if !strings.Contains(body, "be changed here") {
		t.Errorf("测试连接：%s", body)
	}
	// 提交上来的站名、配色不算，数据库照样用指定的
	res, _ = e.do(c, "POST", "/setup", e.form("site_name", "hacked", "theme", "rose", "db", "postgres", "lang", "en"), nil)
	expect(t, res, http.StatusSeeOther)
	b, _ := os.ReadFile(filepath.Join(e.dir, config.FileName))
	if strings.Contains(string(b), "SITE_NAME") || strings.Contains(string(b), "THEME") || strings.Contains(string(b), "DB_") || !strings.Contains(string(b), "SUNKENSTAR_LANG=en") {
		t.Errorf("配置文件：\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "fixed.db")); err != nil {
		t.Errorf("没有用指定的数据库：%v", err)
	}
	cfg, svc := e.boot()
	if cfg.SiteName != "环境变量站" || cfg.Theme != "teal" || cfg.Lang != "en" {
		t.Errorf("新配置：%q %q %q", cfg.SiteName, cfg.Theme, cfg.Lang)
	}
	// 默认版块按选的语言建
	boards, _ := svc.Boards(context.Background())
	if len(boards) == 0 || boards[0].Name != "Off-topic" {
		t.Errorf("默认版块：%v", boards)
	}
}

func TestSetupCodeReused(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Load([]string{"--data-dir", dir})
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	a, _ := web.NewSetup(cfg, log, web.SetupOptions{})
	b, _ := web.NewSetup(cfg, log, web.SetupOptions{})
	if a.Code() != b.Code() || len(a.Code()) != 14 {
		t.Errorf("重启以后安装码变了：%q %q", a.Code(), b.Code())
	}
	// 文件被改坏了就换一个新的
	os.WriteFile(filepath.Join(dir, web.SetupCodeFile), []byte("xx"), 0o600)
	c, _ := web.NewSetup(cfg, log, web.SetupOptions{})
	if c.Code() == a.Code() || len(c.Code()) != 14 {
		t.Errorf("坏文件：%q", c.Code())
	}
	if got := web.SetupURL(cfg, c.Code()); got != "http://127.0.0.1:8080/setup?code="+c.Code() {
		t.Errorf("SetupURL = %q", got)
	}
	cfg.BaseURL = "https://forum.example.com"
	if got := web.SetupURL(cfg, "X"); got != "https://forum.example.com/setup?code=X" {
		t.Errorf("SetupURL = %q", got)
	}
}

func TestSetupRateLimit(t *testing.T) {
	e := newSetupEnv(t, true)
	c := e.client(false)
	limited := false
	for i := 0; i < 15 && !limited; i++ {
		res, _ := e.do(c, "POST", "/setup", e.form("code", "WRONG-CODE-0000"), nil)
		limited = res.StatusCode == http.StatusTooManyRequests
	}
	if !limited {
		t.Error("猜安装码没有限流")
	}
	// 被限流时就算安装码对了也不处理
	res, _ := e.do(c, "POST", "/setup", e.form(), nil)
	expect(t, res, http.StatusTooManyRequests)
}

func TestSetupDBTest(t *testing.T) {
	e := newSetupEnv(t, true)
	c := e.client(false)
	test := func(f url.Values) string {
		_, body := e.do(c, "POST", "/setup/db-test", f, map[string]string{"HX-Request": "true", "Accept-Language": "zh-CN"})
		return body
	}
	pg := func(kv ...string) url.Values {
		f := url.Values{"code": {e.setup.Code()}, "db": {"postgres"}, "pg_host": {"127.0.0.1"}, "pg_port": {"5432"}, "pg_name": {"x"}, "pg_user": {"x"}, "pg_sslmode": {"disable"}}
		for i := 0; i+1 < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		return f
	}
	if body := test(pg("code", "")); !strings.Contains(body, "安装码不正确") {
		t.Errorf("没填安装码：%s", body)
	}
	if body := test(pg("pg_port", "99999")); !strings.Contains(body, "请先填写数据库的地址、端口、数据库名和用户名") {
		t.Errorf("端口不对：%s", body)
	}
	// 本机 1 号端口上没有数据库
	if body := test(pg("pg_port", "1")); !strings.Contains(body, "无法连接") || !strings.Contains(body, "setup-raw") {
		t.Errorf("连不上：%s", body)
	}
	// 提交时连不上：表单保留，显示数据库的原话
	res, body := e.do(c, "POST", "/setup", e.form("db", "postgres", "pg_host", "127.0.0.1", "pg_port", "1", "pg_name", "x", "pg_user", "x", "pg_sslmode", "disable"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(body, "无法连接数据库") || !strings.Contains(body, `value="1"`) || !strings.Contains(body, `id="db-postgres" checked`) {
		t.Errorf("提交时连不上：%s", body)
	}
	if _, err := os.Stat(filepath.Join(e.dir, config.FileName)); !os.IsNotExist(err) {
		t.Error("连不上数据库也写了配置文件")
	}
}

// TestSetupSizes 看选数据库那一步：问打算做多大，每样写着用哪种数据库、要做什么；容器里不教人在容器外面敲命令，也不预填 127.0.0.1。
func TestSetupSizes(t *testing.T) {
	e := newSetupEnv(t, true)
	c := e.client(false)
	zh := map[string]string{"Accept-Language": "zh-CN"}
	_, body := e.do(c, "GET", "/setup", nil, zh)
	contains(t, "选数据库", body, "你计划的站点规模有多大？", `value="sqlite" id="db-sqlite" checked`, `value="postgres" id="db-postgres"`, `value="remote" id="db-remote"`,
		"sudo apt install -y postgresql", `value="127.0.0.1" data-near="127.0.0.1"`, "详细步骤教程")

	// "大站"也是 PostgreSQL；连不上时回到表单，选的还是它，填的都在。
	res, body := e.do(c, "POST", "/setup", e.form("db", "remote", "pg_host", "127.0.0.1", "pg_port", "1", "pg_name", "x", "pg_user", "x", "pg_sslmode", "disable"), zh)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "大站连不上", body, "无法连接数据库", `id="db-remote" checked`, `name="pg_port" type="text" inputmode="numeric" value="1"`)

	s, err := web.NewSetup(e.cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), web.SetupOptions{DBChoice: true, Container: true})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("GET", "/setup", nil)
	r.Header.Set("Accept-Language", "zh-CN")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	contains(t, "容器里", w.Body.String(), "论坛运行在 Docker 中", "地址不要填写 127.0.0.1", `name="pg_host" type="text" value="" data-near=""`)
	if strings.Contains(w.Body.String(), "sudo apt") {
		t.Error("容器里还在教人运行 apt")
	}
}

// TestSetupPostgres 用 PostgreSQL 走一遍安装：设置了 SUNKENSTAR_TEST_PG_DSN 时才跑，
// 会临时建一个数据库，测完删掉。
// pgSetupFields 建一个空的 PostgreSQL 测试库，返回安装表单里数据库那几项。没有测试库时跳过。
func pgSetupFields(t *testing.T) (fields []string, name string) {
	t.Helper()
	dsn := os.Getenv("SUNKENSTAR_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("没有设置 SUNKENSTAR_TEST_PG_DSN")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	name = fmt.Sprintf("setup_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE " + name); err != nil {
		admin.Close()
		t.Skip("不能建数据库：", err)
	}
	t.Cleanup(func() {
		admin.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
		admin.Close()
	})
	u, _ := url.Parse(dsn)
	pw, _ := u.User.Password()
	ssl := u.Query().Get("sslmode")
	if ssl == "" {
		ssl = "disable"
	}
	return []string{"db", "postgres", "pg_host", u.Hostname(), "pg_port", u.Port(), "pg_name", name, "pg_user", u.User.Username(), "pg_password", pw, "pg_sslmode", ssl}, name
}

func TestSetupPostgres(t *testing.T) {
	fields, name := pgSetupFields(t)
	e := newSetupEnv(t, true)
	c := e.client(false)
	f := e.form(fields...)
	_, body := e.do(c, "POST", "/setup/db-test", f, map[string]string{"Accept-Language": "zh-CN"})
	if !strings.Contains(body, "连上了") || !strings.Contains(body, "数据库为空") {
		t.Fatalf("测试连接：%s", body)
	}
	res, _ := e.do(c, "POST", "/setup", f, nil)
	expect(t, res, http.StatusSeeOther)
	cfg, svc := e.boot()
	if cfg.DBDriver != "postgres" || !strings.Contains(cfg.DBDSN, "/"+name+"?") || svc.Dialect() != "postgres" {
		t.Errorf("新配置：%q %q", cfg.DBDriver, cfg.DBDSN)
	}
	if _, err := os.Stat(filepath.Join(e.dir, "sunkenstar.db")); !os.IsNotExist(err) {
		t.Error("选了 PostgreSQL 还建了 SQLite 文件")
	}
	res, _ = e.do(c, "GET", "/admin", nil, nil)
	expect(t, res, http.StatusOK)

	// 同一个数据库再装一次：已经有数据了
	e2 := newSetupEnv(t, true)
	f2 := e2.form(fields...)
	_, body = e2.do(c, "POST", "/setup/db-test", f2, map[string]string{"Accept-Language": "zh-CN"})
	if !strings.Contains(body, "已经有 1 个用户") {
		t.Errorf("测试连接（有数据）：%s", body)
	}
	res, body = e2.do(e2.client(false), "POST", "/setup", f2, nil)
	expect(t, res, http.StatusConflict)
	if !strings.Contains(body, "此数据库中已有用户") {
		t.Errorf("装到有数据的库：%s", body)
	}
}
