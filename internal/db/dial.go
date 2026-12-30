package db

import (
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// 对面多久没动静就不等了。数据库在另一台机器上时，连接会悄悄断掉：那台突然断电、云数据库换到备机、
// 防火墙忘了闲着的连接。两头都收不到通知，系统要重试十几分钟才放弃，这期间用到这条连接的页面一直干等。
// 数据库只是算得久不算没动静：那台机器还在应答。
const (
	siteQuiet = 15 * time.Second // 论坛自己用的：等的是人
	bulkQuiet = 2 * time.Minute  // 备份、恢复、换数据库：断一次就要从头来，网络晃一下的多等等
)

// dialPostgres 返回连 PostgreSQL 的函数。timeout 是连接串里写的 connect_timeout，没写是 0。
func dialPostgres(timeout, quiet time.Duration) pgconn.DialFunc {
	if timeout == 0 {
		timeout = 10 * time.Second // 防火墙不放行时没有回音，系统要等两分钟
	}
	d := &net.Dialer{
		Timeout:         timeout,
		KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: 10 * time.Second, Interval: 5 * time.Second, Count: int(quiet / (5 * time.Second))},
		Control: func(network, _ string, c syscall.RawConn) (err error) {
			if !strings.HasPrefix(network, "tcp") { // 同一台机器上的 Unix 套接字
				return nil
			}
			if e := c.Control(func(fd uintptr) { err = setQuiet(fd, quiet) }); e != nil {
				return e
			}
			return err
		},
	}
	return d.DialContext
}
