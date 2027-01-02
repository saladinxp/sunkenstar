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
	ModeAuto   = "auto"   // 再加上：站点时区的凌晨 4 点到 6 点自动安装同一主版本内的新版本
	ModeNotify = "notify" // 只提示有新版本，不在线安装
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
	autoFrom      = 4 // 自动升级的时间窗口：站点时区的 [4, 6) 点
	autoTo        = 6

	// 下载、校验、试运行加起来最多多久。备份不算在里面：上亿层楼要几十分钟到几小时，时限写死了，大站就永远升不了级。
	prepareLimit = 20 * time.Minute
	// 备份停住不动多久才放弃。不管总共多久，只看备份文件还在不在变大。
	backupStall = 30 * time.Minute
	backupTick  = 2 * time.Second
)

var (
	ErrDisabled = say.New("没有启用在线升级")
	ErrNoUpdate = say.New("已经是最新版本")
	ErrBusy     = say.New("正在升级，请稍等")
	ErrBlocked  = say.New("这种部署方式不能在线安装")
	// ErrChanged 是点升级时又查了一次，查到的不能直接当成他点的那个装，要管理员看过再点。
	ErrChanged = say.New("最新版本和刚才看到的不一样，请看过再升级")

	errStalled = say.New("备份停在那里半个小时没动，已经放弃。看看硬盘是不是满了、数据库还连不连得上")
)

// Options 是 Updater 的设置。
type Options struct {
	Mode      string // 留空等于 manual
	Feed      string // 更新清单的地址（latest.json），签名在同一地址加 .sig
	Token     string // 更新源是私有仓库时用的访问令牌，只发给和清单同一个主机的请求
	PublicKey string // 验证签名用的公钥（base64）
	Current   string // 当前版本
	DataDir   string

	// Backup 把数据库备份到 dest，要一边备份一边往 dest 里写：它不再变大，就当成卡住了。为 nil 时不备份。
	Backup func(ctx context.Context, dest string) error
	// NoBackup 是站长自己另有备份（云数据库的快照、PostgreSQL 的增量备份），升级前不用再整个备份一遍。
	NoBackup bool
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
	Stall     time.Duration // 备份停住多久算卡住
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
// 下载时 Done 是下载了多少，Total 是一共多少；备份时 Done 是备份文件现在多大，一共多大不知道，Total 是 0。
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
	Image   string // 在容器里时，镜像里那份程序是哪一版；和 Current 不一样就是在后台升级过

	NoBackup bool // 升级前不备份数据库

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

	container bool   // 在容器里：新版本放在数据目录里，见 image.go
	restart   string // 换好以后从哪个程序重新启动，容器里是镜像里那份
	image     string // 镜像里是哪一版

	mu        sync.Mutex
	zone      *time.Location // 站点时区，见 SetZone；没设过用服务器的
	latest    *Manifest
	signed    [2][]byte // latest 的原文和签名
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
		opt.Container = InContainer
	}
	if opt.SelfTest == nil {
		opt.SelfTest = runVersion
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if opt.Stall == 0 {
		opt.Stall = backupStall
	}
	// 记录和页面上显示的备份位置用绝对路径，看得明白。
	if abs, err := filepath.Abs(opt.DataDir); err == nil && opt.DataDir != "" {
		opt.DataDir = abs
	}
	u := &Updater{opt: opt, exe: opt.Exe}
	if u.exe == "" {
		u.exe, u.exeErr = executable()
	}
	u.restart, u.container = u.exe, opt.Container()
	if u.container {
		u.image = Canon(opt.Current)
		if inApp(opt.DataDir, u.exe) {
			u.restart = imageOf(opt.DataDir, u.exe)
			if v := Canon(os.Getenv(envImageVer)); v != "" {
				u.image = v
			}
		}
	}
	return u
}

// SetMode 换在线升级的方式（后台改了设置），马上生效。
func (u *Updater) SetMode(mode string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.opt.Mode = mode
}

// SetBackup 换升级前备不备份（后台改了设置），马上生效。
func (u *Updater) SetBackup(on bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.opt.NoBackup = !on
}

// SetZone 设站点时区，自动升级在凌晨几点按它算。后台改了时区再调一次，马上生效。没设过用服务器的。
func (u *Updater) SetZone(z *time.Location) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.zone = z
}

// LocalNow 是现在，按站点时区。
func (u *Updater) LocalNow() time.Time {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.zone == nil {
		return u.opt.Now()
	}
	return u.opt.Now().In(u.zone)
}

func (u *Updater) backsUp() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.opt.Backup != nil && !u.opt.NoBackup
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
		NoBackup:  u.opt.NoBackup,
		Current:   u.opt.Current,
		Exe:       u.exe,
		Image:     u.image,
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
	case u.mode() == ModeNotify:
		return "update.block.notify", ""
	case u.container:
		if !dirWritable(u.opt.DataDir) {
			return "update.block.data", u.opt.DataDir
		}
		if noExec(u.opt.DataDir) {
			return "update.block.noexec", u.opt.DataDir
		}
	case u.exeErr != nil:
		return "update.block.exe", u.exeErr.Error()
	case !dirWritable(filepath.Dir(u.exe)):
		return "update.block.readonly", filepath.Dir(u.exe)
	}
	if m != nil {
		a, ok := m.Assets[Platform()]
		if !ok {
			return "update.block.platform", Platform()
		}
		if u.container && a.BinSHA256 == "" {
			return "update.block.container", ""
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
	m, signed, err := u.fetch(ctx)
	u.checked(m, signed, err)
	return err
}

// checked 记下查到了什么，查不到就记下为什么。
func (u *Updater) checked(m *Manifest, signed [2][]byte, err error) {
	u.mu.Lock()
	u.checkedAt = u.opt.Now()
	if err != nil {
		u.checkErr = err.Error()
	} else {
		u.latest, u.signed, u.checkErr = m, signed, ""
	}
	u.mu.Unlock()
	if err == nil && Newer(m.Version, u.opt.Current) {
		u.opt.Log.Info("发现新版本", "current", u.opt.Current, "latest", m.Version)
	}
}

func (u *Updater) fetch(ctx context.Context) (m *Manifest, signed [2][]byte, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	feed := u.feedURL()
	data, err := u.getBytes(ctx, feed, maxManifest)
	if err != nil {
		return nil, signed, err
	}
	// 签名和清单放在一起，只在路径后面加 .sig，? 后面的参数照旧带着：有的私有源把令牌写在参数里。
	// （只签了清单这一个地址的预签名链接用不了，那种链接去掉参数也一样拿不到签名。）
	sigURL := *feed
	sigURL.Path += ".sig"
	sigURL.RawPath = ""
	sig, err := u.getBytes(ctx, &sigURL, maxSignature)
	if err != nil {
		return nil, signed, err
	}
	if err := Verify(u.opt.PublicKey, data, string(sig)); err != nil {
		return nil, signed, err
	}
	m, err = ParseManifest(data)
	return m, [2][]byte{data, sig}, err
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

// Upgrade 是管理员点了"升级到 seen"：先查一次，有更新的就直接装最新的，不用升完再升一次。
//
//   - 查不到（连不上更新源）：照已经查到的装，不因为网络慢就升不了。
//   - 最新的这会儿装不了（比如要先升到中间某一版），而已经查到的装得了：装已经查到的。
//   - 最新的和 seen 不是同一个大版本，或者比 seen 还旧（seen 撤下来了）：不装，返回 ErrChanged，让管理员看过再点。
//
// seen 是页面上写的版本，空着就当成已经查到的那个。
func (u *Updater) Upgrade(ctx context.Context, seen string) error {
	if u.disabledReason() != "" {
		return ErrDisabled
	}
	if u.busy.Load() {
		return ErrBusy
	}
	known := u.known()
	if seen = Canon(seen); seen == "" {
		if known == nil {
			return ErrNoUpdate
		}
		seen = known.Version
	}
	if err := u.recheck(ctx); err != nil && known != nil {
		u.opt.Log.Warn("升级以前没查到有没有更新的，照已经查到的装", "to", known.Version, "err", err)
	}
	return u.start(seen)
}

// recheck 是装以前再查一次。和 Check 不一样的是，已经查到的那个还装得了时不轻易丢掉：
// 这次没查到、或者最新的现在还装不了（要先升到中间某一版），都留着它。
func (u *Updater) recheck(ctx context.Context) error {
	known := u.known()
	m, signed, err := u.fetch(ctx)
	switch {
	case err != nil && known != nil:
	case err == nil && known != nil && Newer(m.Version, known.Version) && !u.installable(m) && u.installable(known):
		u.opt.Log.Info("最新的版本现在还装不了，先装已经查到的", "latest", m.Version, "to", known.Version)
	default:
		u.checked(m, signed, err)
	}
	return err
}

func (u *Updater) known() *Manifest {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.latest
}

func (u *Updater) installable(m *Manifest) bool {
	why, _ := u.blockReason(m)
	return why == ""
}

// Start 在后台开始升级到最近一次检查到的新版本。进度用 Status 查看。
func (u *Updater) Start() error { return u.start("") }

func (u *Updater) start(seen string) error {
	m, signed, err := u.claim(seen)
	if err != nil {
		return err
	}
	go func() { _ = u.install(context.Background(), m, signed) }()
	return nil
}

// Install 在当前协程里升级（命令行用）。
func (u *Updater) Install(ctx context.Context) error {
	m, signed, err := u.claim("")
	if err != nil {
		return err
	}
	return u.install(ctx, m, signed)
}

// claim 检查能不能升级，能的话占住"正在升级"的标记。signed 是清单的原文和签名。
// seen 是管理员点的版本，要装的不能当成它就返回 ErrChanged；空着不管这个。
func (u *Updater) claim(seen string) (m *Manifest, signed [2][]byte, err error) {
	if !u.busy.CompareAndSwap(false, true) {
		return nil, signed, ErrBusy
	}
	defer func() {
		if err != nil {
			u.busy.Store(false)
		}
	}()
	for {
		st := u.Status()
		switch {
		case !st.Enabled:
			return nil, signed, ErrDisabled
		case !st.Available:
			return nil, signed, ErrNoUpdate
		case !st.CanApply:
			return nil, signed, ErrBlocked
		case seen != "" && (Newer(seen, st.Latest.Version) || !SameMajor(seen, st.Latest.Version)):
			return nil, signed, ErrChanged
		}
		if signed, ok := u.take(st.Latest); ok {
			return st.Latest, signed, nil
		}
	}
}

// take 在最近查到的还是 m 时把进度设成开始下载，返回它的原文和签名。刚好又检查了一次、换成别的了就返回 false，
// 新的那个能不能装要重新看。在 claim 返回之前就设好：后台页面拿到的第一份状态必须已经是"正在升级"，它才会开始轮询。
func (u *Updater) take(m *Manifest) (signed [2][]byte, ok bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.latest != m {
		return signed, false
	}
	u.prog = Progress{Phase: PhaseDownloading, Target: m.Version, Total: m.Assets[Platform()].Size, Started: u.opt.Now()}
	return u.signed, true
}

func (u *Updater) setPhase(p Phase) {
	u.mu.Lock()
	u.prog.Phase = p
	if p == PhaseBackingUp {
		u.prog.Done, u.prog.Total = 0, 0
	}
	u.mu.Unlock()
}

// install 下载、校验、自检、备份、替换程序文件，最后请求重启。
func (u *Updater) install(ctx context.Context, m *Manifest, signed [2][]byte) (err error) {
	prep, cancel := context.WithTimeout(ctx, prepareLimit)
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

	pkg, err := u.download(prep, work, asset)
	if err != nil {
		return err
	}
	u.setPhase(PhaseVerifying)
	dir, owner := filepath.Dir(u.exe), u.exe
	if u.container { // 先放进数据目录里的一个临时目录，都验过了再改成正式的名字
		owner = u.opt.DataDir
		if err = os.MkdirAll(appDir(u.opt.DataDir), 0o750); err == nil {
			matchOwner(appDir(u.opt.DataDir), owner)
			dir, err = os.MkdirTemp(appDir(u.opt.DataDir), ".new-*")
		}
		defer func() {
			if err != nil {
				os.RemoveAll(dir)
			}
		}()
	}
	var bin string
	if err == nil {
		bin, err = extractBinary(pkg, dir)
	}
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
	matchOwner(bin, owner)
	if u.container {
		matchOwner(dir, owner)
		if err := checkBinary(bin, asset); err != nil {
			return err
		}
	}
	if err := u.opt.SelfTest(prep, bin, m.Version); err != nil {
		return err
	}

	backup := ""
	if u.backsUp() {
		u.setPhase(PhaseBackingUp)
		if backup, err = u.BackupFrom(ctx, Canon(u.opt.Current)); err != nil {
			return err
		}
	} else {
		u.opt.Log.Info("设置的是升级前不备份数据库")
	}

	u.setPhase(PhaseInstalling)
	rec := &Record{
		Status: StatusPending, From: Canon(u.opt.Current), To: Canon(m.Version),
		Exe: u.exe, Backup: backup, Started: u.opt.Now().UTC(),
	}
	if u.container {
		rec.App, rec.Exe = true, appExe(u.opt.DataDir, rec.To)
		if err := os.Rename(bin, filepath.Join(dir, binaryName)); err != nil {
			return err
		}
		if err := putApp(u.opt.DataDir, dir, rec.To, signed[0], signed[1]); err != nil {
			return say.Errorf("把新版本放进数据目录失败：%w", err)
		}
	} else {
		rec.Old = u.exe + ".old"
		if err := replaceExe(u.exe, bin, rec.Old); err != nil {
			return err
		}
	}
	if err := saveRecord(u.opt.DataDir, rec); err != nil {
		// 没有记录，新版本启动失败时就没法自动换回来，所以放弃这次升级。
		if u.container {
			_ = dropApp(u.opt.DataDir, rec.To)
		} else {
			_ = os.Rename(rec.Old, u.exe)
		}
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
	u.opt.OnRestart(u.restart)
	return nil
}

// BackupFrom 备份数据库，返回备份文件路径；不需要备份时返回空串。文件名里写着是 from 这一版留下的。
// 不是在线升级、自己换了程序或者镜像的，迁移数据库以前也用它。
func (u *Updater) BackupFrom(ctx context.Context, from string) (string, error) {
	if !u.backsUp() {
		return "", nil
	}
	dir := filepath.Join(u.opt.DataDir, "backups")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	matchOwner(dir, u.opt.DataDir)
	sweepBackups(dir)
	ext := u.opt.BackupExt
	if ext == "" {
		ext = ".db"
	}
	name := fmt.Sprintf("pre-upgrade-%s-%s%s", from, u.opt.Now().UTC().Format("20060102-150405"), ext)
	// 写完了才改成正式的名字：大站要备份很久，中途断电、重启的话，不能留下一个看着像备份、其实只有半截的。
	dest, part := filepath.Join(dir, name), filepath.Join(dir, partPrefix+name)
	if err := u.watched(ctx, part); err != nil {
		os.Remove(part)
		return "", say.Errorf("升级前备份数据库失败：%w", err)
	}
	if err := os.Rename(part, dest); err != nil {
		os.Remove(part)
		return "", say.Errorf("升级前备份数据库失败：%w", err)
	}
	matchOwner(dest, u.opt.DataDir)
	pruneBackups(dir, keepBackups)
	return dest, nil
}

// watched 备份到 part，隔一会儿看一眼它有没有接着在写：在写就一直等，多久都行；停住太久才放弃。
func (u *Updater) watched(ctx context.Context, part string) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(min(backupTick, u.opt.Stall/4))
		defer t.Stop()
		var size int64
		var wrote time.Time
		moved := time.Now()
		for {
			select {
			case <-done:
				return
			case <-t.C:
			}
			fi, err := os.Stat(part)
			if err == nil && (fi.Size() != size || !fi.ModTime().Equal(wrote)) {
				size, wrote, moved = fi.Size(), fi.ModTime(), time.Now()
				u.mu.Lock()
				if u.prog.Phase == PhaseBackingUp {
					u.prog.Done = size
				}
				u.mu.Unlock()
			} else if time.Since(moved) >= u.opt.Stall {
				stop(errStalled)
				return
			}
		}
	}()
	err := u.opt.Backup(ctx, part)
	if err != nil && errors.Is(context.Cause(ctx), errStalled) {
		return errStalled
	}
	return err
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
			u.maybeAuto(ctx)
		}
	}
}

// maybeAuto 在自动升级的时间窗口里安装同一主版本内的新版本。
// 已经查到的可能是十几个小时以前的，装以前再查一次，直接装最新的。没查到就先不装，过一会儿（下一个十分钟）再来：
// 没人在等，而更新源连不上时硬装，下载多半也失败，这一版以后就不再自动装了。
func (u *Updater) maybeAuto(ctx context.Context) bool {
	if u.autoTarget() == "" {
		return false
	}
	if err := u.recheck(ctx); err != nil {
		if ctx.Err() == nil {
			u.opt.Log.Warn("自动升级以前没查到最新的是哪一版，过一会儿再试", "err", err)
		}
		return false
	}
	target := u.autoTarget() // 查到的可能换了，再看一遍能不能自动装
	if target == "" {
		return false
	}
	u.opt.Log.Info("自动升级", "to", target)
	if err := u.Start(); err != nil {
		u.opt.Log.Warn("自动升级没有开始", "err", err)
		return false
	}
	return true
}

// autoTarget 是现在能自动装的版本，没有就是空的。
// 某个版本自动升级失败过一次，就不再自动装它，等管理员来看。
func (u *Updater) autoTarget() string {
	if u.mode() != ModeAuto {
		return ""
	}
	if h := u.LocalNow().Hour(); h < autoFrom || h >= autoTo {
		return ""
	}
	st := u.Status()
	if !st.Available || !st.CanApply || st.Progress.Running() || !SameMajor(st.Latest.Version, u.opt.Current) {
		return ""
	}
	target := Canon(st.Latest.Version)
	if st.Progress.Phase == PhaseFailed && Canon(st.Progress.Target) == target {
		return ""
	}
	if st.Last != nil && st.Last.Status != StatusDone && Canon(st.Last.To) == target {
		return ""
	}
	return target
}

// ---- 小工具 ----

func executable() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(p)
}

// Relaunch 是不换版本、只重启一次时该从哪个程序启动：就是现在这个；容器里是镜像里那份，由它挑最新的。
func Relaunch(dataDir string) (string, error) {
	exe, err := executable()
	if err == nil && InContainer() {
		exe = imageOf(dataDir, exe)
	}
	return exe, err
}

// InContainer 判断是否在 Docker / Podman 容器里，或者跑的是官方镜像（有的平台把镜像放进虚拟机里跑）。
func InContainer() bool {
	if os.Getenv(envInImage) != "" {
		return true
	}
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
