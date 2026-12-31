package dbmove

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// site 是一个用着 SQLite 的站，换数据库都从它开始。
type site struct {
	t       *testing.T
	cfg     *config.Config
	svc     *forum.Service
	admin   *ent.User
	m       *Mover
	stop    context.CancelFunc
	restart chan struct{}
}

func newSite(t *testing.T) *site {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Load([]string{"--data-dir", dir})
	if err != nil {
		t.Fatal(err)
	}
	s := &site{t: t, cfg: cfg}
	s.svc = open(t, current(cfg))
	if err := s.svc.EnsureDefaultBoards(t.Context(), "zh"); err != nil {
		t.Fatal(err)
	}
	if s.admin, err = s.svc.Register(t.Context(), "站长", "boss@example.com", "password-1", ""); err != nil {
		t.Fatal(err)
	}
	s.post("第一帖")
	s.boot()
	return s
}

func open(t *testing.T, d DB) *forum.Service {
	t.Helper()
	c, err := db.Open(d.Driver, d.DSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := db.Migrate(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	return forum.New(c, d.Driver)
}

// boot 像重启了一次论坛：重新认一遍进度，接着干。
func (s *site) boot() {
	s.t.Helper()
	if s.stop != nil {
		s.stop()
	}
	if b := Begin(s.cfg, quiet); b.Pending() {
		s.t.Fatal("还没换过去就说是换过去以后的第一次启动")
	}
	s.restart = make(chan struct{}, 1)
	s.m = New(Options{
		Config: s.cfg, Gate: s.svc.Gate(), Log: quiet, Tick: 20 * time.Millisecond,
		Save:    func(x []config.Setting) error { return config.SaveFile(s.cfg.File, x) },
		Restart: func() { s.restart <- struct{}{} },
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.m.Run(ctx); close(done) }()
	s.stop = func() { cancel(); <-done }
	s.t.Cleanup(s.stop)
}

func (s *site) post(title string) error {
	_, err := s.svc.CreateThread(s.t.Context(), s.admin, 1, title, "正文 🌊")
	return err
}

func (s *site) wait(what string, ok func(Status) bool) Status {
	s.t.Helper()
	for range 1500 {
		if st := s.m.Status(); ok(st) {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.t.Fatalf("等不到%s，停在 %+v", what, s.m.Status())
	return Status{}
}

func ready(st Status) bool { return st.Ready }

func titles(t *testing.T, svc *forum.Service) string {
	t.Helper()
	var out []string
	for _, th := range svc.DB().Thread.Query().Order(ent.Asc("id")).AllX(t.Context()) {
		out = append(out, th.Title)
	}
	return strings.Join(out, ",")
}

// targets 是换去哪：另一个 SQLite 文件总能测，有 PostgreSQL 时再测它。
func targets(t *testing.T) map[string]DB {
	out := map[string]DB{"sqlite": {"sqlite", filepath.Join(t.TempDir(), "new.db")}}
	if dsn := os.Getenv("SUNKENSTAR_TEST_PG_DSN"); dsn != "" {
		out["postgres"] = DB{"postgres", schema(t, dsn)}
	}
	return out
}

// schema 在测试用的 PostgreSQL 里另开一块空地方，不碰别的测试的表。
func schema(t *testing.T, dsn string) string {
	t.Helper()
	sdb, err := db.OpenSQL("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sdb.Close() })
	const name = "dbmove_test"
	for _, q := range []string{"DROP SCHEMA IF EXISTS " + name + " CASCADE", "CREATE SCHEMA " + name} {
		if _, err := sdb.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _, _ = sdb.Exec("DROP SCHEMA IF EXISTS " + name + " CASCADE") })
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return dsn + sep + "search_path=" + name
}

// 从头换一趟：复制、跟上新帖、换过去、用新数据库启动，帖子一条不少，接着能发。
func TestMove(t *testing.T) {
	for name, to := range targets(t) {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			// 以前的版本存下来的空字符和坏掉的 UTF-8，PostgreSQL 不收：不能因为一帖就换不过去
			if _, err := db.Pool(s.svc.DB()).ExecContext(t.Context(), "UPDATE posts SET body = ?", "正\x00文\xff"); err != nil {
				t.Fatal(err)
			}
			if err := s.m.SwitchNow(); !errors.Is(err, ErrNotReady) {
				t.Fatalf("还没开始就能换过去：%v", err)
			}
			if err := s.m.Start(t.Context(), to); err != nil {
				t.Fatal(err)
			}
			if err := s.m.Start(t.Context(), to); !errors.Is(err, ErrBusy) {
				t.Fatalf("正在换还能再开始一次：%v", err)
			}
			s.wait("复制好", ready)
			if s.m.Frozen() {
				t.Fatal("还没点换过去，就不能发帖了")
			}
			if err := s.post("复制以后发的"); err != nil {
				t.Fatal(err)
			}
			if err := s.m.SwitchNow(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-s.restart:
			case <-time.After(20 * time.Second):
				t.Fatalf("没有重启，停在 %+v", s.m.Status())
			}
			if err := s.post("换的时候发的"); !errors.Is(err, db.ErrFrozen) || !s.m.Frozen() {
				t.Fatalf("两边一样以后还能往旧数据库里写：%v", err)
			}
			s.stop()

			// 重启：设置已经是新的了。
			cfg, err := config.Load([]string{"--data-dir", s.cfg.DataDir})
			if err != nil {
				t.Fatal(err)
			}
			if current(cfg) != to {
				t.Fatalf("设置没改成新的：%+v", current(cfg))
			}
			b := Begin(cfg, quiet)
			if !b.Pending() {
				t.Fatal("没认出是换过去以后的第一次启动")
			}
			svc := open(t, to)
			first := New(Options{Config: cfg, Gate: svc.Gate(), Log: quiet}) // 论坛先建好，再认"换好了"
			if err := first.Confirm(b); err != nil {
				t.Fatal(err)
			}
			if st := first.Status(); st.Phase != Done || b.Pending() {
				t.Fatalf("记下换好了，页面上还在换：%+v", st)
			}
			if got := svc.DB().Post.Query().Order(ent.Asc("id")).FirstX(t.Context()).Body; got != "正\uFFFD文\uFFFD" {
				t.Errorf("带空字符的那一帖换过去成了 %q", got)
			}
			if got := titles(t, svc); got != "第一帖,复制以后发的" {
				t.Fatalf("新数据库里的帖子：%s", got)
			}
			if _, err := svc.CreateThread(t.Context(), svc.DB().User.GetX(t.Context(), s.admin.ID), 1, "新的", "正文"); err != nil {
				t.Fatalf("换过去以后发不了帖：%v", err)
			}
			raw, _ := os.ReadFile(statePath(cfg.DataDir))
			if strings.Contains(string(raw), "sstest:sstest") {
				t.Error("换好以后还留着密码")
			}
			m := New(Options{Config: cfg, Gate: svc.Gate(), Log: quiet})
			if st := m.Status(); st.Phase != Done || st.Finished.IsZero() || st.Frozen.IsZero() || !st.To.same(to) {
				t.Fatalf("换好了：%+v", st)
			}
			if Begin(cfg, quiet).Pending() {
				t.Error("第二次启动不该再算第一次")
			}
			m.Dismiss()
			if _, err := os.Stat(statePath(cfg.DataDir)); !errors.Is(err, os.ErrNotExist) {
				t.Error("看过以后进度文件还在")
			}
		})
	}
}

// 停下不换了，新数据库里那份清掉，下次还能用；论坛一直不受影响。
func TestStop(t *testing.T) {
	for name, to := range targets(t) {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			for range 2 {
				if err := s.m.Start(t.Context(), to); err != nil {
					t.Fatal(err)
				}
				s.wait("复制好", ready)
				if err := s.m.Stop(t.Context()); err != nil {
					t.Fatal(err)
				}
				if st := s.m.Status(); st.Phase != None {
					t.Fatalf("停下以后是 %+v", st)
				}
				if _, used, err := db.LastVersion(t.Context(), to.Driver, to.DSN); used || err != nil {
					t.Fatalf("停下以后新数据库里还有东西：%v", err)
				}
			}
			// 刚点开始就停下
			if err := s.m.Start(t.Context(), to); err != nil {
				t.Fatal(err)
			}
			if err := s.m.Stop(t.Context()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(100 * time.Millisecond)
			if st := s.m.Status(); st.Phase != None {
				t.Fatalf("停下以后又回来了：%+v", st)
			}
			if err := s.post("照常发"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// 新数据库里有人在用、和现在是同一个、连不上：都不开始。
func TestStartRefused(t *testing.T) {
	s, other := newSite(t), newSite(t)
	if err := s.m.Start(t.Context(), current(other.cfg)); !errors.Is(err, ErrUsed) {
		t.Errorf("别人的数据库：%v", err)
	}
	if err := s.m.Start(t.Context(), current(s.cfg)); !errors.Is(err, ErrSame) {
		t.Errorf("同一个：%v", err)
	}
	if err := s.m.Start(t.Context(), DB{"postgres", "postgres://x:y@127.0.0.1:1/z?sslmode=disable"}); err == nil {
		t.Error("连不上也开始了")
	}
	if st := s.m.Status(); st.Phase != None {
		t.Errorf("没开始，进度却是 %+v", st)
	}
	if got := titles(t, other.svc); got != "第一帖" {
		t.Errorf("别人的数据库被动过：%s", got)
	}
}

// 中途重启：复制到一半的从头来，跟到一半的接着跟，停着的时候发的帖也带得过去。
func TestRestartHalfway(t *testing.T) {
	s := newSite(t)
	to := DB{"sqlite", filepath.Join(t.TempDir(), "new.db")}
	if err := s.m.Start(t.Context(), to); err != nil {
		t.Fatal(err)
	}
	s.boot() // 多半还在复制
	s.wait("复制好", ready)
	s.stop()
	if err := s.post("停着的时候发的"); err != nil {
		t.Fatal(err)
	}
	s.boot()
	s.wait("跟上", ready)
	if got := titles(t, open(t, to)); got != "第一帖,停着的时候发的" {
		t.Fatalf("新数据库里：%s", got)
	}

	// 复制好了、进度还没记下就断电：里面是自己写的那份，盖掉重来。
	s.stop()
	st, err := load(s.cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	st.Phase, st.Cursor = Copying, nil
	if err := st.save(s.cfg.DataDir); err != nil {
		t.Fatal(err)
	}
	s.boot()
	s.wait("重新复制好", ready)
}

// 用新数据库启动不了：设置改回旧的，接着用，还能再换。
func TestRollback(t *testing.T) {
	s := newSite(t)
	to := DB{"sqlite", filepath.Join(t.TempDir(), "new.db")}
	for _, crash := range []bool{false, true} {
		if s.m.Status().Phase == None {
			if err := s.m.Start(t.Context(), to); err != nil {
				t.Fatal(err)
			}
		}
		s.wait("复制好", ready)
		if err := s.m.SwitchNow(); err != nil {
			t.Fatal(err)
		}
		<-s.restart
		s.stop()
		load := func() *config.Config {
			cfg, err := config.Load([]string{"--data-dir", s.cfg.DataDir})
			if err != nil {
				t.Fatal(err)
			}
			return cfg
		}
		b := Begin(load(), quiet)
		if crash { // 启动到一半就没了，来不及自己换回来
			for range maxTries {
				if b.GaveUp() {
					t.Fatal("放弃得太早")
				}
				b = Begin(load(), quiet)
			}
			if !b.GaveUp() {
				t.Fatal("一直起不来也不放弃")
			}
		}
		again, err := b.Rollback(errors.New("连不上"))
		if !again || err != nil {
			t.Fatalf("没换回来：%v %v", again, err)
		}
		if cfg := load(); !current(cfg).same(current(s.cfg)) {
			t.Fatalf("设置没改回去：%+v", current(cfg))
		}
		s.svc = open(t, current(s.cfg)) // 重启以后闸门是新的
		s.boot()
		if st := s.m.Status(); st.Phase != Follow || !strings.Contains(st.Err, "连不上") {
			t.Fatalf("换回来以后：%+v", st)
		}
		if err := s.post("换回来以后发的"); err != nil {
			t.Fatal(err)
		}
	}
	s.wait("又跟上", ready)
	if got := titles(t, open(t, to)); strings.Count(got, "换回来以后发的") != 2 {
		t.Fatalf("新数据库里：%s", got)
	}
}

// 设置写在环境变量里：两边一样以后等站长自己改，先不换了就恢复发帖；改好重启就算换好了。
func TestEnv(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "env.db")
	t.Setenv("SUNKENSTAR_DB_DSN", old)
	s := newSite(t)
	to := DB{"sqlite", filepath.Join(t.TempDir(), "new.db")}
	if err := s.m.Start(t.Context(), to); err != nil {
		t.Fatal(err)
	}
	s.wait("复制好", ready)
	if s.m.Status().Own {
		t.Fatal("环境变量给的设置，程序说自己改得了")
	}
	if err := s.m.SwitchNow(); err != nil {
		t.Fatal(err)
	}
	waiting := func(st Status) bool { return st.Phase == Wait }
	s.wait("两边一样", waiting)
	if err := s.post("这会儿发的"); !errors.Is(err, db.ErrFrozen) {
		t.Fatalf("等站长改设置时还能发帖：%v", err)
	}
	s.m.Back()
	s.wait("恢复", ready)
	if err := s.post("先不换了"); err != nil {
		t.Fatal(err)
	}
	if err := s.m.SwitchNow(); err != nil {
		t.Fatal(err)
	}
	s.wait("两边又一样", waiting)
	s.stop()

	// 没改设置就重启了：接着用旧的，接着跟。
	s.svc = open(t, current(s.cfg))
	s.boot()
	s.wait("接着跟", ready)
	if err := s.m.SwitchNow(); err != nil {
		t.Fatal(err)
	}
	s.wait("两边一样", waiting)
	s.stop()

	t.Setenv("SUNKENSTAR_DB_DSN", to.DSN)
	cfg, err := config.Load([]string{"--data-dir", s.cfg.DataDir})
	if err != nil {
		t.Fatal(err)
	}
	b := Begin(cfg, quiet)
	if !b.Pending() {
		t.Fatal("没认出站长改好了设置")
	}
	if err := b.Confirm(); err != nil {
		t.Fatal(err)
	}
	if got := titles(t, open(t, to)); got != "第一帖,先不换了" {
		t.Fatalf("新数据库里：%s", got)
	}
}

// 核对得太久、自动恢复发帖以后，不能再说换好了：那时旧数据库里可能已经有新帖。
func TestLateFreeze(t *testing.T) {
	s := newSite(t)
	if err := s.svc.Gate().Freeze(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.m.hold(10 * time.Millisecond)
	s.wait("自动恢复", func(Status) bool { return !s.m.Frozen() })
	if s.m.keep() {
		t.Error("已经恢复发帖了，还说两边一样")
	}
	if err := s.post("恢复以后"); err != nil {
		t.Error(err)
	}
	if err := s.svc.Gate().Freeze(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.m.hold(30 * time.Millisecond)
	if !s.m.keep() {
		t.Fatal("还冻结着，说已经恢复了")
	}
	time.Sleep(80 * time.Millisecond)
	if !s.m.Frozen() {
		t.Error("两边一样以后又自动恢复了")
	}
}

func TestLabel(t *testing.T) {
	a := DB{"postgres", "postgres://u:p%40ss@10.0.0.2:5432/forum?sslmode=disable"}
	if a.Label() != "10.0.0.2/forum" || !a.same(DB{"postgres", "host=10.0.0.2 user=u password=x dbname=forum"}) {
		t.Errorf("%s", a.Label())
	}
	if b := (DB{"postgres", "postgres://u:p@h:6432/forum"}); b.Label() != "h:6432/forum" || strings.Contains(b.bare().DSN, "u:p") || b.bare().Label() != b.Label() {
		t.Errorf("%s %s", b.Label(), b.bare().DSN)
	}
}

func TestProgress(t *testing.T) {
	now := time.Unix(0, 0)
	p := newProgress(map[string]int64{"users": 100, "posts": 300}, func() time.Time { return now })
	var l Live
	p.at(&l, "users", 50)
	now = now.Add(10 * time.Second)
	p.at(&l, "users", 100)
	if l.Done != 0.25 || l.Left != 30*time.Second || l.Of != 100 {
		t.Errorf("%+v", l)
	}
	p.end(&l, "users")
	p.at(&l, "posts", 400) // 复制的时候又多了几条
	if l.Done != 1 || l.Left != 0 || l.Of != 400 {
		t.Errorf("%+v", l)
	}
}
