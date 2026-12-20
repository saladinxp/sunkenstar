package upload

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestFileExt(t *testing.T) {
	for name, want := range map[string]string{
		"资料.zip": "zip", "A.PDF": "pdf", "a.tar.gz": "", "没有扩展名": "", ".zip": "zip", "run.exe": "", "page.html": "", "pic.svg": "", "a.zip.exe": "", "书.epub": "epub",
	} {
		if got := FileExt(name); got != want {
			t.Errorf("FileExt(%q) = %q，想要 %q", name, got, want)
		}
	}
	for _, ext := range FileExts {
		if ext != "txt" && len(fileHeads[ext]) == 0 {
			t.Errorf("%s 没写开头是什么样的", ext)
		}
		if IsImage("2026/12/" + strings.Repeat("0", 32) + "." + ext) {
			t.Errorf("%s 不能也当成图片", ext)
		}
	}
}

func TestFileName(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Users\我\桌面\合同.PDF`: "合同.pdf", "../../etc/a.txt": "a.txt", "a\x00b\r\nc.zip": "abc.zip", "  名字 有空格 .zip": "名字 有空格.zip",
		`怎么"办<b>?.txt`: "怎么_办_b__.txt", ".zip": "file.zip", "\u202egpj.zip": "gpj.zip",
		strings.Repeat("长", 200) + ".zip": strings.Repeat("长", maxFileName) + ".zip",
	} {
		if got := FileName(in); got != want {
			t.Errorf("FileName(%q) = %q，想要 %q", in, got, want)
		}
	}
}

func TestSaveFile(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	good := map[string]string{
		"zip": "PK\x03\x04内容", "docx": "PK\x03\x04[Content_Types].xml", "rar": "Rar!\x1a\x07\x01\x00", "7z": "7z\xbc\xaf\x27\x1c", "pdf": "%PDF-1.7\n", "txt": "随便写点", "epub": "PK\x03\x04mimetype",
	}
	for ext, data := range good {
		key, size, err := SaveFile(dir, strings.NewReader(data), ext, 1<<20, now)
		if err != nil || size != int64(len(data)) {
			t.Fatalf("%s：%d %v", ext, size, err)
		}
		if !strings.HasPrefix(key, "2026/12/") || !strings.HasSuffix(key, "."+ext) || !KeyRe.MatchString(key) || IsImage(key) {
			t.Fatalf("%s 的路径不对：%s", ext, key)
		}
		f, err := Open(dir, key)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(f)
		f.Close()
		if string(got) != data {
			t.Fatalf("%s 存的不一样：%q", ext, got)
		}
		again, _, err := SaveFile(dir, strings.NewReader(data), ext, 1<<20, now)
		if err != nil || again != key {
			t.Fatalf("同一个文件再传一次：%s %v", again, err)
		}
	}
	// 记事本存成"Unicode"的文本是 UTF-16，里面有 0 字节。
	if _, _, err := SaveFile(dir, strings.NewReader("\xff\xfeh\x00i\x00"), "txt", 1<<20, now); err != nil {
		t.Fatalf("UTF-16 的文本：%v", err)
	}

	count := func() (n int) {
		_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, _ error) error {
			if !d.IsDir() {
				n++
			}
			return nil
		})
		return n
	}
	had := count()
	for what, x := range map[string]struct {
		r    io.Reader
		ext  string
		want error
	}{
		"不能传的":       {strings.NewReader("MZ"), "exe", ErrFileType},
		"没有扩展名":      {strings.NewReader("PK\x03\x04"), "", ErrFileType},
		"改了名字":       {strings.NewReader("MZ\x90\x00"), "zip", ErrFileContent},
		"程序改成文本":     {strings.NewReader("MZ\x90\x00\x03"), "txt", ErrFileContent},
		"空的":         {strings.NewReader(""), "zip", ErrEmpty},
		"太大":         {io.MultiReader(strings.NewReader("PK\x03\x04"), bytes.NewReader(make([]byte, 1<<20))), "zip", ErrTooLarge},
		"断在半路":       {io.MultiReader(strings.NewReader("PK\x03\x04"+strings.Repeat("x", 600)), iotest.ErrReader(io.ErrUnexpectedEOF)), "zip", io.ErrUnexpectedEOF},
		"刚开头就断了（网断）": {iotest.ErrReader(os.ErrDeadlineExceeded), "zip", os.ErrDeadlineExceeded},
	} {
		if key, _, err := SaveFile(dir, x.r, x.ext, 1<<20, now); !errors.Is(err, x.want) || key != "" {
			t.Errorf("%s：%q %v，想要 %v", what, key, err, x.want)
		}
	}
	if n := count(); n != had {
		t.Errorf("没存成的不该留下文件：%d 变成 %d", had, n)
	}
	// 正好这么大可以。
	if _, _, err := SaveFile(dir, io.MultiReader(strings.NewReader("PK\x03\x04"), bytes.NewReader(make([]byte, 1<<20-4))), "zip", 1<<20, now); err != nil {
		t.Errorf("正好 1 MB：%v", err)
	}
}

func TestReceive(t *testing.T) {
	dir := t.TempDir()
	data := strings.Repeat("一大段内容", 1000)
	sum := sha256.Sum256([]byte(data))
	key := "2026/12/" + hex.EncodeToString(sum[:16]) + ".zip"
	p := filepath.Join(dir, filepath.FromSlash(key))
	left := func(want int) {
		t.Helper()
		es, _ := os.ReadDir(filepath.Dir(p))
		if len(es) != want {
			t.Fatalf("目录里应该有 %d 个文件：%v", want, es)
		}
	}
	if _, err := Receive(dir, key, strings.NewReader("别的内容"), 1<<20, false); !errors.Is(err, ErrMismatch) {
		t.Fatalf("内容不对：%v", err)
	}
	if _, err := Receive(dir, key, strings.NewReader(data), 100, false); !errors.Is(err, ErrMismatch) {
		t.Fatalf("太大：%v", err)
	}
	var re *ReadError
	if _, err := Receive(dir, key, io.MultiReader(strings.NewReader(data[:300]), iotest.ErrReader(io.ErrUnexpectedEOF)), 1<<20, false); !errors.As(err, &re) || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("断在半路：%v", err)
	}
	left(0)
	if _, err := Receive(dir, "../evil.zip", strings.NewReader(data), 1<<20, false); err == nil {
		t.Fatal("路径不对的不该收")
	}
	n, err := Receive(dir, key, strings.NewReader(data), int64(len(data)), false)
	if err != nil || n != int64(len(data)) {
		t.Fatal(n, err)
	}
	if got, _ := os.ReadFile(p); string(got) != data {
		t.Fatal("存的不一样")
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o644 {
		t.Fatal("权限不对", st.Mode())
	}
	// 已经有的：不换时只核对，换的时候才写。
	os.WriteFile(p, []byte("坏了"), 0o644)
	if _, err := Receive(dir, key, strings.NewReader(data), 1<<20, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != "坏了" {
		t.Fatal("不该换掉")
	}
	if _, err := Receive(dir, key, strings.NewReader(data), 1<<20, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(p); string(got) != data {
		t.Fatal("应该换掉")
	}
	left(1)
}

func TestRemoveFile(t *testing.T) {
	dir := t.TempDir()
	key, _, err := SaveFile(dir, strings.NewReader("PK\x03\x04内容"), "zip", 1<<20, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if gone, err := RemoveFile(dir, key, time.Hour); gone || err != nil {
		t.Fatal("刚传的先不删", gone, err)
	}
	p := filepath.Join(dir, filepath.FromSlash(key))
	old := time.Now().Add(-2 * time.Hour)
	os.Chtimes(p, old, old)
	for range 2 { // 本来就没有的也算删了
		if gone, err := RemoveFile(dir, key, time.Hour); !gone || err != nil {
			t.Fatal(gone, err)
		}
	}
	if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	for _, k := range []string{"../../etc/passwd", "2026/12/" + strings.Repeat("0", 32) + ".png"} {
		if _, err := RemoveFile(dir, k, 0); err == nil {
			t.Fatalf("%s 不该能删", k)
		}
	}
}
