package backup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/say"
)

const (
	// Prefix 是程序自己做的备份的文件名开头，自动清理只清理这种文件。
	Prefix = "sunkenstar-backup-"
	// AutoHour 是每天自动备份的时间（站点时区的几点）。
	AutoHour = 3
	// autoGap 是离上一份多久以内就不自动备份了：在那个钟点里重启过、刚手动备过的，不用再来一份。
	// 要比半天短：改了时区，或者原来按服务器时间在白天备的，头一个凌晨也要备。
	autoGap = 12 * time.Hour
	// TokenTTL 是迁移令牌的有效期。
	TokenTTL = 30 * time.Minute
)

var (
	ErrBusy     = say.New("已经有一个备份在进行")
	ErrBadToken = say.New("迁移令牌不对或者已经过期")
	ErrNotFound = say.New("没有这个备份文件")
)

// Options 配置 Manager。
type Options struct {
	Source Source
	Dir    string // 备份目录，一般是 <数据目录>/backups
	Keep   int    // 自动备份、保留最近几份；0 表示不自动备份，也不自动清理
	// Uploads 是本地存图片的目录。手动备份可以选择带上图片，迁移导出总是带上；
	// 每天的自动备份不带（图片只增不改，原图就在旁边，每天打包一遍太占地方），由 Remote 一张张传到远端。
	Uploads string
	// Remote 是异地备份的位置；为 nil 表示不上传。
	Remote *Remote
	// ImageProgress 在往远端传图片时每传完一张调用一次（可能几个协程同时调用），命令行用来显示进度。可以为 nil。
	ImageProgress func(ImageSync)
	Log           *slog.Logger
	Now           func() time.Time
}

// Result 是一次备份的结果。
type Result struct {
	File     string
	Size     int64
	Rows     int64
	Uploads  int64 // 带了几张图片
	Auto     bool
	Err      string
	Started  time.Time
	Finished time.Time
}

// File 是备份目录里的一个文件。
type File struct {
	Name string
	Size int64
	Time time.Time
	Kind string // backup：备份包；upgrade：在线升级前的备份
	// Remote：本地的这份已经传到远端了（同名同大小）；远端列表里的都是 true。
	Remote bool
	How    string // 谁做的，见 Manifest；以前的包和远端列表里的不知道，是空的
	Images bool   // 带着图片和附件
}

// Status 是后台页面要显示的状态。
type Status struct {
	Keep     int
	Dir      string
	Driver   string
	Uploads  bool // 本地有图片目录：手动备份时可以选择带上图片
	Running  bool
	Phase    string // 进行中的是什么：backup（备份）、upload（上传备份包）或 images（上传图片）
	Started  time.Time
	Last     *Result
	Files    []File
	FilesErr string
	// TokenExpires 是当前迁移令牌的过期时间；没有令牌时为零值。
	TokenExpires time.Time
	Exporting    bool // 新服务器正在用迁移令牌拉取数据
	// Remote 是异地备份的状态；没设置时为 nil。
	Remote *RemoteStatus
}

// Manager 管理备份目录：定时备份、手动备份、列表、下载、删除，以及换服务器用的迁移令牌。
type Manager struct {
	opt Options

	// 关闭论坛时（Shutdown）取消 base，等 wg 里正在做的备份、上传停下来。
	base   context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu        sync.Mutex
	zone      *time.Location // 站点时区，见 SetZone；没设过用服务器的
	closed    bool
	running   bool
	phase     string
	started   time.Time
	last      *Result
	tokenHash []byte
	tokenExp  time.Time
	exporting bool

	remoteFiles   []File
	remoteErr     string
	remoteLoaded  bool
	remoteLoading bool
	remoteChecked time.Time
	lastSync      *SyncResult
	images        *ImageSync      // 正在传图片时的进度
	sending       map[string]bool // 这会儿正在传的几张

	lookMu sync.Mutex
	looked map[string]File // 看过包头的备份，免得每次列出来都打开一遍
}

// NewManager 创建 Manager。
func NewManager(opt Options) *Manager {
	if opt.Log == nil {
		opt.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	if abs, err := filepath.Abs(opt.Dir); err == nil {
		opt.Dir = abs
	}
	m := &Manager{opt: opt}
	m.base, m.cancel = context.WithCancel(context.Background())
	return m
}

// Shutdown 让正在做的备份和上传停下来，等它们收拾好（删掉没写完的文件和数据库快照）再返回；ctx 到时间就不等了。
// 关闭以后不能再开始新的（返回 ErrBusy）。关闭论坛、在线升级重启时在关数据库之前调用。
func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.cancel()
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Dir 是备份目录。
func (m *Manager) Dir() string { return m.opt.Dir }

// Configure 换掉保留几份和异地备份的位置（后台改了设置），马上生效。正在传的那次照旧传到原来的地方。
func (m *Manager) Configure(keep int, r *Remote) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.opt.Remote.same(r) { // 换了地方：以前读到的列表、上次的结果都不算数了
		m.remoteFiles, m.remoteErr, m.remoteLoaded, m.remoteChecked, m.lastSync = nil, "", false, time.Time{}, nil
	}
	m.opt.Keep, m.opt.Remote = keep, r
}

// SetZone 设站点时区，每天几点自动备份按它算。后台改了时区再调一次，马上生效。
func (m *Manager) SetZone(z *time.Location) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.zone = z
}

// LocalNow 是现在，按站点时区。
func (m *Manager) LocalNow() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.zone == nil {
		return m.opt.Now()
	}
	return m.opt.Now().In(m.zone)
}

// keep 是本地保留几份，0 表示不自动备份。
func (m *Manager) keep() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.opt.Keep
}

func (m *Manager) remote() *Remote {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.opt.Remote
}

// Status 返回当前状态和备份列表。
func (m *Manager) Status() Status {
	m.mu.Lock()
	st := Status{
		Keep: m.opt.Keep, Dir: m.opt.Dir, Driver: m.opt.Source.Driver,
		Running: m.running, Phase: m.phase, Started: m.started, Last: m.last, Exporting: m.exporting,
	}
	st.Remote = m.remoteStatusLocked()
	st.Uploads = m.hasUploads()
	if st.Remote != nil {
		st.Remote.Images = st.Uploads && m.opt.Remote.Images
	}
	if m.tokenHash != nil && m.opt.Now().Before(m.tokenExp) {
		st.TokenExpires = m.tokenExp
	}
	m.mu.Unlock()
	files, err := m.Files()
	st.Files = files
	if err != nil {
		st.FilesErr = err.Error()
	}
	if st.Remote != nil {
		up := map[string]int64{}
		for _, f := range st.Remote.Files {
			up[f.Name] = f.Size
		}
		for i, f := range st.Files {
			if size, ok := up[f.Name]; ok && f.Kind == "backup" && size == f.Size {
				st.Files[i].Remote = true
			}
		}
	}
	return st
}

// hasUploads：本地有没有存图片的目录（传过图片才有）。
func (m *Manager) hasUploads() bool {
	if m.opt.Uploads == "" {
		return false
	}
	fi, err := os.Stat(m.opt.Uploads)
	return err == nil && fi.IsDir()
}

// Files 列出备份目录里的备份，从新到旧。目录不存在时返回空。
func (m *Manager) Files() ([]File, error) {
	entries, err := os.ReadDir(m.opt.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []File
	for _, e := range entries {
		kind := fileKind(e.Name())
		if kind == "" || !e.Type().IsRegular() {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, File{Name: e.Name(), Size: fi.Size(), Time: fi.ModTime(), Kind: kind})
	}
	m.look(out)
	slices.SortFunc(out, func(a, b File) int { return b.Time.Compare(a.Time) })
	return out, nil
}

// look 给备份包填上是谁做的、带没带图片，写在包最前面的 manifest.json 里。看过的记着；读不出来的空着，不算错。
func (m *Manager) look(files []File) {
	m.lookMu.Lock()
	defer m.lookMu.Unlock()
	now := make(map[string]File, len(files))
	for i := range files {
		f := &files[i]
		if f.Kind != "backup" {
			continue
		}
		was, ok := m.looked[f.Name]
		if !ok || was.Size != f.Size || !was.Time.Equal(f.Time) {
			was = *f
			if man, err := readManifest(filepath.Join(m.opt.Dir, f.Name)); err == nil {
				was.How, was.Images = man.How, man.Images
			}
		}
		f.How, f.Images = was.How, was.Images
		now[f.Name] = was
	}
	m.looked = now
}

func readManifest(path string) (*Manifest, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r, err := NewReader(f)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return r.Manifest, nil
}

// fileKind 判断文件是不是备份；临时文件、快照和别的文件返回空串。
func fileKind(name string) string {
	switch {
	case strings.HasPrefix(name, "."):
		return ""
	case strings.HasPrefix(name, Prefix) && strings.HasSuffix(name, Ext):
		return "backup"
	case strings.HasPrefix(name, "pre-upgrade-") && (strings.HasSuffix(name, ".db") || strings.HasSuffix(name, Ext)):
		return "upgrade"
	}
	return ""
}

// CanRestore 表示这份能用 sunkenstar restore 恢复。以前升级前备份的是整个 SQLite 文件（.db），那种是自己换回去的。
func CanRestore(name string) bool { return fileKind(name) != "" && strings.HasSuffix(name, Ext) }

// Path 返回备份文件的完整路径。只认备份目录里列得出来的文件名，防止借下载读到别的文件。
func (m *Manager) Path(name string) (string, error) {
	if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, `/\`) || fileKind(name) == "" {
		return "", ErrNotFound
	}
	p := filepath.Join(m.opt.Dir, name)
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return "", ErrNotFound
	}
	return p, nil
}

// Delete 删除一个备份文件。
func (m *Manager) Delete(name string) error {
	p, err := m.Path(name)
	if err != nil {
		return err
	}
	return os.Remove(p)
}

// Start 在后台做一次备份，马上返回。uploads 表示带上本地的图片。已经在备份时返回 ErrBusy。
func (m *Manager) Start(uploads bool) error {
	if !m.claim() {
		return ErrBusy
	}
	go func() {
		ctx, cancel := context.WithTimeout(m.base, 6*time.Hour)
		defer cancel()
		m.backup(ctx, false, uploads) //nolint:errcheck // 结果记在 last 里
	}()
	return nil
}

// Backup 做一次备份，等它完成。uploads 表示带上本地的图片。
func (m *Manager) Backup(ctx context.Context, uploads bool) (*Result, error) {
	if !m.claim() {
		return nil, ErrBusy
	}
	return m.backup(ctx, false, uploads)
}

// claim 占住"正在备份（上传）"，占到了做完以后要 release。
func (m *Manager) claim() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running || m.closed {
		return false
	}
	m.running, m.phase, m.started = true, "backup", m.opt.Now()
	m.wg.Add(1)
	return true
}

func (m *Manager) release() {
	m.mu.Lock()
	m.running, m.phase = false, ""
	m.mu.Unlock()
	m.wg.Done()
}

func (m *Manager) backup(ctx context.Context, auto, uploads bool) (*Result, error) {
	defer m.release()
	res := &Result{Auto: auto}
	m.mu.Lock()
	res.Started = m.started
	m.mu.Unlock()

	src := m.opt.Source
	src.How = "manual"
	if auto {
		src.How = "auto"
	}
	if uploads {
		src.Uploads = m.opt.Uploads
	}
	err := m.write(ctx, src, res)
	res.Finished = m.opt.Now()
	if err != nil {
		res.Err = err.Error()
		if m.base.Err() != nil {
			m.opt.Log.Warn("论坛正在关闭，没做完的备份停了", "auto", auto, "err", err)
		} else {
			m.opt.Log.Error("备份失败", "auto", auto, "err", err)
		}
	} else {
		m.opt.Log.Info("备份完成", "auto", auto, "file", res.File, "rows", res.Rows, "uploads", res.Uploads, "size", res.Size,
			"took", res.Finished.Sub(res.Started).Round(time.Millisecond))
		m.prune()
	}
	m.mu.Lock()
	m.last = res
	to := m.opt.Remote
	if err != nil {
		to = nil
	}
	if to != nil {
		m.phase = "upload"
	}
	m.mu.Unlock()
	if to != nil {
		m.sync(ctx, to)
	}
	if err != nil {
		return res, err
	}
	return res, nil
}

func (m *Manager) write(ctx context.Context, src Source, res *Result) error {
	if err := os.MkdirAll(m.opt.Dir, 0o700); err != nil {
		return err
	}
	// 同一秒里做了两次就在后面加序号，文件名按时间排序也还是对的。
	stamp := Stamp(res.Started.UTC())
	path := filepath.Join(m.opt.Dir, Prefix+stamp+Ext)
	for i := 2; ; i++ {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			break
		}
		path = filepath.Join(m.opt.Dir, fmt.Sprintf("%s%s-%d%s", Prefix, stamp, i, Ext))
	}
	man, err := WriteFile(ctx, src, path)
	if err != nil {
		return err
	}
	res.File = filepath.Base(path)
	res.Rows = man.TotalRows()
	res.Uploads = man.Uploads
	if fi, err := os.Stat(path); err == nil {
		res.Size = fi.Size()
	}
	return nil
}

// prune 只保留最近 Keep 份备份包。在线升级前的备份由在线升级自己清理。
func (m *Manager) prune() {
	keep := m.keep()
	if keep <= 0 {
		return
	}
	files, err := m.Files()
	if err != nil {
		return
	}
	// 按文件名里的时间排，不按修改时间：备份文件被复制、挪动过，修改时间就不准了。
	var names []string
	for _, f := range files {
		if f.Kind == "backup" {
			names = append(names, f.Name)
		}
	}
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(backupKey(b), backupKey(a)) })
	for _, name := range names[min(len(names), keep):] {
		if err := os.Remove(filepath.Join(m.opt.Dir, name)); err == nil {
			m.opt.Log.Info("删除旧备份", "file", name)
		}
	}
}

// backupKey 是备份包按新旧排序用的键：sunkenstar-backup-20261219-030000-2.tar.zst → 20261219-030000-0002。
func backupKey(name string) string {
	s := strings.TrimSuffix(strings.TrimPrefix(name, Prefix), Ext)
	stamp, seq := s, 1
	if len(s) > 15 && s[15] == '-' {
		stamp = s[:15]
		fmt.Sscanf(s[16:], "%d", &seq)
	}
	return fmt.Sprintf("%s-%04d", stamp, seq)
}

// Run 是后台任务：每天凌晨 AutoHour 点（站点时区）自动备份一次。Keep 为 0 时不备份，但还是等着：在后台改大以后接着管。ctx 取消时退出。
func (m *Manager) Run(ctx context.Context) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.maybeAuto(ctx)
		}
	}
}

// autoTime 判断现在是不是自动备份的那个钟点。
// 不直接比 now.Hour()：芬兰、希腊这些地方换夏令时的那天，3 点直接跳到 4 点，那天就没有 3 点；time.Date 会给一个挨着的、真有的时间。
func autoTime(now time.Time) bool {
	y, mo, d := now.Date()
	past := now.Sub(time.Date(y, mo, d, AutoHour, 0, 0, 0, now.Location()))
	return past >= 0 && past < time.Hour
}

// maybeAuto 到了时间、今天还没备份过就备份。论坛在那个钟点重启过也不会重复备份。
func (m *Manager) maybeAuto(ctx context.Context) bool {
	now := m.LocalNow()
	if m.keep() <= 0 || !autoTime(now) {
		return false
	}
	files, _ := m.Files()
	for _, f := range files {
		if f.Kind == "backup" && now.Sub(f.Time) < autoGap {
			return false
		}
	}
	if !m.claim() {
		return false
	}
	m.backup(ctx, true, false) //nolint:errcheck // 结果记在 last 里
	return true
}

// NewToken 生成换服务器用的迁移令牌，TokenTTL 内有效，新服务器完整拉取一次后作废。
// 再生成一个，旧的就作废。只保存令牌的 SHA-256。
func (m *Manager) NewToken() (string, time.Time) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(token))
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokenHash, m.tokenExp = sum[:], m.opt.Now().Add(TokenTTL)
	return token, m.tokenExp
}

// CancelToken 让当前的迁移令牌作废。
func (m *Manager) CancelToken() {
	m.mu.Lock()
	m.tokenHash = nil
	m.mu.Unlock()
}

// BeginExport 校验迁移令牌，开始一次迁移导出。同一时间只能有一个导出；
// 导出结束后调用 finish(ok)，完整导出（ok 为 true）以后令牌作废，中途断了可以用同一个令牌重试。
func (m *Manager) BeginExport(token string) (finish func(ok bool), err error) {
	sum := sha256.Sum256([]byte(token))
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.tokenOKLocked(sum[:]) {
		return nil, ErrBadToken
	}
	if m.exporting {
		return nil, ErrBusy
	}
	m.exporting = true
	return func(ok bool) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.exporting = false
		if ok && m.tokenHash != nil && subtle.ConstantTimeCompare(sum[:], m.tokenHash) == 1 {
			m.tokenHash = nil
		}
	}, nil
}

// BeginSyncExport 开始一次不用迁移令牌的导出（同步转移时新站带着同步密钥来拉快照，密钥由调用方校验）。
// 和 BeginExport 一样，同一时间只能有一个导出；结束后调用 finish。
func (m *Manager) BeginSyncExport() (finish func(), err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.exporting {
		return nil, ErrBusy
	}
	m.exporting = true
	return func() {
		m.mu.Lock()
		m.exporting = false
		m.mu.Unlock()
	}, nil
}

// tokenOKLocked 看令牌（的 SHA-256）对不对、过期没有。
func (m *Manager) tokenOKLocked(sum []byte) bool {
	return m.tokenHash != nil && m.opt.Now().Before(m.tokenExp) && subtle.ConstantTimeCompare(sum, m.tokenHash) == 1
}

// CheckToken 只看迁移令牌对不对，不作废它。
func (m *Manager) CheckToken(token string) error {
	sum := sha256.Sum256([]byte(token))
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.tokenOKLocked(sum[:]) {
		return ErrBadToken
	}
	return nil
}

// UseToken 校验迁移令牌并让它当场作废（开始同步转移时用：换成一个同步密钥）。
func (m *Manager) UseToken(token string) error {
	sum := sha256.Sum256([]byte(token))
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.tokenOKLocked(sum[:]) {
		return ErrBadToken
	}
	if m.exporting {
		return ErrBusy
	}
	m.tokenHash = nil
	return nil
}

// Source 返回要备份的数据库（同步转移时旧站要另外打开一个只读的连接）。
func (m *Manager) Source() Source { return m.opt.Source }

// Uploads 返回本地存图片的目录。
func (m *Manager) Uploads() string { return m.opt.Uploads }

// Dump 导出整个数据库和本地的图片写到 w（换服务器用）；SQLite 的快照放在备份目录里。
func (m *Manager) Dump(ctx context.Context, w io.Writer) (*Manifest, error) {
	src := m.opt.Source
	src.TempDir = m.opt.Dir
	src.Uploads = m.opt.Uploads
	return Dump(ctx, src, w)
}

// Export 校验迁移令牌并导出，相当于 BeginExport + Dump。
func (m *Manager) Export(ctx context.Context, token string, w io.Writer) (*Manifest, error) {
	finish, err := m.BeginExport(token)
	if err != nil {
		return nil, err
	}
	man, err := m.Dump(ctx, w)
	finish(err == nil)
	if err != nil {
		m.opt.Log.Warn("迁移导出失败", "err", err)
		return nil, err
	}
	m.opt.Log.Info("迁移导出完成，令牌已作废", "rows", man.TotalRows(), "uploads", man.Uploads)
	return man, nil
}

// Size 把字节数写成人看的大小：812 B、4.2 KB、13.5 MB、1.2 GB。
func Size(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTP"[exp])
}
