package backup

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMigrateURL(t *testing.T) {
	for _, c := range []struct{ in, want, code string }{
		{"https://forum.example.com", "https://forum.example.com/migrate/export", ""},
		{" https://forum.example.com/bbs/ ", "https://forum.example.com/bbs/migrate/export", ""},
		{"https://forum.example.com/migrate/export?x=1#y", "https://forum.example.com/migrate/export", ""},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080/migrate/export", ""},
		{"http://localhost:8080", "http://localhost:8080/migrate/export", ""},
		{"http://[::1]:8080", "http://[::1]:8080/migrate/export", ""},
		{"http://forum.example.com", "", "insecure"},
		{"forum.example.com", "", "url"},
		{"ftp://forum.example.com", "", "url"},
		{"", "", "url"},
	} {
		u, err := MigrateURL(c.in)
		var fe *FetchError
		switch {
		case c.code != "":
			if !errors.As(err, &fe) || fe.Code != c.code {
				t.Errorf("%q：%v，应为 %s", c.in, err, c.code)
			}
		case err != nil || u.String() != c.want:
			t.Errorf("%q → %v %v，应为 %q", c.in, u, err, c.want)
		}
	}
}

func TestFetch(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("令牌被带到了别的主机")
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("Authorization") {
		case "Bearer good":
			if r.URL.Path != "/migrate/export" || r.UserAgent() != "test/1" {
				t.Errorf("请求：%s %q", r.URL.Path, r.UserAgent())
			}
			_, _ = io.WriteString(w, "PACK")
		case "Bearer busy":
			w.WriteHeader(http.StatusConflict)
		case "Bearer old":
			http.NotFound(w, r)
		case "Bearer broken":
			w.WriteHeader(http.StatusBadGateway)
		case "Bearer away":
			http.Redirect(w, r, other.URL+"/migrate/export", http.StatusFound)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()

	rc, err := Fetch(context.Background(), srv.URL, "good", "test/1")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "PACK" {
		t.Fatalf("拉到 %q", b)
	}
	for token, code := range map[string]string{"bad": "token", "busy": "busy", "old": "not_forum", "broken": "status", "away": "redirect"} {
		_, err := Fetch(context.Background(), srv.URL, token, "test/1")
		var fe *FetchError
		if !errors.As(err, &fe) || fe.Code != code {
			t.Errorf("令牌 %s：%v，应为 %s", token, err, code)
			continue
		}
		if code == "status" && fe.Status != http.StatusBadGateway {
			t.Errorf("状态码 %d", fe.Status)
		}
	}
	// 连不上
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	_, err = Fetch(context.Background(), dead.URL, "good", "test/1")
	var fe *FetchError
	if !errors.As(err, &fe) || fe.Code != "network" || fe.Err == nil {
		t.Errorf("连不上：%v", err)
	}
}
