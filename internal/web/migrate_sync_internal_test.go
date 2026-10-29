package web

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/db"
)

func TestSyncAutoThaw(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dsn := filepath.Join(dir, "t.db")
	client, err := db.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := db.Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	gate := db.WriteGate(client)
	log := slog.New(slog.DiscardHandler)
	ss := newSyncServer(dir, gate, "sqlite", dsn, log)
	if err := ss.finish(""); err == nil {
		t.Error("没冻结就切换应该报错")
	}

	until, err := ss.freeze(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !gate.Frozen() {
		t.Fatal("应该冻结了")
	}
	b, err := os.ReadFile(filepath.Join(dir, SyncStateFile))
	if err != nil || !strings.Contains(string(b), "frozen_until") {
		t.Fatalf("状态文件里应该记着冻结到什么时候：%s %v", b, err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, SyncStateFile)); fi.Mode().Perm() != 0o600 {
		t.Errorf("状态文件权限 %v，想要 0600", fi.Mode().Perm())
	}

	// 时间还没到不解冻；到了自动解冻。
	ss.autoThaw()
	if !gate.Frozen() {
		t.Fatal("还没到时间就解冻了")
	}
	ss.now = func() time.Time { return until.Add(time.Second) }
	ss.autoThaw()
	if gate.Frozen() {
		t.Fatal("到时间应该自动解冻")
	}
	if m, _ := ss.mode(); m != moveNone {
		t.Fatalf("解冻以后状态 %v", m)
	}

	// 重启时冻结已经过期：不冻结，清掉记录。
	st := syncState{FrozenUntil: time.Now().Add(-time.Minute)}
	b, _ = json.Marshal(st)
	if err := os.WriteFile(filepath.Join(dir, SyncStateFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
	ss2 := newSyncServer(dir, gate, "sqlite", dsn, log)
	if m, _ := ss2.mode(); m != moveNone || gate.Frozen() {
		t.Fatal("过期的冻结不该再生效")
	}
	b, _ = os.ReadFile(filepath.Join(dir, SyncStateFile))
	if strings.Contains(string(b), "frozen_until") {
		t.Errorf("过期的冻结应该从文件里清掉：%s", b)
	}

	// 同步密钥：对的能用、用了往后延，错的、过期的不行。
	key := ss2.newKey()
	if !ss2.check(key) || ss2.check("x"+key) || ss2.check("") {
		t.Fatal("同步密钥校验不对")
	}
	ss2.now = func() time.Time { return time.Now().Add(syncKeyTTL + time.Hour) }
	if ss2.check(key) {
		t.Fatal("过期的同步密钥不该能用")
	}
}
