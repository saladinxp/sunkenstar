package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/dbmove"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/update"
	"sunkenstar/internal/web/views"
)

// ---- 后台"数据库"里的换数据库：开着论坛搬过去。干活的在 internal/dbmove，这里只管按钮和显示 ----

// SetRestart 换上让程序原地重启的办法，要在 StartBackground 以前调用。没有的话换数据库的最后一步要站长自己重启。
func (s *Server) SetRestart(f func()) { s.mover.SetRestart(f) }

// DBMoved 在换过数据库以后第一次启动时调用：新数据库能用，记下换好了。要在开始接待访客以前。
func (s *Server) DBMoved(b *dbmove.Boot) error { return s.mover.Confirm(b) }

// saveDB 把数据库的设置写进配置文件，不和后台别的改设置撞在一起。
func (s *Server) saveDB(set []config.Setting) error {
	s.confMu.Lock()
	defer s.confMu.Unlock()
	return config.SaveFile(s.cfg.File, set)
}

// moveData 是换到哪一步了，d 是现在用的数据库。
func (s *Server) moveData(r *http.Request, d *views.DatabaseData) views.DBMove {
	container := update.InContainer()
	mv := views.DBMove{
		Status: s.mover.Status(), Now: *d, Container: container,
		PG: views.NewSetupPG(container || d.Postgres),
	}
	if d.Postgres { // 换成单独一台，多半要加密
		mv.PG.SSLMode = "require"
	}
	mv.OldSize, mv.Stuck = d.Size, r.URL.Query().Has("left")
	if mv.Phase == dbmove.Done && mv.From.Driver == "sqlite" {
		mv.OldSize = 0 // 现在的大小是新数据库的
		if fi, err := os.Stat(mv.From.Label()); err == nil {
			mv.OldSize = fi.Size()
		}
	}
	if !mv.Own && mv.Going() {
		mv.Conf, mv.Restart = confPlace(s.cfg, thisExe(), container)
		mv.DSN = mv.To.DSN
		if !s.proven(r) { // 密码只给刚证明过是本人的看
			mv.DSN = hidePassword(r.Context(), mv.DSN)
		}
	}
	return mv
}

// confPlace 是数据库的设置写在哪个文件、改好以后怎么重启。空的是说不准：环境变量或者启动参数里，自己重启。
func confPlace(cfg *config.Config, exe string, container bool) (file, restart string) {
	env := false
	for _, k := range []string{config.KeyDBDriver, config.KeyDBDSN} {
		src := cfg.Source(k)
		env = env || src == config.FromEnv || src == config.FromFlag
	}
	installed := !container && filepath.Dir(exe) == installDir
	switch {
	case container:
		file, restart = "docker-compose.yml", "docker compose up -d"
	case installed:
		file, restart = "/etc/sunkenstar/sunkenstar.env", "sudo systemctl restart sunkenstar"
	}
	if !env { // 配置文件写不进去
		file = absPath(cfg.File)
		if container {
			restart = "docker compose restart"
		}
	}
	return file, restart
}

// hidePassword 把连接串里的密码换成"密码"两个字。
func hidePassword(ctx context.Context, dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.User == nil { // 认不出来的整个不写
		return i18n.T(ctx, "dbm.password")
	}
	host := u.User.Username() + ":" + i18n.T(ctx, "dbm.password") + "@" + u.Host
	return u.Scheme + "://" + host + u.RequestURI()
}

// moveCheck 是概况的"运行状况"里数据库那一行：正在换的时候写换到哪了。warn 是要站长去点一下。
func (s *Server) moveCheck(ctx context.Context) (text string, warn bool) {
	switch st := s.mover.Status(); {
	case st.Phase == dbmove.Failed:
		return i18n.T(ctx, "dbm.check_failed"), true
	case st.Ready, st.Phase == dbmove.Wait:
		return i18n.T(ctx, "dbm.check_ready"), true
	case s.mover.Busy():
		return i18n.T(ctx, "dbm.check_busy"), false
	}
	return "", false
}

// moveBack 做完一件事回到"数据库"页。
func (s *Server) moveBack(w http.ResponseWriter, r *http.Request) {
	redirect(w, r, "/admin/database")
}

// dbMoveStart 开始换：先试新数据库连得上、是空的，再在后台复制。
func (s *Server) dbMoveStart(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	d, err := s.databaseData(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	pg, password := readPG(r)
	errs := map[string]string{}
	dsn := validPG(pg, password, errs)
	fail, raw := "", ""
	switch {
	case len(errs) > 0:
	case s.syncBusy():
		fail = "dbm.err_sync"
	default:
		err := s.mover.Start(ctx, dbmove.DB{Driver: "postgres", DSN: dsn})
		switch {
		case err == nil:
			to := dbmove.DB{Driver: "postgres", DSN: dsn}.Label()
			s.log.Info("管理员开始换数据库", "user", currentUser(ctx).Username, "to", to)
			s.noted(r, "database", did("database.move", to))
			s.moveBack(w, r)
			return
		case errors.Is(err, dbmove.ErrBusy):
			s.moveBack(w, r)
			return
		case errors.Is(err, dbmove.ErrUsed):
			fail = "dbm.err_used"
		case errors.Is(err, dbmove.ErrSame):
			fail = "dbm.err_same"
		default:
			fail, raw = "setup.pg_fail", err.Error()
		}
	}
	mv := s.moveData(r, d)
	mv.PG, mv.Errors, mv.Fail, mv.Raw = pg, errs, fail, raw
	s.render(w, r, http.StatusUnprocessableEntity, views.DatabasePage(s.page(r, i18n.T(ctx, "dbs.heading")), *d, mv))
}

// syncBusy 表示正在往新服务器搬：那边也要冻结写入，两件事不能一起。
func (s *Server) syncBusy() bool {
	mode, _ := s.sync.mode()
	return mode != moveNone || s.sync.status(context.Background()).Active
}

// dbMoveStop 停下不换了，清掉复制过去的。
func (s *Server) dbMoveStop(w http.ResponseWriter, r *http.Request) {
	st := s.mover.Status()
	if st.Phase != dbmove.Copying && st.Phase != dbmove.Follow {
		s.moveBack(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 40*time.Second)
	defer cancel()
	err := s.mover.Stop(ctx)
	s.log.Info("管理员不换数据库了", "user", currentUser(ctx).Username, "to", st.To.Label())
	s.noted(r, "database", undid("database.stop", st.To.Label()))
	if err != nil {
		s.log.Warn("新数据库里复制过去的没清掉", "err", err)
		redirect(w, r, "/admin/database?left=1")
		return
	}
	s.moveBack(w, r)
}

// dbMoveSwitch 换过去。管理日志要在停下写入以前记，这样新数据库里也有。
func (s *Server) dbMoveSwitch(w http.ResponseWriter, r *http.Request) {
	if st := s.mover.Status(); st.Ready {
		s.log.Info("管理员点了换过去", "user", currentUser(r.Context()).Username, "to", st.To.Label())
		s.noted(r, "database", did("database.switch", st.To.Label()))
		_ = s.mover.SwitchNow() // 刚好又不能换了的，页面上看得到
	}
	s.moveBack(w, r)
}

// dbMoveBack 是等站长改设置的时候先不换了。
func (s *Server) dbMoveBack(w http.ResponseWriter, r *http.Request) {
	s.mover.Back()
	s.moveBack(w, r)
}

// dbMoveDone 收起"换好了"。
func (s *Server) dbMoveDone(w http.ResponseWriter, r *http.Request) {
	s.mover.Dismiss()
	s.moveBack(w, r)
}
