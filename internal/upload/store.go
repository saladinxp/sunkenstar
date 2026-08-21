package upload

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// KeyRe 是图片路径的格式：年/月/32 位十六进制.扩展名。
var KeyRe = regexp.MustCompile(`^[0-9]{4}/[0-9]{2}/[0-9a-f]{32}\.(jpg|png|gif|webp)$`)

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
		return "", fmt.Errorf("图片路径格式不对：%q", key)
	}
	return Path(key), WriteFile(l.Dir, key, data)
}

// WriteFile 把一张图片写进目录 dir：先写临时文件，写完再改名，不会留下半张图。已经有了就跳过。
func WriteFile(dir, key string, data []byte) error {
	p := filepath.Join(dir, filepath.FromSlash(key))
	if _, err := os.Stat(p); err == nil {
		return nil
	}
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

// Open 打开本地目录里的一张图片。路径不合格式的一律当作不存在，不会读到目录外面去。
func Open(dir, key string) (*os.File, error) {
	if !KeyRe.MatchString(key) {
		return nil, fs.ErrNotExist
	}
	return os.OpenInRoot(dir, key)
}

// Walk 按路径顺序列出目录里所有的图片（不合格式的文件跳过），备份时用。目录不存在时什么也不做。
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

func (s *S3) Name() string {
	host := s.Endpoint
	if host == "" {
		host = "s3." + s.Region + ".amazonaws.com"
	}
	return s.Bucket + " @ " + strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://")
}

// URL 是访客看到的图片地址。
func (s *S3) URL(key string) string { return strings.TrimRight(s.PublicURL, "/") + "/" + key }

func (s *S3) objectURL(key string) string {
	if s.Endpoint == "" {
		return "https://" + s.Bucket + ".s3." + s.Region + ".amazonaws.com/" + key
	}
	ep := strings.TrimRight(s.Endpoint, "/")
	if s.VirtualHost {
		if u, err := url.Parse(ep); err == nil && u.Host != "" {
			u.Host = s.Bucket + "." + u.Host
			return u.String() + "/" + key
		}
	}
	return ep + "/" + s.Bucket + "/" + key
}

func (s *S3) Put(ctx context.Context, key string, data []byte) (string, error) {
	if !KeyRe.MatchString(key) {
		return "", fmt.Errorf("图片路径格式不对：%q", key)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.objectURL(key), bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", ContentType(key))
	req.Header.Set("Cache-Control", CacheControl)
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	sum := sha256.Sum256(data)
	sign(req, s.AccessKey, s.SecretKey, s.Region, hex.EncodeToString(sum[:]), now())
	c := s.Client
	if c == nil {
		c = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("上传到对象存储失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", fmt.Errorf("上传到对象存储失败：HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return Path(key), nil
}

// sign 按 AWS 签名第 4 版（SigV4）给请求签名。签 host、Content-Type、Cache-Control、Date、Range 和所有 x-amz-* 头。
// 只用到不带查询参数的请求。
func sign(req *http.Request, accessKey, secretKey, region, payloadHash string, t time.Time) {
	amzDate := t.UTC().Format("20060102T150405Z")
	date := amzDate[:8]
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	headers := map[string]string{"host": req.URL.Host}
	for k, vs := range req.Header {
		lk := strings.ToLower(k)
		switch {
		case lk == "content-type", lk == "cache-control", lk == "date", lk == "range", strings.HasPrefix(lk, "x-amz-"):
			trimmed := make([]string, len(vs))
			for i, v := range vs {
				trimmed[i] = strings.Join(strings.Fields(v), " ")
			}
			headers[lk] = strings.Join(trimmed, ",")
		}
	}
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var ch strings.Builder
	for _, k := range names {
		ch.WriteString(k + ":" + headers[k] + "\n")
	}
	signed := strings.Join(names, ";")

	uri := encodePath(req.URL.Path)
	req.URL.RawPath = uri
	creq := strings.Join([]string{req.Method, uri, "", ch.String(), signed, payloadHash}, "\n")
	scope := date + "/" + region + "/s3/aws4_request"
	h := sha256.Sum256([]byte(creq))
	sts := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(h[:])
	k := hmacSHA256([]byte("AWS4"+secretKey), date)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, sts))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+accessKey+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}

func hmacSHA256(key []byte, msg string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(msg))
	return m.Sum(nil)
}

// encodePath 按 S3 的规则编码路径：除了字母、数字和 -_.~ 以外都写成 %XX，斜杠保留。
func encodePath(p string) string {
	if p == "" {
		return "/"
	}
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' || c == '/' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
