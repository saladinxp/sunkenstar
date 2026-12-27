package web

import (
	"cmp"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"sunkenstar/internal/config"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/say"
	"sunkenstar/internal/web/views"
)

// ---- 后台：对外网址 ----
//
// 常见的是先用 IP 装好、过几天再绑域名。邮件里的链接、第三方登录的回调、Passkey 都按对外网址来，
// 填错了会把站长自己关在外面（填成 https 而网站只有 http 时，登录 Cookie 存不下来）。
// 所以只收"正在用的这个"：先用新网址打开后台，再来这里改，能提交上来就说明它真的能用。

// baseData 是"对外网址"那一块。
func (s *Server) baseData(r *http.Request) views.BaseData {
	return views.BaseData{
		Form:   views.ConfForm{V: map[string]string{"base_url": s.baseURL()}},
		Locked: s.lockedText(config.KeyBaseURL),
		Here:   s.otherHost(r),
	}
}

func (s *Server) baseSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	if s.lockedText(config.KeyBaseURL) != "" {
		redirect(w, r, "/admin/site#base")
		return
	}
	in := formText(r, "base_url")
	show := func(status int, fill func(*views.ConfForm)) {
		s.renderSiteAdmin(w, r, status, func(d *views.SiteData) {
			d.Base.Form.V["base_url"] = in
			fill(&d.Base.Form)
		})
	}
	base, msg := s.checkBase(r, in)
	if msg != "" {
		show(http.StatusUnprocessableEntity, func(f *views.ConfForm) { f.Errors = map[string]string{"base_url": msg} })
		return
	}
	if s.saveConf(r, "site", say.T("对外网址 ")+base, []config.Setting{{Key: config.KeyBaseURL, Value: base}}, func(msg string) {
		show(http.StatusInternalServerError, func(f *views.ConfForm) { f.SaveErr = msg })
	}) {
		redirect(w, r, "/admin/site?done=1")
	}
}

// checkBase 检查填的对外网址，返回整理好的和哪里不对（文案的键）。
func (s *Server) checkBase(r *http.Request, in string) (base, msg string) {
	// Origin 是浏览器自己写的：地址栏里是什么就是什么，不受反向代理转发了哪些头影响。
	here := place(r.Header.Get("Origin"))
	if in != "" && !strings.Contains(in, "://") { // 只填了域名
		scheme, _, _ := strings.Cut(here, "://")
		in = cmp.Or(scheme, "https") + "://" + in
	}
	base, err := config.ParseBaseURL(in)
	switch {
	case errors.Is(err, config.ErrBasePath):
		return "", "setup.err_base_path"
	case err != nil:
		return "", "setup.err_base_url"
	}
	c := config.Config{BaseURL: base}
	if c.BasePath() != s.base {
		return "", "base.err_path"
	}
	if here == "" || place(c.Origin()) != here {
		return "", "base.err_here"
	}
	return here + s.base, ""
}

// place 把网址整理成 scheme://主机[:端口]，和浏览器写的 Origin 一样：主机小写，不写默认端口。
// 中文域名要写成 xn-- 开头的样子（页面上会告诉站长现在用的是哪个）。
// 不是 http、https 的网址时返回空。
func place(v string) string {
	u, err := url.Parse(v)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" && !(u.Scheme == "https" && port == "443") && !(u.Scheme == "http" && port == "80") {
		host += ":" + port
	}
	return u.Scheme + "://" + host
}

// otherHost 是现在打开后台用的域名，和对外网址里的一样时是空的。
// 用 IP 打开的不算：反向代理没转发 Host 时，这里看到的是 127.0.0.1。
func (s *Server) otherHost(r *http.Request) string {
	if !isDomain(r.Host) {
		return ""
	}
	if u, err := url.Parse(s.baseURL()); err == nil && strings.EqualFold(u.Host, r.Host) {
		return ""
	}
	return r.Host
}

// isDomain 说 host（可以带端口）是不是域名：不是 IP，也不是 localhost 这种不带点的。
func isDomain(host string) bool {
	h := (&url.URL{Host: host}).Hostname()
	if _, err := netip.ParseAddr(h); err == nil {
		return false
	}
	return strings.Contains(strings.Trim(h, "."), ".")
}

// baseCheck 是概况"运行状况"里的对外网址：没设，或者还是装的时候的 IP、现在已经用上域名了，才提一句。
func (s *Server) baseCheck(r *http.Request) (text string, bad bool) {
	b := s.baseURL()
	if b == "" {
		return i18n.T(r.Context(), "base.check_none"), true
	}
	u, err := url.Parse(b)
	if err != nil || isDomain(u.Host) {
		return "", false
	}
	if h := s.otherHost(r); h != "" {
		return i18n.T(r.Context(), "base.check_old", u.Host, h), true
	}
	return "", false
}
