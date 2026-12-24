package netguard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"testing"
)

func TestBlocked(t *testing.T) {
	for ip, want := range map[string]bool{
		"169.254.169.254": true, "::ffff:169.254.169.254": true, "fe80::1": true, "fe80::1%eth0": true,
		"100.100.100.200": true, "fd00:ec2::254": true, "168.63.129.16": true,
		"0.0.0.0": true, "::": true, "224.0.0.1": true, "ff02::1": true,
		"127.0.0.1": false, "::1": false, "10.0.0.5": false, "192.168.1.2": false, "172.17.0.2": false,
		"100.64.0.1": false, "fd12:3456::1": false, "1.1.1.1": false, "2606:4700::1111": false,
	} {
		if got := Blocked(netip.MustParseAddr(ip)); got != want {
			t.Errorf("Blocked(%s) = %v", ip, got)
		}
	}
}

// 连的时候才看 IP：本机能连，元数据地址一个包也不发。
func TestTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	tr := Transport()
	tr.Proxy = nil
	c := &http.Client{Transport: tr}
	res, err := c.Get(srv.URL)
	if err != nil {
		t.Fatalf("本机该能连：%v", err)
	}
	res.Body.Close()
	for _, u := range []string{"http://169.254.169.254/latest/meta-data/", "https://100.100.100.200/", "http://0.0.0.0:1/"} {
		if _, err := c.Get(u); !errors.Is(err, ErrBlocked) {
			t.Errorf("%s：%v", u, err)
		}
	}
}

func TestPrivate(t *testing.T) {
	for ip, want := range map[string]bool{
		"127.0.0.1": true, "::1": true, "10.0.0.5": true, "192.168.1.2": true, "172.17.0.2": true, "100.64.0.1": true, "fd12:3456::1": true,
		"::ffff:127.0.0.1": true, "::ffff:10.0.0.1": true, "64:ff9b::7f00:1": true, "2002:7f00:1::": true, "169.254.169.254": true,
		"0.0.0.0": true, "0.1.2.3": true, "255.255.255.255": true, "fe80::1%eth0": true, "ff02::1": true,
		"1.1.1.1": false, "8.8.8.8": false, "172.15.0.1": false, "172.32.0.1": false, "198.18.0.1": false, "2606:4700::1111": false, "2400:3200::1": false,
	} {
		if got := Private(netip.MustParseAddr(ip)); got != want {
			t.Errorf("Private(%s) = %v", ip, got)
		}
	}
}

// 会员给的地址连不到本机，跳转过去的也不行。
func TestPublic(t *testing.T) {
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(k, "")
	}
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit = true }))
	defer srv.Close()
	c := &http.Client{Transport: Public()}
	for _, u := range []string{srv.URL, "http://localhost:" + srv.URL[len("http://127.0.0.1:"):], "http://10.0.0.1/", "http://169.254.169.254/"} {
		if _, err := c.Get(u); !errors.Is(err, ErrPrivate) {
			t.Errorf("%s：%v", u, err)
		}
	}
	if hit {
		t.Fatal("连到本机了")
	}
}

// 走代理时先自己解析一遍。
func TestPublicProxied(t *testing.T) {
	p := Public().(*public)
	p.lookup = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		if host == "inside.example.com" {
			return []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("10.0.0.1")}, nil
		}
		return nil, errors.New("no such host")
	}
	var asked []string
	proxy := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { asked = append(asked, r.Host) }))
	defer proxy.Close()
	to, _ := url.Parse(proxy.URL)
	p.proxied.Proxy = http.ProxyURL(to)
	p.via = func(*http.Request) (*url.URL, error) { return to, nil }
	c := &http.Client{Transport: p}
	for u, want := range map[string]error{"http://inside.example.com/": ErrPrivate, "http://127.0.0.1/": ErrPrivate, "http://nowhere.example.com/": nil} {
		if _, err := c.Get(u); err == nil || want != nil && !errors.Is(err, want) {
			t.Errorf("%s：%v", u, err)
		}
	}
	if res, err := c.Get("http://1.1.1.1/"); err != nil {
		t.Error(err)
	} else {
		res.Body.Close()
	}
	if len(asked) != 1 || asked[0] != "1.1.1.1" {
		t.Errorf("代理收到 %v", asked)
	}
}
