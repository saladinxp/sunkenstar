package views

import (
	"net/url"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// LoginLinkData 是"用邮件登录"页：填用户名或邮箱，往注册邮箱发登录链接。
type LoginLinkData struct {
	Login  string
	Next   string // 登录以后回到哪
	Sent   bool   // 已经提交过（不管账号存不存在，都显示同样的话）
	Errors map[string]string
}

// LoginLinkConfirmData 是邮件里的登录链接打开的页面：确认一下要登录的账号，按了按钮才登录。
type LoginLinkConfirmData struct {
	Token   string
	Next    string
	Invalid bool               // 链接无效或者过期了
	User    *ent.User          // 要登录的账号
	Current *ent.User          // 这个浏览器上现在登录着的别的账号（登录以后换掉它）
	Banned  *forum.BannedError // 按了按钮才发现账号被封禁了
	Error   string             // 按了按钮但是没登录上的原因（i18n 的键），比如限流
}

// loginLinkURL 是"用邮件登录"页，带上登录以后回到哪、登录页已经填的用户名或邮箱。
func loginLinkURL(next, login string) string {
	q := url.Values{}
	if next != "" && next != "/" {
		q.Set("next", next)
	}
	if login = strings.TrimSpace(login); login != "" {
		q.Set("login", login)
	}
	if len(q) == 0 {
		return "/login/email"
	}
	return "/login/email?" + q.Encode()
}

// loginLinkUseURL 是登录链接确认页的表单地址（就是链接本身，不带参数）。
func loginLinkUseURL(token string) string { return "/login/email/" + url.PathEscape(token) }
