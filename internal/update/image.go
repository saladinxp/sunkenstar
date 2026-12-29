package update

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"sunkenstar/internal/say"
)

// 容器里的在线升级。镜像里的程序换不掉：它属于 root，换了重建容器也会丢。所以新版本放在数据目录里：
//
//	upgrade/app/v0.11.0/sunkenstar         程序文件
//	upgrade/app/v0.11.0/latest.json(.sig)  这一版签过名的清单，里面有程序文件的校验值
//
// 容器启动时跑起来的总是镜像里那份，它先看这里有没有比自己新的，签名和校验值都对得上，就换成它（Launch）。
// 起不来的删掉那个目录，再从镜像里那份重新来过，自然就回到上一版。镜像比这里的新了，用镜像里的。
// 数据目录论坛自己能写，所以每次启动都要验：被人塞进来的程序，签名对不上就不会跑。

const (
	imageExe     = "/usr/local/bin/sunkenstar" // 官方镜像里程序在哪
	envInImage   = "SUNKENSTAR_IN_IMAGE"       // 官方镜像里设着：有的平台不是 Docker，看不出是容器
	envImageExe  = "SUNKENSTAR_IMAGE_EXE"      // 换过去的时候告诉新程序：镜像里那份在哪、是哪一版
	envImageVer  = "SUNKENSTAR_IMAGE_VERSION"
	manifestFile = "latest.json"
)

func appDir(dataDir string) string { return filepath.Join(dataDir, "upgrade", "app") }

// inApp 表示 exe 是不是数据目录里升级上来的那份。
func inApp(dataDir, exe string) bool {
	dir := appDir(dataDir)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	return strings.HasPrefix(exe, dir+string(filepath.Separator))
}

// imageOf 是镜像里那份程序在哪：现在跑的 exe 就是它，或者由它换过来的时候告诉的。
func imageOf(dataDir, exe string) string {
	if exe != "" && !inApp(dataDir, exe) {
		return exe
	}
	if exe := os.Getenv(envImageExe); exe != "" {
		return exe
	}
	return imageExe
}

// Launcher 是镜像里那份程序启动时要用的。
type Launcher struct {
	DataDir   string
	PublicKey string
	Current   string // 自己的版本
	Log       *slog.Logger

	Exe       string      // 留空就是正在跑的这个程序，测试里可以替换
	Container func() bool // 同 Options.Container
}

// ready 表示现在跑的是容器里镜像自带的那份。
func (l *Launcher) ready() bool {
	if l.Log == nil {
		l.Log = slog.New(slog.DiscardHandler)
	}
	if l.Container == nil {
		l.Container = inContainer
	}
	if l.Exe == "" {
		l.Exe, _ = executable()
	}
	return l.PublicKey != "" && Canon(l.Current) != "" && l.Exe != "" && l.Container() && !inApp(l.DataDir, l.Exe)
}

// Launch 在程序一启动时调用，返回要换成哪个程序（接着用 Exec），空的就是自己接着跑。
// serve 表示这次是启动论坛，不是跑一条命令。
func (l *Launcher) Launch(serve bool) string {
	if !l.ready() {
		return ""
	}
	os.Unsetenv(envImageExe)
	os.Unsetenv(envImageVer)
	rec := l.pending()
	if !serve {
		rec = nil
	}
	if rec != nil {
		// 新程序自己也数（Begin）。它要是一起来就死，来不及数，在这里兜底。
		if rec.Launches++; rec.Launches > maxAttempts+1 {
			l.giveUp(rec, say.T("新版本已经连续启动失败多次"))
		} else {
			_ = saveRecord(l.DataDir, rec)
		}
	}
	v, bad := l.newest()
	if rec != nil && rec.Status == StatusPending && v != rec.To {
		why := say.T("数据目录里没有这一版了")
		if bad != nil {
			why = bad.Error()
		}
		l.giveUp(rec, why)
	}
	if v == "" {
		return ""
	}
	os.Setenv(envImageExe, l.Exe)
	os.Setenv(envImageVer, Canon(l.Current))
	return appExe(l.DataDir, v)
}

// Failed 在 Exec 没成功时调用（成功的话不会回来）：刚装的新版本换不过去，记下原因、去掉它。
// 返回 true 表示再调用一次 Launch，看看还有没有别的能用；false 就自己接着跑。
func (l *Launcher) Failed(exe string, err error) bool {
	l.Log.Error("数据目录里的新版本运行不了", "exe", exe, "err", err)
	rec := l.pending()
	if rec == nil || exe != appExe(l.DataDir, rec.To) {
		return false
	}
	l.giveUp(rec, err.Error())
	return true
}

// pending 是刚装好、还没启动成功的那次升级，没有就是 nil。
func (l *Launcher) pending() *Record {
	rec, _ := LoadRecord(l.DataDir)
	if rec == nil || !rec.App || rec.Status != StatusPending || !Newer(rec.To, l.Current) {
		return nil
	}
	return rec
}

// giveUp 不要刚装的这一版了，接下来用剩下的里面最新的。
func (l *Launcher) giveUp(rec *Record, why string) {
	l.Log.Error("新版本启动失败，换回旧版本", "to", rec.To, "err", why)
	rec.Status, rec.Error, rec.Finished = StatusRolledBack, why, time.Now().UTC()
	if err := saveRecord(l.DataDir, rec); err != nil {
		l.Log.Warn("写在线升级记录失败", "err", err)
	}
	if err := dropApp(l.DataDir, rec.To); err != nil {
		l.Log.Warn("没能去掉起不来的版本", "to", rec.To, "err", err)
	}
}

func appExe(dataDir, v string) string { return filepath.Join(appDir(dataDir), v, binaryName) }

// newest 找数据目录里比自己新、又验得过的最新一版，没有就是空的。bad 是比它更新、却不能用的那一版不能用的原因。
func (l *Launcher) newest() (v string, bad error) {
	rec, _ := LoadRecord(l.DataDir)
	for _, v := range apps(l.DataDir) {
		if !Newer(v, l.Current) {
			break
		}
		if rec != nil && rec.App && rec.To == v && (rec.Status == StatusRolledBack || rec.Status == StatusFailed) {
			continue // 起不来、又没能删掉的
		}
		err := checkApp(filepath.Join(appDir(l.DataDir), v), v, l.PublicKey)
		if err == nil {
			return v, bad
		}
		l.Log.Warn("数据目录里的新版本不能用", "version", v, "err", err)
		if bad == nil {
			bad = err
		}
	}
	return "", bad
}

// apps 列出数据目录里有哪几版，从新到旧。
func apps(dataDir string) []string {
	es, _ := os.ReadDir(appDir(dataDir))
	var out []string
	for _, e := range es {
		if e.IsDir() && Canon(e.Name()) == e.Name() {
			out = append(out, e.Name())
		}
	}
	slices.SortFunc(out, func(a, b string) int { return semver.Compare(b, a) })
	return out
}

// checkApp 验 dir 里的这一版：清单是我们签的，说的就是这一版，程序文件和清单里写的一样。
func checkApp(dir, version, pub string) error {
	data, err := readSmall(filepath.Join(dir, manifestFile), maxManifest)
	if err != nil {
		return err
	}
	sig, err := readSmall(filepath.Join(dir, manifestFile+".sig"), maxSignature)
	if err != nil {
		return err
	}
	if err := Verify(pub, data, string(sig)); err != nil {
		return err
	}
	m, err := ParseManifest(data)
	if err != nil {
		return err
	}
	if Canon(m.Version) != version {
		return say.Errorf("目录名是 %s，清单里写的是 %s", version, m.Version)
	}
	a, ok := m.Assets[Platform()]
	if !ok || a.BinSHA256 == "" {
		return say.Errorf("清单里没有 %s 的程序文件", Platform())
	}
	return checkBinary(filepath.Join(dir, binaryName), a)
}

func readSmall(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

// checkBinary 核对解出来的程序文件和清单里写的校验值。
func checkBinary(path string, a Asset) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != a.BinSHA256 {
		return say.New("程序文件的校验值和清单对不上：文件可能损坏或被篡改")
	}
	return nil
}

// putApp 把验过的程序和清单放进数据目录里这一版的目录。
func putApp(dataDir, tmp, version string, manifest, sig []byte) error {
	for name, b := range map[string][]byte{manifestFile: manifest, manifestFile + ".sig": sig} {
		if err := writeSynced(filepath.Join(tmp, name), b); err != nil {
			return err
		}
		matchOwner(filepath.Join(tmp, name), dataDir)
	}
	if err := dropApp(dataDir, version); err != nil { // 以前装过、没起来的
		return err
	}
	return os.Rename(tmp, filepath.Join(appDir(dataDir), version))
}

func writeSynced(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// dropApp 去掉数据目录里的一版。先改名再删：删到一半断了电，也不会留下一个看着还在的。
func dropApp(dataDir, version string) error {
	v := Canon(version)
	if v == "" {
		return say.Errorf("版本号 %q 不对", version)
	}
	gone := filepath.Join(appDir(dataDir), ".old-"+v)
	_ = os.RemoveAll(gone)
	if err := os.Rename(filepath.Join(appDir(dataDir), v), gone); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	_ = os.RemoveAll(gone)
	return nil
}

// CleanApps 在论坛启动好以后去掉用不着的：升级到一半被打断留下的安装包，和旧的版本。
// 比现在跑的旧的只留一版，好手动换回去；镜像追上来了的都不留。
func CleanApps(dataDir, current string) {
	exe, err := executable()
	if err != nil || Canon(current) == "" {
		return
	}
	cleanApps(dataDir, current, inApp(dataDir, exe))
}

func cleanApps(dataDir, current string, fromApp bool) {
	for _, p := range []string{"download-*.tar.gz", "app/.new-*", "app/.old-*"} { // 下到一半、装到一半、删到一半的
		left, _ := filepath.Glob(filepath.Join(dataDir, "upgrade", p))
		for _, f := range left {
			// 命令行里也能升级，可能正在下载，刚动过的先留着
			if fi, err := os.Stat(f); err == nil && time.Since(fi.ModTime()) > time.Hour {
				_ = os.RemoveAll(f)
			}
		}
	}
	keep := 0
	if fromApp {
		keep = 1
	}
	for _, v := range apps(dataDir) {
		switch {
		case Newer(v, current), fromApp && v == Canon(current):
		case keep > 0:
			keep--
		default:
			_ = dropApp(dataDir, v)
		}
	}
}

// ErrNoBack 表示没有能换回去的：跑的就是镜像里那一版。
var ErrNoBack = say.New("现在用的就是镜像里的版本，没有能换回去的。要用更旧的，换成旧版本的镜像")

// Back 换回升级以前的那一版，重启容器以后生效。只能由镜像里那份程序来做：新版本可能已经跑不起来了。
func (l *Launcher) Back() (from, to string, err error) {
	if !l.ready() {
		return "", "", say.New("只有在容器里才这样换回去。别的装法把旧程序文件改名换回来，见 README 的“手动回滚”")
	}
	if from, _ = l.newest(); from == "" {
		return "", "", ErrNoBack
	}
	if err := dropApp(l.DataDir, from); err != nil {
		return "", "", err
	}
	if to, _ = l.newest(); to == "" {
		to = Canon(l.Current)
	}
	now := time.Now().UTC()
	return from, to, saveRecord(l.DataDir, &Record{Status: StatusRolledBack, App: true, Manual: true, From: to, To: from, Started: now, Finished: now})
}
