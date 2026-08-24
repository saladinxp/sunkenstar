// Package mailtest 是测试用的假 SMTP 服务器：收到的信放进通道，测试从里面取出来检查。
// 支持 STARTTLS、一连上就加密、PLAIN 和 LOGIN 登录。只给测试用。
package mailtest

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	netmail "net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Options 是假服务器的行为。
type Options struct {
	TLS      bool   // 支持 STARTTLS（Implicit 为 false 时）
	Implicit bool   // 一连上就加密（465 端口那种）
	User     string // 设置了就必须登录
	Password string
	Mechs    string // 登录方式，默认 "PLAIN LOGIN"
	Reject   string // RCPT 时用这句话拒绝，比如 "550 no such user"
}

// Mail 是收到的一封信。
type Mail struct {
	From string
	To   []string
	User string // 登录用的用户名，没登录为空
	TLS  bool   // 是不是通过加密连接收到的
	Data []byte // 信的原文（换行是 \n）
}

// Server 是假 SMTP 服务器。
type Server struct {
	Host string
	Port int

	// ClientTLS 信任假服务器的证书，交给 mail.SMTP.TLSConfig。
	ClientTLS *tls.Config

	opt   Options
	ln    net.Listener
	srvTL *tls.Config
	mails chan Mail
	wg    sync.WaitGroup

	mu    sync.Mutex
	count int
}

// Start 启动假服务器，测试结束时自动关闭。
func Start(t testing.TB, opt Options) *Server {
	t.Helper()
	if opt.Mechs == "" {
		opt.Mechs = "PLAIN LOGIN"
	}
	s := &Server{opt: opt, mails: make(chan Mail, 32)}
	if opt.TLS || opt.Implicit {
		// 借 httptest 的自签证书（127.0.0.1 和 ::1 都有效）。
		hs := httptest.NewTLSServer(http.NotFoundHandler())
		s.srvTL = hs.TLS.Clone()
		s.ClientTLS = hs.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
		hs.Close()
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if opt.Implicit {
		ln = tls.NewListener(ln, s.srvTL)
	}
	s.ln = ln
	addr := ln.Addr().(*net.TCPAddr)
	s.Host, s.Port = "127.0.0.1", addr.Port
	s.wg.Add(1)
	go s.serve()
	t.Cleanup(func() {
		ln.Close()
		s.wg.Wait()
	})
	return s
}

// Addr 是 host:port。
func (s *Server) Addr() string { return net.JoinHostPort(s.Host, strconv.Itoa(s.Port)) }

// Count 是收到的信的数量。
func (s *Server) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.count
}

// Wait 等一封信，超时就让测试失败。
func (s *Server) Wait(t testing.TB, timeout time.Duration) Mail {
	t.Helper()
	select {
	case m := <-s.mails:
		return m
	case <-time.After(timeout):
		t.Fatalf("等了 %s 没收到信", timeout)
		return Mail{}
	}
}

// None 确认一段时间内没有收到信。
func (s *Server) None(t testing.TB, wait time.Duration) {
	t.Helper()
	select {
	case m := <-s.mails:
		t.Fatalf("不应该发信，却收到了发给 %v 的信", m.To)
	case <-time.After(wait):
	}
}

func (s *Server) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
			s.session(conn)
		}()
	}
}

func (s *Server) session(conn net.Conn) {
	_, secure := conn.(*tls.Conn)
	tp := textproto.NewConn(conn)
	reply := func(format string, args ...any) { _ = tp.PrintfLine(format, args...) }
	reply("220 mailtest ESMTP")
	var cur Mail
	var authed string
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		verb, arg, _ := strings.Cut(line, " ")
		switch strings.ToUpper(verb) {
		case "EHLO":
			lines := []string{"mailtest"}
			if s.opt.TLS && !secure {
				lines = append(lines, "STARTTLS")
			}
			// 和真的服务器一样：支持加密时，加密以后才提供登录。
			if s.opt.User != "" && (secure || !s.opt.TLS) {
				lines = append(lines, "AUTH "+s.opt.Mechs)
			}
			lines = append(lines, "8BITMIME")
			for i, l := range lines {
				sep := "-"
				if i == len(lines)-1 {
					sep = " "
				}
				reply("250%s%s", sep, l)
			}
		case "HELO":
			reply("250 mailtest")
		case "STARTTLS":
			if !s.opt.TLS || secure {
				reply("502 not supported")
				continue
			}
			reply("220 go ahead")
			tc := tls.Server(conn, s.srvTL)
			if err := tc.Handshake(); err != nil {
				return
			}
			conn, secure = tc, true
			tp = textproto.NewConn(tc)
			cur, authed = Mail{}, ""
		case "AUTH":
			user, ok := s.auth(tp, arg)
			if !ok {
				reply("535 5.7.8 authentication failed")
				continue
			}
			authed = user
			reply("235 2.7.0 ok")
		case "MAIL":
			if s.opt.User != "" && authed == "" {
				reply("530 5.7.0 authentication required")
				continue
			}
			cur = Mail{From: addrOf(arg), User: authed, TLS: secure}
			reply("250 ok")
		case "RCPT":
			if s.opt.Reject != "" {
				reply("%s", s.opt.Reject)
				continue
			}
			cur.To = append(cur.To, addrOf(arg))
			reply("250 ok")
		case "DATA":
			if cur.From == "" || len(cur.To) == 0 {
				reply("503 bad sequence")
				continue
			}
			reply("354 go ahead")
			data, err := tp.ReadDotBytes()
			if err != nil {
				return
			}
			cur.Data = data
			s.mu.Lock()
			s.count++
			s.mu.Unlock()
			s.mails <- cur
			cur = Mail{User: authed, TLS: secure}
			reply("250 queued")
		case "RSET":
			cur = Mail{User: authed, TLS: secure}
			reply("250 ok")
		case "NOOP":
			reply("250 ok")
		case "QUIT":
			reply("221 bye")
			return
		default:
			reply("502 unknown command")
		}
	}
}

func (s *Server) auth(tp *textproto.Conn, arg string) (string, bool) {
	mech, initial, _ := strings.Cut(arg, " ")
	if !strings.Contains(" "+strings.ToUpper(s.opt.Mechs)+" ", " "+strings.ToUpper(mech)+" ") {
		return "", false
	}
	ask := func(prompt string) (string, bool) {
		_ = tp.PrintfLine("334 %s", base64.StdEncoding.EncodeToString([]byte(prompt)))
		line, err := tp.ReadLine()
		if err != nil {
			return "", false
		}
		b, err := base64.StdEncoding.DecodeString(line)
		return string(b), err == nil
	}
	switch strings.ToUpper(mech) {
	case "PLAIN":
		var resp string
		if initial != "" {
			b, err := base64.StdEncoding.DecodeString(initial)
			if err != nil {
				return "", false
			}
			resp = string(b)
		} else {
			var ok bool
			if resp, ok = ask(""); !ok {
				return "", false
			}
		}
		parts := strings.Split(resp, "\x00")
		if len(parts) != 3 || parts[1] != s.opt.User || parts[2] != s.opt.Password {
			return "", false
		}
		return parts[1], true
	case "LOGIN":
		user, ok := ask("Username:")
		if !ok {
			return "", false
		}
		pass, ok := ask("Password:")
		if !ok || user != s.opt.User || pass != s.opt.Password {
			return "", false
		}
		return user, true
	}
	return "", false
}

func addrOf(arg string) string {
	_, a, _ := strings.Cut(arg, ":")
	a = strings.TrimSpace(a)
	if i := strings.IndexByte(a, ' '); i >= 0 {
		a = a[:i] // 去掉 SIZE=… 之类的参数
	}
	return strings.Trim(a, "<>")
}

// Parsed 是解开的信。
type Parsed struct {
	Header  netmail.Header
	Subject string // 解码后的标题
	Text    string // 纯文本正文
	HTML    string // HTML 正文
}

// Parse 解开信：解码标题，拆开 multipart，解码 quoted-printable 和 base64。
func (m Mail) Parse() (Parsed, error) {
	msg, err := netmail.ReadMessage(strings.NewReader(string(m.Data)))
	if err != nil {
		return Parsed{}, err
	}
	p := Parsed{Header: msg.Header}
	dec := new(mime.WordDecoder)
	if p.Subject, err = dec.DecodeHeader(msg.Header.Get("Subject")); err != nil {
		return p, err
	}
	ct, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		return p, err
	}
	if !strings.HasPrefix(ct, "multipart/") {
		body, err := decodeBody(msg.Header.Get("Content-Transfer-Encoding"), msg.Body)
		if err != nil {
			return p, err
		}
		p.set(ct, body)
		return p, nil
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return p, nil
		}
		if err != nil {
			return p, err
		}
		pct, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		// multipart 会自动解开 quoted-printable，这里只要处理 base64。
		body, err := decodeBody(part.Header.Get("Content-Transfer-Encoding"), part)
		if err != nil {
			return p, err
		}
		p.set(pct, body)
	}
}

func (p *Parsed) set(ct, body string) {
	switch ct {
	case "text/plain":
		p.Text = body
	case "text/html":
		p.HTML = body
	}
}

func decodeBody(enc string, r io.Reader) (string, error) {
	switch strings.ToLower(enc) {
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, r) // 它会跳过换行
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return "", fmt.Errorf("解码正文：%w", err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n"), nil
}
