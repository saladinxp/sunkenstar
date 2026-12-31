package web

import (
	"path/filepath"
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
	check("尚未阅读", 0, 0)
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
func TestConfPlace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my data")
	load := func() *config.Config {
		t.Helper()
		c, err := config.Load([]string{"--data-dir", dir})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	file := filepath.Join(dir, config.FileName)
	const bin = installDir + "/sunkenstar"
	for _, c := range []struct {
		what, exe     string
		container     bool
		env           bool // 数据库是用环境变量设的
		file, restart string
	}{
		{"Compose", "/usr/local/bin/sunkenstar", true, true, "docker-compose.yml", "docker compose up -d"},
		{"Docker，配置文件写不进", "/usr/local/bin/sunkenstar", true, false, file, "docker compose restart"},
		{"systemd", bin, false, true, "/etc/sunkenstar/sunkenstar.env", "sudo systemctl restart sunkenstar"},
		{"systemd，配置文件写不进", bin, false, false, file, "sudo systemctl restart sunkenstar"},
		{"自己放的", "/srv/ss", false, false, file, ""},
		{"自己放的，环境变量", "/srv/my forum/ss", false, true, "", ""},
	} {
		if c.env {
			t.Setenv("SUNKENSTAR_DB_DRIVER", "sqlite")
		} else {
			t.Setenv("SUNKENSTAR_DB_DRIVER", "")
		}
		if file, restart := confPlace(load(), c.exe, c.container); file != c.file || restart != c.restart {
			t.Errorf("%s：改 %q、重启 %q，应该是 %q、%q", c.what, file, restart, c.file, c.restart)
		}
	}
}

func TestHidePassword(t *testing.T) {
	ctx := t.Context()
	for dsn, want := range map[string]string{
		"postgres://u:p%40ss@db:5432/x?sslmode=disable": "postgres://u:密码@db:5432/x?sslmode=disable",
		"postgres://u@db/x":                             "postgres://u:密码@db/x",
		"host=db user=u password=secret":                "密码",
	} {
		if got := hidePassword(ctx, dsn); got != want {
			t.Errorf("%s 写成 %s，应该是 %s", dsn, got, want)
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
