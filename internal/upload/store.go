package upload

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"sunkenstar/internal/s3"
	"sunkenstar/internal/say"
)

// KeyRe 是图片和附件路径的格式：年/月/32 位十六进制.扩展名。
var KeyRe = regexp.MustCompile(`^[0-9]{4}/[0-9]{2}/[0-9a-f]{32}\.(jpg|png|gif|webp|` + strings.Join(FileExts, "|") + `)$`)

// IsImage 表示这个路径是图片。附件（见 file.go）不能从图片的地址打开。
func IsImage(key string) bool {
	return KeyRe.MatchString(key) && strings.HasPrefix(ContentType(key), "image/")
}

// ContentType 按扩展名返回图片的类型。
func ContentType(key string) string {
	switch path.Ext(key) {
	case ".jpg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	}
	return "application/octet-stream"
}

// HashOf 是路径里的哈希部分（也就是内容 SHA-256 的前 32 位十六进制）。
func HashOf(key string) string {
	base := path.Base(key)
	return strings.TrimSuffix(base, path.Ext(base))
}

// CacheControl 是图片的缓存头：文件名就是内容的哈希，内容永远不变，可以缓存一年。
const CacheControl = "public, max-age=31536000, immutable"

// Path 是论坛自己的图片地址：/uploads/路径。本地存储和对象存储都用它，
// 换存储方式、换对象存储的域名，帖子里的图片地址都不用变。
func Path(key string) string { return "/uploads/" + key }

// Store 是存图片的地方。
type Store interface {
	// Put 保存一张图片，返回帖子里引用它的地址。同一个路径已经有了就不再存一遍（路径里有内容的哈希）。
	Put(ctx context.Context, key string, data []byte) (string, error)
	// Name 是在后台显示的存储位置。
	Name() string
}

// Local 把图片存在本地目录里，由论坛自己提供访问（/uploads/…）。
type Local struct{ Dir string }

func (l Local) Name() string { return l.Dir }

func (l Local) Put(_ context.Context, key string, data []byte) (string, error) {
	if !KeyRe.MatchString(key) {
		return "", say.Errorf("图片路径格式不对：%q", key)
	}
	return Path(key), WriteFile(l.Dir, key, data)
}

// WriteFile 把一张图片写进目录 dir：先写临时文件，写完再改名，不会留下半张图。已经有了就跳过。
// 路径不合格式的不写（恢复备份、同步转移时路径是别处来的）。
func WriteFile(dir, key string, data []byte) error {
	if !KeyRe.MatchString(key) {
		return say.Errorf("图片路径不对：%q", key)
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(key))); err == nil {
		return nil
	}
	return ReplaceFile(dir, key, data)
}

// ReplaceFile 和 WriteFile 一样，但已经有了也换掉（从备份里取回图片，本地那张大小不对时用）。
func ReplaceFile(dir, key string, data []byte) error {
	if !KeyRe.MatchString(key) {
		return say.Errorf("图片路径不对：%q", key)
	}
	p := filepath.Join(dir, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o644); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// ErrMismatch 表示收到的内容和文件名里的哈希对不上：来源那边坏了，或者不是要的那个。
var ErrMismatch = say.New("内容和文件名里的校验值对不上")

// ReadError 是收到一半来源那边出错（断网、备份包不完整），和写不进硬盘分开。
type ReadError struct{ Err error }

func (e *ReadError) Error() string { return e.Err.Error() }
func (e *ReadError) Unwrap() error { return e.Err }

// Receive 把 r 里的一个文件边收边写进 dir，返回收了多少字节。核对过内容和 key 里的哈希才改名，
// 对不上返回 ErrMismatch（超过 max 字节也算），什么也不留下。附件能有 100 MB，不能整个读进内存。
// replace 为假时，已经有的不动，只核对收到的。
func Receive(dir, key string, r io.Reader, max int64, replace bool) (int64, error) {
	if !KeyRe.MatchString(key) {
		return 0, say.Errorf("图片路径不对：%q", key)
	}
	p := filepath.Join(dir, filepath.FromSlash(key))
	h := sha256.New()
	var w io.Writer = h
	var f *os.File
	if _, err := os.Stat(p); err != nil || replace {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return 0, err
		}
		if f, err = os.CreateTemp(filepath.Dir(p), ".tmp-*"); err != nil {
			return 0, err
		}
		defer func() {
			f.Close()
			os.Remove(f.Name()) // 改过名的已经不在这儿了
		}()
		w = io.MultiWriter(f, h)
	}
	src := &source{r: io.LimitReader(r, max+1)}
	n, err := io.Copy(w, src)
	switch {
	case src.err != nil:
		return n, &ReadError{src.err}
	case err != nil:
		return n, err
	case n > max || hex.EncodeToString(h.Sum(nil)[:16]) != HashOf(key):
		return n, ErrMismatch
	case f == nil:
		return n, nil
	}
	if err := f.Close(); err != nil {
		return n, err
	}
	if err := os.Chmod(f.Name(), 0o644); err != nil {
		return n, err
	}
	return n, os.Rename(f.Name(), p)
}

// source 记下读的时候出的错。
type source struct {
	r   io.Reader
	err error
}

func (s *source) Read(b []byte) (int, error) {
	n, err := s.r.Read(b)
	if err != nil && err != io.EOF {
		s.err = err
	}
	return n, err
}

// Open 打开本地目录里的一张图片。路径不合格式的一律当作不存在，不会读到目录外面去。
func Open(dir, key string) (*os.File, error) {
	if !KeyRe.MatchString(key) {
		return nil, fs.ErrNotExist
	}
	return os.OpenInRoot(dir, key)
}

// Walk 按路径顺序列出目录里所有的图片和附件（不合格式的文件跳过），备份时用。目录不存在时什么也不做。
func Walk(dir string, fn func(key string, size int64) error) error {
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if !KeyRe.MatchString(key) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return fn(key, info.Size())
	})
}

// S3 把图片存到 S3 兼容的对象存储（AWS S3、Cloudflare R2、Backblaze B2、MinIO……）。
// 帖子里的地址还是 /uploads/…，论坛把它跳转到 PublicURL，访客从对象存储读图片。
type S3 struct {
	// Endpoint 是服务地址，比如 R2 的 https://<账号 ID>.r2.cloudflarestorage.com。
	// 留空表示 AWS S3：https://<桶>.s3.<区域>.amazonaws.com。
	Endpoint string
	// VirtualHost 为 true 时用"桶.服务地址/路径"访问（有的服务只支持这种），默认用"服务地址/桶/路径"。
	VirtualHost bool
	Region      string // R2 用 auto
	Bucket      string
	AccessKey   string
	SecretKey   string
	// PublicURL 是访客读图片的地址，比如 https://img.example.com（R2 绑定的自定义域名或 r2.dev 地址）。
	PublicURL string

	Client *http.Client
	Now    func() time.Time
}

func (s *S3) Name() string { return s.client().Name() }

// URL 是访客看到的图片地址。
func (s *S3) URL(key string) string { return strings.TrimRight(s.PublicURL, "/") + "/" + key }

func (s *S3) client() *s3.Client {
	return &s3.Client{
		Endpoint: s.Endpoint, VirtualHost: s.VirtualHost, Region: s.Region, Bucket: s.Bucket,
		AccessKey: s.AccessKey, SecretKey: s.SecretKey, HTTP: s.Client, Now: s.Now,
	}
}

// Get 从对象存储里取一张图片，最多 max 字节。没有这张时返回 fs.ErrNotExist。
func (s *S3) Get(ctx context.Context, key string, max int64) ([]byte, error) {
	if !KeyRe.MatchString(key) {
		return nil, fs.ErrNotExist
	}
	rc, _, err := s.client().Get(ctx, key)
	if s3.NotFound(err) {
		return nil, fs.ErrNotExist
	}
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return ReadLimit(rc, max)
}

// ReadLimit 读完 r，超过 max 字节时返回 ErrTooLarge。
func ReadLimit(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err == nil && int64(len(b)) > max {
		return nil, ErrTooLarge
	}
	return b, err
}

// Delete 从对象存储里删掉一张图片。
func (s *S3) Delete(ctx context.Context, key string) error { return s.client().Delete(ctx, key) }

func (s *S3) objectURL(key string) string { return s.client().ObjectURL(key) }

func (s *S3) Put(ctx context.Context, key string, data []byte) (string, error) {
	if !KeyRe.MatchString(key) {
		return "", say.Errorf("图片路径格式不对：%q", key)
	}
	if s.Client == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
	}
	h := http.Header{"Content-Type": {ContentType(key)}, "Cache-Control": {CacheControl}}
	if err := s.client().PutBytes(ctx, key, data, h); err != nil {
		return "", say.Errorf("上传到对象存储失败：%w", err)
	}
	return Path(key), nil
}
