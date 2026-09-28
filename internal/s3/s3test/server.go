// Package s3test 是测试用的假对象存储：对象放在内存里，每个请求都重新算一遍签名来核对，
// 也检查请求体和签进去的 SHA-256 对不对得上。
package s3test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/s3"
)

// Server 是一个只有一个桶的假对象存储，用"服务地址/桶/路径"访问。
type Server struct {
	*httptest.Server
	Bucket    string
	AccessKey string
	SecretKey string
	Region    string
	// PageSize 是列表每页最多几个，用来测翻页；0 表示 1000。
	PageSize int

	mu      sync.Mutex
	objects map[string]object
	// Fail 不为空时，方法和路径（比如 "PUT /bucket/x"、"GET /bucket/?list"）以它开头的请求返回这个错误。
	Fail     map[string]int
	Requests []string
}

type object struct {
	data     []byte
	modified time.Time
	header   http.Header
}

// New 起一个假对象存储。
func New() *Server {
	s := &Server{Bucket: "forum", AccessKey: "test-ak", SecretKey: "test-sk", Region: "auto", objects: map[string]object{}, Fail: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	return s
}

// Client 返回能访问这个桶的客户端。
func (s *Server) Client() *s3.Client {
	return &s3.Client{Endpoint: s.URL, Region: s.Region, Bucket: s.Bucket, AccessKey: s.AccessKey, SecretKey: s.SecretKey}
}

// Put 直接放一个对象进去（不走网络）。
func (s *Server) Put(key string, data []byte, modified time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = object{data: data, modified: modified}
}

// Object 取出一个对象的内容。
func (s *Server) Object(key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.objects[key]
	return o.data, ok
}

// Header 取出上传对象时带的头。
func (s *Server) Header(key string) http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.objects[key].header
}

// Keys 列出所有对象的名字。
func (s *Server) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ks []string
	for k := range s.objects {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// SetFail 让以 prefix 开头的请求返回 status（0 表示取消）。
func (s *Server) SetFail(prefix string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if status == 0 {
		delete(s.Fail, prefix)
	} else {
		s.Fail[prefix] = status
	}
}

func xmlError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`, code, msg)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	line := r.Method + " " + r.URL.Path
	if r.URL.Query().Get("list-type") == "2" {
		line = r.Method + " /" + strings.Trim(r.URL.Path, "/") + "/?list"
	}
	s.mu.Lock()
	s.Requests = append(s.Requests, line)
	fail := 0
	for p, st := range s.Fail {
		if strings.HasPrefix(line, p) {
			fail = st
		}
	}
	s.mu.Unlock()

	// 核对签名：用收到的请求原样再签一遍，Authorization 要一模一样。
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential="+s.AccessKey+"/") {
		xmlError(w, http.StatusForbidden, "InvalidAccessKeyId", "The access key ID you provided does not exist in our records.")
		return
	}
	at, err := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
	if err != nil {
		xmlError(w, http.StatusForbidden, "AccessDenied", "bad date")
		return
	}
	hash := r.Header.Get("X-Amz-Content-Sha256")
	if sum := sha256.Sum256(body); hash != hex.EncodeToString(sum[:]) {
		xmlError(w, http.StatusBadRequest, "XAmzContentSHA256Mismatch", "The provided 'x-amz-content-sha256' header does not match what was computed.")
		return
	}
	check := r.Clone(r.Context())
	check.URL.Host = r.Host
	check.Header = r.Header.Clone()
	s3.Sign(check, s.AccessKey, s.SecretKey, s.Region, hash, at)
	if check.Header.Get("Authorization") != auth {
		xmlError(w, http.StatusForbidden, "SignatureDoesNotMatch", "The request signature we calculated does not match the signature you provided.")
		return
	}
	if fail != 0 {
		xmlError(w, fail, http.StatusText(fail), "injected failure")
		return
	}

	prefix := "/" + s.Bucket + "/"
	if r.URL.Path == "/"+s.Bucket {
		r.URL.Path = prefix
	}
	if !strings.HasPrefix(r.URL.Path, prefix) {
		xmlError(w, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist")
		return
	}
	key := strings.TrimPrefix(r.URL.Path, prefix)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && key == "":
		s.list(w, r)
	case r.Method == http.MethodPut:
		if r.ContentLength != int64(len(body)) {
			xmlError(w, http.StatusBadRequest, "IncompleteBody", "length mismatch")
			return
		}
		h := http.Header{}
		for _, k := range []string{"Content-Type", "Cache-Control"} {
			if v := r.Header.Get(k); v != "" {
				h.Set(k, v)
			}
		}
		s.objects[key] = object{data: body, modified: time.Now().UTC(), header: h}
		w.Header().Set("ETag", `"x"`)
	case r.Method == http.MethodGet:
		o, ok := s.objects[key]
		if !ok {
			xmlError(w, http.StatusNotFound, "NoSuchKey", "The specified key does not exist.")
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(o.data)))
		_, _ = w.Write(o.data)
	case r.Method == http.MethodDelete:
		delete(s.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		xmlError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "")
	}
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	pfx, after := q.Get("prefix"), q.Get("continuation-token")
	var keys []string
	for k := range s.objects {
		if strings.HasPrefix(k, pfx) && k > after {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	size := s.PageSize
	if size <= 0 {
		size = 1000
	}
	type content struct {
		Key          string
		LastModified string
		Size         int
	}
	res := struct {
		XMLName               xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ ListBucketResult"`
		Name                  string
		Prefix                string
		KeyCount              int
		IsTruncated           bool
		Contents              []content
		NextContinuationToken string `xml:",omitempty"`
	}{Name: s.Bucket, Prefix: pfx}
	if len(keys) > size {
		res.IsTruncated = true
		keys = keys[:size]
		res.NextContinuationToken = keys[len(keys)-1]
	}
	for _, k := range keys {
		o := s.objects[k]
		res.Contents = append(res.Contents, content{Key: k, LastModified: o.modified.UTC().Format("2006-01-02T15:04:05.000Z"), Size: len(o.data)})
	}
	res.KeyCount = len(keys)
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, xml.Header)
	_ = xml.NewEncoder(w).Encode(res)
}
