package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"sunkenstar/internal/say"
)

// 安装时顺便装好 Caddy：从系统自带的软件源装，把论坛的几行加进它的配置，等证书申请下来。
// 只在 80、443 端口没人用、或者用着的就是 Caddy 时才问。已经有的配置不改，只在后面加；加了以后读不通就退回原样。

const (
	caddyfile  = "/etc/caddy/Caddyfile"
	caddyTitle = "# 沉星（SunkenStar）\n"
)

// canCaddy 表示能替站长装好 Caddy：域名能申请证书、80 和 443 没被别的程序占着、有办法装。端口被占时 why 是给站长看的说明。
func canCaddy(base string) (ok bool, why string) {
	if caddyHost(base) == "" {
		return false, ""
	}
	_, missing := exec.LookPath("caddy")
	if missing == nil && runCmd("systemctl", "is-active", "--quiet", "caddy") == nil {
		return true, ""
	}
	for _, addr := range []string{":80", ":443"} {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return false, say.F("%s 端口已经有别的程序在用（比如 Nginx、Apache 或者面板），域名要在它那边转发，装完会告诉你转发到哪里。", addr[1:])
		}
		l.Close()
	}
	if missing != nil {
		_, missing = exec.LookPath("apt-get") // 只有 Debian、Ubuntu 自带的软件源里有它
	}
	return missing == nil, ""
}

// caddyHost 是能申请证书的域名；对外地址是 http 的、带端口的、是 IP 或者内网名字的，返回空的。
func caddyHost(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Port() != "" || !strings.Contains(u.Hostname(), ".") || net.ParseIP(u.Hostname()) != nil {
		return ""
	}
	return u.Hostname()
}

// caddyBlock 是 Caddyfile 里论坛的那几行，和 deploy/Caddyfile.example 一样。base 是空的时候写着"你的域名"。
func caddyBlock(base, target string) string {
	site, path := say.T("你的域名"), ""
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		site, path = u.Host, strings.Trim(u.Path, "/")
		if u.Scheme == "http" {
			site = "http://" + site // 这样写 Caddy 就不申请证书
		}
	}
	if path == "" {
		return fmt.Sprintf("%s {\n\t@compress not path /live\n\tencode @compress zstd gzip\n\treverse_proxy %s\n}\n", site, target)
	}
	return fmt.Sprintf("%s {\n\tredir /%s /%s/\n\thandle /%s/* {\n\t\t@compress not path /%s/live\n\t\tencode @compress zstd gzip\n\t\treverse_proxy %s\n\t}\n}\n", site, path, path, path, path, target)
}

// hasSite 表示 Caddyfile 里已经写了这个域名（注释里的不算）。
func hasSite(text, host string) bool {
	re := regexp.MustCompile(`(?i)(^|[\s,/])` + regexp.QuoteMeta(host) + `($|[\s,:/{])`)
	for line := range strings.Lines(text) {
		line, _, _ = strings.Cut(line, "#")
		if re.MatchString(line) {
			return true
		}
	}
	return false
}

// addSite 在 Caddyfile 里加上论坛。old 是上次安装时填的地址：域名填错了重来的，把那次加的几行换掉。
// 已经转发给论坛的原样返回；域名写在里面、但是给了别的网站，报错。
func addSite(text, old, base, target string) (string, error) {
	if old != "" && old != base {
		text = strings.Replace(text, caddyTitle+caddyBlock(old, target), "", 1)
	}
	if hasSite(text, caddyHost(base)) {
		if !strings.Contains(text, target) {
			return "", say.Errorf("%s 里已经有 %s，转发到了别的地方，没有动它", caddyfile, caddyHost(base))
		}
		return text, nil
	}
	if text = strings.TrimRight(text, "\n"); text != "" {
		text += "\n\n"
	}
	return text + caddyTitle + caddyBlock(base, target), nil
}

// setupCaddy 装好 Caddy，加上论坛的配置，再看看网址打不打得开。
func setupCaddy(w io.Writer, old, base, target string) error {
	host := caddyHost(base)
	if _, err := exec.LookPath("caddy"); err != nil {
		say.Fprintln(w, "正在装 Caddy，要一两分钟……")
		if err := installCaddy(); err != nil {
			return say.Errorf("系统自带的软件源里装不上它（Ubuntu 24.04、Debian 12 或者更新的才有），可以照 https://caddyserver.com/docs/install 装好，再运行一次安装命令。\n%w", err)
		}
	}
	was, err := os.ReadFile(caddyfile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	text, err := addSite(string(was), old, base, target)
	if err != nil {
		return err
	}
	if text != string(was) {
		// 直接往里写，不换文件：主人、权限和软链接都照旧。
		if err := os.WriteFile(caddyfile, []byte(text), 0o644); err != nil {
			return err
		}
	}
	if err := reloadCaddy(); err != nil {
		if text != string(was) {
			err = say.Errorf("加上论坛的配置以后它起不来，已经把 %s 退回原样。\n%w", caddyfile, errors.Join(err, os.WriteFile(caddyfile, was, 0o644)))
		}
		return err
	}
	// 还没解析就不等了，证书肯定下不来。
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupHost(ctx, host)
	if err != nil {
		say.Fprintf(w, "Caddy 好了，不过 %s 还没有解析。去域名服务商那里加一条 A 记录，指向这台服务器的 IP。\n", host)
	} else {
		say.Fprintf(w, "Caddy 好了，正在等 %s 的证书……\n", host)
		if waitHTTPS(host, "127.0.0.1:443", 45*time.Second) == nil {
			return nil
		}
		say.Fprintf(w, "\n证书还没申请下来。看看这两样：\n- %s 现在解析到 %s，是不是这台服务器的 IP；\n- 服务商的防火墙（安全组）有没有放行 80 和 443 端口。\n", host, say.List(ips))
	}
	say.Fprintln(w, "弄好以后不用重装，运行 sudo systemctl restart caddy，等一分钟再打开下面的网址。")
	return nil
}

// reloadCaddy 让 Caddy 用上新的配置。先读一遍，读不通就不去动正在跑的。
func reloadCaddy() error {
	if err := runCmd("caddy", "adapt", "--config", caddyfile, "--adapter", "caddyfile"); err != nil {
		return err
	}
	if err := runCmd("systemctl", "enable", "--quiet", "caddy"); err != nil {
		return err
	}
	if err := runCmd("systemctl", "reload-or-restart", "caddy"); err != nil {
		return say.Errorf("看日志：journalctl -u caddy -n 50\n%w", err)
	}
	return nil
}

// installCaddy 用 apt 装 Caddy。刚开机的服务器常常在自动更新，等它让出锁；软件列表没更新成也接着试，装得上就行。
func installCaddy() error {
	apt := []string{"DEBIAN_FRONTEND=noninteractive", "apt-get", "-q", "-y", "-o", "DPkg::Lock::Timeout=300"}
	update := runCmd("env", append(apt[:len(apt):len(apt)], "update")...)
	if err := runCmd("env", append(apt[:len(apt):len(apt)], "install", "caddy")...); err != nil {
		return errors.Join(update, err)
	}
	return nil
}

// waitHTTPS 等到 https://host 打得开：直接连本机的 Caddy（云服务器常常连不到自己的公网 IP），证书要是真的。
func waitHTTPS(host, addr string, limit time.Duration) error {
	c := http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	end := time.Now().Add(limit)
	for {
		res, err := c.Get("https://" + host + "/")
		if err == nil {
			res.Body.Close()
			return nil
		}
		if time.Now().After(end) {
			return err
		}
		time.Sleep(2 * time.Second)
	}
}
