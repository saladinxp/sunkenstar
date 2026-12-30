package web

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"sunkenstar/internal/config"
)

func TestStarting(t *testing.T) {
	cfg, err := config.Load([]string{"--data-dir", t.TempDir(), "--site-name", "星港", "--base-url", "https://example.com/bbs"})
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewStarting(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s)
	defer ts.Close()
	do := func(method, path string) (*http.Response, string) {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, nil)
		req.Header.Set("Accept-Language", "zh-CN")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, string(b)
	}
	res, body := do("GET", "/bbs/t/12?page=3")
	if res.StatusCode != http.StatusServiceUnavailable || res.Header.Get("Retry-After") == "" || res.Header.Get("Refresh") == "" {
		t.Fatalf("应该是 503，隔几秒再来：%d %v", res.StatusCode, res.Header)
	}
	for _, want := range []string{"正在升级，马上就好", "星港", "noindex", `href="/bbs/t/12?page=3"`} {
		if !strings.Contains(body, want) {
			t.Errorf("页面里没有 %q", want)
		}
	}
	// 健康检查要过，不然备份到一半会被当成坏了关掉。
	if res, body := do("GET", "/healthz"); res.StatusCode != http.StatusOK || body != StartingBody {
		t.Fatalf("健康检查：%d %q", res.StatusCode, body)
	}
	if res, body := do("POST", "/bbs/t/12/reply"); res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, `href="/`) {
		t.Fatalf("提交：%d", res.StatusCode)
	}
	// 外接应用、脚本等着的是 JSON，和论坛平时的错误一个样子
	for _, path := range []string{"/bbs/api/v1/me", "/bbs/api/mcp"} {
		res, body := do("GET", path)
		var got struct {
			Error struct{ Code, Message string }
		}
		if err := json.Unmarshal([]byte(body), &got); err != nil || got.Error.Code != "starting" || !strings.Contains(got.Error.Message, "正在升级") ||
			res.StatusCode != http.StatusServiceUnavailable || res.Header.Get("Retry-After") == "" || res.Header.Get("Refresh") != "" {
			t.Errorf("%s：%d %v %s", path, res.StatusCode, res.Header, body)
		}
	}
	s.Handoff(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	if res, _ := do("GET", "/healthz"); res.StatusCode != http.StatusTeapot {
		t.Fatalf("论坛好了以后应该交过去：%d", res.StatusCode)
	}
}
