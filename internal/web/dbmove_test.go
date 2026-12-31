package web_test

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/dbmove"
)

// runMover 让换数据库的后台跑起来，测完停下。
func runMover(t *testing.T, e *env) *dbmove.Mover {
	t.Helper()
	m := e.web.Mover()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return m
}

func waitMove(t *testing.T, m *dbmove.Mover, what string, ok func(dbmove.Status) bool) {
	t.Helper()
	for range 3000 {
		if ok(m.Status()) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等不到%s，停在 %+v", what, m.Status())
}

// 填得不对、连不上的都不开始，填的还在，密码不带回来。
func TestDatabaseMoveForm(t *testing.T) {
	e, admin := confEnv(t)
	res, html := e.do(admin, "POST", "/admin/database/move", vals("pg_host", "", "pg_port", "99999", "pg_name", "", "pg_user", "ss", "pg_password", "s3cret"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没填全", html, `value="99999"`, `value="ss"`, `class="field has-err"`, `class="card dbs-early" open`)
	if strings.Contains(html, "s3cret") {
		t.Error("密码写回页面上了")
	}
	res, html = e.do(admin, "POST", "/admin/database/move", vals("pg_host", "127.0.0.1", "pg_port", "1", "pg_name", "x", "pg_user", "x", "pg_sslmode", "disable"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "连不上", html, "无法连接，请检查地址、端口、用户名和密码", `class="setup-raw"`)
	if st := e.web.Mover().Status(); st.Phase != dbmove.None {
		t.Errorf("连不上也开始了：%+v", st)
	}
	// 没在换的时候，别的几个按钮什么都不做。
	for _, p := range []string{"stop", "switch", "back", "done"} {
		res, _ := e.do(admin, "POST", "/admin/database/move/"+p, nil, nil)
		expect(t, res, http.StatusSeeOther)
	}
	if n := e.db.ModLog.Query().CountX(t.Context()); n != 0 {
		t.Errorf("什么都没做，管理日志里多了 %d 条", n)
	}
}

// 换数据库从头走到"等站长改设置"：测试里的数据库是用启动参数设的，程序改不了。
func TestDatabaseMove(t *testing.T) {
	e, admin := confEnv(t)
	alice := regUser(t, e, "alice")
	m := runMover(t, e)
	hx := map[string]string{"HX-Request": "true"}
	page := func() string {
		t.Helper()
		res, html := e.do(admin, "GET", "/admin/database", nil, nil)
		expect(t, res, http.StatusOK)
		return html
	}

	// 没在换：局部刷新的请求要整页重开。
	res, _ := e.do(admin, "GET", "/admin/database", nil, hx)
	if res.Header.Get("HX-Refresh") != "true" {
		t.Error("没在换的时候应该让页面整个重开")
	}

	to := dbmove.DB{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "new.db")}
	if err := m.Start(t.Context(), to); err != nil {
		t.Fatal(err)
	}
	waitMove(t, m, "可以换", func(st dbmove.Status) bool { return st.Ready })
	html := page()
	contains(t, "可以换了", html, `id="dbmove"`, `hx-trigger="every 10s"`, "新数据库已同步，可以切换", "SQLite · new.db", "数据库设置保存在环境变量或启动参数中，程序无法修改", "立即切换", "停止更换")
	for _, no := range []string{"开始复制", `class="dbs-hero"`} {
		if strings.Contains(html, no) {
			t.Errorf("正在换的时候不该有 %s", no)
		}
	}
	if _, frag := e.do(admin, "GET", "/admin/database", nil, hx); !strings.HasPrefix(strings.TrimSpace(frag), `<section id="dbmove"`) {
		t.Errorf("局部刷新该只有那一块：%.200s", frag)
	}
	_, html = e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "概况", html, "新数据库已同步，可以切换")

	// 只有管理员点得动。
	for _, p := range []string{"stop", "back", "done"} {
		res, _ := e.do(alice, "POST", "/admin/database/move/"+p, nil, nil)
		expect(t, res, http.StatusForbidden)
	}

	// 换过去：核对完停下发帖，等站长改设置。
	res, _ = e.do(admin, "POST", "/admin/database/move/switch", nil, nil)
	expect(t, res, http.StatusSeeOther)
	waitMove(t, m, "等站长改设置", func(st dbmove.Status) bool { return st.Phase == dbmove.Wait })
	html = page()
	contains(t, "等站长改设置", html, "两边数据已一致，等待你修改设置", "SUNKENSTAR_DB_DRIVER=sqlite", "SUNKENSTAR_DB_DSN="+to.DSN, "重启论坛", "暂不切换", `class="ban-bar move-bar"`, "论坛正在更换数据库")
	res, html = e.do(alice, "POST", "/new", vals("board", "1", "title", "换的时候发帖", "body", "无法发布"), nil)
	expect(t, res, http.StatusServiceUnavailable)
	contains(t, "换的时候发帖", html, "正在更换数据库", "在此之前请勿关闭正在编写的内容")
	res, _ = e.do(admin, "POST", "/admin/database/move/stop", nil, nil) // 这时候只有"暂不切换"能点
	expect(t, res, http.StatusServiceUnavailable)

	// 先不换了：马上能发帖，新的也跟过去。
	res, _ = e.do(admin, "POST", "/admin/database/move/back", nil, nil)
	expect(t, res, http.StatusSeeOther)
	waitMove(t, m, "恢复发帖", func(st dbmove.Status) bool { return st.Phase == dbmove.Follow && !m.Frozen() })
	res, _ = e.do(alice, "POST", "/new", vals("board", "1", "title", "恢复以后发帖", "body", "已发送"), nil)
	expect(t, res, http.StatusSeeOther)

	// 停下：表单回来了，新数据库清空，管理日志里记着。
	res, _ = e.do(admin, "POST", "/admin/database/move/stop", nil, nil)
	expect(t, res, http.StatusSeeOther)
	if location(res) != "/admin/database" {
		t.Errorf("没清掉新数据库：%s", location(res))
	}
	contains(t, "停下以后", page(), "开始复制", "当前配置足够使用")
	_, html = e.do(admin, "GET", "/admin/log", nil, nil)
	contains(t, "管理日志", html, "切换到新数据库", "停止更换数据库", "new.db")
}

// 往新服务器搬和换数据库不能一起。
func TestDatabaseMoveOrSync(t *testing.T) {
	e := newEnv(t)
	admin, token := syncToken(t, e)
	m := e.web.Mover()
	if err := m.Start(t.Context(), dbmove.DB{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "new.db")}); err != nil {
		t.Fatal(err)
	}
	res, _ := e.do(e.client(false), "POST", "/migrate/sync/begin", nil, map[string]string{"Authorization": "Bearer " + token})
	if res.StatusCode == http.StatusOK {
		t.Error("正在换数据库，还让新服务器来搬")
	}
	if err := m.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	startSync(t, e, token)
	res, html := e.do(admin, "POST", "/admin/database/move", vals("pg_host", "127.0.0.1", "pg_port", "1", "pg_name", "x", "pg_user", "x", "pg_sslmode", "disable"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "正在往新服务器搬", html, "论坛正在迁移到新服务器")
}

// 有 PostgreSQL 的话，从网页上填好连接信息真的复制一遍，再停下。
func TestDatabaseMovePostgres(t *testing.T) {
	fields, _ := pgSetupFields(t)
	e, admin := confEnv(t)
	m := runMover(t, e)
	res, _ := e.do(admin, "POST", "/admin/database/move", vals(fields[2:]...), nil)
	expect(t, res, http.StatusSeeOther)
	waitMove(t, m, "可以换", func(st dbmove.Status) bool { return st.Ready })
	_, html := e.do(admin, "GET", "/admin/database", nil, nil)
	contains(t, "可以换了", html, "PostgreSQL · ", "立即切换")
	res, _ = e.do(admin, "POST", "/admin/database/move/switch", nil, nil)
	expect(t, res, http.StatusSeeOther)
	waitMove(t, m, "等站长改设置", func(st dbmove.Status) bool { return st.Phase == dbmove.Wait })

	// 连接串里的密码只给刚证明过是本人的看。
	_, html = e.do(admin, "GET", "/admin/database", nil, nil)
	contains(t, "刚登录", html, m.Status().To.DSN[:20])
	if strings.Contains(html, ":密码@") {
		t.Error("刚登录的也看不到密码，没法照着改")
	}
	now := time.Now()
	e.svc.Now = func() time.Time { return now.Add(time.Hour) }
	_, html = e.do(admin, "GET", "/admin/database", nil, nil)
	contains(t, "过了一小时", html, ":密码@")
	e.svc.Now = time.Now

	res, _ = e.do(admin, "POST", "/admin/database/move/back", nil, nil)
	expect(t, res, http.StatusSeeOther)
	waitMove(t, m, "恢复发帖", func(st dbmove.Status) bool { return st.Phase == dbmove.Follow })
	res, _ = e.do(admin, "POST", "/admin/database/move/stop", nil, nil)
	expect(t, res, http.StatusSeeOther)
	// 清干净了，可以再来一次。
	res, _ = e.do(admin, "POST", "/admin/database/move", vals(fields[2:]...), nil)
	expect(t, res, http.StatusSeeOther)
	if st := m.Status(); st.Phase == dbmove.None {
		t.Error("停下以后不能再开始")
	}
	_ = m.Stop(t.Context())
}
