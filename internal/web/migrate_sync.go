package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/db"
	"sunkenstar/internal/say"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/version"
	"sunkenstar/internal/web/views"
)

// 同步转移（不停机换服务器）的旧站一侧。
//
// 新服务器用旧站后台生成的迁移令牌调用 /migrate/sync/begin，令牌当场作废，换回一个同步密钥；
// 之后拉快照、追变更、核对、冻结、切换都用这个密钥（Authorization: Bearer）。
// 冻结和"已经搬走"的状态存在数据目录的 migrate-sync.json 里，重启以后照样只读、照样跳转。

const (
	SyncStateFile = "migrate-sync.json"
	syncKeyTTL    = 7 * 24 * time.Hour // 同步密钥多久不用就作废
	defaultFreeze = 10 * time.Minute   // 冻结多久没切完就自动恢复
	maxFreeze     = time.Hour
)

type syncState struct {
	KeyHash     string    `json:"key_hash,omitempty"`
	KeyExpires  time.Time `json:"key_expires,omitzero"`
	FrozenUntil time.Time `json:"frozen_until,omitzero"`
	Moved       bool      `json:"moved,omitempty"`
	MovedTo     string    `json:"moved_to,omitempty"`
	MovedAt     time.Time `json:"moved_at,omitzero"`
}

// moveMode 是论坛现在的状态。
type moveMode int

const (
	moveNone   moveMode = iota
	moveFrozen          // 正在切换：只读
	moveMoved           // 已经搬走：只读，或者跳转到新地址
	moveSwap            // 正在换数据库：只读（见 dbmove.go）
)

type syncServer struct {
	path   string
	gate   *db.Gate
	driver string
	dsn    string
	log    *slog.Logger
	now    func() time.Time

	mu       sync.Mutex
	st       syncState
	timer    *time.Timer
	src      *backup.SyncSource
	lastSeen time.Time
	cursor   int64
	saved    time.Time // 上次为了延长密钥有效期写文件的时间
}

func newSyncServer(dataDir string, gate *db.Gate, driver, dsn string, log *slog.Logger) *syncServer {
	ss := &syncServer{gate: gate, driver: driver, dsn: dsn, log: log, now: time.Now}
	if dataDir == "" {
		return ss
	}
	ss.path = filepath.Join(dataDir, SyncStateFile)
	b, err := os.ReadFile(ss.path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Error("读不了同步转移的状态文件", "file", ss.path, "err", err)
		}
		return ss
	}
	if err := json.Unmarshal(b, &ss.st); err != nil {
		log.Error("同步转移的状态文件格式不对", "file", ss.path, "err", err)
		return ss
	}
	now := ss.now()
	switch {
	case ss.st.Moved:
		_ = gate.Freeze(context.Background()) // 刚启动，还没有写入
		if ss.st.MovedTo != "" {
			log.Warn("论坛已经搬到新服务器，所有访问都跳转过去", "to", ss.st.MovedTo)
		} else {
			log.Warn("论坛已经搬到新服务器，这里只读；要恢复正常运行 sunkenstar sync --reset")
		}
	case ss.st.FrozenUntil.After(now):
		_ = gate.Freeze(context.Background())
		ss.timer = time.AfterFunc(ss.st.FrozenUntil.Sub(now), ss.autoThaw)
		log.Warn("同步转移正在切换，写入冻结中", "until", ss.st.FrozenUntil)
	case !ss.st.FrozenUntil.IsZero():
		ss.st.FrozenUntil = time.Time{}
		ss.saveLocked()
	}
	return ss
}

// saveLocked 写状态文件：先写临时文件再改名。调用方拿着锁。
func (ss *syncServer) saveLocked() {
	if ss.path == "" {
		return
	}
	b, _ := json.MarshalIndent(ss.st, "", "  ")
	tmp := ss.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		ss.log.Error("写同步转移的状态文件失败", "err", err)
		return
	}
	if err := os.Rename(tmp, ss.path); err != nil {
		ss.log.Error("写同步转移的状态文件失败", "err", err)
	}
}

func (ss *syncServer) mode() (moveMode, string) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	switch {
	case ss.st.Moved:
		return moveMoved, ss.st.MovedTo
	case !ss.st.FrozenUntil.IsZero():
		return moveFrozen, ""
	}
	return moveNone, ""
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// newKey 生成同步密钥，旧的作废。
func (ss *syncServer) newKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	key := base64.RawURLEncoding.EncodeToString(b)
	ss.mu.Lock()
	defer ss.mu.Unlock()
	ss.st.KeyHash, ss.st.KeyExpires = hashKey(key), ss.now().Add(syncKeyTTL)
	ss.lastSeen, ss.cursor = ss.now(), 0
	ss.saveLocked()
	return key
}

// check 校验同步密钥；对的话记下新站来过，有效期往后延。
func (ss *syncServer) check(key string) bool {
	if key == "" {
		return false
	}
	h := hashKey(key)
	ss.mu.Lock()
	defer ss.mu.Unlock()
	now := ss.now()
	if ss.st.KeyHash == "" || !now.Before(ss.st.KeyExpires) || subtle.ConstantTimeCompare([]byte(h), []byte(ss.st.KeyHash)) != 1 {
		return false
	}
	ss.lastSeen = now
	ss.st.KeyExpires = now.Add(syncKeyTTL)
	if now.Sub(ss.saved) > time.Hour {
		ss.saved = now
		ss.saveLocked()
	}
	return true
}

func (ss *syncServer) seen(cursor int64) {
	ss.mu.Lock()
	ss.cursor = cursor
	ss.mu.Unlock()
}

// source 打开（只打开一次）读数据用的连接：SQLite 上读的时候不拿写锁。
func (ss *syncServer) source() (*backup.SyncSource, error) {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.src != nil {
		return ss.src, nil
	}
	rdb, err := db.OpenReader(ss.driver, ss.dsn)
	if err != nil {
		return nil, err
	}
	ss.src = backup.NewSyncSource(rdb, ss.driver)
	return ss.src, nil
}

// freeze 冻结写入，等正在进行的写入做完；d 以后没切完自动恢复。
func (ss *syncServer) freeze(ctx context.Context, d time.Duration) (time.Time, error) {
	if ss.gate == nil {
		return time.Time{}, say.New("这个站没有写入闸门")
	}
	ss.mu.Lock()
	already := !ss.st.FrozenUntil.IsZero()
	ss.mu.Unlock()
	if err := ss.gate.Freeze(ctx); err != nil {
		if !already {
			ss.gate.Thaw()
		}
		return time.Time{}, err
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	ss.st.FrozenUntil = ss.now().Add(d)
	if ss.timer != nil {
		ss.timer.Stop()
	}
	ss.timer = time.AfterFunc(d, ss.autoThaw)
	ss.saveLocked()
	return ss.st.FrozenUntil, nil
}

func (ss *syncServer) autoThaw() {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.st.Moved || ss.st.FrozenUntil.IsZero() || ss.now().Before(ss.st.FrozenUntil) {
		return
	}
	ss.st.FrozenUntil = time.Time{}
	ss.gate.Thaw()
	ss.saveLocked()
	ss.log.Warn("新服务器没有在时限内切换完，旧站自动恢复写入")
}

func (ss *syncServer) thaw() {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.st.Moved {
		return
	}
	if ss.timer != nil {
		ss.timer.Stop()
	}
	if !ss.st.FrozenUntil.IsZero() {
		ss.st.FrozenUntil = time.Time{}
		ss.gate.Thaw()
		ss.saveLocked()
	}
}

// stop 让同步密钥作废并恢复写入（管理员在后台点"停止同步"）。已经搬走的不管。
func (ss *syncServer) stop() {
	ss.thaw()
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if !ss.st.Moved {
		ss.st.KeyHash, ss.st.KeyExpires = "", time.Time{}
		ss.saveLocked()
	}
	if ss.src != nil {
		src := ss.src
		ss.src, ss.cursor = nil, 0
		go src.DB.Close() // 不用了的连接还给数据库；要等正在读的读完，不在这里等
	}
}

func (ss *syncServer) finish(movedTo string) error {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.st.Moved {
		if ss.st.MovedTo != movedTo {
			return say.New("已经切换过了")
		}
		return nil
	}
	if ss.st.FrozenUntil.IsZero() {
		return say.New("要先冻结写入才能切换")
	}
	if ss.timer != nil {
		ss.timer.Stop()
	}
	ss.st.Moved, ss.st.MovedTo, ss.st.MovedAt, ss.st.FrozenUntil = true, movedTo, ss.now(), time.Time{}
	ss.saveLocked()
	return nil
}

func (ss *syncServer) status(ctx context.Context) views.MoveStatus {
	ss.mu.Lock()
	st := views.MoveStatus{
		Active:      ss.st.KeyHash != "" && ss.now().Before(ss.st.KeyExpires),
		LastSeen:    ss.lastSeen,
		FrozenUntil: ss.st.FrozenUntil,
		Moved:       ss.st.Moved,
		MovedTo:     ss.st.MovedTo,
		Behind:      -1,
	}
	src, cursor := ss.src, ss.cursor
	ss.mu.Unlock()
	if st.Active && src != nil && cursor > 0 {
		if latest, err := src.Latest(ctx); err == nil {
			st.Behind = max(0, latest-cursor)
		}
	}
	return st
}

// ResetSyncState 删掉数据目录里同步转移的状态（sunkenstar sync --reset 用）：
// 解除冻结和跳转，同步密钥作废。论坛要重启才生效。返回之前是什么状态。
func ResetSyncState(dataDir string) (moved bool, movedTo string, existed bool, err error) {
	path := filepath.Join(dataDir, SyncStateFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, "", false, nil
	}
	if err != nil {
		return false, "", false, err
	}
	var st syncState
	_ = json.Unmarshal(b, &st)
	return st.Moved, st.MovedTo, true, os.Remove(path)
}

type movingKey struct{}

// migrateGuard 在冻结或者搬走以后管住所有请求：搬走并且有新地址时整站跳转过去；
// 否则只能看，写操作返回 503。同步接口和健康检查不管；冻结时后台的"停止同步"也要能点。
func (s *Server) migrateGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mode, to := s.sync.mode()
		if mode == moveNone && s.mover.Frozen() {
			mode = moveSwap
		}
		if mode == moveNone || strings.HasPrefix(r.URL.Path, "/migrate/") || r.URL.Path == "/healthz" ||
			(mode == moveFrozen && r.URL.Path == "/admin/backup/move/stop") ||
			(mode == moveSwap && r.URL.Path == "/admin/database/move/back") {
			next.ServeHTTP(w, r)
			return
		}
		if mode == moveMoved && to != "" {
			code := http.StatusPermanentRedirect
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				code = http.StatusMovedPermanently
			}
			http.Redirect(w, r, to+r.URL.RequestURI(), code)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), movingKey{}, mode))
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		s.movingPage(w, r, mode)
	})
}

// movingPage 是冻结或者搬走以后写操作看到的 503 页面。
func (s *Server) movingPage(w http.ResponseWriter, r *http.Request, mode moveMode) {
	title, body := "move.title", "move.frozen_body"
	switch mode {
	case moveMoved:
		body = "move.moved_body"
	case moveSwap:
		title, body = "move.swap_title", "move.swap_body"
	}
	w.Header().Set("Retry-After", "30")
	s.errorPageWith(w, r, http.StatusServiceUnavailable, title, body)
}

// movingOf 返回页头下面要显示的搬家提示："frozen"、"moved"、"swap" 或者空。
func movingOf(ctx context.Context) string {
	switch ctx.Value(movingKey{}) {
	case moveFrozen:
		return "frozen"
	case moveMoved:
		return "moved"
	case moveSwap:
		return "swap"
	}
	return ""
}

// bearer 取出 Authorization: Bearer 后面的令牌，没有时是空的。同步密钥和 API 令牌都这样带。
func bearer(r *http.Request) string {
	kind, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(kind, "Bearer") {
		return ""
	}
	return strings.TrimSpace(key)
}

// syncAuth 要求带上有效的同步密钥。
func (s *Server) syncAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if !s.sync.check(bearer(r)) {
			s.badMigrateKey(w, r, "同步密钥不对或已经失效", "invalid or expired sync key")
			return
		}
		h(w, r)
	}
}

// badMigrateKey 是迁移令牌、同步密钥不对时的回应。同一个 IP 老是不对的不再每次都写日志，回 429。
// 只算不对的：正常的同步一秒钟就有很多请求。
func (s *Server) badMigrateKey(w http.ResponseWriter, r *http.Request, logMsg, msg string) {
	if !s.allow(s.migrateLimit, r) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "too many attempts", http.StatusTooManyRequests)
		return
	}
	s.log.Warn(logMsg, "ip", client(r.Context()).ip, "path", r.URL.Path)
	http.Error(w, msg, http.StatusUnauthorized)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	body := http.MaxBytesReader(w, r.Body, 4<<20)
	if err := json.NewDecoder(body).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

// syncBegin 用迁移令牌开始同步：令牌当场作废，换回同步密钥和本站每张表的列（新站拿来核对两边版本）。
func (s *Server) syncBegin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if mode, _ := s.sync.mode(); mode == moveMoved {
		http.Error(w, "this site has already moved", http.StatusConflict)
		return
	}
	if s.mover.Busy() {
		http.Error(w, "this site is moving its database", http.StatusConflict)
		return
	}
	// 先看令牌对不对再去读库；真正作废放在读完以后，读库出错时还能用同一个令牌重试。
	if s.bak.CheckToken(bearer(r)) != nil {
		s.badMigrateKey(w, r, "迁移令牌不对或已过期", "invalid or expired migration token")
		return
	}
	src, err := s.sync.source()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	tables, err := src.Schema(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	switch err := s.bak.UseToken(bearer(r)); {
	case errors.Is(err, backup.ErrBusy):
		http.Error(w, "another export is running", http.StatusConflict)
		return
	case err != nil:
		s.badMigrateKey(w, r, "迁移令牌不对或已过期", "invalid or expired migration token")
		return
	}
	key := s.sync.newKey()
	s.log.Info("新服务器开始同步转移，迁移令牌已作废", "ip", client(r.Context()).ip)
	writeJSON(w, http.StatusOK, backup.SyncInfo{Key: key, Version: version.Version, Driver: s.cfg.DBDriver, Tables: tables})
}

// syncStream 先发响应头再写返回流；中途出错时在流里写一行错误，新站看得到原因。
func (s *Server) syncStream(w http.ResponseWriter, r *http.Request, failed string, fn func(io.Writer) error) {
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()
	if err := fn(w); err != nil {
		if !errors.Is(err, context.Canceled) {
			s.log.Error(failed, "err", err)
		}
		backup.WriteError(w, err)
	}
}

func (s *Server) syncChanges(w http.ResponseWriter, r *http.Request) {
	var req backup.ChangesRequest
	if !readJSON(w, r, &req) {
		return
	}
	src, err := s.sync.source()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.sync.seen(req.After)
	s.syncStream(w, r, "同步转移：读变更失败", func(w io.Writer) error {
		h, err := src.Changes(r.Context(), req, w)
		if h != nil && err == nil {
			// 新站写完这一批就追到这里了：后台显示的"落后几条"按这个算。
			top := req.After
			for _, id := range h.Logs {
				top = max(top, id)
			}
			s.sync.seen(top)
		}
		return err
	})
}

func (s *Server) syncSums(w http.ResponseWriter, r *http.Request) {
	var req backup.SumsRequest
	if !readJSON(w, r, &req) {
		return
	}
	src, err := s.sync.source()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.syncStream(w, r, "同步转移：算校验值失败", func(w io.Writer) error { return src.Sums(r.Context(), req, w) })
}

func (s *Server) syncRows(w http.ResponseWriter, r *http.Request) {
	var req backup.RowsRequest
	if !readJSON(w, r, &req) {
		return
	}
	src, err := s.sync.source()
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.syncStream(w, r, "同步转移：读整段数据失败", func(w io.Writer) error { return src.Rows(r.Context(), req, w) })
}

func (s *Server) syncUploads(w http.ResponseWriter, r *http.Request) {
	list, err := backup.ListUploads(s.bak.Uploads())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) syncUpload(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("k")
	dir := s.bak.Uploads()
	if dir == "" || !upload.KeyRe.MatchString(key) {
		http.NotFound(w, r)
		return
	}
	f, err := upload.Open(dir, key)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = io.Copy(w, f)
}

// syncFreeze 冻结写入：等正在进行的写入做完才返回（最多 20 秒）。seconds 以后没切完自动恢复。
func (s *Server) syncFreeze(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Seconds int `json:"seconds"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if mode, _ := s.sync.mode(); mode == moveMoved {
		http.Error(w, "this site has already moved", http.StatusConflict)
		return
	}
	d := time.Duration(req.Seconds) * time.Second
	if d <= 0 {
		d = defaultFreeze
	}
	d = min(max(d, 30*time.Second), maxFreeze)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	until, err := s.sync.freeze(ctx, d)
	if err != nil {
		s.log.Warn("同步转移：冻结写入失败，已恢复", "err", err)
		http.Error(w, fmt.Sprintf("could not freeze writes: %v", err), http.StatusConflict)
		return
	}
	s.log.Warn("同步转移：旧站冻结写入，开始切换", "until", until)
	writeJSON(w, http.StatusOK, backup.FreezeResult{Until: until})
}

func (s *Server) syncThaw(w http.ResponseWriter, r *http.Request) {
	if mode, _ := s.sync.mode(); mode == moveMoved {
		http.Error(w, "this site has already moved", http.StatusConflict)
		return
	}
	s.sync.thaw()
	s.log.Info("同步转移：新服务器放弃了这次切换，旧站恢复写入")
	writeJSON(w, http.StatusOK, struct{}{})
}

// syncFinish 切换完成：以后一直只读，moved_to 不为空时所有访问跳转过去。
func (s *Server) syncFinish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MovedTo string `json:"moved_to"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	to := strings.TrimRight(strings.TrimSpace(req.MovedTo), "/")
	if to != "" {
		u, err := url.Parse(to)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
			http.Error(w, "moved_to must be like https://forum.example.com", http.StatusBadRequest)
			return
		}
	}
	if err := s.sync.finish(to); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	s.log.Warn("同步转移完成：论坛已经搬到新服务器", "to", to)
	writeJSON(w, http.StatusOK, struct{}{})
}

// backupMoveStop 是后台的"停止同步"：同步密钥作废，冻结着的话恢复写入。
func (s *Server) backupMoveStop(w http.ResponseWriter, r *http.Request) {
	s.sync.stop()
	s.log.Info("管理员停止了同步转移", "user", currentUser(r.Context()).Username)
	s.backupDone(w, r, s.backupData(r))
}
