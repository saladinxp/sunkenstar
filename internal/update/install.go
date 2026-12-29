package update

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"sunkenstar/internal/say"
)

const (
	binaryName  = "sunkenstar"
	maxPackage  = 200 << 20 // 安装包最大 200 MB
	maxBinary   = 300 << 20 // 解压出来的程序文件最大 300 MB
	keepBackups = 3         // 升级前的数据库备份保留最近几份
)

// download 下载安装包到数据目录的 upgrade/ 下，边下边算校验值，返回读位置在开头的文件。
func (u *Updater) download(ctx context.Context, work string, a Asset) (*os.File, error) {
	if a.Size > maxPackage {
		return nil, say.Errorf("安装包太大（%d 字节）", a.Size)
	}
	target, err := u.feedURL().Parse(a.URL)
	if err != nil {
		return nil, say.Errorf("安装包地址不对：%w", err)
	}
	resp, err := u.get(ctx, target)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	f, err := os.CreateTemp(work, "download-*.tar.gz")
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*os.File, error) {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h, progressWriter{u}), io.LimitReader(resp.Body, a.Size+1))
	if err != nil {
		return fail(say.Errorf("下载安装包失败：%w", err))
	}
	if n != a.Size {
		return fail(say.Errorf("安装包大小不对：下载到 %d 字节，清单里写的是 %d 字节", n, a.Size))
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != a.SHA256 {
		return fail(say.New("安装包的校验值和清单对不上：文件可能损坏或被篡改"))
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fail(err)
	}
	return f, nil
}

type progressWriter struct{ u *Updater }

func (w progressWriter) Write(p []byte) (int, error) {
	w.u.mu.Lock()
	w.u.prog.Done += int64(len(p))
	w.u.mu.Unlock()
	return len(p), nil
}

// openBinary 在安装包（tar.gz）里找到程序文件，返回从那里开始读的内容。
func openBinary(r io.Reader) (io.Reader, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, say.Errorf("安装包不是 tar.gz：%w", err)
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, say.New("安装包里没有 sunkenstar 程序文件")
		}
		if err != nil {
			return nil, say.Errorf("读取安装包失败：%w", err)
		}
		// 程序文件在包的最外层，或者包在一层目录里（GoReleaser 的 wrap_in_directory）。
		parts := strings.Split(strings.TrimPrefix(path.Clean(hdr.Name), "./"), "/")
		if hdr.Typeflag != tar.TypeReg || len(parts) > 2 || parts[len(parts)-1] != binaryName {
			continue
		}
		if hdr.Size > maxBinary {
			return nil, say.Errorf("安装包里的程序文件太大（%d 字节）", hdr.Size)
		}
		return io.LimitReader(tr, maxBinary), nil
	}
}

// BinarySHA256 算安装包里程序文件的校验值，发版时写进清单。
func BinarySHA256(pkg io.Reader) (string, error) {
	bin, err := openBinary(pkg)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, bin); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extractBinary 从 tar.gz 里取出程序文件，写到 dir 里的一个临时文件，返回它的路径。
// 写在程序所在的目录，换文件时才能用改名一步完成。
func extractBinary(r io.Reader, dir string) (string, error) {
	bin, err := openBinary(r)
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, ".sunkenstar-new-*")
	if err != nil {
		return "", say.Errorf("没法在 %s 里写文件：%w", dir, err)
	}
	_, err = io.Copy(f, bin)
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = f.Chmod(0o755)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", say.Errorf("解压程序文件失败：%w", err)
	}
	return f.Name(), nil
}

// runVersion 运行新程序的 version 命令，确认它能在这台机器上运行，而且版本号和清单一致。
func runVersion(ctx context.Context, bin, want string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "version").CombinedOutput()
	text := strings.TrimSpace(string(out))
	if len(text) > 300 {
		text = text[:300]
	}
	if err != nil {
		return say.Errorf("新版本在这台机器上运行不了：%v %s", err, text)
	}
	// 输出形如：sunkenstar 0.2.0 (commit abc1234, built ...)
	f := strings.Fields(text)
	if len(f) < 2 || f[0] != binaryName || Canon(f[1]) != Canon(want) {
		return say.Errorf("新程序报告的版本和清单不一致：%q", text)
	}
	return nil
}

// replaceExe 用 newBin 换掉 exe，旧文件留在 old。
// 先给旧文件建一个硬链接再改名覆盖，程序文件在任何时刻都是完整的。
func replaceExe(exe, newBin, old string) error {
	_ = os.Remove(old)
	if err := os.Link(exe, old); err != nil {
		if err := copyFile(exe, old); err != nil {
			return say.Errorf("备份旧程序文件失败：%w", err)
		}
	}
	if err := os.Rename(newBin, exe); err != nil {
		return say.Errorf("替换程序文件失败：%w", err)
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(dst)
		return err
	}
	matchOwner(dst, src)
	return nil
}

// partPrefix 是还没写完的备份的文件名开头。
const partPrefix = ".part-"

// sweepBackups 删掉以前备份到一半被打断留下的文件：论坛多大它就有多大，一直放着占地方。
// 一天没动过的才删：每天的自动备份可能正在写，它的快照写好以后还要读很久。
func sweepBackups(dir string) {
	for _, p := range []string{partPrefix + "pre-upgrade-*", ".tmp-*.tar.zst", ".snapshot-*.db"} {
		left, _ := filepath.Glob(filepath.Join(dir, p))
		for _, f := range left {
			if fi, err := os.Stat(f); err == nil && time.Since(fi.ModTime()) > 24*time.Hour {
				_ = os.Remove(f)
			}
		}
	}
}

// pruneBackups 只保留最近 keep 份升级前的数据库备份。
func pruneBackups(dir string, keep int) {
	files, _ := filepath.Glob(filepath.Join(dir, "pre-upgrade-*"))
	files = slices.DeleteFunc(files, func(f string) bool {
		return !strings.HasSuffix(f, ".db") && !strings.HasSuffix(f, ".tar.zst")
	})
	if len(files) <= keep {
		return
	}
	// 文件名里带时间（20061224-150405），按名字倒序就是从新到旧。
	slices.SortFunc(files, func(a, b string) int {
		return strings.Compare(backupStamp(b), backupStamp(a))
	})
	for _, f := range files[keep:] {
		_ = os.Remove(f)
	}
}

// backupStamp 取备份文件名最后的时间部分：pre-upgrade-v0.1.0-20261219-083000.db → 20261219-083000。
// 用 PostgreSQL 时备份是 .tar.zst 备份包。
func backupStamp(name string) string {
	base := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(name), ".db"), ".tar.zst")
	if i := strings.LastIndexByte(base, '-'); i > 0 {
		if j := strings.LastIndexByte(base[:i], '-'); j >= 0 {
			return base[j+1:]
		}
	}
	return base
}
