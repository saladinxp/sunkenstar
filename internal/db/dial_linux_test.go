package db

import (
	"net"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// 连 PostgreSQL 的连接要设好"对面多久没动静就断开"，不然那台机器断电以后页面要等十几分钟。
func TestDialPostgres(t *testing.T) {
	opt := func(network, addr string, quiet time.Duration) (user, idle int) {
		t.Helper()
		l, err := net.Listen(network, addr)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		c, err := dialPostgres(0, quiet)(t.Context(), network, l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		tc, ok := c.(*net.TCPConn)
		if !ok {
			return 0, 0
		}
		raw, err := tc.SyscallConn()
		if err != nil {
			t.Fatal(err)
		}
		if err := raw.Control(func(fd uintptr) {
			user, _ = syscall.GetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpUserTimeout)
			idle, _ = syscall.GetsockoptInt(int(fd), syscall.IPPROTO_TCP, syscall.TCP_KEEPIDLE)
		}); err != nil {
			t.Fatal(err)
		}
		return user, idle
	}
	for _, q := range []time.Duration{siteQuiet, bulkQuiet} {
		if user, idle := opt("tcp", "127.0.0.1:0", q); user != int(q.Milliseconds()) || idle != 10 {
			t.Fatalf("%v：没回音 %d 毫秒断开，闲 %d 秒问一次", q, user, idle)
		}
	}
	opt("unix", filepath.Join(t.TempDir(), "s"), siteQuiet) // 不是网络的照样连得上
}
