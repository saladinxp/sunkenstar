package db_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
)

func TestLastVersion(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "a.db")
	check := func(version string, used bool) {
		t.Helper()
		v, u, err := db.LastVersion(ctx, "sqlite", dsn)
		if err != nil || v != version || u != used {
			t.Fatalf("得到 %q %v %v，想要 %q %v", v, u, err, version, used)
		}
	}
	check("", false)
	if _, err := os.Stat(dsn); err == nil {
		t.Fatal("只是看一眼，不能把数据库建出来")
	}
	client, err := db.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	check("", false) // 空的数据库
	if err := db.Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	check("", false) // 有表，没有用户
	svc := forum.New(client, "sqlite")
	if err := svc.NoteVersion(ctx, "v0.10.0"); err != nil {
		t.Fatal(err)
	}
	check("", false)
	if _, err := svc.Register(ctx, "admin", "admin@example.com", "password-123", ""); err != nil {
		t.Fatal(err)
	}
	check("v0.10.0", true)
	if err := svc.NoteVersion(ctx, "v0.11.0"); err != nil {
		t.Fatal(err)
	}
	check("v0.11.0", true)
	if _, err := client.ExecContext(ctx, `DELETE FROM settings`); err != nil {
		t.Fatal(err)
	}
	check("", true) // v0.10.0 以前的不记
}
