package db

import (
	"context"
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
