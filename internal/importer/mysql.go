package importer

import (
	"context"
	"database/sql"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"sunkenstar/internal/say"
)

// OpenMySQL 连接旧论坛的 MySQL/MariaDB。dsn 可以写成 mysql://用户:密码@主机:3306/库名，
// 也可以是 Go 驱动的写法 用户:密码@tcp(主机:3306)/库名。只读，不会改旧库。
//
// charset 是连接用的字符集，一般留空（utf8mb4）。老论坛常见表声明成 latin1、里面存的其实是 UTF-8
// （直接导出来是"ç»¼åˆ"这样的乱码），这时用 latin1：数据库原样交出字节，就是正确的 UTF-8。
func OpenMySQL(dsn, charset string) (*sql.DB, error) {
	cfg, err := parseMySQLDSN(dsn)
	if err != nil {
		return nil, err
	}
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	if charset == "" {
		charset = "utf8mb4"
	}
	if !prefixRe.MatchString(charset) {
		return nil, say.Errorf("字符集 %q 不对", charset)
	}
	if err := cfg.Apply(mysql.Charset(charset, "")); err != nil {
		return nil, err
	}
	// Flarum 存的是 UTC 时间：连接也用 UTC，免得服务器时区把时间改了。
	cfg.Params["time_zone"] = "'+00:00'"
	conn, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(conn)
	db.SetMaxOpenConns(8)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, say.Errorf("连不上旧论坛的数据库：%w", err)
	}
	return db, nil
}

func parseMySQLDSN(dsn string) (*mysql.Config, error) {
	if !strings.HasPrefix(dsn, "mysql://") && !strings.HasPrefix(dsn, "mariadb://") {
		cfg, err := mysql.ParseDSN(dsn)
		if err != nil {
			return nil, say.Errorf("数据库地址不对（写成 mysql://用户:密码@主机:3306/库名）：%w", err)
		}
		return cfg, nil
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, say.Errorf("数据库地址不对：%w", err)
	}
	cfg := mysql.NewConfig()
	cfg.User = u.User.Username()
	cfg.Passwd, _ = u.User.Password()
	cfg.Net = "tcp"
	cfg.Addr = u.Host
	if u.Port() == "" {
		cfg.Addr = u.Hostname() + ":3306"
	}
	if s := u.Query().Get("socket"); s != "" {
		cfg.Net, cfg.Addr = "unix", s
	}
	cfg.DBName = strings.TrimPrefix(u.Path, "/")
	if cfg.DBName == "" {
		return nil, say.Errorf("数据库地址里没有库名（mysql://用户:密码@主机:3306/库名）")
	}
	return cfg, nil
}

// tables 是库里所有的表名。
func tables(ctx context.Context, db *sql.DB) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, "SHOW TABLES")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	return out, rows.Err()
}

// columns 是表的所有列名（小写）。
func columns(ctx context.Context, db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.QueryContext(ctx, "SELECT * FROM "+quote(table)+" LIMIT 0")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, n := range names {
		out[strings.ToLower(n)] = true
	}
	return out, nil
}

var prefixRe = regexp.MustCompile(`^[A-Za-z0-9_]*$`)

// DetectPrefix 找出表名前缀：有 marker 这张表的前缀（比如 Discuz 的 forum_post 前面的 pre_）。
// 只有一个时返回它，没有或者有好几个时报错，让人用 --prefix 指定。
func DetectPrefix(ctx context.Context, db *sql.DB, marker string, also ...string) (string, error) {
	all, err := tables(ctx, db)
	if err != nil {
		return "", err
	}
	var found []string
	for t := range all {
		if !strings.HasSuffix(t, marker) {
			continue
		}
		p := strings.TrimSuffix(t, marker)
		if !prefixRe.MatchString(p) {
			continue
		}
		ok := true
		for _, a := range also {
			ok = ok && all[p+a]
		}
		if ok {
			found = append(found, p)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return "", say.Errorf("库里没找到 %s 这张表，是不是连错库了？表名有前缀的话用 --prefix 指定", marker)
	}
	return "", say.Errorf("库里有好几套表（前缀 %s），用 --prefix 指定要导哪一套", say.List(found))
}

func quote(name string) string { return "`" + strings.ReplaceAll(name, "`", "``") + "`" }

func unix(n int64) time.Time {
	if n <= 0 {
		return time.Time{}
	}
	return time.Unix(n, 0).UTC()
}

// each 执行查询，每一行调用一次 fn。
func each(ctx context.Context, db *sql.DB, query string, fn func(*sql.Rows) error, args ...any) error {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// nullTime 读可以为空的时间列。
func nullTime(t sql.NullTime) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time.UTC()
}
