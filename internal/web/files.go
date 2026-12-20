package web

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// 帖子里的附件：传上来、下载。谁能下载见 forum 包 attachments.go，什么样的能传、存在哪见 upload 包 file.go。

// fileMax 是一个附件的大小上限（字节），0 表示没有开放附件。
func (s *Server) fileMax() int64 { return int64(s.ext().cfg.FileMaxMB) << 20 }

// removeFile 删掉一个没人用的附件。刚传上来的先不删：同样的内容也许正好又传了一次，还没来得及记下来。
func (s *Server) removeFile(key string) error {
	gone, err := upload.RemoveFile(s.cfg.UploadDir(), key, time.Hour)
	if err == nil && !gone {
		s.strayFiles.Store(key, true)
	}
	return err
}

// cleanupFiles 每小时清理一次没人用的附件，返回删了几个。
func (s *Server) cleanupFiles(ctx context.Context) (int, error) {
	var err error
	s.strayFiles.Range(func(k, _ any) bool {
		var used bool
		if used, err = s.svc.FileUsed(ctx, k.(string)); err != nil {
			return false
		}
		s.strayFiles.Delete(k)
		if !used {
			err = s.removeFile(k.(string)) // 还是刚传的就放回去，下次再看
		}
		return err == nil
	})
	n, e := s.svc.CleanupFiles(ctx, s.removeFile)
	return n, errors.Join(err, e)
}

// fileTime 是收一个附件最多等多久：最大能设到 100 MB，家里宽带的上行常常只有几 Mbps。
const fileTime = 15 * time.Minute

// uploadAttachment 接收发帖框传上来的一个附件，存好后返回写进帖子的链接。和 uploadImage 一样是给页面脚本用的，总是返回 JSON。
func (s *Server) uploadAttachment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	max := s.fileMax()
	if max == 0 {
		s.uploadError(w, r, http.StatusNotFound, "file.disabled")
		return
	}
	u := currentUser(ctx)
	if u == nil {
		s.uploadError(w, r, http.StatusUnauthorized, "upload.login")
		return
	}
	if !s.allowMe(s.uploadLimit, r) {
		s.uploadError(w, r, http.StatusTooManyRequests, "upload.rate")
		return
	}
	switch err := s.svc.CheckFile(ctx, u); {
	case err == nil:
	case errors.Is(err, forum.ErrMuted):
		s.uploadError(w, r, http.StatusForbidden, "err.muted")
		return
	case errors.Is(err, forum.ErrUnverified):
		s.uploadError(w, r, http.StatusForbidden, "err.unverified")
		return
	case errors.Is(err, forum.ErrFileQuota):
		s.uploadError(w, r, http.StatusTooManyRequests, "file.quota", forum.FilesPerDay)
		return
	default:
		s.log.Error("检查附件数量失败", "err", err)
		s.uploadError(w, r, http.StatusInternalServerError, "upload.failed")
		return
	}

	slowBody(w, fileTime)
	r.Body = http.MaxBytesReader(w, r.Body, max+1<<20)
	file, name := filePart(r)
	if file == nil {
		s.uploadError(w, r, http.StatusBadRequest, "upload.failed")
		return
	}
	name = upload.FileName(name)
	key, size, err := upload.SaveFile(s.cfg.UploadDir(), file, upload.FileExt(name), max, s.svc.Now())
	var tooBig *http.MaxBytesError
	switch {
	case err == nil:
	case errors.Is(err, upload.ErrTooLarge), errors.As(err, &tooBig):
		s.uploadError(w, r, http.StatusRequestEntityTooLarge, "file.too_large", max>>20)
		return
	case errors.Is(err, upload.ErrFileType):
		s.uploadError(w, r, http.StatusUnsupportedMediaType, "file.not_file", views.FileExtText())
		return
	case errors.Is(err, upload.ErrFileContent):
		s.uploadError(w, r, http.StatusUnsupportedMediaType, "file.content")
		return
	case errors.Is(err, upload.ErrEmpty):
		s.uploadError(w, r, http.StatusBadRequest, "file.empty")
		return
	case ctx.Err() != nil, errors.Is(err, io.ErrUnexpectedEOF):
		return // 用户取消了，断在半路
	default:
		s.log.Error("保存附件失败", "err", err)
		s.uploadError(w, r, http.StatusInternalServerError, "upload.failed")
		return
	}
	a, err := s.svc.RecordFile(ctx, u, key, name, size)
	if err != nil {
		s.strayFiles.Store(key, true) // 没记下来，文件过一会儿删
	}
	if errors.Is(err, forum.ErrFileQuota) {
		// 同时传了好几个，前面检查的时候还没到上限。
		s.uploadError(w, r, http.StatusTooManyRequests, "file.quota", forum.FilesPerDay)
		return
	}
	if err != nil {
		s.log.Error("记录附件失败", "err", err)
		s.uploadError(w, r, http.StatusInternalServerError, "upload.failed")
		return
	}
	link := forum.FileURL(a)
	writeJSON(w, http.StatusOK, uploadResult{URL: link, Markdown: "[" + escapeMarkdown(name+" · "+backup.Size(size)) + "](" + link + ")"})
}

// filePart 找到表单里叫 file 的那个文件和它的文件名，没有时返回 nil。
func filePart(r *http.Request) (io.Reader, string) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, ""
	}
	for range 8 {
		p, err := mr.NextPart()
		if err != nil {
			break
		}
		if p.FormName() == "file" {
			return p, p.FileName()
		}
	}
	return nil, ""
}

// escapeMarkdown 让一段文字在 Markdown 里原样显示：标点前面都加反斜杠，只有常见又不会惹事的不加。
func escapeMarkdown(text string) string {
	var b strings.Builder
	for _, r := range text {
		if r < 0x80 && strings.ContainsRune("!\"#$%&'()*+,/:;<=>?@[\\]^_`{|}~", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// fileDisposition 是让浏览器按原来的名字存下来的响应头。名字不全是 ASCII 时前面再放一个 ASCII 的，给只认旧写法的下载工具用。
func fileDisposition(name string) string {
	v := mime.FormatMediaType("attachment", map[string]string{"filename": name})
	if star, ok := strings.CutPrefix(v, "attachment; filename*="); ok {
		v = `attachment; filename="file` + path.Ext(name) + `"; filename*=` + star
	}
	return v
}

// downloadFile 下载附件 GET /files/{code}。没登录的先去登录；看不到那层楼的当作没有这个附件。
// 关掉附件以后，已经传过的照样能下载。
func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a, err := s.svc.FileFor(ctx, r.PathValue("code"), currentUser(ctx))
	if errors.Is(err, forum.ErrLogin) && currentUser(ctx) == nil {
		noStore(w)
		redirect(w, r, "/login?why=file&next="+url.QueryEscape(r.URL.RequestURI()))
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if !s.allowMe(s.fileLimit, r) {
		s.errorMsg(w, r, http.StatusTooManyRequests, "file.rate")
		return
	}
	f, err := upload.Open(s.cfg.UploadDir(), a.Key)
	if err != nil {
		s.log.Warn("附件的文件不见了", "key", a.Key, "err", err)
		s.notFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		s.notFound(w, r)
		return
	}
	// 慢的网络也要能下完：按每秒 16 KB 给时间。
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Minute + time.Duration(st.Size()>>14)*time.Second))
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream") // 不管是什么都当成要存下来的文件，不在浏览器里打开
	h.Set("Content-Disposition", fileDisposition(a.Name))
	h.Set("Cache-Control", "private, no-cache") // 每次都来问一遍还能不能下载
	h.Set("ETag", `"`+upload.HashOf(a.Key)+`"`)
	http.ServeContent(w, r, "", st.ModTime(), f)
}
