package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestBackupSQLite(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "sunkenstar.db")
	client, err := Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Board.Create().SetSlug("chat").SetName("闲聊").Save(ctx); err != nil {
		t.Fatal(err)
	}

	dest := filepath.Join(dir, "backup.db")
	if err := BackupSQLite(ctx, src, dest); err != nil {
		t.Fatal(err)
	}
	if err := BackupSQLite(ctx, src, dest); err == nil {
		t.Error("备份文件已存在时应该报错，而不是覆盖")
	}

	backup, err := Open("sqlite", dest)
	if err != nil {
		t.Fatal(err)
	}
	defer backup.Close()
	n, err := backup.Board.Query().Count(ctx)
	if err != nil || n != 1 {
		t.Fatalf("备份里的版块数是 %d（%v），想要 1", n, err)
	}
}

// 目录名里有 #、?、% 时，数据库也要建在那个目录里。
func TestSQLitePathSpecial(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a#b", "100%", "50%41", "什么?", "a b&c=d", "普通"} {
		dir := filepath.Join(root, name)
		path := filepath.Join(dir, "论坛#1.db")
		sdb, err := OpenSQL("sqlite", path)
		if err != nil {
			t.Fatalf("%s：%v", name, err)
		}
		if _, err := sdb.Exec("CREATE TABLE t (v TEXT); INSERT INTO t VALUES (?)", name); err != nil {
			t.Fatalf("%s：%v", name, err)
		}
		var fk int
		if err := sdb.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
			t.Errorf("%s：连接参数没生效：%d %v", name, fk, err)
		}
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s：数据库没建在该在的地方：%v", name, err)
		}
		dest := filepath.Join(dir, "备份#1.db")
		if err := BackupSQLite(context.Background(), path, dest); err != nil {
			t.Errorf("%s：备份：%v", name, err)
		}
		uri, err := sqliteDSN(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := SQLitePath(uri); got != path {
			t.Errorf("从连接串取路径：%s，应该是 %s", got, path)
		}
		for what, open := range map[string]func() (*sql.DB, error){
			"读连接":     func() (*sql.DB, error) { return OpenReader("sqlite", path) },
			"连接串的读连接": func() (*sql.DB, error) { return OpenReader("sqlite", uri) },
			"只读打开备份":  func() (*sql.DB, error) { return OpenSQLiteReadOnly(dest) },
		} {
			r, err := open()
			if err != nil {
				t.Errorf("%s：%s：%v", name, what, err)
				continue
			}
			var v string
			if err := r.QueryRow("SELECT v FROM t").Scan(&v); err != nil || v != name {
				t.Errorf("%s：%s读到 %q，%v", name, what, v, err)
			}
			r.Close()
		}
		sdb.Close()
	}
	es, err := os.ReadDir(root)
	if err != nil || len(es) != 6 {
		t.Errorf("多出了别的文件：%v %v", es, err)
	}
}

func TestSQLitePath(t *testing.T) {
	for dsn, want := range map[string]string{
		"/data/a#b.db":                 "/data/a#b.db",
		"file:/data/a.db?mode=ro":      "/data/a.db",
		"file:/data/a%23b.db#x?y":      "/data/a#b.db",
		"file:/data/100%/a.db?mode=ro": "/data/100%/a.db",
	} {
		if got := SQLitePath(dsn); got != want {
			t.Errorf("%s：得到 %s，应该是 %s", dsn, got, want)
		}
	}
}

// 关掉客户端以后不再留着它的引用：安装向导每试一次就开一个。
func TestCloseForgets(t *testing.T) {
	c, err := Open("sqlite", filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	if Pool(c) == nil || WriteGate(c) == nil {
		t.Fatal("打开以后应该查得到")
	}
	if err := Migrate(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if Pool(c) != nil || WriteGate(c) != nil {
		t.Error("关掉以后还留着")
	}
}
