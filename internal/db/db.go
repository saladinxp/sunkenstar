// Package db 负责打开数据库（PostgreSQL 或 SQLite）、执行迁移、注册全局钩子。
package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "github.com/jackc/pgx/v5/stdlib" // 注册 "pgx" 驱动
	_ "modernc.org/sqlite"             // 注册 "sqlite" 驱动（纯 Go，不需要 CGO）

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/migrate"
)

// Open 打开数据库并返回 Ent 客户端。driver 是 "sqlite" 或 "postgres"。
func Open(driver, dsn string) (*ent.Client, error) {
	var drv *entsql.Driver
	switch driver {
	case "sqlite":
		path, err := sqliteDSN(dsn)
		if err != nil {
			return nil, err
		}
		sdb, err := sql.Open("sqlite", path)
		if err != nil {
			return nil, err
		}
		// SQLite 同一时间只能有一个写入者。WAL 模式下读不阻塞写；
		// _txlock=immediate 让事务一开始就拿写锁，避免"读了一半再升级成写"导致的 SQLITE_BUSY。
		sdb.SetMaxOpenConns(4)
		sdb.SetMaxIdleConns(4)
		sdb.SetConnMaxIdleTime(5 * time.Minute)
		drv = entsql.OpenDB(dialect.SQLite, sdb)
	case "postgres":
		pdb, err := sql.Open("pgx", dsn)
		if err != nil {
			return nil, err
		}
		pdb.SetMaxOpenConns(20)
		pdb.SetMaxIdleConns(10)
		pdb.SetConnMaxIdleTime(5 * time.Minute)
		drv = entsql.OpenDB(dialect.Postgres, pdb)
	default:
		return nil, fmt.Errorf("db: unsupported driver %q", driver)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := drv.DB().PingContext(ctx); err != nil {
		_ = drv.Close()
		return nil, fmt.Errorf("db: 连接失败：%w", err)
	}

	client := ent.NewClient(ent.Driver(drv))
	client.Use(changeLogHook())
	return client, nil
}

// Migrate 自动迁移数据结构。Ent 默认只加不删（不删列、不删索引），符合"迁移只加不删"的约定。
// PostgreSQL 和 SQLite 的表结构变更都在事务里执行，失败会整体回滚。
func Migrate(ctx context.Context, client *ent.Client) error {
	return client.Schema.Create(ctx, migrate.WithForeignKeys(true))
}

// BackupSQLite 用 VACUUM INTO 把 SQLite 数据库复制到 dest。
// 得到的是某一时刻的完整快照，论坛不用停；dest 已存在时会报错，不会覆盖。
func BackupSQLite(ctx context.Context, dsn, dest string) error {
	path, err := sqliteDSN(dsn)
	if err != nil {
		return err
	}
	sdb, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer sdb.Close()
	_, err = sdb.ExecContext(ctx, "VACUUM INTO ?", dest)
	return err
}

// sqliteDSN 把文件路径转换成带推荐参数的 modernc 连接串。
// 已经是 file: 开头的连接串原样使用，方便高级用户自己调参数。
func sqliteDSN(dsn string) (string, error) {
	if strings.HasPrefix(dsn, "file:") {
		return dsn, nil
	}
	if dir := filepath.Dir(dsn); dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return "", fmt.Errorf("db: 无法创建数据目录 %s：%w", dir, err)
		}
	}
	q := url.Values{}
	for _, p := range []string{"foreign_keys(1)", "journal_mode(WAL)", "synchronous(NORMAL)", "busy_timeout(5000)"} {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	// 默认会把 time.Time 按 String() 存成文本（带单调时钟读数），换成标准格式，按字符串排序也是对的。
	q.Set("_time_format", "sqlite")
	return "file:" + dsn + "?" + q.Encode(), nil
}
