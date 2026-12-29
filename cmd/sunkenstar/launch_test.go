package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sunkenstar/internal/config"
	"sunkenstar/internal/version"
)

func TestHasFlag(t *testing.T) {
	for _, c := range []struct {
		args string
		want bool
	}{
		{"--back", true}, {"-back", true}, {"--data-dir /x --back", true}, {"--back=true", true},
		{"--back=false", false}, {"--yes", false}, {"back", false}, {"", false},
	} {
		if got := hasFlag(strings.Fields(c.args), "back"); got != c.want {
			t.Errorf("%q：得到 %v", c.args, got)
		}
	}
	if cmd, rest := command([]string{"--addr", ":1"}); cmd != "serve" || len(rest) != 2 {
		t.Errorf("没写命令就是 serve：%q %v", cmd, rest)
	}
}

// 换了新程序以后第一次打开数据库，迁移以前要有一份备份；同一版再打开不用。
func TestBackupBeforeMigrate(t *testing.T) {
	old := version.Version
	t.Cleanup(func() { version.Version = old })
	ctx := context.Background()
	dir := t.TempDir()
	cfg, err := config.Load([]string{"--data-dir", dir})
	if err != nil {
		t.Fatal(err)
	}
	saved := func() []string {
		t.Helper()
		files, _ := filepath.Glob(filepath.Join(dir, "backups", "pre-upgrade-*.db"))
		return files
	}
	openAs := func(v string) {
		t.Helper()
		version.Version = v
		svc, done, err := open(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		if first, _ := svc.IsFirstUser(ctx); first {
			if _, err := svc.Register(ctx, "admin", "admin@example.com", "password-123", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	openAs("dev") // 开发版不记版本，和 v0.10.0 以前的一样
	openAs("0.10.0")
	if f := saved(); len(f) != 1 || !strings.Contains(f[0], "pre-upgrade-old-") {
		t.Fatalf("从旧版本换上来应该先备份：%v", f)
	}
	openAs("0.10.0")
	if f := saved(); len(f) != 1 {
		t.Fatalf("同一版不用再备份：%v", f)
	}
	openAs("0.11.0")
	if f := saved(); len(f) != 2 {
		t.Fatalf("又换了新版本，应该再备份：%v", f)
	}
	openAs("0.10.0")
	if f := saved(); len(f) != 2 {
		t.Fatalf("换回旧的不用备份：%v", f)
	}

	// 站长自己另有备份的不备份。
	cfg.UpdateBackup = false
	openAs("0.11.5")
	if f := saved(); len(f) != 2 {
		t.Fatalf("设置了不备份：%v", f)
	}
	cfg.UpdateBackup = true

	// 备份不了也要能打开。
	if err := os.RemoveAll(filepath.Join(dir, "backups")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backups"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	openAs("0.12.0")
	if _, older, err := olderData(ctx, cfg, slog.New(slog.DiscardHandler)); err != nil || older {
		t.Fatalf("打开以后应该记成现在这一版：%v %v", older, err)
	}
}
