package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sunkenstar/internal/s3/s3test"
	"sunkenstar/internal/upload"
)

// putImage 往 dir 里放一张"图片"，文件名按内容算，和真的上传一样。
func putImage(t *testing.T, dir string, data []byte) string {
	t.Helper()
	sum := sha256.Sum256(data)
	key := "2026/12/" + hex.EncodeToString(sum[:16]) + ".png"
	if err := upload.WriteFile(dir, key, data); err != nil {
		t.Fatal(err)
	}
	return key
}

func TestUploads(t *testing.T) {
	ctx := context.Background()
	dsn := sqliteDSN(t)
	fill(t, openSvc(t, "sqlite", dsn))
	src := t.TempDir()
	k1 := putImage(t, src, []byte("png-1"))
	k2 := strings.TrimSuffix(putImage(t, src, []byte("second image")), ".png") + ".zip" // 帖子里的附件，和图片放在一起
	if err := os.Rename(filepath.Join(src, filepath.FromSlash(strings.TrimSuffix(k2, ".zip")+".png")), filepath.Join(src, filepath.FromSlash(k2))); err != nil {
		t.Fatal(err)
	}
	// 不合格式的文件（临时文件、别的东西）不进备份。
	os.WriteFile(filepath.Join(src, "notes.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(src, "2026", "12", ".tmp-123"), []byte("x"), 0o644)

	var buf bytes.Buffer
	m, err := Dump(ctx, Source{Driver: "sqlite", DSN: dsn, Version: "v0.1.0", Uploads: src}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if m.Uploads != 2 || m.UploadBytes != int64(len("png-1")+len("second image")) {
		t.Fatalf("导出的图片数量不对：%d 张 %d 字节", m.Uploads, m.UploadBytes)
	}
	b := buf.Bytes()
	es := unpack(t, b)
	var names []string
	for _, e := range es {
		names = append(names, e.name)
	}
	n := len(names)
	if names[n-1] != checksumsName || names[n-3] != "uploads/"+k1 && names[n-3] != "uploads/"+k2 || !strings.HasPrefix(names[n-4], "data/") {
		t.Fatalf("图片应该在数据之后、checksums.json 之前：%v", names)
	}
	var sums checksums
	if err := json.Unmarshal(es[n-1].data, &sums); err != nil || sums.Uploads == nil || sums.Uploads.Files != 2 {
		t.Fatalf("checksums.json 里应该记着图片数量：%s", es[n-1].data)
	}

	t.Run("恢复时写回图片", func(t *testing.T) {
		dst := t.TempDir()
		m, err := Restore(ctx, "sqlite", sqliteDSN(t), bytes.NewReader(b), RestoreOptions{Uploads: dst})
		if err != nil {
			t.Fatal(err)
		}
		if m.Uploads != 2 {
			t.Fatalf("恢复了 %d 张图片，想要 2 张", m.Uploads)
		}
		for key, want := range map[string]string{k1: "png-1", k2: "second image"} {
			got, err := os.ReadFile(filepath.Join(dst, filepath.FromSlash(key)))
			if err != nil || string(got) != want {
				t.Fatalf("图片 %s 不对：%q %v", key, got, err)
			}
		}
		// 再恢复一次到同一个目录：已经有的图片跳过，不报错。
		if _, err := Restore(ctx, "sqlite", sqliteDSN(t), bytes.NewReader(b), RestoreOptions{Uploads: dst}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("不恢复图片", func(t *testing.T) {
		if _, err := Restore(ctx, "sqlite", sqliteDSN(t), bytes.NewReader(b), RestoreOptions{}); err != nil {
			t.Fatal(err)
		}
	})
	edit := func(fn func(es []entry) []entry) []byte { return pack(t, fn(unpack(t, b))) }
	bad := map[string]struct {
		b    []byte
		want string
	}{
		"图片内容被改了": {edit(func(es []entry) []entry {
			for i := range es {
				if strings.HasPrefix(es[i].name, "uploads/") {
					es[i].data = []byte("tampered")
				}
			}
			return es
		}), "校验值对不上"},
		"少了一张图片": {edit(func(es []entry) []entry {
			for i := range es {
				if strings.HasPrefix(es[i].name, "uploads/") {
					return append(es[:i], es[i+1:]...)
				}
			}
			return es
		}), "图片对不上"},
		"文件名想跑到目录外面": {edit(func(es []entry) []entry {
			for i := range es {
				if strings.HasPrefix(es[i].name, "uploads/") {
					es[i].name = "uploads/../../evil.png"
				}
			}
			return es
		}), "文件名不对"},
	}
	for name, c := range bad {
		t.Run(name, func(t *testing.T) {
			dsn := targetWithBoard(t)
			dst := filepath.Join(t.TempDir(), "uploads")
			_, err := Restore(ctx, "sqlite", dsn, bytes.NewReader(c.b), RestoreOptions{Uploads: dst})
			assertUntouched(t, dsn, err, c.want)
			if _, err := os.Stat(filepath.Join(filepath.Dir(dst), "evil.png")); err == nil {
				t.Fatal("文件写到了图片目录外面")
			}
		})
	}

	t.Run("不带图片的备份", func(t *testing.T) {
		es := unpack(t, dumpSample(t))
		for _, e := range es {
			if strings.HasPrefix(e.name, "uploads/") {
				t.Fatalf("没要图片却带了 %s", e.name)
			}
		}
		var sums checksums
		if err := json.Unmarshal(es[len(es)-1].data, &sums); err != nil || sums.Uploads != nil {
			t.Fatalf("没带图片的 checksums.json 不该有图片数量：%s", es[len(es)-1].data)
		}
	})
}

func TestManagerUploads(t *testing.T) {
	ctx := context.Background()
	m, _ := newTestManager(t, 0)
	m.opt.Uploads = filepath.Join(t.TempDir(), "uploads")
	if m.Status().Uploads {
		t.Fatal("图片目录还不存在时不显示「包括图片」")
	}
	putImage(t, m.opt.Uploads, []byte("img"))
	if !m.Status().Uploads {
		t.Fatal("有图片目录时应该能选「包括图片」")
	}
	with, err := m.Backup(ctx, true)
	if err != nil || with.Uploads != 1 {
		t.Fatalf("手动备份勾了包括图片：%+v %v", with, err)
	}
	without, err := m.Backup(ctx, false)
	if err != nil || without.Uploads != 0 {
		t.Fatalf("不带图片的备份：%+v %v", without, err)
	}
	// 设置了异地备份：每天的自动备份包里不带图片，图片单独传过去。
	srv := s3test.New()
	defer srv.Close()
	m.opt.Remote = &Remote{Client: srv.Client(), Prefix: "backups/", Keep: 2, Images: true}
	if !m.claim() {
		t.Fatal("没占到")
	}
	auto, err := m.backup(ctx, true, false)
	if l := m.Status().Remote.Last; err != nil || auto.Uploads != 0 || l == nil || l.Err != "" || l.Images == nil || l.Images.Uploaded != 1 {
		t.Fatalf("自动备份以后应该把图片传过去：%+v %v %+v", auto, err, l)
	}
	// 迁移导出总是带图片。
	var buf bytes.Buffer
	man, err := m.Dump(ctx, &buf)
	if err != nil || man.Uploads != 1 {
		t.Fatalf("迁移导出应该带上图片：%+v %v", man, err)
	}
}
