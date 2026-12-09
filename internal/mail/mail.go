// Package mail 用 SMTP 发邮件（找回密码、密码已修改的提醒）。
//
// 只做 SMTP：Amazon SES、Postmark、Resend、Mailgun、Brevo、Gmail、QQ 邮箱、自己搭的邮件服务器都提供 SMTP，
// 不用为每家写一套接口。
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	netmail "net/mail"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Message 是一封邮件。
type Message struct {
	To      string // 收件地址
	Subject string
	Text    string // 纯文本正文
	HTML    string // HTML 正文，可以留空；有它时纯文本作为备选一起发
}

// Sender 能发邮件。
type Sender interface {
	Send(ctx context.Context, m Message) error
	Name() string // 给后台显示，比如 smtp.example.com:587
}

// 连接加密方式。
const (
	StartTLS = "starttls" // 先明文连上再升级成加密（一般是 587 端口）
	TLS      = "tls"      // 一连上就加密（一般是 465 端口）
	None     = "none"     // 不加密，只适合本机或内网的邮件中转
)

// Securities 是支持的加密方式。
var Securities = []string{StartTLS, TLS, None}

// SMTP 通过 SMTP 服务器发信。
type SMTP struct {
	Host     string
	Port     int
	Security string // StartTLS、TLS 或 None
	User     string // 留空表示不登录（本机的邮件中转一般不用）
	Password string
	From     netmail.Address
	Hello    string        // EHLO 时报的名字，一般用站点域名；留空用 localhost
	Timeout  time.Duration // 整封信的超时，默认 30 秒

	// TLSConfig 用来连加密的服务器，留空时用系统证书。测试时换成信任自签证书的配置。
	TLSConfig *tls.Config
}

// Name 是服务器地址。
func (s *SMTP) Name() string { return net.JoinHostPort(s.Host, strconv.Itoa(s.Port)) }

func (s *SMTP) tlsConfig() *tls.Config {
	if s.TLSConfig != nil {
		c := s.TLSConfig.Clone()
		if c.ServerName == "" {
			c.ServerName = s.Host
		}
		return c
	}
	return &tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12}
}

// Send 发一封信。出错时的说明是中文，会原样记到日志、显示在后台的测试邮件结果里。
func (s *SMTP) Send(ctx context.Context, m Message) error {
	if err := m.check(); err != nil {
		return err
	}
	msg, err := Build(s.From, m, time.Now(), newMessageID(s.From.Address))
	if err != nil {
		return err
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	addr := s.Name()
	d := &net.Dialer{}
	var conn net.Conn
	if s.Security == TLS {
		conn, err = (&tls.Dialer{NetDialer: d, Config: s.tlsConfig()}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("连不上邮件服务器 %s：%w", addr, err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	// 超时或者取消时直接断开，免得卡在读写上。
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		return fmt.Errorf("邮件服务器 %s 没有正常应答：%w", addr, err)
	}
	defer c.Close()
	hello := s.Hello
	if hello == "" {
		hello = "localhost"
	}
	if err := c.Hello(hello); err != nil {
		return fmt.Errorf("邮件服务器拒绝了 EHLO：%w", err)
	}
	if s.Security == StartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("邮件服务器 %s 不支持 STARTTLS；如果它用 465 端口，把加密方式设成 tls", addr)
		}
		if err := c.StartTLS(s.tlsConfig()); err != nil {
			return fmt.Errorf("和邮件服务器建立加密连接失败：%w", err)
		}
	}
	if s.User != "" {
		a, err := s.auth(c)
		if err != nil {
			return err
		}
		if err := c.Auth(a); err != nil {
			return fmt.Errorf("邮件服务器拒绝登录（检查用户名和密码，有的邮箱要用专门的授权码）：%w", err)
		}
	}
	if err := c.Mail(s.From.Address); err != nil {
		return fmt.Errorf("邮件服务器不接受发件人 %s（发件人一般要和登录的账号或者验证过的域名一致）：%w", s.From.Address, err)
	}
	if err := c.Rcpt(m.To); err != nil {
		return fmt.Errorf("邮件服务器不接受收件人：%w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("邮件服务器不接受信的内容：%w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("发送信的内容失败：%w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("邮件服务器没有收下这封信：%w", err)
	}
	// 信已经收下了，QUIT 出错不算失败。
	_ = c.Quit()
	return nil
}

// auth 按服务器支持的方式选登录方法。微软的 Outlook、Office 365 只支持 LOGIN。
func (s *SMTP) auth(c *smtp.Client) (smtp.Auth, error) {
	ok, params := c.Extension("AUTH")
	if !ok {
		if s.Security == None {
			return nil, errors.New("邮件服务器在不加密的连接上不提供登录；去掉 SUNKENSTAR_SMTP_USER，或者换成加密连接")
		}
		return nil, errors.New("邮件服务器不需要登录；去掉 SUNKENSTAR_SMTP_USER 试试")
	}
	mechs := strings.Fields(strings.ToUpper(params))
	switch {
	case slices.Contains(mechs, "PLAIN"):
		return smtp.PlainAuth("", s.User, s.Password, s.Host), nil
	case slices.Contains(mechs, "LOGIN"):
		return &loginAuth{user: s.User, pass: s.Password, host: s.Host}, nil
	}
	return nil, fmt.Errorf("邮件服务器只支持 %s 登录，沉星支持 PLAIN 和 LOGIN", params)
}

// loginAuth 是 LOGIN 登录方式：服务器先问用户名，再问密码。
type loginAuth struct{ user, pass, host string }

func (a *loginAuth) Start(si *smtp.ServerInfo) (string, []byte, error) {
	// 和 smtp.PlainAuth 一样：不加密的连接上只对本机发密码。
	if !si.TLS && !IsLocal(si.Name) {
		return "", nil, errors.New("不加密的连接上不发送密码")
	}
	if si.Name != a.host {
		return "", nil, errors.New("服务器名字对不上")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(from []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	q := strings.ToLower(strings.TrimSpace(string(from)))
	switch {
	case strings.HasPrefix(q, "user"):
		return []byte(a.user), nil
	case strings.HasPrefix(q, "pass"):
		return []byte(a.pass), nil
	}
	return nil, fmt.Errorf("LOGIN 登录时服务器问了没见过的问题：%q", from)
}

// IsLocal 表示 host 是不是本机（不加密时只允许对本机发密码）。
func IsLocal(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (m Message) check() error {
	if strings.ContainsAny(m.To, "\r\n") || strings.ContainsAny(m.Subject, "\r\n") {
		return errors.New("邮件地址或标题里有换行")
	}
	a, err := netmail.ParseAddress(m.To)
	if err != nil || a.Address != m.To {
		return fmt.Errorf("收件地址格式不对：%q", m.To)
	}
	return nil
}

// Build 拼出整封信（RFC 5322）：UTF-8，正文用 quoted-printable 编码，有 HTML 时用 multipart/alternative。
func Build(from netmail.Address, m Message, now time.Time, id string) ([]byte, error) {
	if err := m.check(); err != nil {
		return nil, err
	}
	if strings.ContainsAny(from.Name+from.Address, "\r\n") {
		return nil, errors.New("发件人的名字或地址里有换行")
	}
	var b bytes.Buffer
	h := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	h("From", from.String())
	h("To", m.To)
	h("Subject", mime.BEncoding.Encode("utf-8", m.Subject))
	h("Date", now.Format(time.RFC1123Z))
	h("Message-ID", "<"+id+">")
	h("MIME-Version", "1.0")
	// 告诉对方这是程序自动发的，度假自动回复之类的就不会回过来。
	h("Auto-Submitted", "auto-generated")

	if m.HTML == "" {
		h("Content-Type", "text/plain; charset=utf-8")
		h("Content-Transfer-Encoding", "quoted-printable")
		b.WriteString("\r\n")
		if err := writeQP(&b, m.Text); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	}
	mw := multipart.NewWriter(&b)
	h("Content-Type", mime.FormatMediaType("multipart/alternative", map[string]string{"boundary": mw.Boundary()}))
	b.WriteString("\r\n")
	// 按 RFC 2046，越靠后越"好"：纯文本在前，HTML 在后。
	for _, p := range []struct{ ct, body string }{
		{"text/plain; charset=utf-8", m.Text},
		{"text/html; charset=utf-8", m.HTML},
	} {
		w, err := mw.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {p.ct},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		if err != nil {
			return nil, err
		}
		if err := writeQP(w, p.body); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func writeQP(w io.Writer, s string) error {
	qp := quotedprintable.NewWriter(w)
	if _, err := io.WriteString(qp, s); err != nil {
		return err
	}
	return qp.Close()
}

// newMessageID 生成 Message-ID：随机数@发件域名。
func newMessageID(from string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	domain := "localhost"
	if i := strings.LastIndexByte(from, '@'); i >= 0 && i < len(from)-1 {
		domain = from[i+1:]
	}
	return hex.EncodeToString(b) + "@" + domain
}
