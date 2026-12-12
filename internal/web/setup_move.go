package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/version"
	"sunkenstar/internal/web/views"
)

// ---- 从旧站搬过来、从备份恢复 ----
//
// 这两种方式不建管理员，数据全部来自旧站：提交以后先写好配置文件，再在后台把备份包恢复进数据库，
// 页面每秒刷新一次进度。恢复在一个事务里，失败了数据库原样不动，回到表单显示原因，改好可以再提交。
// 成功以后和全新安装一样关闭 done，main 按新配置启动论坛；论坛的 /setup/progress 让页面跳到登录页。

const setupJobCookie = "sunkenstar_setup"

// setupJob 是一次正在进行的恢复。
type setupJob struct {
	key   string // 提交的浏览器拿到的 Cookie：只有它能看详细进度和失败原因
	mode  string // move 或 file
	host  string // 旧站的主机名
	start time.Time
	form  views.SetupData // 提交的表单（不含令牌和密码）：失败时原样放回去，不用重填

	got atomic.Int64 // 已经从旧站收到（或者从文件读出）的字节数

	mu     sync.Mutex
	total  int64  // 备份文件的大小；从旧站拉取时不知道
	phase  string // connect、receive（从旧站接收）、read（读文件）、load、verify、done、failed
	tables []views.SetupTable
	rows   int64
	errKey string // 失败时给人看的说明（翻译键）
	errArg any
	raw    string // 失败时的原始错误
}

func (j *setupJob) set(phase string) {
	j.mu.Lock()
	j.phase = phase
	j.mu.Unlock()
}

func (j *setupJob) table(name string, rows int64) {
	j.mu.Lock()
	j.phase = "load"
	j.tables = append(j.tables, views.SetupTable{Name: name, Rows: rows})
	j.rows += rows
	j.mu.Unlock()
}

func (j *setupJob) view(mine bool) views.SetupProgressData {
	j.mu.Lock()
	defer j.mu.Unlock()
	d := views.SetupProgressData{
		Mode: j.mode, Mine: mine, Phase: j.phase, Host: j.host,
		Tables: append([]views.SetupTable(nil), j.tables...), Rows: j.rows,
		Elapsed: time.Since(j.start).Round(time.Second).String(),
	}
	if n := j.got.Load(); n > 0 {
		d.Got = backup.Size(n)
	}
	if j.total > 0 {
		d.Total = backup.Size(j.total)
	}
	return d
}

// countReader 数读了多少字节，进度页显示"已收到多少"。
type countReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// owns 判断请求是不是提交这次恢复的浏览器。
func (j *setupJob) owns(r *http.Request) bool {
	c, err := r.Cookie(setupJobCookie)
	return err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(j.key)) == 1
}

// fail 记下失败原因，给人看的说明按错误种类挑。认得的错误说明已经够清楚，不再附原话；
// 连不上旧站时附上网络错误的原话，不认得的错误附上整句原话。
func (j *setupJob) fail(err error) {
	key, arg, raw := "setup.restore_failed", any(nil), err.Error()
	var fe *backup.FetchError
	switch {
	case errors.As(err, &fe):
		key, raw = "setup.move_err_"+fe.Code, ""
		switch fe.Code {
		case "redirect", "not_forum":
			arg = fe.Host
		case "network":
			arg = fe.Host
			if fe.Err != nil {
				raw = fe.Err.Error()
			}
		case "status":
			arg = fe.Status
		}
	case errors.Is(err, backup.ErrNotEmpty):
		key, raw = "setup.restore_not_empty", ""
	case errors.Is(err, io.ErrUnexpectedEOF):
		key, raw = "setup.move_err_broken", ""
	}
	j.mu.Lock()
	j.phase, j.errKey, j.errArg, j.raw = "failed", key, arg, raw
	j.mu.Unlock()
}

// message 是失败原因的完整说明：翻译好的一句话加上原始错误。
func (j *setupJob) message(ctx context.Context) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	var msg string
	if j.errArg != nil {
		msg = i18n.T(ctx, j.errKey, j.errArg)
	} else {
		msg = i18n.T(ctx, j.errKey)
	}
	if j.raw != "" && !strings.Contains(msg, j.raw) {
		msg += "（" + j.raw + "）"
	}
	return msg
}

// startJob 在后台把备份包恢复进数据库。open 打开备份包：从旧站拉取，或者打开上传的文件。
// 调用时持有 s.mu。
func (s *Setup) startJob(w http.ResponseWriter, r *http.Request, f views.SetupData, host, driver, dsn string, open func(context.Context) (io.ReadCloser, error), cleanup func()) {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	mode := f.Mode
	f.Errors, f.Problem, f.DBResult = nil, "", ""
	j := &setupJob{key: base64.RawURLEncoding.EncodeToString(b), mode: mode, host: host, start: time.Now(), form: f, phase: "connect"}
	if mode == "file" {
		j.phase = "read"
	}
	s.job, s.failed = j, nil
	http.SetCookie(w, &http.Cookie{
		Name: setupJobCookie, Value: j.key, Path: "/setup", HttpOnly: true,
		Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
	s.log.Info("安装向导开始恢复数据", "mode", mode, "from", host, "db", driver)
	go func() {
		err := s.runJob(j, driver, dsn, open)
		cleanup() // 先删上传的临时文件，再让页面知道结束了
		s.mu.Lock()
		defer s.mu.Unlock()
		s.job = nil
		if err != nil {
			j.fail(err)
			s.failed = j
			s.log.Error("安装向导恢复数据失败", "mode", mode, "err", err)
			return
		}
		j.set("done")
		if err := os.Remove(s.codeFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.log.Warn("删除安装码文件失败", "err", err)
		}
		s.log.Info("安装完成：数据已从旧站恢复", "mode", mode, "tables", len(j.tables), "rows", j.rows, "took", time.Since(j.start).Round(time.Second))
		close(s.done)
	}()
}

func (s *Setup) runJob(j *setupJob, driver, dsn string, open func(context.Context) (io.ReadCloser, error)) error {
	ctx := context.Background()
	rc, err := open(ctx)
	if err != nil {
		return err
	}
	defer rc.Close()
	if f, ok := rc.(*os.File); ok {
		if st, err := f.Stat(); err == nil {
			j.mu.Lock()
			j.total = st.Size()
			j.mu.Unlock()
		}
	} else {
		j.set("receive") // 旧站答应了，开始传数据
	}
	_, err = backup.Restore(ctx, driver, dsn, countReader{rc, &j.got}, backup.RestoreOptions{
		Uploads:   s.cfg.UploadDir(),
		Check:     func(*backup.Manifest) error { j.set("load"); return nil },
		Progress:  j.table,
		Verifying: func() { j.set("verify") },
	})
	return err
}

// progress 是进度那一块，页面每秒取一次。恢复结束时让页面跳走：失败了回表单看原因；
// 成功了以后的请求已经不归安装向导管（ServeHTTP 等论坛启动好再交过去），由论坛的同名地址跳到登录页。
func (s *Setup) progress(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	s.mu.Lock()
	j, failed := s.job, s.failed
	s.mu.Unlock()
	switch {
	case j == nil && failed != nil:
		hxRedirect(w, r, "/setup?mode="+failed.mode)
		return
	case j == nil:
		hxRedirect(w, r, "/setup")
		return
	}
	s.renderComponent(w, r, views.SetupProgress(j.view(j.owns(r))))
}

// showProgress 在恢复进行中时显示进度页，返回 true；没有在恢复时返回 false。
func (s *Setup) showProgress(w http.ResponseWriter, r *http.Request) bool {
	s.mu.Lock()
	j := s.job
	s.mu.Unlock()
	if j == nil {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	p := s.page(r)
	p.Title = i18n.T(r.Context(), "setup."+j.mode+"_heading")
	s.renderComponent(w, r, views.SetupProgressPage(p, j.view(j.owns(r))))
	return true
}

func (s *Setup) renderComponent(w http.ResponseWriter, r *http.Request, c interface {
	Render(context.Context, io.Writer) error
}) {
	var buf strings.Builder
	if err := c.Render(r.Context(), &buf); err != nil {
		s.log.Error("渲染安装页失败", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, buf.String())
}

// hxRedirect 让 htmx 整页跳转；不是 htmx 的请求用普通的重定向。
func hxRedirect(w http.ResponseWriter, r *http.Request, to string) {
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", to)
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// moveSource 检查旧站地址和令牌，返回主机名和拉取函数。
func (s *Setup) moveSource(f *setupForm) (host string, open func(context.Context) (io.ReadCloser, error)) {
	u, err := backup.MigrateURL(f.MoveURL)
	var fe *backup.FetchError
	switch {
	case errors.As(err, &fe) && fe.Code == "insecure":
		f.Errors["move_url"] = "setup.err_move_insecure"
	case err != nil:
		f.Errors["move_url"] = "setup.err_move_url"
	}
	if f.moveToken == "" {
		f.Errors["move_token"] = "setup.err_move_token"
	}
	if err != nil {
		return "", nil
	}
	site, token := f.MoveURL, f.moveToken
	return u.Host, func(ctx context.Context) (io.ReadCloser, error) {
		return backup.Fetch(ctx, site, token, "sunkenstar/"+version.Version)
	}
}

// 表单里除了文件以外的字段一共最多多大。
const setupFieldsMax = 64 << 10

// readUpload 读上传备份文件的表单：普通字段放进 r.PostForm，文件边收边存进数据目录里的临时文件。
// 文件框在表单最后，读到它的时候前面的安装码已经读到了：安装码不对就不收文件，免得被人拿来塞满硬盘。
// 返回临时文件的路径（没选文件时为空），调用方负责删掉。
func (s *Setup) readUpload(w http.ResponseWriter, r *http.Request) (string, error) {
	// 备份文件可能很大，传得慢：这个请求不受服务器读超时的限制。写超时也是从收到请求头开始算的，
	// 不去掉的话，传了一分钟以上的文件收完了也回不了话，浏览器只看到连接断开。
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})
	mr, err := r.MultipartReader()
	if err != nil {
		return "", err
	}
	vals := url.Values{}
	var size int64
	tmp := ""
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return tmp, err
		}
		name := part.FormName()
		if part.FileName() == "" {
			b, err := io.ReadAll(io.LimitReader(part, setupFieldsMax-size+1))
			if err != nil {
				return tmp, err
			}
			if size += int64(len(b)); size > setupFieldsMax {
				return tmp, errors.New("form too large")
			}
			vals.Add(name, string(b))
			continue
		}
		if name != "backup" || tmp != "" || !s.checkCode(vals.Get("code")) {
			break // 安装码不对（或者多余的文件）：后面的不读了
		}
		f, err := os.CreateTemp(s.cfg.DataDir, ".setup-upload-*.tar.zst")
		if err != nil {
			return "", err
		}
		tmp = f.Name()
		n, err := io.Copy(f, part)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return tmp, err
		}
		if n == 0 { // 没选文件时浏览器也会发一个空的文件段
			_ = os.Remove(tmp)
			tmp = ""
		}
	}
	r.PostForm, r.Form = vals, vals
	return tmp, nil
}
