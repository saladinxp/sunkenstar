package db

import (
	"context"
	"database/sql"
	"net"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	"github.com/jackc/pgx/v5"

	"sunkenstar/internal/ent"
)

// About 是后台"数据库"页要的：多大、什么版本。
type About struct {
	Size    int64  // 占多少硬盘，字节
	Version string // PostgreSQL 的大版本，比如 16；SQLite 是程序自带的，不写
}

// Describe 看数据库现在多大。只读几个数，几十 GB 的库也是几毫秒。
func Describe(ctx context.Context, c *ent.Client) (About, error) {
	var a About
	d := driverOf(c)
	if d == nil {
		return a, nil
	}
	if d.Dialect() != dialect.Postgres {
		return a, d.DB().QueryRowContext(ctx, `SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()`).Scan(&a.Size)
	}
	err := d.DB().QueryRowContext(ctx, `SELECT pg_database_size(current_database()), current_setting('server_version_num')::int / 10000`).Scan(&a.Size, &a.Version)
	return a, err
}

// SizeOf 是一个数据库占多少硬盘，字节。
func SizeOf(ctx context.Context, sdb *sql.DB, driver string) (n int64, err error) {
	q := `SELECT page_count * page_size FROM pragma_page_count(), pragma_page_size()`
	if driver == dialect.Postgres {
		q = `SELECT pg_database_size(current_database())`
	}
	return n, sdb.QueryRowContext(ctx, q).Scan(&n)
}

// SameMachine 判断连接串里的 PostgreSQL 是不是和论坛在同一台机器上。container 是论坛跑在容器里：
// 这时同一个 Docker 网络里的、宿主机上的都算同一台。看不出来的（比如域名解析不了）算不在一台。
func SameMachine(ctx context.Context, dsn string, container bool) bool {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return false
	}
	host := cfg.Host
	if strings.HasPrefix(host, "/") || strings.HasPrefix(host, "@") || host == "localhost" {
		return true // Unix 套接字
	}
	if container && host == "host.docker.internal" {
		return true
	}
	ips := []net.IP{net.ParseIP(host)}
	if ips[0] == nil {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if ips, err = net.DefaultResolver.LookupIP(ctx, "ip", host); err != nil {
			return false
		}
	}
	own, _ := net.InterfaceAddrs()
	return sameMachine(ips, own, container)
}

// dockerHost 是 Docker 默认网桥上宿主机的地址，面板装的数据库常常这样连。
var dockerHost = net.IPv4(172, 17, 0, 1)

func sameMachine(ips []net.IP, own []net.Addr, container bool) bool {
	for _, ip := range ips {
		if ip.IsLoopback() || container && ip.Equal(dockerHost) {
			return true
		}
		for _, a := range own {
			n, ok := a.(*net.IPNet)
			// 容器自己的网段就是这台机器上的 Docker 网桥；不在容器里的话，同一个网段是局域网里的别的机器。
			if ok && (n.IP.Equal(ip) || container && n.Contains(ip)) {
				return true
			}
		}
	}
	return false
}
