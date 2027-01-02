package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/upload"
)

// uploadEnabled 表示能不能上传图片。
func (s *Server) uploadEnabled() bool { return s.ext().cfg.UploadMaxMB > 0 }

// uploadMax 是单张图片的大小上限（字节）。
func (s *Server) uploadMax() int64 { return int64(s.ext().cfg.UploadMaxMB) << 20 }

// uploadResult 是上传接口返回的 JSON。
type uploadResult struct {
	URL      string `json:"url,omitempty"`
	Markdown string `json:"markdown,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Error    string `json:"error,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) uploadError(w http.ResponseWriter, r *http.Request, status int, key string, args ...any) {
	writeJSON(w, status, uploadResult{Error: i18n.T(r.Context(), key, args...)})
}

// uploadTime 是收一张图片最多等多久。从国内往香港、日本的服务器传几 MB 的图，或者手机信号不好时，要一两分钟。
const uploadTime = 5 * time.Minute

// slowBody 给这个请求放宽时限。服务器平时 30 秒收不完就断开，60 秒没回完也断开，都是从收到请求头开始算的，
// 所以收得久了，回话的时限也要跟着往后推。先确认了是谁、有没有权限再调，免得谁都能占着连接不放。
func slowBody(w http.ResponseWriter, d time.Duration) {
	rc := http.NewResponseController(w)
	end := time.Now().Add(d)
	_ = rc.SetReadDeadline(end)
	_ = rc.SetWriteDeadline(end.Add(time.Minute))
}

// uploadImage 接收发帖框传上来的一张图片：去掉位置等信息、缩小太大的，存好后返回地址。
// 是给页面里的脚本用的接口，出错时也返回 JSON，不跳转到登录页或错误页。
func (s *Server) uploadImage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !s.uploadEnabled() {
		s.uploadError(w, r, http.StatusNotFound, "upload.disabled")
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
	if uerr := s.checkUpload(ctx, u, 0); uerr != nil {
		s.uploadError(w, r, uerr.status, uerr.key)
		return
	}

	slowBody(w, uploadTime)
	max := s.uploadMax()
	// 表单里除了图片只有很少的东西，多留 1 MB 足够了。
	r.Body = http.MaxBytesReader(w, r.Body, max+1<<20)
	file, _ := filePart(r)
	if file == nil {
		s.uploadError(w, r, http.StatusBadRequest, "upload.not_image")
		return
	}

	img, uerr := s.saveImage(ctx, u, file)
	if uerr != nil {
		if uerr.status != 0 {
			s.uploadError(w, r, uerr.status, uerr.key, uerr.args...)
		}
		return
	}
	link := img.URL
	writeJSON(w, http.StatusOK, uploadResult{
		URL: link, Markdown: "![](" + link + ")", Width: img.Width, Height: img.Height,
	})
}

// checkUpload 看 u 现在能不能传图：被禁言、没验证邮箱、今天传满了的不能。token 是用哪个 API 令牌传，网页上是 0。
func (s *Server) checkUpload(ctx context.Context, u *ent.User, token int) *uploadErr {
	err := s.svc.CheckUploadBy(ctx, u, token)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, forum.ErrMuted):
		return &uploadErr{status: http.StatusForbidden, key: "err.muted"}
	case errors.Is(err, forum.ErrUnverified):
		return &uploadErr{status: http.StatusForbidden, key: "err.unverified"}
	case errors.Is(err, forum.ErrUploadQuota):
		return &uploadErr{status: http.StatusTooManyRequests, key: "upload.quota"}
	}
	s.log.Error("检查上传数量失败", "err", err)
	return &uploadErr{status: http.StatusInternalServerError, key: "upload.failed"}
}

// savedImage 是存好的一张图片。
type savedImage struct {
	URL           string
	Width, Height int
}

// uploadErr 是处理、保存图片时出的错：返回给用户的状态码和文案。status 为 0 表示用户已经取消了请求，什么都不用回。
type uploadErr struct {
	status int
	key    string
	args   []any
}

// saveImage 处理一张传上来的图片（去掉位置等信息、转正、缩小太大的），存好并写上传记录。
// 发帖框的上传接口和后台的首屏插画都用它。调用前要检查好能不能传、限制好请求体的大小。
func (s *Server) saveImage(ctx context.Context, u *ent.User, file io.Reader) (*savedImage, *uploadErr) {
	return s.saveImageAs(ctx, u, file, upload.Process)
}

// spool 把传上来的图片收进一个临时文件，最多 max 字节，超过时返回 upload.ErrTooLarge。用完关掉就没了。
// 不放在内存里：好多人同时慢慢传大图时，内存会被占满。
func (s *Server) spool(r io.Reader, max int64) (*os.File, error) {
	f, err := os.CreateTemp(s.cfg.DataDir, ".image-*")
	if errors.Is(err, fs.ErrNotExist) { // 数据库用 PostgreSQL 的，数据目录可能还没人建过
		if err = os.MkdirAll(s.cfg.DataDir, 0o750); err == nil {
			f, err = os.CreateTemp(s.cfg.DataDir, ".image-*")
		}
	}
	if err != nil {
		return nil, err
	}
	_ = os.Remove(f.Name()) // 先把名字删掉，内容等关掉文件才没：程序半路退出也不会留下
	n, err := io.Copy(f, io.LimitReader(r, max+1))
	if err == nil && n > max {
		err = upload.ErrTooLarge
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// saveImageAs 和 saveImage 一样，只是图片怎么处理由 process 定（头像要裁成小正方形）。
func (s *Server) saveImageAs(ctx context.Context, u *ent.User, file io.Reader, process func(io.Reader, int64) (*upload.Image, error)) (*savedImage, *uploadErr) {
	return s.saveImageBy(ctx, u, 0, file, process)
}

// saveImageBy 和 saveImageAs 一样，token 是用哪个 API 令牌传的，网页上是 0。
func (s *Server) saveImageBy(ctx context.Context, u *ent.User, token int, file io.Reader, process func(io.Reader, int64) (*upload.Image, error)) (*savedImage, *uploadErr) {
	max := s.uploadMax()
	// 先收完再排队处理：边收边处理的话，网慢的（或者故意传一半不动的）人占着位置，别人的图都得等他。
	whole, err := s.spool(file, max)
	var im *upload.Image
	if err == nil {
		defer whole.Close()
		// 解码和缩小大图很占内存，同时最多处理两张。
		select {
		case s.imgSem <- struct{}{}:
		case <-ctx.Done():
			return nil, &uploadErr{}
		}
		im, err = process(whole, max)
		<-s.imgSem
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		switch {
		case errors.Is(err, upload.ErrTooLarge), errors.As(err, &tooBig):
			return nil, &uploadErr{http.StatusRequestEntityTooLarge, "upload.too_large", []any{s.ext().cfg.UploadMaxMB}}
		case errors.Is(err, upload.ErrFormat):
			return nil, &uploadErr{status: http.StatusUnsupportedMediaType, key: "upload.not_image"}
		case errors.Is(err, upload.ErrPixels):
			return nil, &uploadErr{status: http.StatusRequestEntityTooLarge, key: "upload.pixels"}
		case errors.Is(err, upload.ErrBroken):
			return nil, &uploadErr{status: http.StatusBadRequest, key: "upload.broken"}
		}
		if ctx.Err() != nil {
			return nil, &uploadErr{} // 用户取消了
		}
		s.log.Error("处理图片失败", "err", err)
		return nil, &uploadErr{status: http.StatusInternalServerError, key: "upload.failed"}
	}

	key := im.Key(s.svc.Now())
	hash := im.Hash()
	var link string
	x := s.ext()
	if _, ok := x.store.(*upload.Host); ok {
		// 同一张图片传过就不再传给图床了：省流量，有的图床收到重复的图片还会报错。
		if prev, err := s.svc.UploadedURL(ctx, hash); err == nil && strings.HasPrefix(prev, "https://") {
			link = prev
		}
	}
	if link == "" {
		if link, err = s.putPic(ctx, x.store, key, im.Data); err != nil {
			if ctx.Err() != nil {
				return nil, &uploadErr{}
			}
			s.log.Error("保存图片失败", "storage", x.cfg.UploadStorage, "err", err)
			return nil, &uploadErr{status: http.StatusBadGateway, key: "upload.failed"}
		}
	}
	if _, err := s.svc.RecordUpload(ctx, u, forum.UploadInfo{
		Key: key, Hash: hash, URL: link, Size: len(im.Data), Width: im.Width, Height: im.Height, Token: token,
	}); errors.Is(err, forum.ErrUploadQuota) {
		// 同时传了很多张，前面检查的时候还没到上限。图已经存下了，没有记录，也没人知道地址。
		return nil, &uploadErr{status: http.StatusTooManyRequests, key: "upload.quota"}
	} else if err != nil {
		s.log.Error("记录上传失败", "err", err)
		return nil, &uploadErr{status: http.StatusInternalServerError, key: "upload.failed"}
	}
	if strings.HasPrefix(link, "https://") {
		s.hosts.forget()
	}
	return &savedImage{URL: link, Width: im.Width, Height: im.Height}, nil
}

// imageHosts 是外部图床在哪些网站上，没用过外部图床时是空的。查不到时也当成没有：图片点了才加载，不会泄露什么。
func (s *Server) imageHosts(ctx context.Context) map[string]bool {
	if !s.ext().usesImageHost() {
		return nil
	}
	m, err := s.hosts.get(ctx, struct{}{}, func(ctx context.Context) (map[string]bool, error) { return s.svc.UploadHosts(ctx) })
	if err != nil {
		s.log.Warn("查图床在哪个网站上失败", "err", err)
	}
	return m
}

// uploadFile 读出本地存的图片。本地没有、图片存在对象存储时跳转到对象存储的公开地址。
// 文件名里带内容哈希，内容永远不变，可以让浏览器和 CDN 一直缓存。
func (s *Server) uploadFile(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !upload.IsImage(key) {
		http.NotFound(w, r)
		return
	}
	veil := s.svc.VeiledKey(key)
	if veil != nil {
		ok, err := s.svc.CanOpenVeiled(r.Context(), currentUser(r.Context()), veil)
		if err != nil && r.Context().Err() == nil {
			s.log.Error("查能不能看盖着的图失败", "err", err)
		}
		if !ok {
			s.picVeiled(w, r, veil)
			return
		}
	}
	if f, err := upload.Open(s.cfg.UploadDir(), key); err == nil {
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", upload.ContentType(key))
		h.Set("Cache-Control", upload.CacheControl)
		if veil != nil {
			noStore(w) // 只有他能看，以后还可能变
		} else {
			h.Set("ETag", `"`+upload.HashOf(key)+`"`)
		}
		http.ServeContent(w, r, "", st.ModTime(), f)
		return
	}
	if s.picPurged(r.Context(), key) {
		s.picGone(w, r)
		return
	}
	if to := s.ext().storedURL(key); to != "" {
		if veil != nil {
			noStore(w)
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=86400")
		http.Redirect(w, r, to, http.StatusMovedPermanently)
		return
	}
	http.NotFound(w, r)
}
