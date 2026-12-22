package backup

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"sunkenstar/internal/netguard"
	"sunkenstar/internal/say"
)

// FetchError 是从旧站拉取失败的原因。Code 给调用方换成自己的说法（命令行的中文、网页上的翻译）。
type FetchError struct {
	Code   string // url、insecure、redirect、token、busy、not_forum、status、network
	Host   string
	Status int   // Code 为 status 时是旧站返回的 HTTP 状态码
	Err    error // Code 为 network 时是原始错误
}

func (e *FetchError) Error() string {
	switch e.Code {
	case "url":
		return say.T("旧站地址格式不对")
	case "insecure":
		return say.T("旧站地址要用 https://，令牌不能明文传输")
	case "redirect":
		return say.T("旧站把请求转到了别的主机或 http://，为了令牌安全不跟过去；请直接填最终的地址")
	case "token":
		return say.T("旧站说迁移令牌不对或者已经过期（有效期 30 分钟，完整拉取一次就作废），请在旧站重新生成")
	case "busy":
		return say.T("旧站正在导出给另一个请求，等它结束再试")
	case "not_forum":
		return say.F("%s 不像是沉星论坛（版本太旧，或者地址不对）", e.Host)
	case "status":
		return say.F("旧站返回 HTTP %d", e.Status)
	}
	return say.F("连不上旧站：%v", e.Err)
}

func (e *FetchError) Unwrap() error { return e.Err }

// MigrateURL 检查旧站地址并补全成导出地址（…/migrate/export）。只接受 https://，本机地址除外。
func MigrateURL(site string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(site))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, &FetchError{Code: "url"}
	}
	if u.Scheme != "https" && !IsLoopback(u.Hostname()) {
		return nil, &FetchError{Code: "insecure", Host: u.Host}
	}
	if !strings.HasSuffix(u.Path, "/migrate/export") {
		u.Path = strings.TrimRight(u.Path, "/") + "/migrate/export"
	}
	u.RawQuery, u.Fragment = "", ""
	return u, nil
}

// Fetch 用迁移令牌从旧站拉取备份包（旧站后台"备份 → 迁移到新服务器"生成的令牌）。
// 令牌只发给填的那个主机：旧站把请求转到别的主机或 http:// 时不跟过去。
// 返回的 Body 由调用方关闭；读到一半旧站断开时，读的人会拿到错误，恢复整个回滚。
func Fetch(ctx context.Context, site, token, userAgent string) (io.ReadCloser, error) {
	u, err := MigrateURL(site)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, &FetchError{Code: "url"}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("User-Agent", userAgent)
	c := &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           netguard.DialContext,
			ForceAttemptHTTP2:     true, // 自己给了 DialContext 时默认不用 HTTP/2
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: 10 * time.Minute, // 旧站先做 SQLite 快照才开始传
		},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if r.URL.Host != u.Host || (r.URL.Scheme != "https" && !IsLoopback(r.URL.Hostname())) {
				return &FetchError{Code: "redirect", Host: r.URL.Host}
			}
			return nil
		},
	}
	resp, err := c.Do(req)
	if err != nil {
		if fe := (*FetchError)(nil); errors.As(err, &fe) {
			return nil, fe
		}
		return nil, &FetchError{Code: "network", Host: u.Host, Err: err}
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, &FetchError{Code: "token", Host: u.Host, Status: resp.StatusCode}
	case http.StatusConflict:
		return nil, &FetchError{Code: "busy", Host: u.Host, Status: resp.StatusCode}
	case http.StatusNotFound:
		return nil, &FetchError{Code: "not_forum", Host: u.Host, Status: resp.StatusCode}
	}
	return nil, &FetchError{Code: "status", Host: u.Host, Status: resp.StatusCode}
}

// IsLoopback 判断是不是本机地址（在本机试用、测试时可以用 http://）。
func IsLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
