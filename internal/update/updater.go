package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"sunkenstar/internal/say"
)

// 升级模式（SUNKENSTAR_UPDATE）。
const (
	ModeManual = "manual" // 默认：定时检查，管理员在后台点"升级"
	ModeAuto   = "auto"   // 再加上：服务器时间凌晨 4 点到 6 点自动安装同一主版本内的新版本
	ModeNotify = "notify" // 只提示有新版本，不在线安装（Docker 镜像默认用这个）
	ModeOff    = "off"    // 不检查
)

// Modes 是所有可选的模式。
var Modes = []string{ModeManual, ModeAuto, ModeNotify, ModeOff}

// ValidMode 判断模式名是否有效。
func ValidMode(m string) bool { return slices.Contains(Modes, m) }

const (
	checkInterval = 12 * time.Hour
	maxManifest   = 1 << 20
	maxSignature  = 4 << 10
	autoFrom      = 4 // 自动升级的时间窗口：服务器本地时间 [4, 6) 点
	autoTo        = 6
)

var (
	ErrDisabled = say.New("没有启用在线升级")
	ErrNoUpdate = say.New("已经是最新版本")
	ErrBusy     = say.New("正在升级，请稍等")
	ErrBlocked  = say.New("这种部署方式不能在线安装")
)

// Options 是 Updater 的设置。
type Options struct {
	Mode      string // 留空等于 manual
	Feed      string // 更新清单的地址（latest.json），签名在同一地址加 .sig
	Token     string // 更新源是私有仓库时用的访问令牌，只发给和清单同一个主机的请求
	PublicKey string // 验证签名用的公钥（base64）
	Current   string // 当前版本
	DataDir   string

	// Backup 把数据库备份到 dest。为 nil 时不备份。
	Backup func(ctx context.Context, dest string) error
	// BackupExt 是备份文件的扩展名，默认 .db（SQLite 的 VACUUM INTO）。
	BackupExt string
	// OnRestart 在新程序换好以后调用，参数是程序文件路径。为 nil 时不重启（命令行升级）。
	OnRestart func(exe string)
	Log       *slog.Logger
	Client    *http.Client

	// 下面几项留空时用默认值，测试里可以替换。
	Exe       string                                               // 程序文件路径
	Container func() bool                                          // 是否在容器里运行
	SelfTest  func(ctx context.Context, bin, version string) error // 运行新程序确认它能用
	Now       func() time.Time
}

// Phase 是升级进行到哪一步。
type Phase string

const (
	PhaseIdle        Phase = ""
	PhaseDownloading Phase = "downloading"
	PhaseVerifying   Phase = "verifying"
	PhaseBackingUp   Phase = "backup"
	PhaseInstalling  Phase = "installing"
	PhaseRestarting  Phase = "restarting"
	PhaseInstalled   Phase = "installed" // 换好了，等手动重启（命令行升级）
	PhaseFailed      Phase = "failed"
)

// Progress 是正在进行（或刚结束）的升级的进度。
type Progress struct {
	Phase   Phase
	Target  string
	Done    int64
	Total   int64
	Err     string
	Started time.Time
}

// Running 表示升级正在进行。
func (p Progress) Running() bool {
	switch p.Phase {
	case PhaseDownloading, PhaseVerifying, PhaseBackingUp, PhaseInstalling, PhaseRestarting:
		return true
	}
	return false
}

// Percent 是下载进度，0 到 100。
func (p Progress) Percent() int {
	if p.Total <= 0 {
		return 0
	}
	return int(min(p.Done*100/p.Total, 100))
}

// Status 是给后台页面和命令行看的升级状态。
type Status struct {
	Mode    string
	Current string
	Exe     string

	Enabled  bool   // 会检查更新
	Disabled string // 不检查的原因（文案键）

	Latest    *Manifest // 最近一次检查到的版本
	Available bool      // Latest 比当前版本新
	CheckedAt time.Time
	CheckErr  string

	CanApply bool   // 可以在线安装 Latest
	Block    string // 不能在线安装的原因（文案键）
	BlockArg string // 原因里要填的值（目录、版本号等）

	Progress Progress
	Last     *Record // 最近一次升级的记录
}

// Updater 负责检查和安装新版本。
type Updater struct {
	opt    Options
	exe    string
	exeErr error
	busy   atomic.Bool

	mu        sync.Mutex
	latest    *Manifest
	checkedAt time.Time
	checkErr  string
	prog      Progress
}

// New 创建 Updater。
func New(opt Options) *Updater {
	if opt.Mode == "" {
		opt.Mode = ModeManual
	}
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	if opt.Client == nil {
		opt.Client = &http.Client{CheckRedirect: checkRedirect}
	}
	if opt.Container == nil {
		opt.Container = inContainer
	}
	if opt.SelfTest == nil {
		opt.SelfTest = runVersion
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	// 记录和页面上显示的备份位置用绝对路径，看得明白。
	if abs, err := filepath.Abs(opt.DataDir); err == nil && opt.DataDir != "" {
		opt.DataDir = abs
	}
	u := &Updater{opt: opt, exe: opt.Exe}
	if u.exe == "" {
		u.exe, u.exeErr = executable()
	}
	return u
}

// SetMode 换在线升级的方式（后台改了设置），马上生效。
func (u *Updater) SetMode(mode string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.opt.Mode = mode
}

func (u *Updater) mode() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.opt.Mode
}

// Available 表示检查到了比当前版本新的版本（给导航栏的小红点用，不碰磁盘）。
func (u *Updater) Available() bool {
	if u == nil {
		return false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.opt.Mode != ModeOff && u.latest != nil && Newer(u.latest.Version, u.opt.Current)
}

// Status 返回当前的升级状态。
func (u *Updater) Status() Status {
	u.mu.Lock()
	st := Status{
		Mode:      u.opt.Mode,
		Current:   u.opt.Current,
		Exe:       u.exe,
		Latest:    u.latest,
		CheckedAt: u.checkedAt,
		CheckErr:  u.checkErr,
		Progress:  u.prog,
	}
	u.mu.Unlock()
	if c := Canon(st.Current); c != "" {
		st.Current = c
	}
	st.Disabled = u.disabledReason()
	st.Enabled = st.Disabled == ""
	st.Available = st.Latest != nil && Newer(st.Latest.Version, u.opt.Current)
	if st.Enabled {
		st.Block, st.BlockArg = u.blockReason(st.Latest)
		st.CanApply = st.Block == ""
	}
	st.Last, _ = LoadRecord(u.opt.DataDir)
	return st
}

// offMode 是关掉了在线升级时的说明，后台能再打开。
const offMode = "update.off.mode"

func (u *Updater) disabledReason() string {
	switch {
	case u.mode() == ModeOff:
		return offMode
	case Canon(u.opt.Current) == "":
		return "update.off.dev"
	case u.opt.PublicKey == "":
		return "update.off.nokey"
	case u.opt.Feed == "":
		return "update.off.nofeed"
	}
	return ""
}

func (u *Updater) blockReason(m *Manifest) (key, arg string) {
	switch {
	case u.opt.Container():
		return "update.block.container", ""
	case u.mode() == ModeNotify:
		return "update.block.notify", ""
	case u.exeErr != nil:
		return "update.block.exe", u.exeErr.Error()
	case !dirWritable(filepath.Dir(u.exe)):
		return "update.block.readonly", filepath.Dir(u.exe)
	}
	if m != nil {
		if _, ok := m.Assets[Platform()]; !ok {
			return "update.block.platform", Platform()
		}
		if m.MinVersion != "" && Newer(m.MinVersion, u.opt.Current) {
			return "update.block.minver", Canon(m.MinVersion)
		}
	}
	return "", ""
}

// Check 从更新源取最新的清单并验证签名。结果保存在 Status 里。
func (u *Updater) Check(ctx context.Context) error {
	if u.disabledReason() != "" {
		return ErrDisabled
	}
	m, err := u.fetch(ctx)
	u.mu.Lock()
	u.checkedAt = u.opt.Now()
	if err != nil {
		u.checkErr = err.Error()
	} else {
		u.latest, u.checkErr = m, ""
	}
	u.mu.Unlock()
	if err == nil && Newer(m.Version, u.opt.Current) {
		u.opt.Log.Info("发现新版本", "current", u.opt.Current, "latest", m.Version)
	}
	return err
}

func (u *Updater) fetch(ctx context.Context) (*Manifest, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	feed := u.feedURL()
	data, err := u.getBytes(ctx, feed, maxManifest)
	if err != nil {
		return nil, err
	}
	// 签名和清单放在一起，只在路径后面加 .sig，? 后面的参数照旧带着：有的私有源把令牌写在参数里。
	// （只签了清单这一个地址的预签名链接用不了，那种链接去掉参数也一样拿不到签名。）
	sigURL := *feed
	sigURL.Path += ".sig"
	sigURL.RawPath = ""
	sig, err := u.getBytes(ctx, &sigURL, maxSignature)
	if err != nil {
		return nil, err
	}
	if err := Verify(u.opt.PublicKey, data, string(sig)); err != nil {
		return nil, err
	}
	return ParseManifest(data)
}

func (u *Updater) feedURL() *url.URL {
	f, err := url.Parse(u.opt.Feed)
	if err != nil {
		return &url.URL{}
	}
	return f
}

func (u *Updater) getBytes(ctx context.Context, target *url.URL, limit int64) ([]byte, error) {
	resp, err := u.get(ctx, target)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, say.Errorf("读取 %s 失败：%w", shortURL(target), err)
	}
	if int64(len(data)) > limit {
		return nil, say.Errorf("%s 太大了", shortURL(target))
	}
	return data, nil
}

func (u *Updater) get(ctx context.Context, target *url.URL) (*http.Response, error) {
	if err := checkURL(target); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "SunkenStar/"+u.opt.Current)
	// 令牌只发给更新源所在的主机。跳转到别的主机时 Go 会自动去掉 Authorization。
	if u.opt.Token != "" && target.Host == u.feedURL().Host {
		req.Header.Set("Authorization", "Bearer "+u.opt.Token)
	}
	resp, err := u.opt.Client.Do(req)
	if err != nil {
		return nil, say.Errorf("连接更新源失败：%w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, say.Errorf("请求 %s 失败：HTTP %d", shortURL(target), resp.StatusCode)
	}
	return resp, nil
}

// Start 在后台开始升级到最近一次检查到的新版本。进度用 Status 查看。
func (u *Updater) Start() error {
	m, err := u.claim()
	if err != nil {
		return err
	}
	go func() { _ = u.install(context.Background(), m) }()
	return nil
}

// Install 在当前协程里升级（命令行用）。
func (u *Updater) Install(ctx context.Context) error {
	m, err := u.claim()
	if err != nil {
		return err
	}
	return u.install(ctx, m)
}

// claim 检查能不能升级，能的话占住"正在升级"的标记。
func (u *Updater) claim() (*Manifest, error) {
	st := u.Status()
	switch {
	case !st.Enabled:
		return nil, ErrDisabled
	case !st.Available:
		return nil, ErrNoUpdate
	case !st.CanApply:
		return nil, ErrBlocked
	}
	if !u.busy.CompareAndSwap(false, true) {
		return nil, ErrBusy
	}
	// 在返回之前就把进度设好：后台页面拿到的第一份状态必须已经是"正在升级"，它才会开始轮询。
	u.mu.Lock()
	u.prog = Progress{Phase: PhaseDownloading, Target: st.Latest.Version, Total: st.Latest.Assets[Platform()].Size, Started: u.opt.Now()}
	u.mu.Unlock()
	return st.Latest, nil
}

func (u *Updater) setPhase(p Phase) {
	u.mu.Lock()
	u.prog.Phase = p
	u.mu.Unlock()
}

// install 下载、校验、自检、备份、替换程序文件，最后请求重启。
func (u *Updater) install(ctx context.Context, m *Manifest) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	asset := m.Assets[Platform()]
	u.opt.Log.Info("开始在线升级", "from", u.opt.Current, "to", m.Version)

	defer func() {
		if err != nil {
			u.opt.Log.Error("在线升级失败", "to", m.Version, "err", err)
			u.mu.Lock()
			u.prog.Phase, u.prog.Err = PhaseFailed, err.Error()
			u.mu.Unlock()
			u.busy.Store(false)
		}
	}()

	work := filepath.Join(u.opt.DataDir, "upgrade")
	if err := os.MkdirAll(work, 0o750); err != nil {
		return err
	}
	matchOwner(work, u.opt.DataDir)

	pkg, err := u.download(ctx, work, asset)
	if err != nil {
		return err
	}
	u.setPhase(PhaseVerifying)
	bin, err := extractBinary(pkg, filepath.Dir(u.exe))
	// 安装包用完马上删：请求重启以后进程随时会被替换，等不到 defer。
	pkg.Close()
	os.Remove(pkg.Name())
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.Remove(bin)
		}
	}()
	matchOwner(bin, u.exe)
	if err := u.opt.SelfTest(ctx, bin, m.Version); err != nil {
		return err
	}

	u.setPhase(PhaseBackingUp)
	backup, err := u.backup(ctx)
	if err != nil {
		return err
	}

	u.setPhase(PhaseInstalling)
	old := u.exe + ".old"
	if err := replaceExe(u.exe, bin, old); err != nil {
		return err
	}
	rec := &Record{
		Status: StatusPending, From: Canon(u.opt.Current), To: Canon(m.Version),
		Exe: u.exe, Old: old, Backup: backup, Started: u.opt.Now().UTC(),
	}
	if err := saveRecord(u.opt.DataDir, rec); err != nil {
		// 没有记录，新版本启动失败时就没法自动换回来，所以放弃这次升级。
		_ = os.Rename(old, u.exe)
		return say.Errorf("写升级记录失败：%w", err)
	}
	u.opt.Log.Info("新版本已换好", "to", m.Version, "backup", backup)

	if u.opt.OnRestart == nil {
		u.setPhase(PhaseInstalled)
		u.busy.Store(false)
		return nil
	}
	// 保持"正在升级"的标记，进程马上就会被新程序替换。
	u.setPhase(PhaseRestarting)
	u.opt.OnRestart(u.exe)
	return nil
}

// backup 在升级前备份数据库，返回备份文件路径；不需要备份时返回空串。
func (u *Updater) backup(ctx context.Context) (string, error) {
	if u.opt.Backup == nil {
		return "", nil
	}
	dir := filepath.Join(u.opt.DataDir, "backups")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	matchOwner(dir, u.opt.DataDir)
	from := Canon(u.opt.Current)
	ext := u.opt.BackupExt
	if ext == "" {
		ext = ".db"
	}
	dest := filepath.Join(dir, fmt.Sprintf("pre-upgrade-%s-%s%s", from, u.opt.Now().UTC().Format("20060102-150405"), ext))
	if err := u.opt.Backup(ctx, dest); err != nil {
		os.Remove(dest)
		return "", say.Errorf("升级前备份数据库失败：%w", err)
	}
	matchOwner(dest, u.opt.DataDir)
	pruneBackups(dir, keepBackups)
	return dest, nil
}

// Run 是后台任务：启动后过几分钟检查一次，之后每 12 小时检查一次；
// auto 模式下每 10 分钟看一下是否到了自动升级的时间。ctx 取消时退出。
func (u *Updater) Run(ctx context.Context) {
	if why := u.disabledReason(); why != "" && why != offMode { // 这几种改设置也打不开
		return
	}
	first := time.NewTimer(time.Minute + rand.N(4*time.Minute))
	defer first.Stop()
	auto := time.NewTicker(10 * time.Minute)
	defer auto.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first.C:
			if err := u.Check(ctx); err != nil && ctx.Err() == nil && !errors.Is(err, ErrDisabled) {
				u.opt.Log.Warn("检查更新失败", "err", err)
			}
			first.Reset(checkInterval)
		case <-auto.C:
			u.maybeAuto()
		}
	}
}

// maybeAuto 在自动升级的时间窗口里安装同一主版本内的新版本。
// 某个版本自动升级失败过一次，就不再自动装它，等管理员来看。
func (u *Updater) maybeAuto() bool {
	if u.mode() != ModeAuto {
		return false
	}
	if h := u.opt.Now().Hour(); h < autoFrom || h >= autoTo {
		return false
	}
	st := u.Status()
	if !st.Available || !st.CanApply || st.Progress.Running() || !SameMajor(st.Latest.Version, u.opt.Current) {
		return false
	}
	target := Canon(st.Latest.Version)
	if st.Progress.Phase == PhaseFailed && Canon(st.Progress.Target) == target {
		return false
	}
	if st.Last != nil && st.Last.Status != StatusDone && Canon(st.Last.To) == target {
		return false
	}
	u.opt.Log.Info("自动升级", "to", target)
	if err := u.Start(); err != nil {
		u.opt.Log.Warn("自动升级没有开始", "err", err)
		return false
	}
	return true
}

// ---- 小工具 ----

func executable() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// inContainer 判断是否在 Docker / Podman 容器里。容器里的程序文件会随镜像更新，不在原地替换。
func inContainer() bool {
	for _, p := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// dirWritable 在目录里试着建一个文件，看能不能替换程序文件。
// 只看权限位不够：systemd 的 ProtectSystem、只读挂载都会让目录写不进去。
func dirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".sunkenstar-probe-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

// checkURL 只允许 HTTPS；本机地址可以用 HTTP，方便测试。
func checkURL(u *url.URL) error {
	switch {
	case u.Scheme == "https" && u.Host != "":
		return nil
	case u.Scheme == "http" && isLoopback(u.Hostname()):
		return nil
	}
	return say.Errorf("更新地址必须用 HTTPS：%s", shortURL(u))
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return say.New("跳转次数太多")
	}
	return checkURL(req.URL)
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// shortURL 用在错误信息里：只要主机和路径，不带查询参数（里面可能有签名之类的东西）。
func shortURL(u *url.URL) string {
	if u.Host == "" {
		return u.Path
	}
	return u.Scheme + "://" + u.Host + u.Path
}
