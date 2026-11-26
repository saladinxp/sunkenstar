package turnstile

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fake 是一个假的核对接口：令牌 ok-<动作> 通过并返回那个动作，其他按表里的回答。
func fake(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if err := r.ParseForm(); err != nil {
			t.Error(err)
		}
		seen = append(seen, r.UserAgent()+"|"+r.PostForm.Get("secret")+"|"+r.PostForm.Get("response"))
		tok := r.PostForm.Get("response")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.PostForm.Get("secret") != "s3cret":
			w.Write([]byte(`{"success":false,"error-codes":["invalid-input-secret"]}`))
		case strings.HasPrefix(tok, "ok-"):
			w.Write([]byte(`{"success":true,"action":"` + strings.TrimPrefix(tok, "ok-") + `","hostname":"forum.example.com","error-codes":[]}`))
		case tok == "noaction":
			w.Write([]byte(`{"success":true,"error-codes":[]}`))
		case tok == "boom":
			http.Error(w, "oops", http.StatusBadGateway)
		case tok == "garbage":
			w.Write([]byte(`<html>`))
		case tok == "internal":
			w.Write([]byte(`{"success":false,"error-codes":["internal-error"]}`))
		default:
			w.Write([]byte(`{"success":false,"error-codes":["timeout-or-duplicate"]}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func TestVerify(t *testing.T) {
	srv, seen := fake(t)
	c := &Client{Secret: "s3cret", UserAgent: "SunkenStar/test", URL: srv.URL}
	ctx := context.Background()
	for _, tc := range []struct {
		token, action string
		want          error
	}{
		{"ok-register", "register", nil},
		{"  ok-login\n", "login", nil},
		{"noaction", "login", nil},          // 对方没返回动作名时不比较
		{"ok-login", "", nil},               // 不要求动作名
		{"ok-login", "register", ErrFailed}, // 别的表单的令牌
		{"spent", "login", ErrFailed},
		{"", "login", ErrMissing},
		{"   ", "login", ErrMissing},
		{strings.Repeat("x", MaxToken+1), "login", ErrFailed},
		{"boom", "login", ErrUnavailable},
		{"garbage", "login", ErrUnavailable},
		{"internal", "login", ErrUnavailable},
	} {
		err := c.Verify(ctx, tc.token, tc.action)
		if tc.want == nil && err != nil || tc.want != nil && !errors.Is(err, tc.want) {
			t.Errorf("Verify(%.20q, %q) = %v, want %v", tc.token, tc.action, err, tc.want)
		}
	}
	// 空的、太长的不送去核对；送去的带着 secret、令牌（去掉首尾空白）和 User-Agent。
	if len(*seen) != 9 {
		t.Errorf("送去核对了 %d 次：%q", len(*seen), *seen)
	}
	if got := (*seen)[1]; got != "SunkenStar/test|s3cret|ok-login" {
		t.Errorf("请求 %q", got)
	}

	t.Run("secret 不对", func(t *testing.T) {
		bad := &Client{Secret: "wrong", URL: srv.URL}
		if err := bad.Verify(ctx, "ok-login", "login"); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "invalid-input-secret") {
			t.Errorf("站长配错了 secret 不是访客的错：%v", err)
		}
	})
	t.Run("连不上", func(t *testing.T) {
		gone := httptest.NewServer(http.NotFoundHandler())
		gone.Close()
		c := &Client{Secret: "s3cret", URL: gone.URL}
		if err := c.Verify(ctx, "ok-login", "login"); !errors.Is(err, ErrUnavailable) {
			t.Errorf("连不上：%v", err)
		}
	})
}
