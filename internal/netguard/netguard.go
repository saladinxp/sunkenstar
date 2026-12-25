// Package netguard 管服务器往站长填的地址（群通知、AI 接口、图床、对象存储）发请求时能连到哪里。
//
// 本机和内网可以连：同一台机器上的 Ollama、同一个 Docker 网络里的程序、自己搭的 MinIO 都是这样接的。
// 云服务器的元数据地址不行：那里能拿到这台机器的临时密钥，正经的服务也不会放在那。
// 连的时候才看，看的是域名解析以后真正的 IP：填一个指向元数据地址的域名也过不去。
package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// ErrBlocked 表示要连的是元数据地址这类不该连的地方。会和别的网络错误一样原样写在后台，所以是英文。
var ErrBlocked = errors.New("refused to connect to a link-local or cloud metadata address")

// 不在链路本地网段里的几个元数据地址。
var metadata = []netip.Addr{
	netip.MustParseAddr("100.100.100.200"), // 阿里云
	netip.MustParseAddr("168.63.129.16"),   // Azure
	netip.MustParseAddr("192.0.0.192"),     // Oracle
	netip.MustParseAddr("fd00:ec2::254"),   // AWS 的 IPv6
}

// Blocked 说明 ip 不该连：链路本地（169.254.169.254 就在里面）、元数据、没指定的（0.0.0.0）、多播。
func Blocked(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsMulticast() {
		return true
	}
	for _, m := range metadata {
		if ip == m {
			return true
		}
	}
	return false
}

// BlockedHost 说明地址里直接写着一个不该连的 IP。域名要到连的时候才知道，见 Transport。
func BlockedHost(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && Blocked(ip)
}

// ---- 用户填的地址 ----
//
// 链接卡片、推送的地址是用户给的，不是站长：只能连公网上的，本机、内网的一概不连，
// 不然谁都能借服务器去看它旁边的机器。

// ErrPrivate 表示要连的是本机或者内网。
var ErrPrivate = errors.New("refused to connect to a private address")

// 标准库没算进"内网"、但也不是公网上的几段。198.18.0.0/15 不在里面：家里的服务器常用的透明代理（Clash 的 fake-ip）
// 把所有域名都解析到那一段，拦了就什么都连不上；真的内网几乎没人用它。
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // 运营商内部、Tailscale
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),   // 里面包着一个 IPv4 地址
	netip.MustParsePrefix("64:ff9b:1::/48"), // 同上
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001::/32"), // 同上
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), // 同上
}

// Private 说明 ip 不是公网上的地址。
func Private(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if Blocked(ip) || ip.IsLoopback() || ip.IsPrivate() || !ip.IsGlobalUnicast() {
		return true
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// Public 是只连公网的一个 RoundTripper，用户给的地址都用它。跳转的每一步也都要过它，所以要用在 http.Client 里。
//
// 服务器自己要走代理出去时（HTTPS_PROXY），域名是代理解析的，这里先自己解析一遍看是不是公网的；解析不了就不连。
func Public() http.RoundTripper {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second, Control: checkPublic}
	direct := http.DefaultTransport.(*http.Transport).Clone()
	direct.Proxy, direct.DialContext = nil, d.DialContext
	return &public{direct: direct, proxied: http.DefaultTransport.(*http.Transport).Clone(), via: http.ProxyFromEnvironment, lookup: net.DefaultResolver.LookupNetIP}
}

type public struct {
	direct, proxied *http.Transport
	via             func(*http.Request) (*url.URL, error)
	lookup          func(ctx context.Context, network, host string) ([]netip.Addr, error)
}

func (p *public) RoundTrip(r *http.Request) (*http.Response, error) {
	to, err := p.via(r)
	if err != nil {
		return nil, err
	}
	if to == nil {
		return p.direct.RoundTrip(r)
	}
	host := r.URL.Hostname()
	ips := []netip.Addr{}
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = append(ips, ip)
	} else if ips, err = p.lookup(r.Context(), "ip", host); err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if Private(ip) {
			return nil, ErrPrivate
		}
	}
	return p.proxied.RoundTrip(r)
}

func checkPublic(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if Private(ap.Addr()) {
		return ErrPrivate
	}
	return nil
}

// Local 说明 host 看着是本机、内网、同一个 Docker 网络里的：发到这里可以用 http。
func Local(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	return host == "localhost" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".internal")
}

// Transport 和 http.DefaultTransport 一样，只是连之前看一眼 IP。设了 HTTPS_PROXY 时连的是代理，对方的 IP 由代理去解析。
func Transport() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = DialContext
	return t
}

// DialContext 给自己建 http.Transport 的用。
var DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: check}).DialContext

// Default 是大家共用的一个，空闲的连接能接着用。要改参数的自己用 Transport 建一个。
var Default = Transport()

// check 在域名解析好、还没连的时候调用，一个域名有几个 IP 时每个都看。
func check(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if Blocked(ap.Addr()) {
		return ErrBlocked
	}
	return nil
}
