package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// boxed 是容器里的 fixture：镜像里的程序是 v0.1.0，数据目录已经挂好。
func boxed(t *testing.T) *fixture {
	f := newFixture(t)
	if err := os.MkdirAll(f.dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envImageExe, "")
	t.Setenv(envImageVer, "")
	return f
}

// release 发布一个容器里也能装的版本。
func (f *fixture) release(version string) {
	f.publish(version, "new-binary "+version, func(m *Manifest) {
		sum := sha256.Sum256([]byte("new-binary " + version))
		a := m.Assets[Platform()]
		a.BinSHA256 = hex.EncodeToString(sum[:])
		m.Assets[Platform()] = a
	})
}

func (f *fixture) launcher(current string) *Launcher {
	return &Launcher{DataDir: f.dataDir, PublicKey: f.pub, Current: current, Exe: f.exe, Container: func() bool { return true }}
}

// upgrade 从 from 升级到 to：发布、检查、安装，返回要从哪个程序重新启动。
func (f *fixture) upgrade(from, to string, edit func(*Options)) string {
	f.t.Helper()
	f.release(to)
	u := f.updater(func(o *Options) {
		o.Current, o.Container = from, func() bool { return true }
		if edit != nil {
			edit(o)
		}
	})
	if err := u.Check(context.Background()); err != nil {
		f.t.Fatal(err)
	}
	if err := u.Install(context.Background()); err != nil {
		f.t.Fatal(err)
	}
	return <-f.restart
}

func (f *fixture) app(v string) string { return appExe(f.dataDir, v) }

func (f *fixture) record() *Record {
	f.t.Helper()
	rec, err := LoadRecord(f.dataDir)
	if err != nil || rec == nil {
		f.t.Fatalf("没有升级记录：%v", err)
	}
	return rec
}

func TestImageUpgrade(t *testing.T) {
	f := boxed(t)
	if exe := f.upgrade("0.1.0", "v0.2.0", nil); exe != f.exe {
		t.Fatalf("应该从镜像里那份重新启动，得到 %s", exe)
	}
	if b, _ := os.ReadFile(f.exe); string(b) != "old-binary" {
		t.Fatal("镜像里的程序不能动")
	}
	rec := f.record()
	if !rec.App || rec.Status != StatusPending || rec.To != "v0.2.0" || rec.Old != "" || rec.Backup == "" {
		t.Fatalf("升级记录不对：%+v", rec)
	}

	// 镜像里那份启动时换过去，并且告诉它镜像在哪、是哪一版。
	l := f.launcher("0.1.0")
	if exe := l.Launch(true); exe != f.app("v0.2.0") {
		t.Fatalf("应该换成新版本，得到 %q", exe)
	}
	if os.Getenv(envImageExe) != f.exe || os.Getenv(envImageVer) != "v0.1.0" {
		t.Fatalf("没有告诉新程序镜像的事：%q %q", os.Getenv(envImageExe), os.Getenv(envImageVer))
	}
	// 新版本自己不会再换；它看得出镜像是哪一版，再升级也是从镜像里那份重新启动。
	in := &Launcher{DataDir: f.dataDir, PublicKey: f.pub, Current: "0.2.0", Exe: f.app("v0.2.0"), Container: func() bool { return true }}
	if exe := in.Launch(true); exe != "" {
		t.Fatalf("新版本不该再换一次：%q", exe)
	}
	u := f.updater(func(o *Options) {
		o.Current, o.Exe, o.Container = "0.2.0", f.app("v0.2.0"), func() bool { return true }
	})
	if st := u.Status(); st.Image != "v0.1.0" || u.restart != f.exe {
		t.Fatalf("镜像版本 %q，重新启动用 %q", st.Image, u.restart)
	}

	boot, err := Begin(f.dataDir, "0.2.0")
	if err != nil || !boot.Pending() {
		t.Fatalf("应该是升级后的首次启动：%v", err)
	}
	if err := boot.Confirm(); err != nil {
		t.Fatal(err)
	}
	// 重建容器：镜像还是 v0.1.0，照样换成新版本，命令也一样。
	for _, serve := range []bool{true, false} {
		if exe := l.Launch(serve); exe != f.app("v0.2.0") {
			t.Fatalf("重建以后应该还是新版本，得到 %q", exe)
		}
	}
	// 不在容器里、开发版、没有公钥的，都不换。
	for name, edit := range map[string]func(*Launcher){
		"不在容器里": func(l *Launcher) { l.Container = func() bool { return false } },
		"开发版":   func(l *Launcher) { l.Current = "dev" },
		"没有公钥":  func(l *Launcher) { l.PublicKey = "" },
	} {
		l := f.launcher("0.1.0")
		edit(l)
		if exe := l.Launch(true); exe != "" {
			t.Errorf("%s：不该换，得到 %q", name, exe)
		}
	}
}

// 拉了更新的镜像：用镜像里的，数据目录里旧的清掉。
func TestImageNewerThanApp(t *testing.T) {
	f := boxed(t)
	f.upgrade("0.1.0", "v0.2.0", nil)
	for _, v := range []string{"0.2.0", "0.3.0"} {
		if exe := f.launcher(v).Launch(true); exe != "" {
			t.Fatalf("镜像是 %s，应该用镜像里的，得到 %q", v, exe)
		}
	}
	cleanApps(f.dataDir, "0.3.0", false)
	if got := apps(f.dataDir); len(got) != 0 {
		t.Fatalf("用不着的版本没清掉：%v", got)
	}
}

// 新版本起不来：删掉它，从镜像里那份重新来过，挑到上一版。
func TestImageRollback(t *testing.T) {
	f := boxed(t)
	f.upgrade("0.1.0", "v0.2.0", nil)
	boot, _ := Begin(f.dataDir, "0.2.0")
	_ = boot.Confirm()

	f.upgrade("0.2.0", "v0.3.0", func(o *Options) { o.Exe = f.app("v0.2.0") })
	l := f.launcher("0.1.0")
	if exe := l.Launch(true); exe != f.app("v0.3.0") {
		t.Fatalf("得到 %q", exe)
	}
	boot, _ = Begin(f.dataDir, "0.3.0")
	var rr *RestartRequest
	if err := boot.Rollback(errors.New("迁移失败")); !errors.As(err, &rr) || !rr.Rollback {
		t.Fatalf("应该要求换回去：%v", err)
	}
	if rec := f.record(); rec.Status != StatusRolledBack || rec.Error != "迁移失败" || rec.From != "v0.2.0" {
		t.Fatalf("升级记录不对：%+v", rec)
	}
	if got := apps(f.dataDir); !slices.Equal(got, []string{"v0.2.0"}) {
		t.Fatalf("剩下的版本不对：%v", got)
	}
	if exe := l.Launch(true); exe != f.app("v0.2.0") {
		t.Fatalf("应该回到上一版，得到 %q", exe)
	}
	// 可以再装一次同一版。
	f.upgrade("0.2.0", "v0.3.0", func(o *Options) { o.Exe = f.app("v0.2.0") })
	if exe := l.Launch(true); exe != f.app("v0.3.0") {
		t.Fatalf("重新装的应该能用，得到 %q", exe)
	}
}

// 新版本一启动就死，来不及自己数、自己换回去：镜像里那份数着，几次以后不再用它。
func TestImageCrashLoop(t *testing.T) {
	f := boxed(t)
	f.upgrade("0.1.0", "v0.2.0", nil)
	l := f.launcher("0.1.0")
	if exe := l.Launch(false); exe == "" || f.record().Launches != 0 {
		t.Fatal("跑一条命令不算启动")
	}
	n := 0
	for ; l.Launch(true) != ""; n++ {
		if n > 10 {
			t.Fatal("一直在启动坏的版本")
		}
	}
	if n != maxAttempts+1 {
		t.Errorf("试了 %d 次，想要 %d 次", n, maxAttempts+1)
	}
	if rec := f.record(); rec.Status != StatusRolledBack || rec.Error == "" {
		t.Fatalf("升级记录不对：%+v", rec)
	}
	if len(apps(f.dataDir)) != 0 {
		t.Fatal("坏的版本没删掉")
	}
}

// 换过去就失败（文件坏了、跑不了）：马上换回来，不用等它死几次。
func TestImageExecFailed(t *testing.T) {
	f := boxed(t)
	f.upgrade("0.1.0", "v0.2.0", nil)
	l := f.launcher("0.1.0")
	exe := l.Launch(true)
	if !l.Failed(exe, errors.New("exec format error")) {
		t.Fatal("应该再找一次")
	}
	if exe := l.Launch(true); exe != "" {
		t.Fatalf("应该用镜像里的，得到 %q", exe)
	}
	if rec := f.record(); rec.Status != StatusRolledBack || rec.Error != "exec format error" {
		t.Fatalf("升级记录不对：%+v", rec)
	}

	// 早就在用的版本偶尔换不过去：不删它，这次先用镜像里的。
	f.upgrade("0.1.0", "v0.2.0", nil)
	boot, _ := Begin(f.dataDir, "0.2.0")
	_ = boot.Confirm()
	if l.Failed(l.Launch(true), errors.New("内存不够")) || len(apps(f.dataDir)) != 1 {
		t.Fatal("在用的版本不能删")
	}
}

// 数据目录谁都可能写得进去：程序、清单、签名、目录名有一样对不上，就不能跑。
func TestImageTampered(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, f *fixture, dir string){
		"程序换了": func(t *testing.T, f *fixture, dir string) { write(t, filepath.Join(dir, binaryName), "evil") },
		"清单改了": func(t *testing.T, f *fixture, dir string) {
			b, _ := os.ReadFile(filepath.Join(dir, manifestFile))
			sum, evil := sha256.Sum256([]byte("new-binary v0.2.0")), sha256.Sum256([]byte("evil"))
			write(t, filepath.Join(dir, manifestFile), strings.Replace(string(b), hex.EncodeToString(sum[:]), hex.EncodeToString(evil[:]), 1))
			write(t, filepath.Join(dir, binaryName), "evil")
		},
		"没有签名": func(t *testing.T, f *fixture, dir string) { os.Remove(filepath.Join(dir, manifestFile+".sig")) },
		"改了版本号": func(t *testing.T, f *fixture, dir string) {
			if err := os.Rename(dir, filepath.Join(filepath.Dir(dir), "v0.9.0")); err != nil {
				t.Fatal(err)
			}
		},
		"程序没了": func(t *testing.T, f *fixture, dir string) { os.Remove(filepath.Join(dir, binaryName)) },
	} {
		t.Run(name, func(t *testing.T) {
			f := boxed(t)
			f.upgrade("0.1.0", "v0.2.0", nil)
			spoil(t, f, filepath.Dir(f.app("v0.2.0")))
			if exe := f.launcher("0.1.0").Launch(true); exe != "" {
				t.Fatalf("不该跑，得到 %q", exe)
			}
			if rec := f.record(); rec.Status != StatusRolledBack || rec.Error == "" {
				t.Fatalf("要写明为什么没换过去：%+v", rec)
			}
		})
	}
}

// 清单里的校验值和安装包里的程序对不上：不装，数据目录里不留东西。
func TestImageBadBinary(t *testing.T) {
	f := boxed(t)
	f.publish("v0.2.0", "new-binary v0.2.0", func(m *Manifest) {
		a := m.Assets[Platform()]
		a.BinSHA256 = strings.Repeat("0", 64)
		m.Assets[Platform()] = a
	})
	u := f.updater(func(o *Options) { o.Container = func() bool { return true } })
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := u.Install(context.Background()); err == nil {
		t.Fatal("应该拒绝")
	}
	if es, _ := os.ReadDir(appDir(f.dataDir)); len(es) != 0 {
		t.Fatalf("留下了 %v", es)
	}
	if rec, _ := LoadRecord(f.dataDir); rec != nil {
		t.Fatalf("没装成不该有记录：%+v", rec)
	}
}

func TestImageBack(t *testing.T) {
	f := boxed(t)
	l := f.launcher("0.1.0")
	if _, _, err := l.Back(); !errors.Is(err, ErrNoBack) {
		t.Fatalf("没升级过，应该是 ErrNoBack：%v", err)
	}
	f.upgrade("0.1.0", "v0.2.0", nil)
	f.upgrade("0.2.0", "v0.3.0", func(o *Options) { o.Exe = f.app("v0.2.0") })
	for _, want := range [][2]string{{"v0.3.0", "v0.2.0"}, {"v0.2.0", "v0.1.0"}} {
		from, to, err := l.Back()
		if err != nil || from != want[0] || to != want[1] {
			t.Fatalf("想要 %v，得到 %s → %s：%v", want, from, to, err)
		}
		if rec := f.record(); rec.Status != StatusRolledBack || !rec.Manual || rec.To != from || rec.From != to {
			t.Fatalf("升级记录不对：%+v", rec)
		}
	}
	if exe := l.Launch(true); exe != "" {
		t.Fatalf("应该回到镜像里的，得到 %q", exe)
	}
	l.Container = func() bool { return false }
	if _, _, err := l.Back(); err == nil || errors.Is(err, ErrNoBack) {
		t.Fatalf("不在容器里应该说清楚：%v", err)
	}
}

func TestCleanApps(t *testing.T) {
	f := boxed(t)
	for _, d := range []string{"v0.9.0", "v0.10.0", "v0.11.0", "v0.12.0", ".new-123", ".old-v0.8.0"} {
		if err := os.MkdirAll(filepath.Join(appDir(f.dataDir), d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	half := filepath.Join(f.dataDir, "upgrade", "download-123.tar.gz")
	fresh := filepath.Join(f.dataDir, "upgrade", "download-456.tar.gz")
	write(t, half, "一半")
	write(t, fresh, "正在下载")
	old := time.Now().Add(-2 * time.Hour)
	for _, p := range []string{half, filepath.Join(appDir(f.dataDir), ".new-123"), filepath.Join(appDir(f.dataDir), ".old-v0.8.0")} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	cleanApps(f.dataDir, "0.11.0", true) // v0.12.0 是命令行刚装好、还没重启的
	es, _ := os.ReadDir(appDir(f.dataDir))
	var got []string
	for _, e := range es {
		got = append(got, e.Name())
	}
	if !slices.Equal(got, []string{"v0.10.0", "v0.11.0", "v0.12.0"}) {
		t.Fatalf("留下的不对：%v", got)
	}
	if _, err := os.Stat(half); err == nil {
		t.Error("下到一半的安装包没清掉")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("正在下载的不能删")
	}
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}
