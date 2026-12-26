package oidc

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"sunkenstar/internal/oidc/oidctest"
)

func TestCheckURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://sso.example.com":                                            "https://sso.example.com",
		" https://sso.example.com/ ":                                         "https://sso.example.com",
		"https://sso.example.com/application/o/forum/":                       "https://sso.example.com/application/o/forum",
		"https://sso.example.com/realms/a/.well-known/openid-configuration":  "https://sso.example.com/realms/a",
		"https://sso.example.com/realms/a/.well-known/openid-configuration/": "https://sso.example.com/realms/a",
		"http://127.0.0.1:8080/realms/a":                                     "http://127.0.0.1:8080/realms/a",
		"http://keycloak:8080":                                               "http://keycloak:8080",
		"http://10.0.0.3":                                                    "http://10.0.0.3",
		"":                                                                   "", "sso.example.com": "", "ftp://sso.example.com": "", "http://sso.example.com": "", "https://a:b@sso.example.com": "",
		"https://sso.example.com/?x=1": "", "https://sso.example.com/#a": "", "https://sso. example.com": "", "http://169.254.169.254/": "",
		"https://169.254.169.254": "", "javascript:alert(1)": "", "https://": "",
	} {
		if got, err := CheckURL(in); got != want || (err == nil) != (want != "") {
			t.Errorf("%q：%q %v，想要 %q", in, got, err, want)
		}
	}
}

func client(s *oidctest.Server) *Client {
	return New(Config{Issuer: s.URL, ID: oidctest.ID, Secret: oidctest.Secret, Callback: "https://forum.test/oauth/oidc/callback"}, "test")
}

// login 走一遍登录，返回对方说的这个人。
func login(t *testing.T, s *oidctest.Server, c *Client, who map[string]any) (*User, error) {
	t.Helper()
	nonce, verifier := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	to, err := c.AuthURL(t.Context(), "st", nonce, verifier)
	if err != nil {
		return nil, err
	}
	back, _ := url.Parse(s.Authorize(to, who))
	return c.Finish(t.Context(), back.Query().Get("code"), nonce, verifier)
}

func TestFinish(t *testing.T) {
	who := map[string]any{"sub": "u-1", "email": "Li@Corp.example", "email_verified": true, "preferred_username": "lilei", "name": "李雷"}
	for _, style := range []string{"", "basic", "post"} {
		s := oidctest.New(t)
		s.Style = style
		c := client(s)
		u, err := login(t, s, c, who)
		if err != nil || *u != (User{Subject: "u-1", Username: "lilei", Name: "李雷", Email: "Li@Corp.example", EmailOK: true}) {
			t.Fatalf("%q：%+v %v", style, u, err)
		}
		// 密钥怎么带试出来以后记住了，说明也不用再读。
		tries := s.Tries
		if _, err := login(t, s, c, who); err != nil || s.Tries != tries+1 || s.Reads != 1 {
			t.Fatalf("%q 第二次：%v，换了 %d 次令牌，读了 %d 次说明", style, err, s.Tries-tries, s.Reads)
		}
	}

	// ID Token 里没有邮箱的，去用户信息接口问。
	s := oidctest.New(t)
	s.Info = map[string]any{"email": "li@corp.example", "email_verified": "true", "preferred_username": "lilei", "nickname": "小李"}
	if u, err := login(t, s, client(s), map[string]any{"sub": "u-1"}); err != nil || u.Email != "li@corp.example" || !u.EmailOK || u.Username != "lilei" || u.Name != "小李" || u.InfoErr != nil {
		t.Fatalf("用户信息接口：%+v %v", u, err)
	}
	// 没说验证过的邮箱（Microsoft Entra）不能当成验证过。
	s.Info = nil
	if u, err := login(t, s, client(s), map[string]any{"sub": "u-1", "email": "boss@corp.example"}); err != nil || u.EmailOK || u.Email != "boss@corp.example" {
		t.Fatalf("没验证过的邮箱：%+v %v", u, err)
	}
	// 用户信息接口说的是另一个人：不听它的，人还是 ID Token 里那个。
	s.Info = map[string]any{"sub": "u-2", "email": "other@corp.example", "email_verified": true}
	if u, err := login(t, s, client(s), map[string]any{"sub": "u-1"}); err != nil || u.Email != "" || u.InfoErr == nil || u.Subject != "u-1" {
		t.Fatalf("另一个人：%+v %v", u, err)
	}
}

// ID Token 有一点不对都不能让人进来。
func TestFinishRefuses(t *testing.T) {
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	for name, set := range map[string]func(s *oidctest.Server){
		"别人发的":    func(s *oidctest.Server) { s.Claims = func(c map[string]any) { c["iss"] = "https://evil.example" } },
		"发给别的应用的": func(s *oidctest.Server) { s.Claims = func(c map[string]any) { c["aud"] = "other" } },
		"几个应用共用的": func(s *oidctest.Server) {
			s.Claims = func(c map[string]any) { c["aud"], c["azp"] = []string{"other", oidctest.ID}, "other" }
		},
		"过期了": func(s *oidctest.Server) {
			s.Claims = func(c map[string]any) { c["exp"] = time.Now().Add(-time.Minute).Unix() }
		},
		"不是这一次的":   func(s *oidctest.Server) { s.Claims = func(c map[string]any) { c["nonce"] = "old" } },
		"没有 nonce": func(s *oidctest.Server) { s.Claims = func(c map[string]any) { delete(c, "nonce") } },
		"没有用户 ID":  func(s *oidctest.Server) { s.Claims = func(c map[string]any) { delete(c, "sub") } },
		"换了钥匙签的": func(s *oidctest.Server) {
			s.Sign = func(h map[string]any, b []byte) string { return oidctest.SignRS256(other, h, b) }
		},
		"没签名": func(s *oidctest.Server) {
			s.Sign = func(_ map[string]any, b []byte) string { return b64([]byte(`{"alg":"none"}`)) + "." + b64(b) + "." }
		},
		"用共享密钥签的": func(s *oidctest.Server) {
			s.Sign = func(_ map[string]any, b []byte) string {
				msg := b64([]byte(`{"alg":"HS256"}`)) + "." + b64(b)
				m := hmac.New(sha256.New, []byte(oidctest.Secret))
				m.Write([]byte(msg))
				return msg + "." + b64(m.Sum(nil))
			}
		},
		"没给":  func(s *oidctest.Server) { s.Sign = func(map[string]any, []byte) string { return "" } },
		"是乱的": func(s *oidctest.Server) { s.Sign = func(map[string]any, []byte) string { return "a.b" } },
	} {
		t.Run(name, func(t *testing.T) {
			s := oidctest.New(t)
			set(s)
			if u, err := login(t, s, client(s), map[string]any{"sub": "u-1"}); err == nil {
				t.Errorf("进来了：%+v", u)
			}
		})
	}
	// 授权码是别人的（code_verifier 对不上）。
	s := oidctest.New(t)
	c := client(s)
	to, err := c.AuthURL(t.Context(), "st", "n", oauth2.GenerateVerifier())
	if err != nil {
		t.Fatal(err)
	}
	back, _ := url.Parse(s.Authorize(to, map[string]any{"sub": "u-1"}))
	if u, err := c.Finish(t.Context(), back.Query().Get("code"), "n", oauth2.GenerateVerifier()); err == nil {
		t.Errorf("PKCE 对不上：%+v", u)
	}
	// 出发时没记 nonce 的不能过。
	if u, err := c.Finish(t.Context(), "x", "", "v"); err == nil {
		t.Errorf("没有 nonce：%+v", u)
	}
}

func TestScopes(t *testing.T) {
	for _, x := range []struct {
		has  any
		want string
	}{{nil, "openid email profile"}, {[]string{"openid", "email"}, "openid email"}, {[]string{"openid"}, "openid"}} {
		s := oidctest.New(t)
		s.Meta = func(m map[string]any) {
			if x.has != nil {
				m["scopes_supported"] = x.has
			}
		}
		to, err := client(s).AuthURL(t.Context(), "st", "n", "v")
		if err != nil {
			t.Fatal(err)
		}
		if u, _ := url.Parse(to); u.Query().Get("scope") != x.want {
			t.Errorf("%v：%q", x.has, u.Query().Get("scope"))
		}
	}
}

// 对方坏了：不让每个人都去等，读过的接着用。
func TestDown(t *testing.T) {
	s := oidctest.New(t)
	c := client(s)
	s.Do(func() { s.Down = true })
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := c.AuthURL(t.Context(), "st", "n", "v"); err == nil {
				t.Error("对方坏了还能出发")
			}
		})
	}
	wg.Wait()
	c.tried = time.Now().Add(-retry)
	s.Do(func() { s.Down = false })
	// 点登录的人走了，也要读完给后面的人用。
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.AuthURL(gone, "st", "n", "v"); err != nil || s.Reads != 1 {
		t.Fatalf("好了以后：%v，读了 %d 次", err, s.Reads)
	}
	// 过了一小时要重新读，这时对方又坏了：接着用以前读到的。
	c.now.Load().at = time.Now().Add(-keep)
	s.Do(func() { s.Down = true })
	if _, err := c.AuthURL(t.Context(), "st", "n", "v"); err != nil {
		t.Fatalf("用旧的说明：%v", err)
	}
}

func TestCheck(t *testing.T) {
	ok := oidctest.New(t)
	if err := client(ok).Check(t.Context()); err != nil {
		t.Fatalf("都对：%v", err)
	}
	slash := oidctest.New(t)
	slash.Meta = func(m map[string]any) { m["issuer"] = slash.URL + "/" }
	slash.Claims = func(c map[string]any) { c["iss"] = slash.URL + "/" }
	if err := client(slash).Check(t.Context()); err != nil {
		t.Fatalf("只差一个斜杠：%v", err)
	}
	if _, err := login(t, slash, client(slash), map[string]any{"sub": "1"}); err != nil {
		t.Fatalf("只差一个斜杠：%v", err)
	}
	for _, style := range []string{"basic", "post"} {
		s := oidctest.New(t)
		s.Style = style
		if err := client(s).Check(t.Context()); err != nil {
			t.Errorf("密钥只能放在 %s 里：%v", style, err)
		}
	}

	bad := func(name, why, msg string, err error) {
		t.Helper()
		var e *Error
		if !errors.As(err, &e) || e.Why != why || !strings.Contains(e.Msg, msg) {
			t.Errorf("%s：%v，想要 %s %s", name, err, why, msg)
		}
	}
	meta := func(f func(m map[string]any)) error {
		s := oidctest.New(t)
		s.Meta = f
		return client(s).Check(t.Context())
	}
	c := client(ok)
	c.Secret = "wrong"
	bad("密钥错了", WhyAuth, "Invalid client credentials", c.Check(t.Context()))
	c = client(ok)
	c.Issuer += "/realms/none"
	bad("路径少了", WhyNone, "", c.Check(t.Context()))
	bad("对方说的地址不一样", WhyIssuer, "http://sso", meta(func(m map[string]any) { m["issuer"] = "http://sso.example.com" }))
	bad("不是说明", WhyNone, "", meta(func(m map[string]any) { clear(m); m["hello"] = "world" }))
	bad("接口是 http 的", WhyURL, "http://sso.example.com/token", meta(func(m map[string]any) { m["token_endpoint"] = "http://sso.example.com/token" }))
	bad("登录页不是网址", WhyURL, "javascript", meta(func(m map[string]any) { m["authorization_endpoint"] = "javascript:alert(1)" }))
	bad("接口在元数据地址上", WhyURL, "169.254", meta(func(m map[string]any) { m["userinfo_endpoint"] = "http://169.254.169.254/x" }))
	bad("没给公钥", WhyURL, "", meta(func(m map[string]any) { delete(m, "jwks_uri") }))
	bad("只会共享密钥", WhyAlg, "HS256", meta(func(m map[string]any) { m["id_token_signing_alg_values_supported"] = []string{"HS256"} }))
	bad("换令牌的接口没有", WhyToken, "/nope", meta(func(m map[string]any) { m["token_endpoint"] = m["issuer"].(string) + "/nope" }))

	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{}})
	}))
	defer empty.Close()
	bad("一把公钥都没有", WhyAlg, "", meta(func(m map[string]any) { m["jwks_uri"] = empty.URL }))

	moved := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://new.example.com"+r.URL.Path, http.StatusMovedPermanently)
	}))
	defer moved.Close()
	c = client(ok)
	c.Issuer = moved.URL + "/realms/a"
	err := c.Check(t.Context())
	bad("搬家了", WhyMoved, "https://new.example.com/realms/a", err)
	if strings.Contains(err.Error(), "well-known") {
		t.Errorf("要给能直接填的地址：%v", err)
	}
	moved.Close()
	bad("连不上", WhyNet, "refused", c.Check(t.Context()))
}
