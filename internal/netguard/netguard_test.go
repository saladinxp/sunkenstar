package netguard

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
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
