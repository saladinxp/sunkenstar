package web

import (
	"net/http"
	"net/netip"
	"strings"
)

// 站点套了 Cloudflare（DNS 开了橙色云朵）时，连过来的都是它的节点，访客的 IP 写在 CF-Connecting-IP 里。
// 只有连过来的确实是 Cloudflare 的地址才看这个头，别人自己写的不算。不用配置，开了、关了都自动对。
//
// 地址段来自 https://www.cloudflare.com/ips/ ，好几年才动一次。它加了新的而这里没有时，
// 从新节点来的访客显示成节点的 IP，别的不受影响。
var cloudflareNets = prefixes(
	"173.245.48.0/20 103.21.244.0/22 103.22.200.0/22 103.31.4.0/22 141.101.64.0/18 108.162.192.0/18 190.93.240.0/20 188.114.96.0/20 " +
		"197.234.240.0/22 198.41.128.0/17 162.158.0.0/15 104.16.0.0/13 104.24.0.0/14 172.64.0.0/13 131.0.72.0/22 " +
		"2400:cb00::/32 2606:4700::/32 2803:f800::/32 2405:b500::/32 2405:8100::/32 2a06:98c0::/29 2c0f:f248::/32")

func prefixes(s string) []netip.Prefix {
	var out []netip.Prefix
	for _, x := range strings.Fields(s) {
		out = append(out, netip.MustParsePrefix(x))
	}
	return out
}

// behindCloudflare 返回访客真正的 IP：ip 是 Cloudflare 的节点时用它带来的地址，不是或者没带就还是 ip。
func behindCloudflare(ip netip.Addr, h http.Header) netip.Addr {
	for _, p := range cloudflareNets {
		if p.Contains(ip) {
			if a, err := netip.ParseAddr(strings.TrimSpace(h.Get("CF-Connecting-IP"))); err == nil {
				return a.Unmap()
			}
			break
		}
	}
	return ip
}
