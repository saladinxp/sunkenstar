package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
)

// VersionKey 是 settings 表里的一行：上次用这个数据库的是哪一版程序（v0.10.0 起才记）。
const VersionKey = "app.version"

// LastVersion 看一眼数据库上次是哪一版程序在用，不建表、不迁移，换了新程序、迁移以前用。
// used 表示论坛已经在用了（有用户）；version 是空的表示那一版还不记这个，比 v0.10.0 旧。
func LastVersion(ctx context.Context, driver, dsn string) (version string, used bool, err error) {
	if driver == "sqlite" {
		if _, err := os.Stat(SQLitePath(dsn)); errors.Is(err, os.ErrNotExist) {
			return "", false, nil // 打开它就会建出来
		}
	}
	sdb, err := OpenSQL(driver, dsn)
	if err != nil {
		return "", false, err
	}
	defer sdb.Close()
	has := `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('users', 'settings')`
	if driver == "postgres" {
		has = `SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name IN ('users', 'settings')`
	}
	var n int
	if err := sdb.QueryRowContext(ctx, has).Scan(&n); err != nil || n == 0 {
		return "", false, err
	}
	if err := sdb.QueryRowContext(ctx, `SELECT COUNT(*) FROM (SELECT id FROM users LIMIT 1) u`).Scan(&used); err != nil || !used {
		return "", false, err
	}
	if n == 2 {
		err = sdb.QueryRowContext(ctx, `SELECT value FROM settings WHERE "key" = '`+VersionKey+`'`).Scan(&version)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
	}
	return version, true, err
}
