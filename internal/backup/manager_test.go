package backup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newTestManager(t *testing.T, keep int) (*Manager, *time.Time) {
	t.Helper()
	dsn := sqliteDSN(t)
	fill(t, openSvc(t, "sqlite", dsn))
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.Local)
	m := NewManager(Options{
		Source: Source{Driver: "sqlite", DSN: dsn, Version: "v0.1.0"},
		Dir:    filepath.Join(t.TempDir(), "backups"),
		Keep:   keep,
		Now:    func() time.Time { return now },
	})
	return m, &now
}

func TestManagerBackupAndPrune(t *testing.T) {
	ctx := context.Background()
	m, now := newTestManager(t, 2)
	if files, err := m.Files(); err != nil || len(files) != 0 {
		t.Fatalf("备份目录还不存在时应该是空列表：%v %v", files, err)
	}
	// 在线升级前的备份不归这里清理。
	os.MkdirAll(m.Dir(), 0o700)
	pre := filepath.Join(m.Dir(), "pre-upgrade-v0.1.0-20261218-040000.db")
	os.WriteFile(pre, []byte("x"), 0o600)
	// 修改时间要早于下面的备份，不能用真实时间（真实时间可能比测试里假的"现在"晚）。
	os.Chtimes(pre, now.Add(-30*time.Hour), now.Add(-30*time.Hour))
	os.WriteFile(filepath.Join(m.Dir(), ".tmp-123.tar.zst"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(m.Dir(), "notes.txt"), []byte("x"), 0o600)

	var names []string
	for i := range 3 {
		res, err := m.Backup(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		if res.Rows == 0 || res.Size == 0 || res.Err != "" {
			t.Fatalf("备份结果不对：%+v", res)
		}
		names = append(names, res.File)
		if i == 0 {
			// 同一秒再备份一次：文件名加序号，不覆盖。
			res2, err := m.Backup(ctx, false)
			if err != nil || res2.File == res.File {
				t.Fatalf("同一秒的第二个备份：%v %v", res2, err)
			}
		}
		*now = now.Add(time.Hour)
		// 修改时间决定新旧，测试里手动拉开。
		os.Chtimes(filepath.Join(m.Dir(), res.File), *now, *now)
	}
	files, _ := m.Files()
	var backups, upgrades int
	for _, f := range files {
		switch f.Kind {
		case "backup":
			backups++
		case "upgrade":
			upgrades++
		}
	}
	if backups != 2 || upgrades != 1 || len(files) != 3 {
		t.Fatalf("应该留 2 个备份包和 1 个升级前备份，得到 %+v", files)
	}
	if files[0].Name != names[2] {
		t.Fatalf("列表应该从新到旧：%+v", files)
	}

	// 下载只认列表里的文件名。
	for _, bad := range []string{"", "../sunkenstar.db", "notes.txt", ".tmp-123.tar.zst", "/etc/passwd", "sunkenstar-backup-x.tar.zst"} {
		if _, err := m.Path(bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("Path(%q) 应该是 ErrNotFound，得到 %v", bad, err)
		}
	}
	if p, err := m.Path(names[2]); err != nil || filepath.Dir(p) != m.Dir() {
		t.Fatalf("Path：%v %v", p, err)
	}
	if err := m.Delete(names[2]); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Path(names[2]); !errors.Is(err, ErrNotFound) {
		t.Fatal("删掉以后应该找不到")
	}
}

func TestManagerStartBusy(t *testing.T) {
	m, _ := newTestManager(t, 0)
	if err := m.Start(false); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(false); !errors.Is(err, ErrBusy) {
		t.Fatalf("正在备份时应该是 ErrBusy，得到 %v", err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for m.Status().Running {
		if time.Now().After(deadline) {
			t.Fatal("备份一直没结束")
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := m.Status()
	if st.Last == nil || st.Last.Err != "" || len(st.Files) != 1 {
		t.Fatalf("状态不对：%+v", st)
	}
}

// 关闭论坛时：正在做的备份停下来、不留半截文件；关了以后不再开始新的。
func TestManagerShutdown(t *testing.T) {
	m, _ := newTestManager(t, 0)
	if err := m.Start(false); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.Shutdown(ctx); err != nil {
		t.Fatalf("应该等备份停下来：%v", err)
	}
	if m.Status().Running {
		t.Fatal("Shutdown 返回时备份还在跑")
	}
	left, _ := os.ReadDir(m.Dir())
	for _, e := range left { // 可能赶在取消之前做完了：那就是一份完整的备份
		if _, err := m.Path(e.Name()); err != nil {
			t.Errorf("留下了没写完的 %s", e.Name())
		}
	}
	if err := m.Start(false); !errors.Is(err, ErrBusy) {
		t.Fatalf("关了以后不能再开始：%v", err)
	}
	if _, err := m.Backup(ctx, false); !errors.Is(err, ErrBusy) {
		t.Fatalf("关了以后不能再开始：%v", err)
	}
	if err := m.Shutdown(ctx); err != nil {
		t.Fatalf("再关一次：%v", err)
	}
}

// 正在往对象存储上传时关闭：取消请求，不用等传完；真停不下来的，到时间就不等了。
func TestManagerShutdownCancels(t *testing.T) {
	m, _ := newTestManager(t, 0)
	if !m.claim() {
		t.Fatal("应该能占到")
	}
	stopped := make(chan struct{})
	go func() {
		<-m.base.Done()
		<-stopped
		m.release()
	}()
	short, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := m.Shutdown(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("还没停下来就该等到超时：%v", err)
	}
	close(stopped)
	ctx, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	if err := m.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestManagerAuto(t *testing.T) {
	ctx := context.Background()
	m, now := newTestManager(t, 7)
	if m.maybeAuto(ctx) {
		t.Fatal("10 点不该自动备份")
	}
	*now = time.Date(2026, 12, 20, AutoHour, 5, 0, 0, time.Local)
	if !m.maybeAuto(ctx) {
		t.Fatal("3 点应该自动备份")
	}
	if st := m.Status(); st.Last == nil || !st.Last.Auto {
		t.Fatalf("应该记为自动备份：%+v", st.Last)
	}
	// 文件的修改时间是真实时间，对齐到假时钟。
	files, _ := m.Files()
	os.Chtimes(filepath.Join(m.Dir(), files[0].Name), *now, *now)
	*now = now.Add(30 * time.Minute)
	if m.maybeAuto(ctx) {
		t.Fatal("同一个钟点里重启过，也不该再备份一次")
	}
	*now = now.Add(24 * time.Hour)
	if !m.maybeAuto(ctx) {
		t.Fatal("第二天 3 点应该再备份")
	}
}

// 几点按站点时区算，不管服务器的：Docker 容器里一般是 UTC，北京时间凌晨 3 点是前一天的 19 点。
func TestManagerAutoZone(t *testing.T) {
	ctx := context.Background()
	m, now := newTestManager(t, 7)
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	backed := func() { // 文件的修改时间是真实时间，对齐到假时钟
		t.Helper()
		files, _ := m.Files()
		if len(files) == 0 {
			t.Fatal("没有备份文件")
		}
		os.Chtimes(filepath.Join(m.Dir(), files[0].Name), *now, *now)
	}
	*now = time.Date(2026, 12, 20, 3, 5, 0, 0, time.UTC)
	m.SetZone(shanghai)
	if m.maybeAuto(ctx) {
		t.Fatal("上海是上午 11 点，不该备份")
	}
	m.SetZone(time.UTC)
	if !m.maybeAuto(ctx) {
		t.Fatal("时区改成 UTC 以后就是 3 点，该备份")
	}
	backed()

	// 以前按服务器时间在上午备的，换成站点时区以后，头一个凌晨照样要备。
	m.SetZone(shanghai)
	*now = time.Date(2026, 12, 20, 19, 5, 0, 0, time.UTC)
	if !m.maybeAuto(ctx) {
		t.Fatal("上海是凌晨 3 点，该备份")
	}
	backed()
	*now = now.Add(40 * time.Minute)
	if m.maybeAuto(ctx) {
		t.Fatal("同一个钟点里不该再备份")
	}
}

// 一年里每天都有、也只有一个连着的钟点会备份，换夏令时的那几天也是：芬兰、希腊、埃及那边有一天没有 3 点或者有两个。
func TestAutoTimeEveryDay(t *testing.T) {
	for _, name := range []string{"UTC", "Asia/Shanghai", "Asia/Kathmandu", "Europe/Helsinki", "Europe/Athens", "Europe/Berlin", "Africa/Cairo", "America/New_York", "America/St_Johns", "Australia/Lord_Howe", "Pacific/Auckland"} {
		loc, err := time.LoadLocation(name)
		if err != nil {
			t.Fatal(err)
		}
		at, end := time.Date(2026, 1, 1, 0, 0, 0, 0, loc), time.Date(2027, 1, 1, 0, 0, 0, 0, loc)
		const step = 10 * time.Minute // Run 多久看一次
		var starts []time.Time
		on, length := false, 0
		for ; at.Before(end); at = at.Add(step) {
			is := autoTime(at)
			if is && !on {
				starts, length = append(starts, at), 0
			}
			if is {
				length++
				if h := at.Hour(); h < AutoHour-1 || h > AutoHour+1 {
					t.Errorf("%s：%s 不该备份", name, at)
				}
			}
			if on && !is && length != int(time.Hour/step) {
				t.Errorf("%s：%s 那天的钟点有 %d 个十分钟", name, starts[len(starts)-1], length)
			}
			on = is
		}
		if len(starts) != 365 {
			t.Errorf("%s：一年里备份 %d 次", name, len(starts))
		}
		for i := 1; i < len(starts); i++ {
			if gap := starts[i].Sub(starts[i-1]); gap < 22*time.Hour || gap > 26*time.Hour || gap < autoGap {
				t.Errorf("%s：%s 离上一次 %v", name, starts[i], gap)
			}
		}
	}
}

func TestManagerToken(t *testing.T) {
	ctx := context.Background()
	m, now := newTestManager(t, 0)
	if _, err := m.Export(ctx, "", &bytes.Buffer{}); !errors.Is(err, ErrBadToken) {
		t.Fatalf("没有令牌时：%v", err)
	}
	old, _ := m.NewToken()
	token, exp := m.NewToken()
	if token == old || len(token) < 40 || !exp.Equal(now.Add(TokenTTL)) {
		t.Fatalf("令牌不对：%q %v", token, exp)
	}
	if st := m.Status(); !st.TokenExpires.Equal(exp) {
		t.Fatalf("状态里应该有令牌的过期时间：%v", st.TokenExpires)
	}
	if _, err := m.Export(ctx, old, &bytes.Buffer{}); !errors.Is(err, ErrBadToken) {
		t.Fatal("生成新令牌以后旧令牌应该作废")
	}
	if _, err := m.Export(ctx, token+"x", &bytes.Buffer{}); !errors.Is(err, ErrBadToken) {
		t.Fatal("错的令牌应该被拒绝")
	}

	var buf bytes.Buffer
	man, err := m.Export(ctx, token, &buf)
	if err != nil || man.TotalRows() == 0 {
		t.Fatalf("导出：%v", err)
	}
	if _, err := Restore(ctx, "sqlite", sqliteDSN(t), &buf, RestoreOptions{}); err != nil {
		t.Fatalf("拉到的数据应该能恢复：%v", err)
	}
	if _, err := m.Export(ctx, token, &bytes.Buffer{}); !errors.Is(err, ErrBadToken) {
		t.Fatal("完整拉取一次以后令牌应该作废")
	}
	if st := m.Status(); !st.TokenExpires.IsZero() {
		t.Fatal("作废以后状态里不该再有令牌")
	}

	token, _ = m.NewToken()
	*now = now.Add(TokenTTL + time.Second)
	if _, err := m.Export(ctx, token, &bytes.Buffer{}); !errors.Is(err, ErrBadToken) {
		t.Fatal("过期的令牌应该被拒绝")
	}
	// CheckToken 只看不作废；UseToken 用一次就作废。
	token, _ = m.NewToken()
	if m.CheckToken(token+"x") == nil || m.CheckToken(token) != nil || m.CheckToken(token) != nil {
		t.Fatal("CheckToken 不对")
	}
	// 同步密钥来拉快照时也占着位置：同一时间只有一个导出。
	end, err := m.BeginSyncExport()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.BeginSyncExport(); !errors.Is(err, ErrBusy) {
		t.Fatalf("两个同步导出：%v", err)
	}
	if _, err := m.BeginExport(token); !errors.Is(err, ErrBusy) {
		t.Fatalf("同步导出时用令牌导出：%v", err)
	}
	end()
	if err := m.UseToken(token); err != nil {
		t.Fatal(err)
	}
	if m.CheckToken(token) == nil {
		t.Fatal("UseToken 以后令牌应该作废")
	}

	token, _ = m.NewToken()
	m.CancelToken()
	if _, err := m.Export(ctx, token, &bytes.Buffer{}); !errors.Is(err, ErrBadToken) {
		t.Fatal("取消以后令牌应该作废")
	}
	// 迁移导出的快照放在备份目录里，导出完要删掉。
	left, _ := os.ReadDir(m.Dir())
	for _, e := range left {
		t.Errorf("备份目录里留下了 %s", e.Name())
	}
}
