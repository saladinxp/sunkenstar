package backup

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"entgo.io/ent/dialect/sql/schema"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent/migrate"
	"sunkenstar/internal/say"
)

// Source 是要备份的数据库。
type Source struct {
	Driver  string // sqlite 或 postgres
	DSN     string
	Version string // 当前程序版本，写进 manifest.json
	// TempDir 放 SQLite 快照的目录，默认和数据库文件在同一个目录。
	// 快照和数据库一样大，导出完就删。
	TempDir string
	// Uploads 是本地存图片的目录，不为空时把里面的图片也写进备份包。
	// 存在对象存储和外部图床的图片不在这里，也不进备份。
	Uploads string
	// How 是谁做的，写进 manifest.json：auto、manual，空的不写。
	How string
}

// Dump 导出整个数据库写到 w。论坛不用停：
// SQLite 先用 VACUUM INTO 做一份快照再导出；PostgreSQL 在一个只读的可重复读事务里导出。
func Dump(ctx context.Context, src Source, w io.Writer) (*Manifest, error) {
	return dump(ctx, src, migrate.Tables, w)
}

func dump(ctx context.Context, src Source, tables []*schema.Table, w io.Writer) (*Manifest, error) {
	meta := Manifest{Version: src.Version, How: src.How}
	switch src.Driver {
	case "sqlite":
		path := db.SQLitePath(src.DSN)
		if _, err := os.Stat(path); err != nil {
			return nil, say.Errorf("找不到数据库文件：%w", err)
		}
		dir := src.TempDir
		if dir == "" {
			dir = filepath.Dir(path)
		}
		snap, err := snapshotName(dir)
		if err != nil {
			return nil, err
		}
		defer removeSQLite(snap)
		if err := db.BackupSQLite(ctx, src.DSN, snap); err != nil {
			return nil, say.Errorf("给数据库做快照失败：%w", err)
		}
		sdb, err := db.OpenSQLiteReadOnly(snap)
		if err != nil {
			return nil, err
		}
		defer sdb.Close()
		return export(ctx, sdb, "sqlite", tables, meta, src.Uploads, w)
	case "postgres":
		sdb, err := db.OpenSQL(src.Driver, src.DSN)
		if err != nil {
			return nil, err
		}
		defer sdb.Close()
		tx, err := readTx(ctx, sdb, "postgres")
		if err != nil {
			return nil, err
		}
		defer tx.Rollback() //nolint:errcheck // 只读事务
		return export(ctx, tx, "postgres", tables, meta, src.Uploads, w)
	}
	return nil, say.Errorf("不支持的数据库 %q", src.Driver)
}

// snapshotName 在 dir 里挑一个不存在的快照文件名（VACUUM INTO 要求目标不存在）。
func snapshotName(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".snapshot-*.db")
	if err != nil {
		return "", err
	}
	name := f.Name()
	f.Close()
	return name, os.Remove(name)
}

func removeSQLite(path string) {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		_ = os.Remove(path + suffix)
	}
}

// WriteTo 导出到 path，一边导出一边写，写到一半出错时半截的文件留给调用的人删。path 已经存在时报错。
func WriteTo(ctx context.Context, src Source, path string) error {
	if src.TempDir == "" {
		src.TempDir = filepath.Dir(path)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = Dump(ctx, src, f); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// WriteFile 导出到 path。先写到同目录的临时文件，完整写完才改名，目录里不会出现半截的备份。
// 备份里有密码哈希和邮箱，文件权限是 0600。
func WriteFile(ctx context.Context, src Source, path string) (*Manifest, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if src.TempDir == "" {
		src.TempDir = dir
	}
	f, err := os.CreateTemp(dir, ".tmp-*"+Ext)
	if err != nil {
		return nil, err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	m, err := Dump(ctx, src, f)
	if err != nil {
		return nil, err
	}
	if err := f.Sync(); err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path); err == nil {
		return nil, say.Errorf("%s 已经存在", path)
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, err
	}
	ok = true
	return m, nil
}

// RestoreOptions 控制恢复。
type RestoreOptions struct {
	// Force 允许覆盖已经有用户的数据库。默认只恢复到全新的数据库
	// （只有自动建的默认版块、还没人注册的也算全新）。
	Force bool
	// Check 在读出 manifest.json、动数据库之前调用，返回错误就放弃。命令行用它显示备份信息。
	Check func(*Manifest) error
	// Progress 每导入完一张表调用一次。
	Progress func(table string, rows int64)
	// Step 每读完一小块（最多几兆）调用一次：这张表已经导入了几行。显示进度条用。
	Step func(table string, rows int64)
	// Verifying 开始逐表核对前调用。
	Verifying func()
	// Uploads 是写图片的目录。为空时不恢复备份包里的图片。
	Uploads string
}

// Restore 把备份包恢复到 driver/dsn 指定的数据库。整个过程在一个事务里：
// 先建好当前版本的表结构，清空所有表，按原 ID 写入数据，最后从数据库读回来逐表核对行数和校验值，
// 全部对上才提交，中途任何一步出错，数据库保持原样。
func Restore(ctx context.Context, driver, dsn string, r io.Reader, opt RestoreOptions) (*Manifest, error) {
	return restore(ctx, driver, dsn, migrate.Tables, r, opt)
}

func restore(ctx context.Context, driver, dsn string, tables []*schema.Table, r io.Reader, opt RestoreOptions) (*Manifest, error) {
	br, err := NewReader(r)
	if err != nil {
		return nil, err
	}
	defer br.Close()
	if err := br.check(tables); err != nil {
		return nil, err
	}
	if opt.Check != nil {
		if err := opt.Check(br.Manifest); err != nil {
			return nil, err
		}
	}

	// 先用当前版本建好（或者补齐）表结构。旧版本的备份里没有的列，写入时用默认值。
	client, err := db.Open(driver, dsn)
	if err != nil {
		return nil, err
	}
	err = db.Migrate(ctx, client)
	client.Close()
	if err != nil {
		return nil, say.Errorf("建表失败：%w", err)
	}

	sdb, err := db.OpenSQL(driver, dsn)
	if err != nil {
		return nil, err
	}
	defer sdb.Close()
	sdb.SetMaxOpenConns(1)
	tx, err := sdb.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // 提交以后再回滚没有影响

	if !opt.Force {
		var used bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM "users")`).Scan(&used); err != nil {
			return nil, err
		}
		if used {
			return nil, ErrNotEmpty
		}
	}
	order := ordered(tables)
	for i := len(order) - 1; i >= 0; i-- {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+quote(order[i].Name)); err != nil {
			return nil, say.Errorf("清空表 %s：%w", order[i].Name, err)
		}
	}

	br.step = opt.Step
	sums, got, err := br.load(ctx, tx, driver, tables, opt.Progress, opt.Uploads)
	if err != nil {
		return nil, err
	}
	if driver == "postgres" {
		if err := resetSequences(ctx, tx, tables); err != nil {
			return nil, err
		}
	}

	// 从数据库读回来，按同样的写法再算一遍。对不上说明换数据库时有值变了样。
	if opt.Verifying != nil {
		opt.Verifying()
	}
	if err := inOrder(ctx, tx, driver); err != nil {
		return nil, err
	}
	m := *br.Manifest
	m.Tables = slices.Clone(m.Tables)
	m.Uploads, m.UploadBytes = got.Files, got.Bytes
	for i, mt := range m.Tables {
		var want Table
		for _, s := range sums.Tables {
			if s.Name == mt.Name {
				want = s
			}
		}
		rows, sum, err := scanTable(ctx, tx, findTable(tables, mt.Name), mt.Columns, nil)
		if err != nil {
			return nil, err
		}
		if rows != want.Rows || sum != want.SHA256 {
			return nil, say.Errorf("核对失败：表 %s 写进数据库以后和备份不一致（%d 行，备份里 %d 行）", mt.Name, rows, want.Rows)
		}
		m.Tables[i].Rows, m.Tables[i].SHA256 = rows, sum
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &m, nil
}

// Clear 清空一个数据库里论坛的表，表留着。换数据库换到一半不换了，用它把新数据库恢复成空的，下次还能用。
func Clear(ctx context.Context, driver, dsn string) error {
	sdb, err := db.OpenSQL(driver, dsn)
	if err != nil {
		return err
	}
	defer sdb.Close()
	tx, err := sdb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // 提交以后再回滚没有影响
	var names []string
	for _, t := range ordered(migrate.Tables) {
		have, err := existingColumns(ctx, tx, driver, t.Name)
		if err != nil {
			return err
		}
		if len(have) > 0 {
			names = append(names, quote(t.Name))
		}
	}
	slices.Reverse(names) // 引用别人的先清
	if driver == "postgres" {
		if len(names) == 0 {
			return nil
		}
		// 几千万行也是一下子的事，DELETE 要好久
		if _, err := tx.ExecContext(ctx, "TRUNCATE "+strings.Join(names, ", ")); err != nil {
			return err
		}
		return tx.Commit()
	}
	for _, n := range names {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+n); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// resetSequences 让 PostgreSQL 的自增 ID 从现有最大值之后接着发。
// 按原 ID 写入不会推动序列，不重置的话下一个新帖子会撞上已有的 ID。
func resetSequences(ctx context.Context, tx *sql.Tx, tables []*schema.Table) error {
	for _, t := range tables {
		for _, c := range t.Columns {
			if !c.Increment {
				continue
			}
			q := fmt.Sprintf(`SELECT setval(pg_get_serial_sequence('%s', '%s'), GREATEST(COALESCE(MAX(%s), 0), 1), MAX(%s) IS NOT NULL) FROM %s`,
				quote(t.Name), c.Name, quote(c.Name), quote(c.Name), quote(t.Name))
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return say.Errorf("重置表 %s 的自增序号：%w", t.Name, err)
			}
		}
	}
	return nil
}

// Stamp 是备份文件名里的时间，和在线升级前的备份一样用 UTC。
func Stamp(t time.Time) string { return t.Format("20060102-150405") }
