package db

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestDescribe(t *testing.T) {
	ctx := context.Background()
	c, err := Open("sqlite", filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := Migrate(ctx, c); err != nil {
		t.Fatal(err)
	}
	a, err := Describe(ctx, c)
	if err != nil || a.Version != "" || a.Size < 100<<10 || a.Size > 20<<20 {
		t.Errorf("SQLite：%+v %v", a, err)
	}

	dsn := os.Getenv("SUNKENSTAR_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("没有设置 SUNKENSTAR_TEST_PG_DSN")
	}
	p, err := Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if a, err = Describe(ctx, p); err != nil || !regexp.MustCompile(`^\d\d$`).MatchString(a.Version) || a.Size < 1<<20 {
		t.Errorf("PostgreSQL：%+v %v", a, err)
	}
	if !SameMachine(ctx, dsn, false) {
		t.Error("测试用的 PostgreSQL 就在这台机器上")
	}
}

func TestSameMachine(t *testing.T) {
	ctx := context.Background()
	for dsn, want := range map[string]bool{
		"postgres://u:p@127.0.0.1:5432/x":                  true,
		"postgres://u:p@[::1]:5432/x":                      true,
		"postgres://u:p@localhost/x":                       true,
		"host=/var/run/postgresql user=u dbname=x":         true,
		"postgres://u:p@203.0.113.7/x":                     false,
		"postgres://u:p@no-such-host.invalid/x":            false,
		"postgres://u:p@host.docker.internal.invalid/x":    false,
		"这不是连接串":                                           false,
		"postgres://u:p@203.0.113.7,127.0.0.1/x?port=5432": false, // 先连第一台
	} {
		if got := SameMachine(ctx, dsn, false); got != want {
			t.Errorf("%s：%v，应该是 %v", dsn, got, want)
		}
	}
	if !SameMachine(ctx, "postgres://u:p@host.docker.internal/x", true) {
		t.Error("容器里的 host.docker.internal 是宿主机")
	}

	own := []net.Addr{ipNet("127.0.0.1/8"), ipNet("172.20.0.3/16"), ipNet("fd00::3/64")}
	for _, c := range []struct {
		ip              string
		direct, wrapped bool // 不在容器里、在容器里
	}{
		{"172.20.0.3", true, true},  // 自己的地址
		{"172.20.0.2", false, true}, // 同一个网段：容器里是同一台机器上的另一个容器，不在容器里是局域网的别的机器
		{"fd00::2", false, true},
		{"172.17.0.1", false, true}, // Docker 默认网桥上的宿主机
		{"127.0.0.5", true, true},
		{"10.0.0.8", false, false},
	} {
		ips := []net.IP{net.ParseIP(c.ip)}
		if a, b := sameMachine(ips, own, false), sameMachine(ips, own, true); a != c.direct || b != c.wrapped {
			t.Errorf("%s：不在容器里 %v、在容器里 %v，应该是 %v、%v", c.ip, a, b, c.direct, c.wrapped)
		}
	}
}

func ipNet(s string) *net.IPNet {
	ip, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	n.IP = ip
	return n
}
