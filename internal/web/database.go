package web

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/update"
	"sunkenstar/internal/web/views"
)

// ---- 后台"数据库"：现在多大、还撑得住多久、该不该换地方 ----

// installDir 是 sunkenstar install 装到哪（见 cmd/sunkenstar/install.go）。程序在这里就是用 systemd 跑的。
const installDir = "/opt/sunkenstar"

func (s *Server) databasePage(w http.ResponseWriter, r *http.Request) {
	d, err := s.databaseData(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.DatabasePage(s.page(r, i18n.T(r.Context(), "dbs.heading")), *d))
}

// databaseData 是"数据库"页的数据，概况的"运行状况"也用它。一分钟里只看一次。
func (s *Server) databaseData(ctx context.Context) (*views.DatabaseData, error) {
	return s.dbNow.get(ctx, struct{}{}, func(ctx context.Context) (*views.DatabaseData, error) {
		a, err := db.Describe(ctx, s.svc.DB())
		if err != nil {
			return nil, err
		}
		st, err := s.cachedStats(ctx)
		if err != nil {
			return nil, err
		}
		d := &views.DatabaseData{
			Postgres: s.svc.Dialect() == "postgres", Version: a.Version, Size: a.Size, Posts: st.Posts,
			Busy: s.load.busyHours(time.Now()),
		}
		var since time.Time
		if d.Recent, since, err = s.svc.Growth(ctx); err != nil {
			return nil, err
		}
		if !since.IsZero() {
			d.Age = time.Since(since)
		}
		container := update.InContainer()
		d.Same = d.Postgres && db.SameMachine(ctx, s.cfg.DBDSN, container)
		d.Move = moveWay(s.cfg, thisExe(), container)
		return d, nil
	})
}

// thisExe 是正在跑的程序在哪。
func thisExe() string {
	exe, _ := os.Executable()
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		return p
	}
	return exe
}

func absPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// runWay 是这个站停下来跑一条命令、再启动，各怎么写，按怎么装的来。exe 是正在跑的程序。
func runWay(cfg *config.Config, exe string, container bool) views.RunWay {
	switch {
	case container:
		return views.RunWay{Stop: "docker compose stop sunkenstar", Before: "docker compose run --rm sunkenstar", Start: "docker compose up -d"}
	case filepath.Dir(exe) == installDir:
		return views.RunWay{
			Stop:   "sudo systemctl stop sunkenstar",
			Before: "sudo systemd-run --pipe --wait -p User=sunkenstar -p EnvironmentFile=/etc/sunkenstar/sunkenstar.env " + exe,
			Start:  "sudo systemctl start sunkenstar",
		}
	}
	return views.RunWay{Before: shellWord(exe), After: " --data-dir " + shellWord(absPath(cfg.DataDir))}
}

// moveWay 是这个站换数据库时用哪几条命令、设置写在哪。
func moveWay(cfg *config.Config, exe string, container bool) views.MoveWay {
	w := runWay(cfg, exe, container)
	m := views.MoveWay{Cmds: w.Lines("switch-db", ` --to "`+views.MoveTarget+`"`), Start: w.Start, Conf: absPath(cfg.File)}
	if cfg.Source(config.KeyDBDriver) == config.FromEnv || cfg.Source(config.KeyDBDSN) == config.FromEnv {
		switch {
		case container:
			m.Conf = "docker-compose.yml"
		case filepath.Dir(exe) == installDir:
			m.Conf = "/etc/sunkenstar/sunkenstar.env"
		default:
			m.Conf = ""
		}
	}
	return m
}

// shellWord 把路径写成命令行里的一个词，有空格这类字符时加上引号。
func shellWord(p string) string {
	if strings.IndexFunc(p, func(r rune) bool {
		return !strings.ContainsRune("/._-+", r) && !('0' <= r && r <= '9' || 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z') && r < 0x80
	}) < 0 {
		return p
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// ---- 这台机器忙不忙 ----

// loadWatch 记最近一天里每个小时的平均负载。只记在内存里，重启了重新数。
type loadWatch struct {
	mu    sync.Mutex
	hours [24]loadHour
}

type loadHour struct {
	hour int64 // 从 1970 年起第几个小时
	sum  float64
	n    int
}

// minSamples 是一个小时里至少看过几次才算数（一分钟看一次）。
const minSamples = 30

func (l *loadWatch) add(now time.Time, load float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := now.Unix() / 3600
	x := &l.hours[h%24]
	if x.hour != h {
		*x = loadHour{hour: h}
	}
	x.sum += load
	x.n++
}

// busyHours 是最近 24 小时里有几个小时忙不过来：平均负载比核数多，活干不完、都在排队。
func (l *loadWatch) busyHours(now time.Time) int { return l.over(now, float64(runtime.NumCPU())) }

func (l *loadWatch) over(now time.Time, limit float64) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	h, n := now.Unix()/3600, 0
	for _, x := range l.hours {
		if h-x.hour < 24 && x.n >= minSamples && x.sum/float64(x.n) > limit {
			n++
		}
	}
	return n
}

// sample 看一次负载。只有 Linux 有 /proc/loadavg；容器里读到的是整台机器的，正好。
func (l *loadWatch) sample(now time.Time) {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return
	}
	first, _, _ := strings.Cut(string(b), " ")
	if v, err := strconv.ParseFloat(first, 64); err == nil {
		l.add(now, v)
	}
}
