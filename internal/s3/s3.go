// Package s3 是一个很小的 S3 兼容对象存储客户端（AWS S3、Cloudflare R2、Backblaze B2、MinIO……），
// 只做论坛用到的几件事：上传、下载、删除、列出对象。签名用 AWS 签名第 4 版（SigV4）。
package s3

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/netguard"
	"sunkenstar/internal/say"
)

// EmptyHash 是空请求体的 SHA-256。
const EmptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// Client 访问一个桶。
type Client struct {
	// Endpoint 是服务地址，比如 R2 的 https://<账号 ID>.r2.cloudflarestorage.com。
	// 留空表示 AWS S3：https://<桶>.s3.<区域>.amazonaws.com。
	Endpoint string
	// VirtualHost 为 true 时用"桶.服务地址/路径"访问（有的服务只支持这种），默认用"服务地址/桶/路径"。
	VirtualHost bool
	Region      string // R2 用 auto
	Bucket      string
	AccessKey   string
	SecretKey   string

	HTTP *http.Client
	Now  func() time.Time
}

// Object 是列出来的一个对象。
type Object struct {
	Key      string
	Size     int64
	Modified time.Time
}

// Error 是对象存储返回的错误。
type Error struct {
	Status  int
	Code    string // 比如 AccessDenied、NoSuchBucket、NoSuchKey
	Message string
}

func (e *Error) Error() string {
	s := "HTTP " + strconv.Itoa(e.Status)
	if e.Code != "" {
		s += " " + e.Code
	}
	if e.Message != "" {
		s += " " + e.Message
	}
	return s
}

// NotFound 判断错误是不是"对象或桶不存在"。
func NotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound
}

// Name 是给人看的位置：桶 @ 服务地址。
func (c *Client) Name() string { return c.Bucket + " @ " + c.Host() }

// Host 是服务地址（不带 https://），AWS S3 是 s3.<区域>.amazonaws.com。
func (c *Client) Host() string {
	host := c.Endpoint
	if host == "" {
		host = "s3." + c.Region + ".amazonaws.com"
	}
	return strings.TrimRight(strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://"), "/")
}

// Same 判断两个客户端是不是同一个桶。
func (c *Client) Same(o *Client) bool {
	return c.bucketURL() == o.bucketURL()
}

// bucketURL 是桶的地址，结尾带斜杠。
func (c *Client) bucketURL() string {
	if c.Endpoint == "" {
		return "https://" + c.Bucket + ".s3." + c.Region + ".amazonaws.com/"
	}
	ep := strings.TrimRight(c.Endpoint, "/")
	if c.VirtualHost {
		if u, err := url.Parse(ep); err == nil && u.Host != "" {
			u.Host = c.Bucket + "." + u.Host
			return u.String() + "/"
		}
	}
	return ep + "/" + c.Bucket + "/"
}

// ObjectURL 是对象的地址（不带签名，私有桶直接打开会被拒绝）。key 里的空格、问号、# 这些会转义，不会被当成参数。
func (c *Client) ObjectURL(key string) string { return c.bucketURL() + encode(key, false) }

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

var defaultHTTP = &http.Client{Transport: func() http.RoundTripper {
	t := netguard.Transport()
	// 大文件传完以后，服务器在这段时间里要给回应；整个请求的时间由调用方的 ctx 管。
	t.ResponseHeaderTimeout = 2 * time.Minute
	// 传图片时几张一起传，默认只留 2 个空闲连接，多出来的每次都要重新握手。
	t.MaxIdleConnsPerHost = 8
	return t
}()}

func (c *Client) do(ctx context.Context, method, key string, query url.Values, body io.Reader, size int64, payloadHash string, header http.Header) (*http.Response, error) {
	u := c.ObjectURL(key)
	if key == "" {
		// 桶本身（列表）：和官方 SDK 一样写成 /桶，不带结尾的斜杠。
		u = strings.TrimSuffix(u, "/")
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if query != nil {
		req.URL.RawQuery = query.Encode()
	}
	if body != nil {
		req.ContentLength = size
	}
	for k, vs := range header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	Sign(req, c.AccessKey, c.SecretKey, c.Region, payloadHash, c.now())
	hc := c.HTTP
	if hc == nil {
		hc = defaultHTTP
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return nil, readError(resp)
	}
	return resp, nil
}

func readError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	e := &Error{Status: resp.StatusCode}
	var x struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if xml.Unmarshal(b, &x) == nil && x.Code != "" {
		e.Code, e.Message = x.Code, x.Message
	} else if s := strings.TrimSpace(string(b)); s != "" {
		if len(s) > 200 {
			s = s[:200] + "…"
		}
		e.Message = s
	}
	return e
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
}

// PutBytes 上传一段数据。
func (c *Client) PutBytes(ctx context.Context, key string, data []byte, header http.Header) error {
	sum := sha256.Sum256(data)
	resp, err := c.do(ctx, http.MethodPut, key, nil, bytes.NewReader(data), int64(len(data)), hex.EncodeToString(sum[:]), header)
	if err != nil {
		return err
	}
	drain(resp)
	return nil
}

// PutFile 上传一个文件：先读一遍算出 SHA-256 签进请求，再边读边传，不把整个文件放进内存。
// 单个对象最大 5 GiB（S3 和 R2 不分片上传的上限）。
func (c *Client) PutFile(ctx context.Context, key, path string, header http.Header) error {
	_, err := c.PutFileIf(ctx, key, path, header, nil)
	return err
}

// PutFileIf 和 PutFile 一样，算完内容的 SHA-256（十六进制）先交给 check 看，它返回错误就不传。返回文件大小。
func (c *Client) PutFileIf(ctx context.Context, key, path string, header http.Header, check func(sum string) error) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return 0, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if check != nil {
		if err := check(sum); err != nil {
			return 0, err
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	// 包一层，免得 http 客户端把 *os.File 当成可以直接 sendfile 的特殊情况而忽略 ContentLength。
	resp, err := c.do(ctx, http.MethodPut, key, nil, io.LimitReader(f, size), size, sum, header)
	if err != nil {
		return 0, err
	}
	drain(resp)
	return size, nil
}

// Get 下载一个对象，返回内容和大小（不知道大小时是 -1）。用完要关掉。
func (c *Client) Get(ctx context.Context, key string) (io.ReadCloser, int64, error) {
	resp, err := c.do(ctx, http.MethodGet, key, nil, nil, 0, EmptyHash, nil)
	if err != nil {
		return nil, 0, err
	}
	return resp.Body, resp.ContentLength, nil
}

// Delete 删除一个对象；对象本来就不在也算成功。
func (c *Client) Delete(ctx context.Context, key string) error {
	resp, err := c.do(ctx, http.MethodDelete, key, nil, nil, 0, EmptyHash, nil)
	if err != nil {
		if NotFound(err) {
			return nil
		}
		return err
	}
	drain(resp)
	return nil
}

// List 列出以 prefix 开头的所有对象，按名字排序。
func (c *Client) List(ctx context.Context, prefix string) ([]Object, error) {
	return c.collect(ctx, prefix, "")
}

// ListDir 只列出 prefix 这一层的对象，不进子目录：下面放着几十万张图片也不会一页页翻过去。
func (c *Client) ListDir(ctx context.Context, prefix string) ([]Object, error) {
	return c.collect(ctx, prefix, "/")
}

func (c *Client) collect(ctx context.Context, prefix, delimiter string) ([]Object, error) {
	var out []Object
	err := c.walk(ctx, prefix, delimiter, func(page []Object) error {
		out = append(out, page...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// Walk 一页一页列出以 prefix 开头的对象（每页最多 1000 个），不用都放进内存。
func (c *Client) Walk(ctx context.Context, prefix string, fn func(page []Object) error) error {
	return c.walk(ctx, prefix, "", fn)
}

// walk 用 ListObjectsV2 列对象，自动翻页。delimiter 是 / 时只列这一层。
func (c *Client) walk(ctx context.Context, prefix, delimiter string, fn func(page []Object) error) error {
	token := ""
	for {
		q := url.Values{"list-type": {"2"}, "prefix": {prefix}}
		if delimiter != "" {
			q.Set("delimiter", delimiter)
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		resp, err := c.do(ctx, http.MethodGet, "", q, nil, 0, EmptyHash, nil)
		if err != nil {
			return err
		}
		var r struct {
			IsTruncated bool `xml:"IsTruncated"`
			Contents    []struct {
				Key          string `xml:"Key"`
				Size         int64  `xml:"Size"`
				LastModified string `xml:"LastModified"`
			} `xml:"Contents"`
			NextContinuationToken string `xml:"NextContinuationToken"`
		}
		err = xml.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&r)
		drain(resp)
		if err != nil {
			return say.Errorf("对象存储返回的列表看不懂：%w", err)
		}
		page := make([]Object, 0, len(r.Contents))
		for _, o := range r.Contents {
			t, _ := time.Parse(time.RFC3339, o.LastModified)
			page = append(page, Object{Key: o.Key, Size: o.Size, Modified: t})
		}
		if err := fn(page); err != nil {
			return err
		}
		if !r.IsTruncated || r.NextContinuationToken == "" {
			return nil
		}
		if r.NextContinuationToken == token {
			return say.New("对象存储的列表一直翻不到下一页")
		}
		token = r.NextContinuationToken
	}
}

// Sign 按 AWS 签名第 4 版（SigV4）给请求签名。签 host、Content-Type、Content-MD5、Cache-Control、Date、Range 和所有 x-amz-* 头，
// 查询参数按规范重新编码（请求里发出去的就是签过的那一串）。
func Sign(req *http.Request, accessKey, secretKey, region, payloadHash string, t time.Time) {
	amzDate := t.UTC().Format("20060102T150405Z")
	date := amzDate[:8]
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	headers := map[string]string{"host": req.URL.Host}
	for k, vs := range req.Header {
		lk := strings.ToLower(k)
		switch {
		case lk == "content-type", lk == "content-md5", lk == "cache-control", lk == "date", lk == "range", strings.HasPrefix(lk, "x-amz-"):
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

	if req.URL.Path == "" {
		req.URL.Path = "/"
	}
	uri := encode(req.URL.Path, false)
	req.URL.RawPath = uri
	query := canonicalQuery(req.URL.Query())
	req.URL.RawQuery = query
	creq := strings.Join([]string{req.Method, uri, query, ch.String(), signed, payloadHash}, "\n")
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

// canonicalQuery 把查询参数按名字（同名再按值）排序，名字和值都按 encode 编码，斜杠也编码。
func canonicalQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	pairs := make([]string, 0, len(q))
	for k, vs := range q {
		for _, v := range vs {
			pairs = append(pairs, encode(k, true)+"="+encode(v, true))
		}
	}
	sort.Strings(pairs)
	return strings.Join(pairs, "&")
}

func hmacSHA256(key []byte, msg string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(msg))
	return m.Sum(nil)
}

// encode 按 S3 的规则编码：除了字母、数字和 -_.~ 以外都写成 %XX；路径里的斜杠保留，查询参数里的斜杠也编码。
func encode(s string, slash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' || (c == '/' && !slash) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
