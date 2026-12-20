// Package netguard 管服务器往站长填的地址（群通知、AI 接口、图床、对象存储）发请求时能连到哪里。
//
// 本机和内网可以连：同一台机器上的 Ollama、同一个 Docker 网络里的程序、自己搭的 MinIO 都是这样接的。
// 云服务器的元数据地址不行：那里能拿到这台机器的临时密钥，正经的服务也不会放在那。
// 连的时候才看，看的是域名解析以后真正的 IP：填一个指向元数据地址的域名也过不去。
package netguard

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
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
