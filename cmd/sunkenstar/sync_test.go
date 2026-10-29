package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"sunkenstar/internal/backup"
)

func TestRoughly(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                                       "不到 1 秒",
		900 * time.Millisecond:                  "不到 1 秒",
		3200 * time.Millisecond:                 "3.2 秒",
		2*time.Minute + 5*time.Second:           "2 分 05 秒",
		12*time.Minute + 59600*time.Millisecond: "13 分 00 秒",
	} {
		if got := roughly(d); got != want {
			t.Errorf("roughly(%v) = %q，想要 %q", d, got, want)
		}
	}
}

func TestSyncProgress(t *testing.T) {
	dir := t.TempDir()
	if p, err := loadSyncProgress(dir); err != nil || p != nil {
		t.Fatalf("没有进度文件时应该返回 nil：%v %v", p, err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	p := &syncProgress{Site: "https://old.example.com", Key: "k", Version: "v0.1.0", Started: now,
		Cursor: &backup.SyncCursor{After: 42, Gaps: map[int64]time.Time{40: now}}}
	if err := p.save(dir); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, syncFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("进度文件里有同步密钥，应该只有自己能读：%v %v", fi.Mode(), err)
	}
	q, err := loadSyncProgress(dir)
	if err != nil || q == nil || q.Site != p.Site || q.Cursor.After != 42 || !q.Cursor.Gaps[40].Equal(now) {
		t.Fatalf("读回来的进度不对：%+v %v", q, err)
	}
	if !sameSite("https://old.example.com/", "https://old.example.com") || sameSite("https://a.example.com", "https://b.example.com") {
		t.Error("sameSite 判断不对")
	}
}
