package web

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"sunkenstar/internal/config"
)

func TestCloudflareIP(t *testing.T) {
	var got string
	h := withClientInfo(&config.Config{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = client(r.Context()).ip
	}))
	for _, x := range []struct{ name, remote, xff, cf, want string }{
		{"橙云，前面有 Caddy", "127.0.0.1:1", "172.68.1.2", "203.0.113.9", "203.0.113.9"},
		{"橙云，nginx 会把它自己收到的也带上", "127.0.0.1:1", "203.0.113.9, 172.68.1.2", "203.0.113.9", "203.0.113.9"},
		{"橙云，IPv6 访客", "127.0.0.1:1", "2606:4700:10::1", "2001:db8::5", "2001:db8::5"},
		{"橙云，论坛直接对外", "104.23.1.1:1", "", "203.0.113.9", "203.0.113.9"},
		{"灰云，别人自己写的头不算", "127.0.0.1:1", "198.51.100.7", "203.0.113.9", "198.51.100.7"},
		{"没有反向代理，自己写的头也不算", "198.51.100.7:1", "172.68.1.2", "203.0.113.9", "198.51.100.7"},
		{"冒充 Cloudflare 的中间一跳", "127.0.0.1:1", "172.68.1.2, 198.51.100.7", "203.0.113.9", "198.51.100.7"},
		{"节点没带访客地址", "127.0.0.1:1", "172.68.1.2", "", "172.68.1.2"},
		{"带的不是地址", "127.0.0.1:1", "172.68.1.2", "abc", "172.68.1.2"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = x.remote
		if x.xff != "" {
			r.Header.Set("X-Forwarded-For", x.xff)
		}
		if x.cf != "" {
			r.Header.Set("CF-Connecting-IP", x.cf)
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		if got != x.want {
			t.Errorf("%s：得到 %s，应该是 %s", x.name, got, x.want)
		}
	}
}
