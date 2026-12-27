package config

import (
	netmail "net/mail"
	"net/url"
	"slices"
	"strconv"

	"sunkenstar/internal/mail"
	"sunkenstar/internal/say"
)

// MailSettings 是发邮件的设置。启动时从配置里来（Config.Mail），后台的"邮件"页改的也是这几项。
type MailSettings struct {
	Host     string // 留空表示不发邮件
	Port     int
	Security string `log:"word:mail.sec."` // mail.StartTLS、mail.TLS、mail.None
	User     string // 留空表示不登录
	Password string `log:"secret"`
	From     string // noreply@example.com 或 "沉星 <noreply@example.com>"
	Verify   bool   // 新注册的人要先验证邮箱才能发帖
}

// mailKeys 是连接邮件服务器的几项。密码只会发给和它一起设的那台服务器，所以这几项当成一组：
// 有一项是用环境变量或命令行设的，后台就都不能改（不然能把环境变量里的密码骗到别的服务器上去）。
var mailKeys = []string{
	"SUNKENSTAR_SMTP_HOST", "SUNKENSTAR_SMTP_PORT", "SUNKENSTAR_SMTP_SECURITY",
	"SUNKENSTAR_SMTP_USER", "SUNKENSTAR_SMTP_PASSWORD", "SUNKENSTAR_MAIL_FROM",
}

const verifyKey = "SUNKENSTAR_VERIFY_EMAIL"

// AutoSecurity 是没指定加密方式时用的：465 端口一连上就加密，其他端口用 STARTTLS。
func AutoSecurity(port int) string {
	if port == 465 {
		return mail.TLS
	}
	return mail.StartTLS
}

// Mail 是配置里发邮件的设置。
func (c *Config) Mail() MailSettings {
	return MailSettings{
		Host: c.SMTPHost, Port: c.SMTPPort, Security: c.SMTPSecurity,
		User: c.SMTPUser, Password: c.SMTPPassword, From: c.MailFrom, Verify: c.VerifyEmail,
	}
}

// MailLocked 是用环境变量或命令行参数设的发信设置（写成 SUNKENSTAR_SMTP_HOST 或 --smtp-host），没有就返回空。
// 它们比配置文件优先，在后台改了也不起作用。
func (c *Config) MailLocked() []string {
	var out []string
	for _, k := range mailKeys {
		if n := c.lockedBy(k); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// VerifyLocked 同 MailLocked，说的是"要不要验证邮箱"那一项。
func (c *Config) VerifyLocked() string { return c.lockedBy(verifyKey) }

func (c *Config) lockedBy(key string) string {
	switch c.Source(key) {
	case FromEnv:
		return key
	case FromFlag:
		return "--" + FlagName(key)
	}
	return ""
}

// SaveMail 把发信设置写进配置文件。没有服务器时这几项都从文件里删掉。
func (c *Config) SaveMail(m MailSettings) error {
	vals := map[string]string{}
	if m.Host != "" {
		vals = map[string]string{
			"SUNKENSTAR_SMTP_HOST":     m.Host,
			"SUNKENSTAR_SMTP_PORT":     strconv.Itoa(m.Port),
			"SUNKENSTAR_SMTP_USER":     m.User,
			"SUNKENSTAR_SMTP_PASSWORD": m.Password,
			"SUNKENSTAR_MAIL_FROM":     m.From,
		}
		if m.Security != AutoSecurity(m.Port) {
			vals["SUNKENSTAR_SMTP_SECURITY"] = m.Security
		}
	}
	var out []Setting
	for _, k := range mailKeys {
		out = append(out, Setting{k, vals[k]})
	}
	if c.VerifyLocked() == "" {
		out = append(out, verifySetting(m.Verify))
	}
	return SaveFile(c.File, out)
}

// SaveVerify 只写"要不要验证邮箱"：发信设置在环境变量里时，不能把环境变量里的密码抄到文件里。
func (c *Config) SaveVerify(on bool) error { return SaveFile(c.File, []Setting{verifySetting(on)}) }

func verifySetting(on bool) Setting {
	if on {
		return Setting{Key: verifyKey} // 默认就是要验证
	}
	return Setting{verifyKey, "false"}
}

// Mailer 按配置建发信器。没配置 SMTP 时返回 nil, nil。
func (c *Config) Mailer() (*mail.SMTP, error) { return c.Mail().SMTP(c.BaseURL) }

// SMTP 按设置建发信器，base 是对外地址。没填服务器时返回 nil, nil。
// 发件人没写名字时 From.Name 为空，由调用方填站名。
func (m MailSettings) SMTP(base string) (*mail.SMTP, error) {
	if m.Host == "" {
		return nil, nil
	}
	if base == "" {
		// 邮件里的链接只按这个地址生成，不按请求的 Host 推断：
		// 否则别人伪造 Host 请求找回密码，用户收到的链接就指到别人的网站去了。
		return nil, say.New("发邮件时要设置 SUNKENSTAR_BASE_URL（邮件里的链接用它生成）")
	}
	if m.From == "" {
		return nil, say.New("发邮件时要设置 SUNKENSTAR_MAIL_FROM（发件人地址，比如 noreply@example.com）")
	}
	from, err := netmail.ParseAddress(m.From)
	if err != nil {
		return nil, say.Errorf("SUNKENSTAR_MAIL_FROM 格式不对，要写成 noreply@example.com 或 \"沉星 <noreply@example.com>\"：%q", m.From)
	}
	if m.Port < 1 || m.Port > 65535 {
		return nil, say.Errorf("SUNKENSTAR_SMTP_PORT 要填 1 到 65535：%d", m.Port)
	}
	if !slices.Contains(mail.Securities, m.Security) {
		return nil, say.Errorf("SUNKENSTAR_SMTP_SECURITY 不支持 %q（可选 %s）", m.Security, say.List(mail.Securities))
	}
	if m.Security == mail.None && m.User != "" && !mail.IsLocal(m.Host) {
		return nil, say.New("SUNKENSTAR_SMTP_SECURITY 是 none 时密码会明文传出去，只能连本机的邮件服务器；连外面的服务器请用 starttls 或 tls")
	}
	hello := "localhost"
	if u, err := url.Parse(base); err == nil && u.Hostname() != "" {
		hello = u.Hostname()
	}
	return &mail.SMTP{
		Host: m.Host, Port: m.Port, Security: m.Security,
		User: m.User, Password: m.Password, From: *from, Hello: hello,
	}, nil
}
