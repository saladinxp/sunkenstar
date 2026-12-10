package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sunkenstar/internal/config"
	"sunkenstar/internal/db"
	"sunkenstar/internal/s3/s3test"
	"sunkenstar/internal/upload"
)

// 整个走一遍：备份时图片一起传到对象存储；换一台空的服务器，一条命令把数据库和图片都恢复回来。
func TestBackupRestoreRemoteImages(t *testing.T) {
	srv := s3test.New()
	defer srv.Close()
	t.Setenv("SUNKENSTAR_BACKUP_S3_BUCKET", srv.Bucket)
	t.Setenv("SUNKENSTAR_BACKUP_S3_ENDPOINT", srv.URL)
	t.Setenv("SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID", srv.AccessKey)
	t.Setenv("SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY", srv.SecretKey)
	old, fresh := t.TempDir(), t.TempDir()
	if err := seedCmd([]string{"--data-dir", old}); err != nil {
		t.Fatal(err)
	}
	put := func(dir, data string) string {
		sum := sha256.Sum256([]byte(data))
		key := "2026/12/" + hex.EncodeToString(sum[:16]) + ".png"
		if err := upload.WriteFile(filepath.Join(dir, "uploads"), key, []byte(data)); err != nil {
			t.Fatal(err)
		}
		return key
	}
	keys := []string{put(old, "one"), put(old, "two")}

	if err := backupCmd([]string{"--data-dir", old, "--no-uploads"}); err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if _, ok := srv.Object("backups/uploads/" + k); !ok {
			t.Fatalf("图片没传上去：%v", srv.Keys())
		}
	}

	// 图片传不上去：备份包还是好的，但命令要报错，定时任务才发现得了。
	bad := put(old, "three")
	srv.SetFail("PUT /forum/backups/uploads/", http.StatusForbidden)
	if err := backupCmd([]string{"--data-dir", old, "--no-uploads"}); err == nil || !strings.Contains(err.Error(), "图片没传完") || !strings.Contains(err.Error(), "403") {
		t.Fatalf("图片没传上去应该报错：%v", err)
	}
	srv.SetFail("PUT /forum/backups/uploads/", 0)

	if err := restoreCmd([]string{"remote:latest", "--data-dir", fresh}); err != nil {
		t.Fatal(err)
	}
	image := func(key string) string {
		b, _ := os.ReadFile(filepath.Join(fresh, "uploads", filepath.FromSlash(key)))
		return string(b)
	}
	if image(keys[0]) != "one" || image(keys[1]) != "two" || image(bad) != "" {
		t.Fatal("图片没有跟着恢复")
	}
	cfg, err := config.Load([]string{"--data-dir", fresh})
	if err != nil {
		t.Fatal(err)
	}
	client, err := db.Open(cfg.DBDriver, cfg.DBDSN)
	if err != nil {
		t.Fatal(err)
	}
	n, err := client.User.Query().Count(context.Background())
	client.Close()
	if err != nil || n == 0 {
		t.Fatalf("数据库没有恢复：%d %v", n, err)
	}

	// 数据库里有数据了，再恢复要 --force，这时图片也不该动。
	os.RemoveAll(filepath.Join(fresh, "uploads"))
	if err := restoreCmd([]string{"remote:latest", "--data-dir", fresh}); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("已经有数据时应该要 --force：%v", err)
	}
	if image(keys[0]) != "" {
		t.Fatal("没恢复数据库就不该取图片")
	}
	// 只取图片：不动数据库，也不用 --force。
	if err := restoreCmd([]string{"remote:images", "--data-dir", fresh}); err != nil {
		t.Fatal(err)
	}
	if image(keys[0]) != "one" || image(keys[1]) != "two" {
		t.Fatal("remote:images 没有取回图片")
	}
	// 图片取不回来：数据库恢复好了，命令报错并说清楚怎么接着取。
	os.RemoveAll(filepath.Join(fresh, "uploads"))
	srv.SetFail("GET /forum/backups/uploads/", http.StatusForbidden)
	if err := restoreCmd([]string{"remote:latest", "--data-dir", fresh, "--force", "--yes"}); err == nil ||
		!strings.Contains(err.Error(), "数据库已经恢复好了") || !strings.Contains(err.Error(), "remote:images") {
		t.Fatalf("图片取不回来应该说清楚：%v", err)
	}

	t.Setenv("SUNKENSTAR_BACKUP_S3_BUCKET", "")
	if err := restoreCmd([]string{"remote:images", "--data-dir", fresh}); err == nil || !strings.Contains(err.Error(), "SUNKENSTAR_BACKUP_S3_BUCKET") {
		t.Fatalf("没设置对象存储时：%v", err)
	}
}
