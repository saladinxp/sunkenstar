package update

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"sunkenstar/internal/say"
)

// 升级记录的状态。
const (
	StatusPending    = "pending"     // 新程序已换上，等它启动
	StatusDone       = "done"        // 新程序启动成功
	StatusRolledBack = "rolled_back" // 新程序启动失败，已换回旧程序
	StatusFailed     = "failed"      // 新程序启动失败，旧程序也换不回来（需要手动处理）
)

// 新程序连续启动失败这么多次就换回旧程序。
// 进程直接崩溃、来不及执行回滚时，靠进程守护（systemd、面板）重启后在这里兜底。
const maxAttempts = 3

// Record 是最近一次在线升级的记录，存在数据目录的 upgrade/state.json。
// 换程序文件之前写下，新程序启动时读它来决定是确认成功还是换回旧版本。
type Record struct {
	Status   string    `json:"status"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Exe      string    `json:"exe"`              // 程序文件
	Old      string    `json:"old"`              // 旧程序文件的备份
	Backup   string    `json:"backup,omitempty"` // 升级前的数据库备份
	Attempts int       `json:"attempts,omitempty"`
	Error    string    `json:"error,omitempty"`
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitzero"`

	App      bool `json:"app,omitempty"`      // 容器里的：新版本在数据目录里，没有动镜像里的程序（image.go）
	Launches int  `json:"launches,omitempty"` // 镜像里那份把它启动过几次
	Manual   bool `json:"manual,omitempty"`   // 是人在命令行里换回来的，不是启动失败
}

func statePath(dataDir string) string { return filepath.Join(dataDir, "upgrade", "state.json") }

// LoadRecord 读取最近一次升级记录，没有升级过时返回 nil。
func LoadRecord(dataDir string) (*Record, error) {
	data, err := os.ReadFile(statePath(dataDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, say.Errorf("升级记录 %s 格式不对：%w", statePath(dataDir), err)
	}
	return &r, nil
}

// saveRecord 先写临时文件再改名，写到一半断电也不会留下半个文件。
func saveRecord(dataDir string, r *Record) error {
	path := statePath(dataDir)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "state-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(append(data, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	matchOwner(f.Name(), dataDir)
	return os.Rename(f.Name(), path)
}

// Boot 表示这次启动和上一次在线升级的关系。
type Boot struct {
	dataDir string
	rec     *Record // 只有"升级后的首次启动"才不为 nil
	done    bool
}

// Begin 在程序启动时调用。上一次在线升级换上的正好是当前版本时，这次启动就是
// "升级后的首次启动"：启动成功要调用 Confirm，失败要调用 Rollback。
// 读写记录出错时也返回可用的 *Boot（只是不处理升级记录）。
func Begin(dataDir, current string) (*Boot, error) {
	b := &Boot{dataDir: dataDir}
	rec, err := LoadRecord(dataDir)
	if err != nil || rec == nil || rec.Status != StatusPending || Canon(rec.To) != Canon(current) {
		return b, err
	}
	b.rec = rec
	rec.Attempts++
	return b, saveRecord(dataDir, rec)
}

// Pending 表示这是升级后的首次启动，而且还没有确认或回滚。
func (b *Boot) Pending() bool { return b != nil && b.rec != nil && !b.done }

// From 和 To 是这次升级的旧版本和新版本。
func (b *Boot) From() string { return b.rec.From }
func (b *Boot) To() string   { return b.rec.To }

// GaveUp 表示新版本已经连续启动失败太多次，应该直接换回旧版本。
func (b *Boot) GaveUp() bool { return b.Pending() && b.rec.Attempts > maxAttempts }

// Confirm 记录新版本启动成功。
func (b *Boot) Confirm() error {
	if !b.Pending() {
		return nil
	}
	b.done = true
	b.rec.Status = StatusDone
	b.rec.Error = ""
	b.rec.Finished = time.Now().UTC()
	return saveRecord(b.dataDir, b.rec)
}

// Rollback 把旧程序换回来并记下失败原因，返回一个要求用旧程序原地重启的 *RestartRequest。
// 旧程序换不回来时返回带原因的错误。
func (b *Boot) Rollback(cause error) error {
	if !b.Pending() {
		return cause
	}
	b.done = true
	rec := b.rec
	rec.Error = cause.Error()
	rec.Finished = time.Now().UTC()
	if rec.App {
		return b.rollbackApp(cause)
	}
	if err := os.Rename(rec.Old, rec.Exe); err != nil {
		rec.Status = StatusFailed
		_ = saveRecord(b.dataDir, rec)
		return say.Errorf("%w（新版本 %s 启动失败，旧版本也没能换回来：%v。请手动把 %s 改名为 %s）",
			cause, rec.To, err, rec.Old, rec.Exe)
	}
	rec.Status = StatusRolledBack
	if err := saveRecord(b.dataDir, rec); err != nil {
		return say.Errorf("%w（已换回旧版本 %s，但记录写不进去：%v）", cause, rec.From, err)
	}
	return &RestartRequest{Exe: rec.Exe, Rollback: true, Cause: cause}
}

// rollbackApp 是容器里的换回来：去掉数据目录里的新版本，再从镜像里那份程序重新启动，它会挑剩下的里面最新的。
func (b *Boot) rollbackApp(cause error) error {
	rec := b.rec
	if err := dropApp(b.dataDir, rec.To); err != nil {
		rec.Status = StatusFailed
		_ = saveRecord(b.dataDir, rec)
		return say.Errorf("%w（新版本 %s 启动失败，也没能去掉：%v。请手动删掉 %s）",
			cause, rec.To, err, filepath.Join(appDir(b.dataDir), rec.To))
	}
	rec.Status = StatusRolledBack
	if err := saveRecord(b.dataDir, rec); err != nil {
		return say.Errorf("%w（已换回旧版本 %s，但记录写不进去：%v）", cause, rec.From, err)
	}
	exe, _ := executable()
	return &RestartRequest{Exe: imageOf(b.dataDir, exe), Rollback: true, Cause: cause}
}

// RestartRequest 表示要用 Exe 原地重启：换上了新版本，或者换回了旧版本。
// serve 返回它，main 在关闭数据库等收尾做完以后调用 Exec。
type RestartRequest struct {
	Exe      string
	Rollback bool
	Cause    error // 回滚的原因
}

func (r *RestartRequest) Error() string {
	if r.Rollback {
		return say.F("新版本启动失败，换回旧版本：%v", r.Cause)
	}
	return say.T("重启到新版本")
}

func (r *RestartRequest) Unwrap() error { return r.Cause }
