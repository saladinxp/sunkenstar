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
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/say"
)

// 帖子里的附件（ZIP、PDF 这些）。和图片放在同一个目录里，路径也是 年/月/内容哈希.扩展名，备份、异地备份和搬家都一起带上。
// 只存在本机，不管图片存在哪：对象存储里的桶谁都能读，附件要看版块的权限。

// FileExts 是能传的附件，按这个顺序写在页面上。
var FileExts = []string{"zip", "rar", "7z", "pdf", "txt", "docx", "xlsx", "pptx", "epub"}

var (
	ErrFileType    = say.New("不是能传的附件")
	ErrFileContent = say.New("文件的内容和扩展名对不上")
	ErrEmpty       = say.New("文件是空的")
)

// fileHeads 是每种文件开头的几个字节。txt 没有固定的开头，不能有 0 字节（那是别的文件改了名字），
// 开头写明是 UTF-16 的除外（Windows 记事本存的"Unicode"）。
var fileHeads = map[string][]string{
	"zip": {"PK\x03\x04", "PK\x05\x06"}, "docx": {"PK\x03\x04"}, "xlsx": {"PK\x03\x04"}, "pptx": {"PK\x03\x04"}, "epub": {"PK\x03\x04"},
	"rar": {"Rar!\x1a\x07"}, "7z": {"7z\xbc\xaf\x27\x1c"}, "pdf": {"%PDF-"},
}

// FileExt 是文件名的扩展名（小写），不是能传的附件时是空的。
func FileExt(name string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	if slices.Contains(FileExts, ext) {
		return ext
	}
	return ""
}

func checkHead(ext string, head []byte) error {
	if ext == "txt" {
		utf16 := bytes.HasPrefix(head, []byte("\xff\xfe")) || bytes.HasPrefix(head, []byte("\xfe\xff"))
		if !utf16 && bytes.IndexByte(head, 0) >= 0 {
			return ErrFileContent
		}
		return nil
	}
	for _, h := range fileHeads[ext] {
		if bytes.HasPrefix(head, []byte(h)) {
			return nil
		}
	}
	return ErrFileContent
}

// SaveFile 把一个附件边收边写进目录 dir，返回它的路径和大小。ext 是 FileExt 给的扩展名；超过 max 字节返回 ErrTooLarge。
// 先写临时文件，收完、核对过再改名，断在半路不会留下半个文件。
func SaveFile(dir string, r io.Reader, ext string, max int64, now time.Time) (key string, size int64, err error) {
	if !slices.Contains(FileExts, ext) {
		return "", 0, ErrFileType
	}
	head := make([]byte, 512)
	n, err := io.ReadFull(r, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", 0, err
	}
	if n == 0 {
		return "", 0, ErrEmpty
	}
	head = head[:n]
	if err := checkHead(ext, head); err != nil {
		return "", 0, err
	}
	folder := filepath.Join(dir, now.UTC().Format("2006"), now.UTC().Format("01"))
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", 0, err
	}
	f, err := os.CreateTemp(folder, ".tmp-*")
	if err != nil {
		return "", 0, err
	}
	defer func() {
		f.Close()
		os.Remove(f.Name()) // 改过名的已经不在这儿了
	}()
	h := sha256.New()
	size, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(io.MultiReader(bytes.NewReader(head), r), max+1))
	if err != nil {
		return "", 0, err
	}
	if size > max {
		return "", 0, ErrTooLarge
	}
	if err := f.Close(); err != nil {
		return "", 0, err
	}
	key = now.UTC().Format("2006/01/") + hex.EncodeToString(h.Sum(nil)[:16]) + "." + ext
	if err := os.Chmod(f.Name(), 0o644); err != nil {
		return "", 0, err
	}
	filesMu.Lock()
	defer filesMu.Unlock()
	return key, size, os.Rename(f.Name(), filepath.Join(dir, filepath.FromSlash(key)))
}

// filesMu 让存附件最后改名那一下和 RemoveFile 不撞在一起。
var filesMu sync.Mutex

// RemoveFile 删掉一个没人用的附件。刚存进来不到 fresh 的不删，返回假：同样的内容又传了一次，还没来得及记到数据库里。
// 本来就没有也算删了。
func RemoveFile(dir, key string, fresh time.Duration) (bool, error) {
	if !KeyRe.MatchString(key) || IsImage(key) {
		return false, say.Errorf("附件路径不对：%q", key)
	}
	filesMu.Lock()
	defer filesMu.Unlock()
	p := filepath.Join(dir, filepath.FromSlash(key))
	st, err := os.Stat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return true, nil
	case err != nil:
		return false, err
	case time.Since(st.ModTime()) < fresh:
		return false, nil
	}
	return true, os.Remove(p)
}

// RemoveImage 删掉一张没人用的图片，本来就没有的返回假。
func RemoveImage(dir, key string) (bool, error) {
	if !IsImage(key) {
		return false, say.Errorf("图片路径不对：%q", key)
	}
	err := os.Remove(filepath.Join(dir, filepath.FromSlash(key)))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

const maxFileName = 80 // 文件名最多几个字，不算扩展名

// FileName 整理传上来的文件名：只要最后一段，去掉看不见的字符和各个系统文件名里不能有的，太长的截短，扩展名留着。
func FileName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		switch {
		case r == utf8.RuneError || !unicode.IsPrint(r) && r != ' ':
			return -1
		case strings.ContainsRune(`<>:"|?*`, r):
			return '_'
		}
		return r
	}, name)
	ext := filepath.Ext(name)
	base := []rune(strings.Trim(strings.TrimSuffix(name, ext), " ."))
	if len(base) > maxFileName {
		base = base[:maxFileName]
	}
	if len(base) == 0 {
		base = []rune("file")
	}
	return string(base) + strings.ToLower(ext)
}
