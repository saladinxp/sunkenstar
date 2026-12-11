package mail

import (
	"bytes"
	"context"
	"errors"
	"net"
	netmail "net/mail"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/mail/mailtest"
)

func sender(fs *mailtest.Server, security string) *SMTP {
	return &SMTP{
		Host: fs.Host, Port: fs.Port, Security: security,
		From:      netmail.Address{Name: "沉星", Address: "noreply@example.com"},
		Hello:     "forum.example.com",
		Timeout:   5 * time.Second,
		TLSConfig: fs.ClientTLS,
	}
}

var msg = Message{
	To:      "mochi@example.com",
	Subject: "重置你在「沉星」的密码 Reset your password",
	Text:    "你好，Mochi：\n\n点这个链接设置新密码：\nhttps://forum.example.com/reset/abc\n\n.以点开头的一行\n",
	HTML:    "<p>你好，<b>Mochi</b>：</p><p><a href=\"https://forum.example.com/reset/abc\">设置新密码</a></p>",
}

func TestSendStartTLS(t *testing.T) {
	fs := mailtest.Start(t, mailtest.Options{TLS: true, User: "apikey", Password: "秘密"})
	s := sender(fs, StartTLS)
	s.User, s.Password = "apikey", "秘密"
	if err := s.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	m := fs.Wait(t, 5*time.Second)
	if !m.TLS || m.User != "apikey" {
		t.Errorf("应该加密并登录：TLS=%v User=%q", m.TLS, m.User)
	}
	if m.From != "noreply@example.com" || len(m.To) != 1 || m.To[0] != "mochi@example.com" {
		t.Errorf("信封不对：%q → %v", m.From, m.To)
	}
	p, err := m.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if p.Subject != msg.Subject {
		t.Errorf("标题 %q", p.Subject)
	}
	if p.Text != msg.Text {
		t.Errorf("纯文本正文对不上：\n%q\n%q", p.Text, msg.Text)
	}
	if p.HTML != msg.HTML {
		t.Errorf("HTML 正文对不上：%q", p.HTML)
	}
	from, err := p.Header.AddressList("From")
	if err != nil || len(from) != 1 || from[0].Name != "沉星" || from[0].Address != "noreply@example.com" {
		t.Errorf("发件人 %v %v", from, err)
	}
	if !strings.HasSuffix(p.Header.Get("Message-ID"), "@example.com>") || p.Header.Get("Date") == "" {
		t.Errorf("缺少 Message-ID 或 Date：%v", p.Header)
	}
	if p.Header.Get("Auto-Submitted") != "auto-generated" {
		t.Error("应该标成自动发的信")
	}
}

func TestSendImplicitTLSLogin(t *testing.T) {
	// 只支持 LOGIN 的服务器（Outlook 那种）。
	fs := mailtest.Start(t, mailtest.Options{Implicit: true, User: "me@outlook.com", Password: "pw", Mechs: "LOGIN"})
	s := sender(fs, TLS)
	s.User, s.Password = "me@outlook.com", "pw"
	if err := s.Send(context.Background(), Message{To: "a@example.com", Subject: "hi", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	m := fs.Wait(t, 5*time.Second)
	if !m.TLS || m.User != "me@outlook.com" {
		t.Errorf("TLS=%v User=%q", m.TLS, m.User)
	}
	p, err := m.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(p.Text) != "hello" || p.HTML != "" {
		t.Errorf("只有纯文本时正文 %q / %q", p.Text, p.HTML)
	}
}

func TestSendPlainRelay(t *testing.T) {
	// 本机的邮件中转：不加密、不登录。
	fs := mailtest.Start(t, mailtest.Options{})
	if err := sender(fs, None).Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if m := fs.Wait(t, 5*time.Second); m.TLS || m.User != "" {
		t.Errorf("TLS=%v User=%q", m.TLS, m.User)
	}

	// 不加密但要登录：只有本机允许。
	fs = mailtest.Start(t, mailtest.Options{User: "u", Password: "p"})
	s := sender(fs, None)
	s.User, s.Password = "u", "p"
	if err := s.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	fs.Wait(t, 5*time.Second)
}

func TestSendErrors(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		opt  mailtest.Options
		sec  string
		user string
		pass string
		want string
		step string
	}{
		{"服务器不支持 STARTTLS", mailtest.Options{}, StartTLS, "", "", "STARTTLS", StepNoTLS},
		{"密码不对", mailtest.Options{TLS: true, User: "u", Password: "p"}, StartTLS, "u", "错的", "拒绝登录", StepAuth},
		{"服务器不要登录", mailtest.Options{TLS: true}, StartTLS, "u", "p", "不提供登录", StepNoAuth},
		{"不支持的登录方式", mailtest.Options{TLS: true, User: "u", Password: "p", Mechs: "CRAM-MD5"}, StartTLS, "u", "p", "CRAM-MD5", StepMechs},
		{"没登录就发", mailtest.Options{TLS: true, User: "u", Password: "p"}, StartTLS, "", "", "发件人", StepFrom},
		{"端口不是一连上就加密的", mailtest.Options{}, TLS, "", "", "465", StepPort},
		{"收件人被拒", mailtest.Options{TLS: true, Reject: "550 5.1.1 no such user"}, StartTLS, "", "", "no such user", StepRcpt},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := mailtest.Start(t, c.opt)
			s := sender(fs, c.sec)
			s.User, s.Password = c.user, c.pass
			err := s.Send(ctx, msg)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("应该报 %q，实际 %v", c.want, err)
			}
			if e, ok := errors.AsType[*Error](err); !ok || e.Step != c.step {
				t.Errorf("应该是 %s 这一步，实际 %#v", c.step, err)
			}
			if fs.Count() != 0 {
				t.Error("出错时不应该有信送达")
			}
		})
	}

	// 证书不受信任。
	fs := mailtest.Start(t, mailtest.Options{TLS: true})
	s := sender(fs, StartTLS)
	s.TLSConfig = nil
	if err := s.Send(ctx, msg); err == nil || !strings.Contains(err.Error(), "证书不对") {
		t.Errorf("证书不受信任时应该报错，实际 %v", err)
	}

	// 连不上。
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().(*net.TCPAddr)
	ln.Close()
	s = &SMTP{Host: "127.0.0.1", Port: addr.Port, Security: None, From: netmail.Address{Address: "a@example.com"}}
	if err := s.Send(ctx, msg); err == nil || !strings.Contains(err.Error(), "连不上") {
		t.Errorf("连不上时应该报错，实际 %v", err)
	}

	// 服务器连上了但不说话：按超时断开。
	ln, _ = net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	s = &SMTP{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Security: None,
		From: netmail.Address{Address: "a@example.com"}, Timeout: 300 * time.Millisecond}
	start := time.Now()
	if err := s.Send(ctx, msg); err == nil {
		t.Error("服务器不应答时应该报错")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("超时没生效，等了 %s", d)
	}
}

func TestBuild(t *testing.T) {
	from := netmail.Address{Name: "沉星", Address: "noreply@example.com"}
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)

	// 标题和地址里不能有换行（防止插进别的邮件头）。
	for _, m := range []Message{
		{To: "a@example.com\r\nBcc: x@evil.com", Subject: "hi", Text: "x"},
		{To: "a@example.com", Subject: "hi\r\nBcc: x@evil.com", Text: "x"},
		{To: "不是地址", Subject: "hi", Text: "x"},
		{To: "Mochi <a@example.com>", Subject: "hi", Text: "x"},
	} {
		if _, err := Build(from, m, now, "id@example.com"); err == nil {
			t.Errorf("应该拒绝 %+v", m)
		}
	}

	// 发件人的名字是站点名，后台能改：也不能有换行。
	for _, f := range []netmail.Address{
		{Name: "沉星\r\nBcc: x@evil.com", Address: "noreply@example.com"},
		{Name: "沉星", Address: "noreply@example.com\nBcc: x@evil.com"},
	} {
		if _, err := Build(f, Message{To: "a@example.com", Subject: "hi", Text: "x"}, now, "id@example.com"); err == nil {
			t.Errorf("应该拒绝发件人 %q", f)
		}
	}

	long := Message{
		To:      "a@example.com",
		Subject: strings.Repeat("很长的标题", 30),
		Text:    strings.Repeat("一行很长很长的正文没有换行", 80),
		HTML:    "<p>" + strings.Repeat("长", 500) + "</p>",
	}
	b, err := Build(from, long, now, "id@example.com")
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range bytes.Split(b, []byte("\r\n")) {
		if len(line) > 998 {
			t.Fatalf("第 %d 行有 %d 字节，超过了 998", i+1, len(line))
		}
	}
	if bytes.Contains(bytes.ReplaceAll(b, []byte("\r\n"), nil), []byte("\n")) {
		t.Error("换行应该都是 \\r\\n")
	}
	p, err := (mailtest.Mail{Data: bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))}).Parse()
	if err != nil {
		t.Fatal(err)
	}
	if p.Subject != long.Subject || p.Text != long.Text || p.HTML != long.HTML {
		t.Error("长标题、长正文解开以后对不上")
	}
}
