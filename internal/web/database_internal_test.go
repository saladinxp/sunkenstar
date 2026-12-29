package web

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/config"
)

// 一小时里平均负载超过核数才算忙；看的次数太少的、一天以前的不算。
func TestLoadWatch(t *testing.T) {
	var l loadWatch
	at := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	hour := func(h, n int, load float64) {
		for i := range n {
			l.add(at.Add(time.Duration(h)*time.Hour+time.Duration(i)*time.Minute), load)
		}
	}
	check := func(what string, h, want int) {
		t.Helper()
		if got := l.over(at.Add(time.Duration(h)*time.Hour+59*time.Minute), 4); got != want {
			t.Errorf("%s：忙了 %d 个小时，应该是 %d", what, got, want)
		}
	}
	check("还没看过", 0, 0)
	hour(0, 60, 9)
	hour(1, 60, 4) // 刚好等于核数，不算
	hour(2, minSamples-1, 9)
	hour(3, minSamples, 4.1)
	check("0 点和 3 点", 3, 2)
	hour(4, 30, 7.9) // 半个小时忙、半个小时闲，平均不到
	hour(4, 30, 0)
	check("一阵一阵的不算", 4, 2)
	check("0 点那个小时还在 24 小时里", 23, 2)
	check("0 点那个小时过去一天了", 24, 1)
	hour(24, 60, 9)
	check("新的一天占了同一格", 24, 2)
	check("停了两天再看", 80, 0)

	l = loadWatch{}
	l.sample(at) // 没有 /proc/loadavg 的系统也不能出错
	if l.busyHours(at) != 0 {
		t.Error("只看了一次就算忙了")
	}
}

// 三种装法的命令和设置写在哪。
func TestMoveWay(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my data")
	load := func(args ...string) *config.Config {
		t.Helper()
		c, err := config.Load(append([]string{"--data-dir", dir}, args...))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	file := filepath.Join(dir, config.FileName)
	const bin = installDir + "/sunkenstar"
	for _, c := range []struct {
		what, exe string
		container bool
		env       bool // 数据库是用环境变量设的
		cmd       string
		n         int
		start     string
		conf      string
	}{
		{"Compose", "/usr/local/bin/sunkenstar", true, true, `docker compose run --rm sunkenstar switch-db --to "{db}"`, 2, "docker compose up -d", "docker-compose.yml"},
		{"Docker 里用 SQLite", "/usr/local/bin/sunkenstar", true, false, `docker compose run --rm sunkenstar switch-db --to "{db}"`, 2, "docker compose up -d", file},
		{"systemd", bin, false, true, "-p EnvironmentFile=/etc/sunkenstar/sunkenstar.env " + bin + ` switch-db --to "{db}"`, 2, "sudo systemctl start sunkenstar", "/etc/sunkenstar/sunkenstar.env"},
		{"systemd，安装向导里填的", bin, false, false, bin + ` switch-db --to "{db}"`, 2, "sudo systemctl start sunkenstar", file},
		{"自己放的", "/srv/ss", false, false, `/srv/ss switch-db --data-dir '` + dir + `' --to "{db}"`, 1, "", file},
		{"自己放的，环境变量", "/srv/my forum/ss", false, true, `'/srv/my forum/ss' switch-db`, 1, "", ""},
	} {
		if c.env {
			t.Setenv("SUNKENSTAR_DB_DRIVER", "sqlite")
		} else {
			t.Setenv("SUNKENSTAR_DB_DRIVER", "")
		}
		m := moveWay(load(), c.exe, c.container)
		if len(m.Cmds) != c.n || !strings.Contains(m.Cmds[len(m.Cmds)-1], c.cmd) {
			t.Errorf("%s：命令是 %q，应该有 %q", c.what, m.Cmds, c.cmd)
		}
		if m.Start != c.start || m.Conf != c.conf {
			t.Errorf("%s：启动 %q、设置在 %q，应该是 %q、%q", c.what, m.Start, m.Conf, c.start, c.conf)
		}
	}
}

func TestShellWord(t *testing.T) {
	for p, want := range map[string]string{"/opt/a-b_c.d/数据": "/opt/a-b_c.d/数据", "/a b": "'/a b'", "/it's": `'/it'\''s'`, "/$HOME": "'/$HOME'", "": ""} {
		if got := shellWord(p); got != want {
			t.Errorf("%q 写成 %s，应该是 %s", p, got, want)
		}
	}
}
