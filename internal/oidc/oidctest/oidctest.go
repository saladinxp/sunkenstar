// Package oidctest 是测试用的假的统一登录：和真的一样给说明、发授权码、换令牌、用私钥签 ID Token。
package oidctest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// 给论坛建的那个应用。
const (
	ID     = "forum id/1" // 带着要转义的字符：放在请求头里时要先编码
	Secret = "s3cret+/="
)

// Server 是假的统一登录。下面几个函数改它的行为，测各种不对的情况。
type Server struct {
	*httptest.Server
	t   testing.TB
	key *rsa.PrivateKey

	mu     sync.Mutex
	n      int
	codes  map[string]grant
	tokens map[string]map[string]any

	Meta   func(m map[string]any)                        // 改说明文件
	Claims func(c map[string]any)                        // 改 ID Token 里写的
	Sign   func(head map[string]any, body []byte) string // 换一种签法
	Info   map[string]any                                // 用户信息接口多给的几项；nil 是没有这个接口
	Style  string                                        // 密钥只能怎么带：basic、post，空的是都行
	Down   bool                                          // 什么都答 503
	Reads  int                                           // 说明被读了几次
	Tries  int                                           // 换了几次令牌
}

type grant struct {
	challenge, nonce, redirect string
	who                        map[string]any
}

// New 开一个，测试完自己关掉。
func New(t testing.TB) *Server {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{t: t, key: key, codes: map[string]grant{}, tokens: map[string]map[string]any{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

// Do 在锁里改它的行为。
func (s *Server) Do(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (s *Server) sign(claims map[string]any) string {
	body, _ := json.Marshal(claims)
	head := map[string]any{"alg": "RS256", "kid": "k1", "typ": "JWT"}
	if s.Sign != nil {
		return s.Sign(head, body)
	}
	return SignRS256(s.key, head, body)
}

// SignRS256 用 key 签一个 JWT。
func SignRS256(key *rsa.PrivateKey, head map[string]any, body []byte) string {
	h, _ := json.Marshal(head)
	msg := b64(h) + "." + b64(body)
	sum := sha256.Sum256([]byte(msg))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return msg + "." + b64(sig)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reply := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	if s.Down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		s.Reads++
		m := map[string]any{
			"issuer": s.URL, "authorization_endpoint": s.URL + "/authorize", "token_endpoint": s.URL + "/token", "jwks_uri": s.URL + "/keys",
			"id_token_signing_alg_values_supported": []string{"RS256", "HS256"},
		}
		if s.Info != nil {
			m["userinfo_endpoint"] = s.URL + "/me"
		}
		if s.Meta != nil {
			s.Meta(m)
		}
		reply(http.StatusOK, m)
	case "/keys":
		reply(http.StatusOK, map[string]any{"keys": []any{map[string]any{
			"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256", "n": b64(s.key.N.Bytes()), "e": b64(big.NewInt(int64(s.key.E)).Bytes()),
		}}})
	case "/token":
		s.Tries++
		_ = r.ParseForm()
		id, secret, basic := r.BasicAuth()
		if basic {
			id, _ = url.QueryUnescape(id)
			secret, _ = url.QueryUnescape(secret)
		} else {
			id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
		}
		if id != ID || secret != Secret || s.Style == "basic" && !basic || s.Style == "post" && basic {
			reply(http.StatusUnauthorized, map[string]string{"error": "invalid_client", "error_description": "Invalid client credentials"})
			return
		}
		g, ok := s.codes[r.PostForm.Get("code")]
		delete(s.codes, r.PostForm.Get("code")) // 只能用一次
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || r.PostForm.Get("redirect_uri") != g.redirect || b64(sum[:]) != g.challenge {
			reply(http.StatusBadRequest, map[string]string{"error": "invalid_grant", "error_description": "Code not valid"})
			return
		}
		now := time.Now()
		c := map[string]any{"iss": s.URL, "aud": ID, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "nonce": g.nonce}
		for k, v := range g.who {
			c[k] = v
		}
		if s.Claims != nil {
			s.Claims(c)
		}
		s.n++
		tok := fmt.Sprintf("tok-%d", s.n)
		s.tokens[tok] = g.who
		reply(http.StatusOK, map[string]any{"access_token": tok, "token_type": "Bearer", "expires_in": 300, "id_token": s.sign(c)})
	case "/me":
		who, ok := s.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok || s.Info == nil {
			reply(http.StatusUnauthorized, map[string]string{"error": "invalid_token"})
			return
		}
		m := map[string]any{"sub": who["sub"]}
		for k, v := range s.Info {
			m[k] = v
		}
		reply(http.StatusOK, m)
	default:
		http.NotFound(w, r)
	}
}

// Authorize 模拟 who 在那边登录好了：检查跳过去的地址，返回跳回来的完整地址。
func (s *Server) Authorize(location string, who map[string]any) string {
	s.t.Helper()
	u, err := url.Parse(location)
	if err != nil || !strings.HasPrefix(location, s.URL+"/authorize?") {
		s.t.Fatalf("没有跳到统一登录：%q", location)
	}
	q := u.Query()
	if q.Get("client_id") != ID || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" ||
		q.Get("state") == "" || q.Get("nonce") == "" || !strings.HasPrefix(q.Get("scope")+" ", "openid ") {
		s.t.Fatalf("授权地址缺参数：%s", location)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	code := fmt.Sprintf("code-%d", s.n)
	s.codes[code] = grant{q.Get("code_challenge"), q.Get("nonce"), q.Get("redirect_uri"), who}
	return q.Get("redirect_uri") + "?" + url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
}
