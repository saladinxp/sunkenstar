package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCanonAndCompare(t *testing.T) {
	for in, want := range map[string]string{
		"0.2.0": "v0.2.0", "v1.2.3": "v1.2.3", "1.0": "v1.0.0", "v2.0.0-rc.1": "v2.0.0-rc.1",
		"dev": "", "": "", "v": "", "1.2.3.4": "",
	} {
		if got := Canon(in); got != want {
			t.Errorf("Canon(%q) = %q, want %q", in, got, want)
		}
	}
	if !Newer("v0.2.0", "0.1.9") || Newer("0.1.0", "v0.1.0") || Newer("dev", "0.1.0") || Newer("0.2.0", "dev") {
		t.Error("Newer 判断不对")
	}
	if !Newer("1.0.0", "1.0.0-rc.1") {
		t.Error("正式版应该比预发布版新")
	}
	if !SameMajor("0.3.0", "v0.1.0") || SameMajor("1.0.0", "0.9.0") {
		t.Error("SameMajor 判断不对")
	}
}

func TestSignVerify(t *testing.T) {
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"product":"sunkenstar"}`)
	sig, err := Sign(priv, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(pub, data, sig+"\n"); err != nil {
		t.Fatalf("正确的签名没通过：%v", err)
	}
	if err := Verify(pub, append(data, ' '), sig); err == nil {
		t.Error("改过的数据不应该通过")
	}
	other, _, _ := GenerateKey()
	if err := Verify(other, data, sig); err == nil {
		t.Error("别的公钥不应该通过")
	}
	if _, err := Sign("bad", data); err == nil {
		t.Error("格式不对的私钥应该报错")
	}
}

func TestParseManifest(t *testing.T) {
	good := `{"product":"sunkenstar","version":"v0.2.0","assets":{"linux_amd64":{"url":"a.tar.gz","sha256":"` +
		strings.Repeat("AB", 32) + `","size":10}}}`
	m, err := ParseManifest([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if m.Assets["linux_amd64"].SHA256 != strings.Repeat("ab", 32) {
		t.Error("校验值应该统一成小写")
	}
	for _, bad := range []string{
		`{"product":"other","version":"v0.2.0"}`,
		`{"product":"sunkenstar","version":"latest"}`,
		`{"product":"sunkenstar","version":"v0.2.0","min_version":"x"}`,
		`{"product":"sunkenstar","version":"v0.2.0","assets":{"linux_amd64":{"url":"a","sha256":"zz","size":1}}}`,
		`not json`,
	} {
		if _, err := ParseManifest([]byte(bad)); err == nil {
			t.Errorf("应该拒绝：%s", bad)
		}
	}
}

// ---- 完整的升级流程 ----

type fixture struct {
	t       *testing.T
	pub     string
	priv    string
	srv     *httptest.Server
	mu      sync.Mutex
	files   map[string][]byte
	auth    map[string]string // 路径 → 收到的 Authorization
	dataDir string
	exe     string
	restart chan string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, pub: pub, priv: priv, files: map[string][]byte{}, auth: map[string]string{}, restart: make(chan string, 1)}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.auth[r.URL.Path] = r.Header.Get("Authorization")
		data, ok := f.files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(f.srv.Close)

	root := t.TempDir()
	f.dataDir = filepath.Join(root, "data")
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	f.exe = filepath.Join(binDir, "sunkenstar")
	if err := os.WriteFile(f.exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

// publish 发布一个版本：安装包里的程序文件内容是 body。
func (f *fixture) publish(version, body string, edit func(*Manifest)) {
	f.t.Helper()
	pkg := tarGz(f.t, map[string]string{"README.md": "readme", "deploy/x": "x", "sunkenstar": body})
	name := "/pkg/sunkenstar_" + strings.TrimPrefix(version, "v") + "_" + Platform() + ".tar.gz"
	sum := sha256.Sum256(pkg)
	m := Manifest{
		Product: Product, Version: version, Date: time.Now().UTC(), Notes: "- 新功能",
		Assets: map[string]Asset{Platform(): {URL: name, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(pkg))}},
	}
	if edit != nil {
		edit(&m)
	}
	data, _ := json.Marshal(m)
	sig, err := Sign(f.priv, data)
	if err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[name] = pkg
	f.files["/feed/latest.json"] = data
	f.files["/feed/latest.json.sig"] = []byte(sig)
}

// unpublish 让更新源读不到清单，安装包还在。
func (f *fixture) unpublish() {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.files, "/feed/latest.json")
}

func (f *fixture) updater(edit func(*Options)) *Updater {
	opt := Options{
		Feed:      f.srv.URL + "/feed/latest.json",
		PublicKey: f.pub,
		Current:   "0.1.0",
		DataDir:   f.dataDir,
		Exe:       f.exe,
		Container: func() bool { return false },
		SelfTest: func(_ context.Context, bin, version string) error {
			data, err := os.ReadFile(bin)
			if err != nil {
				return err
			}
			if string(data) != "new-binary "+version {
				return errors.New("新程序运行不了")
			}
			return nil
		},
		Backup: func(_ context.Context, dest string) error {
			return os.WriteFile(dest, []byte("db"), 0o600)
		},
		OnRestart: func(exe string) { f.restart <- exe },
	}
	if edit != nil {
		edit(&opt)
	}
	return New(opt)
}

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func waitPhase(t *testing.T, u *Updater, want Phase) Status {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st := u.Status(); st.Progress.Phase == want {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等不到阶段 %q，现在是 %+v", want, u.Status().Progress)
	return Status{}
}

func TestUpgradeConfirmAndRollback(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	u := f.updater(nil)

	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := u.Status()
	if !st.Available || !st.CanApply || st.Latest.Version != "v0.2.0" || st.Current != "v0.1.0" {
		t.Fatalf("检查结果不对：%+v", st)
	}
	if !u.Available() {
		t.Error("Available 应该是 true")
	}

	if err := u.Start(); err != nil {
		t.Fatal(err)
	}
	if p := u.Status().Progress; !p.Running() || p.Target != "v0.2.0" {
		t.Fatalf("Start 返回时就应该是正在升级，得到 %+v", p)
	}
	select {
	case exe := <-f.restart:
		if exe != f.exe {
			t.Fatalf("重启的程序是 %s", exe)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("没有请求重启：%+v", u.Status().Progress)
	}
	if err := u.Start(); !errors.Is(err, ErrBusy) {
		t.Errorf("重启前再点升级应该是 ErrBusy，得到 %v", err)
	}
	if got := readFile(t, f.exe); got != "new-binary v0.2.0" {
		t.Fatalf("程序文件没换：%q", got)
	}
	if got := readFile(t, f.exe+".old"); got != "old-binary" {
		t.Fatalf("旧程序没留下：%q", got)
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(f.exe), ".sunkenstar-*"))
	downloads, _ := filepath.Glob(filepath.Join(f.dataDir, "upgrade", "download-*"))
	if len(leftovers)+len(downloads) > 0 {
		t.Errorf("留下了临时文件：%v %v", leftovers, downloads)
	}
	rec, err := LoadRecord(f.dataDir)
	if err != nil || rec == nil || rec.Status != StatusPending || rec.From != "v0.1.0" || rec.To != "v0.2.0" {
		t.Fatalf("升级记录不对：%+v %v", rec, err)
	}
	if rec.Backup == "" || readFile(t, rec.Backup) != "db" || !strings.HasSuffix(rec.Backup, ".db") {
		t.Fatalf("没有备份数据库：%q", rec.Backup)
	}

	// 旧版本（比如回滚后）启动时不处理这条记录。
	if b, _ := Begin(f.dataDir, "0.1.0"); b.Pending() {
		t.Fatal("旧版本启动不应该当成升级后的首次启动")
	}

	// 新版本第一次启动失败：换回旧程序。
	b, err := Begin(f.dataDir, "0.2.0")
	if err != nil || !b.Pending() || b.GaveUp() {
		t.Fatalf("Begin：pending=%v gaveUp=%v err=%v", b.Pending(), b.GaveUp(), err)
	}
	err = b.Rollback(errors.New("迁移失败"))
	var rr *RestartRequest
	if !errors.As(err, &rr) || !rr.Rollback || rr.Exe != f.exe {
		t.Fatalf("Rollback 应该返回回滚的 RestartRequest，得到 %v", err)
	}
	if got := readFile(t, f.exe); got != "old-binary" {
		t.Fatalf("没有换回旧程序：%q", got)
	}
	rec, _ = LoadRecord(f.dataDir)
	if rec.Status != StatusRolledBack || rec.Error != "迁移失败" {
		t.Fatalf("回滚记录不对：%+v", rec)
	}
	if b, _ := Begin(f.dataDir, "0.2.0"); b.Pending() {
		t.Fatal("回滚以后不应该再当成待确认的升级")
	}
}

func TestUpgradeConfirm(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	// 用 PostgreSQL 时升级前的备份是备份包，扩展名跟着变。
	u := f.updater(func(o *Options) { o.OnRestart = nil; o.BackupExt = ".tar.zst" })
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := u.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	if p := u.Status().Progress.Phase; p != PhaseInstalled {
		t.Fatalf("命令行升级后应该是 installed，得到 %q", p)
	}
	if rec, _ := LoadRecord(f.dataDir); !strings.HasSuffix(rec.Backup, ".tar.zst") || !strings.Contains(rec.Backup, "pre-upgrade-v0.1.0-") {
		t.Fatalf("备份文件名不对：%q", rec.Backup)
	}
	b, _ := Begin(f.dataDir, "v0.2.0")
	if !b.Pending() || b.From() != "v0.1.0" || b.To() != "v0.2.0" {
		t.Fatal("应该是升级后的首次启动")
	}
	if err := b.Confirm(); err != nil {
		t.Fatal(err)
	}
	if b.Pending() {
		t.Error("确认后不应该再是 pending")
	}
	if err := b.Rollback(errors.New("x")); err == nil || errors.As(err, new(*RestartRequest)) {
		t.Error("确认以后不应该再回滚")
	}
	rec, _ := LoadRecord(f.dataDir)
	if rec.Status != StatusDone || rec.Finished.IsZero() {
		t.Fatalf("确认记录不对：%+v", rec)
	}
}

func TestGiveUpAfterRepeatedCrashes(t *testing.T) {
	dir := t.TempDir()
	if err := saveRecord(dir, &Record{Status: StatusPending, From: "v0.1.0", To: "v0.2.0"}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= maxAttempts; i++ {
		if b, _ := Begin(dir, "0.2.0"); !b.Pending() || b.GaveUp() {
			t.Fatalf("第 %d 次启动不应该放弃", i)
		}
	}
	if b, _ := Begin(dir, "0.2.0"); !b.GaveUp() {
		t.Fatal("连续失败后应该放弃新版本")
	}
}

func TestRollbackWithoutOldBinary(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "sunkenstar")
	if err := saveRecord(dir, &Record{Status: StatusPending, From: "v0.1.0", To: "v0.2.0", Exe: exe, Old: exe + ".old"}); err != nil {
		t.Fatal(err)
	}
	b, _ := Begin(dir, "0.2.0")
	err := b.Rollback(errors.New("启动失败"))
	if err == nil || errors.As(err, new(*RestartRequest)) || !strings.Contains(err.Error(), "启动失败") {
		t.Fatalf("旧程序不在时应该返回普通错误，得到 %v", err)
	}
	if rec, _ := LoadRecord(dir); rec.Status != StatusFailed {
		t.Fatalf("应该记成 failed：%+v", rec)
	}
}

func TestTamperedPackage(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	// 换掉安装包，但清单（和签名）不变。
	f.mu.Lock()
	for k := range f.files {
		if strings.HasSuffix(k, ".tar.gz") {
			pkg := f.files[k]
			pkg[len(pkg)/2] ^= 0xff
		}
	}
	f.mu.Unlock()
	u := f.updater(nil)
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := u.Start(); err != nil {
		t.Fatal(err)
	}
	st := waitPhase(t, u, PhaseFailed)
	if !strings.Contains(st.Progress.Err, "校验值") {
		t.Errorf("错误信息应该说明校验值不对：%s", st.Progress.Err)
	}
	if readFile(t, f.exe) != "old-binary" {
		t.Fatal("程序文件不应该被改动")
	}
	if rec, _ := LoadRecord(f.dataDir); rec != nil {
		t.Fatalf("失败的升级不应该留下记录：%+v", rec)
	}
	// 失败以后可以再试。
	if err := u.Start(); err != nil {
		t.Fatalf("失败后应该可以重试：%v", err)
	}
	waitPhase(t, u, PhaseFailed)
}

func TestSelfTestFailure(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "garbage", nil)
	u := f.updater(nil)
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := u.Start(); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, u, PhaseFailed)
	if readFile(t, f.exe) != "old-binary" {
		t.Fatal("自检失败时不应该换程序")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(f.exe), ".sunkenstar-*")); len(left) > 0 {
		t.Errorf("留下了解压出来的文件：%v", left)
	}
	if backups, _ := filepath.Glob(filepath.Join(f.dataDir, "backups", "*")); len(backups) > 0 {
		t.Errorf("自检失败时不需要备份：%v", backups)
	}
}

// 备份要多久都行，只要还在往前写：上亿层楼的站要备份几个小时。
func TestSlowBackup(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	stall := 400 * time.Millisecond
	seen := make(chan int64, 100)
	var u *Updater
	u = f.updater(func(o *Options) {
		o.Stall = stall
		o.Backup = func(ctx context.Context, dest string) error {
			if d, ok := ctx.Deadline(); ok {
				t.Errorf("备份不该有总的时限：%v", time.Until(d))
			}
			if base := filepath.Base(dest); !strings.HasPrefix(base, partPrefix) {
				t.Errorf("没写完的备份不能叫正式的名字：%s", base)
			}
			w, err := os.Create(dest)
			if err != nil {
				return err
			}
			defer w.Close()
			for end := time.Now().Add(4 * stall); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if _, err := w.WriteString("rows"); err != nil {
					return err
				}
				if n := u.Status().Progress.Done; n > 0 {
					select {
					case seen <- n:
					default:
					}
				}
			}
			return nil
		}
	})
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := u.Start(); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, u, PhaseRestarting)
	if readFile(t, f.exe) != "new-binary v0.2.0" {
		t.Fatal("慢慢备份完也应该装上")
	}
	if len(seen) == 0 {
		t.Error("备份到哪了应该看得见")
	}
	rec, err := LoadRecord(f.dataDir)
	if err != nil || rec == nil || !strings.HasPrefix(filepath.Base(rec.Backup), "pre-upgrade-v0.1.0-") {
		t.Fatalf("升级记录里的备份：%+v %v", rec, err)
	}
	if !strings.HasPrefix(readFile(t, rec.Backup), "rowsrows") {
		t.Error("备份的内容不对")
	}
}

// 备份停住不动就放弃，留在旧版本。
func TestStuckBackup(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	u := f.updater(func(o *Options) {
		o.Stall = 200 * time.Millisecond
		o.Backup = func(ctx context.Context, dest string) error {
			if err := os.WriteFile(dest, []byte("half"), 0o600); err != nil {
				return err
			}
			<-ctx.Done()
			return ctx.Err()
		}
	})
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := u.Start(); err != nil {
		t.Fatal(err)
	}
	if st := waitPhase(t, u, PhaseFailed); !strings.Contains(st.Progress.Err, "没动") {
		t.Errorf("要说清楚是备份停住了：%q", st.Progress.Err)
	}
	if readFile(t, f.exe) != "old-binary" {
		t.Fatal("没备份成不应该换程序")
	}
	if left, _ := os.ReadDir(filepath.Join(f.dataDir, "backups")); len(left) > 0 {
		t.Errorf("留下了半截的备份：%v", left)
	}
	// 失败以后能再试，这次备份是好的。
	u.opt.Backup = func(_ context.Context, dest string) error { return os.WriteFile(dest, []byte("db"), 0o600) }
	if err := u.Start(); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, u, PhaseRestarting)
}

// 站长自己另有备份的，升级前不备份；改了设置马上算数。
func TestNoBackup(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	u := f.updater(func(o *Options) {
		o.NoBackup = true
		o.Backup = func(context.Context, string) error { t.Error("设置了不备份"); return nil }
	})
	if !u.Status().NoBackup {
		t.Error("页面上要说升级前不备份")
	}
	u.SetBackup(true)
	if u.Status().NoBackup {
		t.Error("改成要备份没算数")
	}
	u.SetBackup(false)
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := u.Start(); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, u, PhaseRestarting)
	if readFile(t, f.exe) != "new-binary v0.2.0" {
		t.Fatal("没装上")
	}
	if rec, _ := LoadRecord(f.dataDir); rec == nil || rec.Backup != "" {
		t.Errorf("没备份就不能说有备份：%+v", rec)
	}
	if _, err := os.Stat(filepath.Join(f.dataDir, "backups")); err == nil {
		t.Error("不备份就不用建 backups")
	}
}

// 以前备份到一半被打断的，下次备份时清掉；别人正在写的和别的文件不动。
func TestSweepBackups(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-25 * time.Hour)
	for name, stale := range map[string]bool{
		".part-pre-upgrade-v0.1.0-20261201-000000.db": true, ".tmp-1.tar.zst": true, ".snapshot-1.db": true,
		".part-pre-upgrade-v0.1.0-20261202-000000.db": false, ".tmp-2.tar.zst": false,
		"pre-upgrade-v0.1.0-20261201-000000.db": true, "sunkenstar-backup-20261201-030000.tar.zst": true, "notes.txt": true,
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if stale {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	sweepBackups(dir)
	var left []string
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		left = append(left, f.Name())
	}
	want := ".part-pre-upgrade-v0.1.0-20261202-000000.db .tmp-2.tar.zst notes.txt pre-upgrade-v0.1.0-20261201-000000.db sunkenstar-backup-20261201-030000.tar.zst"
	if got := strings.Join(left, " "); got != want {
		t.Errorf("留下的：%s", got)
	}
}

func TestBadSignature(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	other, _, _ := GenerateKey()
	u := f.updater(func(o *Options) { o.PublicKey = other })
	err := u.Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "签名") {
		t.Fatalf("签名对不上应该报错，得到 %v", err)
	}
	st := u.Status()
	if st.Available || st.CheckErr == "" || st.CheckedAt.IsZero() {
		t.Fatalf("检查失败的状态不对：%+v", st)
	}
	if err := u.Start(); !errors.Is(err, ErrNoUpdate) {
		t.Fatalf("没有验证过的版本不能装：%v", err)
	}
}

func TestNoUpdateAndDowngrade(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.1.0", "new-binary v0.1.0", nil)
	u := f.updater(nil)
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if u.Status().Available || u.Available() {
		t.Fatal("同一个版本不算新版本")
	}
	if err := u.Start(); !errors.Is(err, ErrNoUpdate) {
		t.Fatalf("应该是 ErrNoUpdate，得到 %v", err)
	}
	u = f.updater(func(o *Options) { o.Current = "0.3.0" })
	_ = u.Check(context.Background())
	if u.Status().Available {
		t.Fatal("旧版本不算新版本")
	}
}

// 点升级时先查一次：页面上写的那个版本可能是几个小时以前查到的。
func TestUpgradeChecksFirst(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name    string
		found   string                 // 页面打开时查到的，空着是还没查过
		clicked string                 // 点的
		then    func(f *fixture)       // 点以前更新源又变了
		edit    func(m *Manifest)      // 新的那个清单
		want    string                 // 装的是哪个
		err     error                  // 没装的原因
		check   func(st Status) string // 没装的，页面上该是什么样
	}{
		{name: "没有更新的", found: "v0.2.0", clicked: "v0.2.0", want: "v0.2.0"},
		{name: "又出了一版", found: "v0.2.0", clicked: "v0.2.0", then: func(f *fixture) { f.publish("v0.2.1", "new-binary v0.2.1", nil) }, want: "v0.2.1"},
		{name: "又出了一版，旧页面没带版本号", found: "v0.2.0", then: func(f *fixture) { f.publish("v0.3.0", "new-binary v0.3.0", nil) }, want: "v0.3.0"},
		{name: "连不上更新源", found: "v0.2.0", clicked: "v0.2.0", then: func(f *fixture) { f.unpublish() }, want: "v0.2.0"},
		{name: "签名不对", found: "v0.2.0", clicked: "v0.2.0", then: func(f *fixture) {
			f.publish("v0.2.1", "new-binary v0.2.1", nil)
			f.mu.Lock()
			f.files["/feed/latest.json.sig"] = []byte("bad")
			f.mu.Unlock()
		}, want: "v0.2.0"},
		{name: "页面开着的时候重启过", clicked: "v0.2.0", want: "v0.2.0"},
		{name: "重启过，又连不上", clicked: "v0.2.0", then: func(f *fixture) { f.unpublish() }, err: ErrNoUpdate, check: func(st Status) string {
			if st.CheckErr == "" {
				return "要写明为什么没查到"
			}
			return ""
		}},
		{name: "没查过也没点哪个", err: ErrNoUpdate},
		{name: "新的跨了大版本", found: "v0.2.0", clicked: "v0.2.0", then: func(f *fixture) { f.publish("v1.0.0", "new-binary v1.0.0", nil) }, err: ErrChanged, check: func(st Status) string {
			if !st.Available || !st.CanApply || st.Latest.Version != "v1.0.0" {
				return "要换成新的那个，能再点"
			}
			return ""
		}},
		{name: "看过大版本再点", found: "v1.0.0", clicked: "v1.0.0", then: func(f *fixture) { f.publish("v1.0.1", "new-binary v1.0.1", nil) }, want: "v1.0.1"},
		{name: "后台自己查到了大版本，页面还是旧的", found: "v1.0.0", clicked: "v0.2.0", then: func(f *fixture) { f.unpublish() }, err: ErrChanged},
		{name: "点的撤下来了，换成旧一点的", found: "v0.2.1", clicked: "v0.2.1", then: func(f *fixture) { f.publish("v0.2.0", "new-binary v0.2.0", nil) }, err: ErrChanged, check: func(st Status) string {
			if !st.Available || st.Latest.Version != "v0.2.0" {
				return "要写现在最新的"
			}
			return ""
		}},
		{name: "点的撤下来了，没有新的了", found: "v0.2.0", clicked: "v0.2.0", then: func(f *fixture) { f.publish("v0.1.0", "new-binary v0.1.0", nil) }, err: ErrNoUpdate},
		{name: "新的要先升到这一版", found: "v0.2.0", clicked: "v0.2.0", then: func(f *fixture) {
			f.publish("v0.3.0", "new-binary v0.3.0", func(m *Manifest) { m.MinVersion = "v0.2.0" })
		}, want: "v0.2.0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			u := f.updater(nil)
			f.publish("v0.2.0", "new-binary v0.2.0", nil)
			if c.found != "" {
				f.publish(c.found, "new-binary "+c.found, nil)
				if err := u.Check(ctx); err != nil {
					t.Fatal(err)
				}
			}
			if c.then != nil {
				c.then(f)
			}
			if err := u.Upgrade(ctx, c.clicked); !errors.Is(err, c.err) {
				t.Fatalf("得到 %v，应该是 %v", err, c.err)
			}
			if c.want != "" {
				<-f.restart
				if st := u.Status(); st.Progress.Target != c.want || readFile(t, f.exe) != "new-binary "+c.want {
					t.Fatalf("装的是 %s（%s），应该是 %s", st.Progress.Target, readFile(t, f.exe), c.want)
				}
				return
			}
			st := u.Status()
			if readFile(t, f.exe) != "old-binary" || st.Progress.Phase != PhaseIdle || u.busy.Load() {
				t.Fatalf("不该动程序，也不该占着：%+v", st.Progress)
			}
			if c.check != nil {
				if why := c.check(st); why != "" {
					t.Fatalf("%s：%+v", why, st)
				}
			}
		})
	}
}

// 两个人同时点，只装一次。
func TestUpgradeTwice(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	hold := make(chan struct{})
	u := f.updater(func(o *Options) {
		o.Backup = func(_ context.Context, dest string) error { <-hold; return os.WriteFile(dest, []byte("db"), 0o600) }
	})
	got := make(chan error, 4)
	for range cap(got) {
		go func() { got <- u.Upgrade(context.Background(), "v0.2.0") }()
	}
	ok := 0
	for range cap(got) {
		if err := <-got; err == nil {
			ok++
		} else if !errors.Is(err, ErrBusy) {
			t.Errorf("应该是 ErrBusy，得到 %v", err)
		}
	}
	close(hold)
	<-f.restart
	if ok != 1 {
		t.Fatalf("开始了 %d 次", ok)
	}
}

func TestDisabledReasons(t *testing.T) {
	f := newFixture(t)
	cases := map[string]func(*Options){
		"update.off.mode":   func(o *Options) { o.Mode = ModeOff },
		"update.off.dev":    func(o *Options) { o.Current = "dev" },
		"update.off.nokey":  func(o *Options) { o.PublicKey = "" },
		"update.off.nofeed": func(o *Options) { o.Feed = "" },
	}
	for want, edit := range cases {
		u := f.updater(edit)
		st := u.Status()
		if st.Enabled || st.Disabled != want {
			t.Errorf("%s：得到 enabled=%v disabled=%q", want, st.Enabled, st.Disabled)
		}
		if err := u.Check(context.Background()); !errors.Is(err, ErrDisabled) {
			t.Errorf("%s：Check 应该返回 ErrDisabled，得到 %v", want, err)
		}
	}
}

func TestBlockReasons(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.3.0", "new-binary v0.3.0", func(m *Manifest) { m.MinVersion = "v0.2.0" })
	check := func(want string, edit func(*Options)) {
		t.Helper()
		u := f.updater(edit)
		if err := u.Check(context.Background()); err != nil {
			t.Fatal(err)
		}
		st := u.Status()
		if st.CanApply || st.Block != want {
			t.Errorf("想要 %q，得到 canApply=%v block=%q", want, st.CanApply, st.Block)
		}
		if !st.Available {
			t.Errorf("%s：不能安装也应该提示有新版本", want)
		}
		if err := u.Start(); !errors.Is(err, ErrBlocked) {
			t.Errorf("%s：Start 应该返回 ErrBlocked，得到 %v", want, err)
		}
	}
	check("update.block.minver", nil)
	check("update.block.notify", func(o *Options) { o.Current = "0.2.5"; o.Mode = ModeNotify })
	inBox := func(o *Options) { o.Current = "0.2.5"; o.Container = func() bool { return true } }
	check("update.block.data", inBox) // 数据目录还没有，写不进去
	if err := os.MkdirAll(f.dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	check("update.block.container", inBox) // 清单里没有程序文件的校验值，是 v0.10.0 以前发的
	check("update.block.readonly", func(o *Options) {
		o.Current = "0.2.5"
		o.Exe = filepath.Join(t.TempDir(), "missing", "sunkenstar")
	})

	f.publish("v0.3.0", "new-binary v0.3.0", func(m *Manifest) { m.Assets = map[string]Asset{} })
	check("update.block.platform", func(o *Options) { o.Current = "0.2.5" })
}

func TestTokenOnlyForFeedHost(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	u := f.updater(func(o *Options) { o.Token = "secret" })
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	got := f.auth["/feed/latest.json"]
	f.mu.Unlock()
	if got != "Bearer secret" {
		t.Fatalf("更新源应该收到令牌，得到 %q", got)
	}

	// 换一个主机名（localhost 和 127.0.0.1 是不同的主机），令牌不能发过去。
	other := strings.Replace(f.srv.URL, "127.0.0.1", "localhost", 1)
	f.publish("v0.2.0", "new-binary v0.2.0", func(m *Manifest) {
		a := m.Assets[Platform()]
		a.URL = other + a.URL
		m.Assets[Platform()] = a
	})
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := u.Start(); err != nil {
		t.Fatal(err)
	}
	<-f.restart
	f.mu.Lock()
	defer f.mu.Unlock()
	for path, a := range f.auth {
		if strings.HasSuffix(path, ".tar.gz") && a != "" {
			t.Fatalf("令牌被发给了别的主机：%s %q", path, a)
		}
	}
}

func TestRequireHTTPS(t *testing.T) {
	f := newFixture(t)
	u := f.updater(func(o *Options) { o.Feed = "http://example.com/latest.json" })
	err := u.Check(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("非本机的 HTTP 地址应该拒绝，得到 %v", err)
	}
}

func TestAutoUpgradeWindow(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	at := func(hour int) func() time.Time {
		return func() time.Time { return time.Date(2026, 12, 20, hour, 30, 0, 0, time.Local) }
	}
	for _, c := range []struct {
		mode    string
		hour    int
		current string
		want    bool
	}{
		{ModeAuto, 4, "0.1.0", true},
		{ModeAuto, 7, "0.1.0", false},   // 不在时间窗口里
		{ModeManual, 4, "0.1.0", false}, // 不是自动模式
	} {
		u := f.updater(func(o *Options) { o.Mode = c.mode; o.Now = at(c.hour); o.Current = c.current })
		if err := u.Check(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := u.maybeAuto(context.Background()); got != c.want {
			t.Errorf("%s %d 点：自动升级=%v，想要 %v", c.mode, c.hour, got, c.want)
		}
		if c.want {
			<-f.restart
			os.Remove(statePath(f.dataDir))
			_ = os.WriteFile(f.exe, []byte("old-binary"), 0o755)
		}
	}

	// 跨主版本不自动升级。
	f.publish("v1.0.0", "new-binary v1.0.0", nil)
	u := f.updater(func(o *Options) { o.Mode = ModeAuto; o.Now = at(5) })
	_ = u.Check(context.Background())
	if u.maybeAuto(context.Background()) {
		t.Error("跨主版本不应该自动升级")
	}

	// 自动升级失败过的版本不再自动装。
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	if err := saveRecord(f.dataDir, &Record{Status: StatusRolledBack, From: "v0.1.0", To: "v0.2.0"}); err != nil {
		t.Fatal(err)
	}
	u = f.updater(func(o *Options) { o.Mode = ModeAuto; o.Now = at(5) })
	_ = u.Check(context.Background())
	if u.maybeAuto(context.Background()) {
		t.Error("回滚过的版本不应该再自动升级")
	}
}

// 凌晨几点按站点时区算，不管服务器的：Docker 容器里一般是 UTC，按它算的话国内的站中午重启升级。
func TestAutoUpgradeZone(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	now := time.Date(2026, 12, 20, 4, 30, 0, 0, time.UTC)
	u := f.updater(func(o *Options) { o.Mode = ModeAuto; o.Now = func() time.Time { return now } })
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		zone string
		hour int // UTC 几点
		want string
	}{
		{"UTC", 4, "v0.2.0"},
		{"Asia/Shanghai", 4, ""},          // 中午 12 点半
		{"Asia/Shanghai", 19, ""},         // 3 点半，还在备份
		{"Asia/Shanghai", 20, "v0.2.0"},   // 4 点半
		{"Asia/Shanghai", 21, "v0.2.0"},   // 5 点半
		{"Asia/Shanghai", 22, ""},         // 6 点半
		{"America/New_York", 4, ""},       // 前一天 23 点半
		{"America/New_York", 9, "v0.2.0"}, // 4 点半
	} {
		z, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		now = time.Date(2026, 12, 20, c.hour, 30, 0, 0, time.UTC)
		u.SetZone(z) // 后台改了时区，不用重启
		if got := u.autoTarget(); got != c.want {
			t.Errorf("%s，UTC %d 点半：要装 %q，应该是 %q", c.zone, c.hour, got, c.want)
		}
	}
}

// 自动升级也先查一次：装以前出了新的，直接装新的。
func TestAutoUpgradeChecksFirst(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		found string           // 白天查到的
		then  func(f *fixture) // 到了凌晨，更新源又变了
		want  string           // 装的是哪个，空着是不装
	}{
		{"没有更新的", "v0.2.0", nil, "v0.2.0"},
		{"又出了一版", "v0.2.0", func(f *fixture) { f.publish("v0.2.1", "new-binary v0.2.1", nil) }, "v0.2.1"},
		{"又出了大版本，等管理员来点", "v0.2.0", func(f *fixture) { f.publish("v1.0.0", "new-binary v1.0.0", nil) }, ""},
		{"查到的撤下来了，换成旧一点的", "v0.2.1", func(f *fixture) { f.publish("v0.2.0", "new-binary v0.2.0", nil) }, "v0.2.0"},
		{"查到的撤下来了，没有新的了", "v0.2.0", func(f *fixture) { f.publish("v0.1.0", "new-binary v0.1.0", nil) }, ""},
		{"新的要先升到这一版", "v0.2.0", func(f *fixture) {
			f.publish("v0.3.0", "new-binary v0.3.0", func(m *Manifest) { m.MinVersion = "v0.2.0" })
		}, "v0.2.0"},
		{"新的自动装失败过", "v0.2.0", func(f *fixture) {
			f.publish("v0.2.1", "new-binary v0.2.1", nil)
			if err := saveRecord(f.dataDir, &Record{Status: StatusRolledBack, From: "v0.1.0", To: "v0.2.1"}); err != nil {
				f.t.Fatal(err)
			}
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.publish(c.found, "new-binary "+c.found, nil)
			u := f.updater(func(o *Options) {
				o.Mode = ModeAuto
				o.Now = func() time.Time { return time.Date(2026, 12, 20, 4, 30, 0, 0, time.Local) }
			})
			if err := u.Check(ctx); err != nil {
				t.Fatal(err)
			}
			if c.then != nil {
				c.then(f)
			}
			if got := u.maybeAuto(ctx); got != (c.want != "") {
				t.Fatalf("自动升级=%v，应该装 %q", got, c.want)
			}
			if c.want == "" {
				if readFile(t, f.exe) != "old-binary" || u.busy.Load() {
					t.Fatal("不该动程序")
				}
				return
			}
			<-f.restart
			if readFile(t, f.exe) != "new-binary "+c.want {
				t.Fatalf("装的是 %s，应该是 %s", readFile(t, f.exe), c.want)
			}
		})
	}

	// 连不上更新源：这一次先不装，也不算失败过；下一次连上了照样装。
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	u := f.updater(func(o *Options) {
		o.Mode = ModeAuto
		o.Now = func() time.Time { return time.Date(2026, 12, 20, 4, 30, 0, 0, time.Local) }
	})
	if err := u.Check(ctx); err != nil {
		t.Fatal(err)
	}
	f.unpublish()
	if u.maybeAuto(ctx) {
		t.Fatal("没查到就不该装")
	}
	if st := u.Status(); st.Progress.Phase != PhaseIdle || !st.Available {
		t.Fatalf("不算失败，查到过的也还在：%+v", st)
	}
	f.publish("v0.2.1", "new-binary v0.2.1", nil)
	if !u.maybeAuto(ctx) {
		t.Fatal("连上了应该装")
	}
	<-f.restart
	if readFile(t, f.exe) != "new-binary v0.2.1" {
		t.Fatalf("装的是 %s", readFile(t, f.exe))
	}
}

func TestExtractBinaryInDirectory(t *testing.T) {
	pkg := tarGz(t, map[string]string{"sunkenstar_0.2.0_linux_amd64/sunkenstar": "bin", "a/b/sunkenstar": "deep"})
	dir := t.TempDir()
	path, err := extractBinary(bytes.NewReader(pkg), dir)
	if err != nil {
		t.Fatal(err)
	}
	if readFile(t, path) != "bin" {
		t.Fatal("取错了文件")
	}
	fi, _ := os.Stat(path)
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("程序文件权限是 %v", fi.Mode().Perm())
	}
	if _, err := extractBinary(bytes.NewReader(tarGz(t, map[string]string{"README.md": "x"})), dir); err == nil {
		t.Error("没有程序文件时应该报错")
	}
}

func TestPruneBackups(t *testing.T) {
	dir := t.TempDir()
	names := []string{
		"pre-upgrade-v0.1.0-20261201-010000.db",
		"pre-upgrade-v0.10.0-20261203-010000.db",
		"pre-upgrade-v0.2.0-20261202-010000.db",
		"pre-upgrade-v0.3.0-20261204-010000.db",
		"pre-upgrade-v0.4.0-20261205-010000.tar.zst", // 用 PostgreSQL 时是备份包
		"manual.db",
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pruneBackups(dir, 3)
	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	got := map[string]bool{}
	for _, l := range left {
		got[filepath.Base(l)] = true
	}
	for _, n := range []string{"pre-upgrade-v0.10.0-20261203-010000.db", "pre-upgrade-v0.3.0-20261204-010000.db", "pre-upgrade-v0.4.0-20261205-010000.tar.zst", "manual.db"} {
		if !got[n] {
			t.Errorf("%s 不该被删", n)
		}
	}
	if len(got) != 4 {
		t.Errorf("剩下 %v", got)
	}
}

// 在后台换方式，不用重启。
func TestSetMode(t *testing.T) {
	f := newFixture(t)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	u := f.updater(func(o *Options) {
		o.Mode = ModeOff
		o.Now = func() time.Time { return time.Date(2026, 12, 20, 4, 30, 0, 0, time.Local) }
	})
	ctx := context.Background()
	if err := u.Check(ctx); !errors.Is(err, ErrDisabled) {
		t.Fatalf("关着：%v", err)
	}
	u.SetMode(ModeNotify)
	if err := u.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if st := u.Status(); !st.Enabled || st.Mode != ModeNotify || st.Block != "update.block.notify" || !u.Available() || u.maybeAuto(context.Background()) {
		t.Fatalf("只提示：%+v", st)
	}
	u.SetMode(ModeOff)
	if st := u.Status(); st.Enabled || u.Available() {
		t.Fatalf("又关掉以后不该再提示：%+v", st)
	}
	u.SetMode(ModeAuto)
	if !u.maybeAuto(context.Background()) {
		t.Fatal("换成自动以后，到了时间该装")
	}
	<-f.restart
}

// 关着的时候后台任务也要活着：在后台打开以后它接着管。
func TestRunSurvivesOff(t *testing.T) {
	f := newFixture(t)
	for name, c := range map[string]struct {
		edit func(*Options)
		ends bool
	}{
		"关掉":  {func(o *Options) { o.Mode = ModeOff }, false},
		"开发版": {func(o *Options) { o.Current = "dev" }, true},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		u := f.updater(c.edit)
		go func() { u.Run(ctx); close(done) }()
		select {
		case <-done:
			if !c.ends {
				t.Errorf("%s：不该退出", name)
			}
		case <-time.After(100 * time.Millisecond):
			if c.ends {
				t.Errorf("%s：没事可做，该退出", name)
			}
		}
		cancel()
		<-done
	}
}

// 看完能不能装、正要开始下载时，后台刚好又查到了另一份：不能照着旧的判断去装新的，要重新看。
func TestClaimRechecks(t *testing.T) {
	f := newFixture(t)
	u := f.updater(nil)
	f.publish("v0.2.0", "new-binary v0.2.0", nil)
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	old := u.known()
	f.publish("v0.4.0", "new-binary v0.4.0", func(m *Manifest) { m.MinVersion = "v0.3.0" })
	if err := u.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := u.take(old); ok || u.Status().Progress.Phase != PhaseIdle {
		t.Fatal("已经不是那一份了还开始装")
	}
	if _, _, err := u.claim(""); !errors.Is(err, ErrBlocked) || u.busy.Load() {
		t.Fatalf("新的现在装不了：%v，占着 %v", err, u.busy.Load())
	}
}
