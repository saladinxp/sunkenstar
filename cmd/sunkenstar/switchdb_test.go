package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
)

// 换数据库：连不上、里面已经有人的，备份以前就说；空的才搬，旧的不动。
func TestSwitchDB(t *testing.T) {
	dir := t.TempDir()
	if err := seedCmd([]string{"--data-dir", dir}); err != nil {
		t.Fatal(err)
	}
	backups := func() int {
		t.Helper()
		cfg, err := config.Load([]string{"--data-dir", dir})
		if err != nil {
			t.Fatal(err)
		}
		files, _ := os.ReadDir(cfg.BackupDir())
		return len(files)
	}
	run := func(to string, more ...string) error {
		return switchDBCmd(append([]string{"--data-dir", dir, "--to", to}, more...))
	}
	if err := run("postgres://u:p@127.0.0.1:1/x?sslmode=disable"); err == nil || backups() != 0 {
		t.Fatalf("连不上的应该先说，不用等备份：%v，备份了 %d 份", err, backups())
	}
	other := t.TempDir()
	if err := seedCmd([]string{"--data-dir", other}); err != nil {
		t.Fatal(err)
	}
	if err := run(filepath.Join(other, "sunkenstar.db")); !errors.Is(err, errTargetUsed) || backups() != 0 {
		t.Fatalf("已经有人在用的应该先说：%v，备份了 %d 份", err, backups())
	}

	to := filepath.Join(t.TempDir(), "new.db")
	if err := run(to); err != nil {
		t.Fatal(err)
	}
	if backups() != 1 {
		t.Errorf("搬以前应该备份一份，现在有 %d 份", backups())
	}
	count := func(path string) int {
		t.Helper()
		c, err := db.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		st, err := forum.New(c, "sqlite").Stats(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return st.Posts
	}
	if a, b := count(filepath.Join(dir, "sunkenstar.db")), count(to); a == 0 || a != b {
		t.Errorf("旧的 %d 层，新的 %d 层", a, b)
	}
	if err := run(to, "--force", "--yes"); err != nil {
		t.Errorf("加了 --force 应该能写：%v", err)
	}
}
