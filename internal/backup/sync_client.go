package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"sunkenstar/internal/netguard"
	"sunkenstar/internal/say"
	"sunkenstar/internal/upload"
)

// SyncClient 是新站访问旧站同步接口用的。和 Fetch 一样只走 HTTPS（本机地址除外），
// 而且不跟任何跳转：同步密钥只发给填的那个地址。
type SyncClient struct {
	Key       string // 同步密钥，Begin 以后才有
	UserAgent string
	base      *url.URL
	http      *http.Client
}

// SyncError 是旧站拒绝了同步请求。
type SyncError struct {
	Status int
	Msg    string
}

func (e *SyncError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return say.T("旧站说同步密钥不对或者已经失效：重新在旧站生成迁移令牌，加 --restart 从头同步")
	case http.StatusNotFound:
		return say.T("旧站没有同步接口：先把旧站升级到和新站一样的版本")
	}
	if e.Msg != "" {
		return say.F("旧站返回 HTTP %d：%s", e.Status, e.Msg)
	}
	return say.F("旧站返回 HTTP %d", e.Status)
}

// NewSyncClient 检查旧站地址并创建客户端。key 为空时先调用 Begin。
func NewSyncClient(site, key, userAgent string) (*SyncClient, error) {
	u, err := MigrateURL(site)
	if err != nil {
		return nil, err
	}
	u.Path = strings.TrimSuffix(u.Path, "/migrate/export")
	return &SyncClient{
		Key: key, UserAgent: userAgent, base: u,
		http: &http.Client{
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				DialContext:           netguard.DialContext,
				ForceAttemptHTTP2:     true, // 自己给了 DialContext 时默认不用 HTTP/2
				TLSHandshakeTimeout:   30 * time.Second,
				ResponseHeaderTimeout: 2 * time.Minute,
			},
			CheckRedirect: func(r *http.Request, _ []*http.Request) error {
				return &FetchError{Code: "redirect", Host: r.URL.Host}
			},
		},
	}, nil
}

// Site 是旧站地址。
func (c *SyncClient) Site() string { return c.base.String() }

// Host 是旧站的主机名。
func (c *SyncClient) Host() string { return c.base.Host }

func (c *SyncClient) do(ctx context.Context, method, path, auth string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	u := *c.base
	u.Path += path
	if p, q, ok := strings.Cut(path, "?"); ok {
		u.Path, u.RawQuery = c.base.Path+p, q
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+auth)
	req.Header.Set("User-Agent", c.UserAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if fe := (*FetchError)(nil); errors.As(err, &fe) {
			return nil, fe
		}
		return nil, &FetchError{Code: "network", Host: c.base.Host, Err: err}
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
	return nil, &SyncError{Status: resp.StatusCode, Msg: strings.TrimSpace(string(msg))}
}

func (c *SyncClient) json(ctx context.Context, method, path, auth string, body, out any) error {
	resp, err := c.do(ctx, method, path, auth, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out); err != nil {
		return say.Errorf("旧站返回的内容看不懂：%w", err)
	}
	return nil
}

// Begin 用迁移令牌开始同步：令牌当场作废，换回一个同步密钥（以后的请求都用它）。
func (c *SyncClient) Begin(ctx context.Context, token string) (*SyncInfo, error) {
	var info SyncInfo
	err := c.json(ctx, http.MethodPost, "/migrate/sync/begin", token, struct{}{}, &info)
	var se *SyncError
	if errors.As(err, &se) && se.Status == http.StatusUnauthorized {
		return nil, &FetchError{Code: "token", Host: c.base.Host, Status: se.Status}
	}
	if err != nil {
		return nil, err
	}
	if info.Key == "" {
		return nil, say.New("旧站没有给同步密钥")
	}
	c.Key = info.Key
	return &info, nil
}

// Export 拉取完整的快照（备份包），和换服务器时一样。
func (c *SyncClient) Export(ctx context.Context) (io.ReadCloser, error) {
	return Fetch(ctx, c.base.String(), c.Key, c.UserAgent)
}

// Changes 要变更，返回流交给 Applier.ApplyChanges。
func (c *SyncClient) Changes(ctx context.Context, req ChangesRequest) (io.ReadCloser, error) {
	resp, err := c.do(ctx, http.MethodPost, "/migrate/sync/changes", c.Key, req)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Sums 要旧站每段的校验值。
func (c *SyncClient) Sums(ctx context.Context, req SumsRequest) ([]TableSums, error) {
	resp, err := c.do(ctx, http.MethodPost, "/migrate/sync/sums", c.Key, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return ReadSums(resp.Body)
}

// Rows 要整段的行，返回流交给 Applier.ApplyRows。
func (c *SyncClient) Rows(ctx context.Context, req RowsRequest) (io.ReadCloser, error) {
	resp, err := c.do(ctx, http.MethodPost, "/migrate/sync/rows", c.Key, req)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// FreezeResult 是旧站冻结写入的结果。
type FreezeResult struct {
	Until time.Time `json:"until"`
}

// Freeze 让旧站冻结写入，d 以后自动解冻（新站中途出了事，旧站不会一直只读）。
func (c *SyncClient) Freeze(ctx context.Context, d time.Duration) (*FreezeResult, error) {
	var out FreezeResult
	err := c.json(ctx, http.MethodPost, "/migrate/sync/freeze", c.Key, map[string]int{"seconds": int(d / time.Second)}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// Thaw 让旧站恢复写入（放弃这次切换）。
func (c *SyncClient) Thaw(ctx context.Context) error {
	return c.json(ctx, http.MethodPost, "/migrate/sync/thaw", c.Key, struct{}{}, nil)
}

// Finish 告诉旧站切换完成：以后一直只读；movedTo 不为空时把所有访问跳转过去。
func (c *SyncClient) Finish(ctx context.Context, movedTo string) error {
	return c.json(ctx, http.MethodPost, "/migrate/sync/finish", c.Key, map[string]string{"moved_to": movedTo}, nil)
}

// UploadFile 是一张本地存的图片。
type UploadFile struct {
	Key  string `json:"k"`
	Size int64  `json:"n"`
}

// Uploads 列出旧站本地存的所有图片。
func (c *SyncClient) Uploads(ctx context.Context) ([]UploadFile, error) {
	var out []UploadFile
	if err := c.json(ctx, http.MethodGet, "/migrate/sync/uploads", c.Key, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// FetchUploads 把旧站有、本地 dir 里没有（或者大小不对）的图片下载下来，核对内容和文件名里的哈希。返回下载的张数和字节数。
func (c *SyncClient) FetchUploads(ctx context.Context, dir string) (int, int64, error) {
	if dir == "" {
		return 0, 0, nil
	}
	remote, err := c.Uploads(ctx)
	if err != nil {
		return 0, 0, err
	}
	have := map[string]int64{}
	if err := upload.Walk(dir, func(key string, size int64) error {
		have[key] = size
		return nil
	}); err != nil {
		return 0, 0, err
	}
	n, bytes := 0, int64(0)
	for _, f := range remote {
		if size, ok := have[f.Key]; ok && size == f.Size {
			continue // 文件名就是内容的哈希，大小也对就是同一张；大小不对的（比如硬盘满过）重新下载
		}
		if !upload.KeyRe.MatchString(f.Key) || f.Size < 0 || f.Size > maxUpload {
			return n, bytes, say.Errorf("旧站的图片 %q 文件名或大小不对", f.Key)
		}
		resp, err := c.do(ctx, http.MethodGet, "/migrate/sync/upload?k="+url.QueryEscape(f.Key), c.Key, nil)
		var se *SyncError
		if errors.As(err, &se) && se.Status == http.StatusNotFound {
			continue // 列出来以后被删掉了
		}
		if err != nil {
			return n, bytes, err
		}
		size, err := upload.Receive(dir, f.Key, resp.Body, maxUpload, true)
		resp.Body.Close()
		var re *upload.ReadError
		switch {
		case errors.As(err, &re):
			return n, bytes, &FetchError{Code: "network", Host: c.base.Host, Err: re.Err}
		case errors.Is(err, upload.ErrMismatch):
			return n, bytes, say.Errorf("图片 %s 的内容和文件名里的校验值对不上", f.Key)
		case err != nil:
			return n, bytes, say.Errorf("写入图片 %s：%w", f.Key, err)
		}
		n++
		bytes += size
	}
	return n, bytes, nil
}

// ListUploads 列出 dir 里本地存的所有图片（旧站给新站用）。
func ListUploads(dir string) ([]UploadFile, error) {
	out := []UploadFile{}
	if dir == "" {
		return out, nil
	}
	err := upload.Walk(dir, func(key string, size int64) error {
		out = append(out, UploadFile{Key: key, Size: size})
		return nil
	})
	return out, err
}
