package web

import (
	"context"
	"errors"
	"net"
	"net/http"
	netmail "net/mail"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/config"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/mail"
	"sunkenstar/internal/web/views"
)

// ---- 后台：邮件设置 ----
//
// 设置存在数据目录的 config.env 里（和安装向导写的是同一个文件，权限 0600），不进数据库：备份、搬家的包里没有密码。
// 存下来以后马上换上，不用重启。保存前先用新设置给管理员发一封信，发不出去就不存，免得新注册的人都收不到验证邮件。

// mailTryTimeout 是在后台试着发信最多等多久。
const mailTryTimeout = 15 * time.Second

// mailConn 是一份发信设置。换设置时整个换掉，正在发的信照旧用它自己那一份。
type mailConn struct {
	set    config.MailSettings
	sender mail.Sender // 没配置邮件时为 nil
	smtp   *mail.SMTP
	from   string // 发件人，给后台显示
}

// mailer 是现在用的发信器，没配置邮件时为 nil。
func (s *Server) mailer() mail.Sender {
	if c := s.mailNow.Load(); c != nil {
		return c.sender
	}
	return nil
}

func (s *Server) newMailConn(set config.MailSettings) (*mailConn, error) {
	c := &mailConn{set: set}
	smtp, err := set.SMTP(s.baseURL())
	if err != nil || smtp == nil {
		return c, err
	}
	if smtp.From.Name == "" {
		// 发件人没写名字就用站名，收件箱里显示"沉星"而不是一串地址。
		smtp.From.Name = s.site().Name
		if smtp.From.Name == "" {
			smtp.From.Name = i18n.T(i18n.WithLang(context.Background(), s.ext().cfg.Lang), "site.name")
		}
	}
	// From.String() 会把中文名编码成 =?utf-8?…?=，后台显示用好读的写法。
	c.sender, c.smtp, c.from = smtp, smtp, smtp.From.Name+" <"+smtp.From.Address+">"
	return c, nil
}

// useMail 换上一份发信设置。
func (s *Server) useMail(c *mailConn) {
	s.mailNow.Store(c)
	// 配好了邮件才要求验证邮箱：收不到信的站不能把新注册的人卡住。
	s.svc.VerifyEmail.Store(c.sender != nil && c.set.Verify)
}

func (s *Server) mailAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderMailAdmin(w, r, http.StatusOK, func(d *views.MailData) { d.Done = r.URL.Query().Get("done") })
}

func (s *Server) renderMailAdmin(w http.ResponseWriter, r *http.Request, status int, fill func(*views.MailData)) {
	ctx := r.Context()
	now := s.mailNow.Load()
	first := "qq"
	if i18n.Lang(ctx) == i18n.EN {
		first = "gmail"
	}
	d := views.MailData{
		On: now.sender != nil, From: now.from, To: currentUser(ctx).Email,
		NoBase: s.baseURL() == "", Locked: s.cfg.MailLocked(), VerifyLocked: s.cfg.VerifyLocked(),
		File: s.configFile(), Site: s.siteName(r),
		Form: views.NewMailForm(now.set, first), HasPass: now.set.Password != "",
	}
	if d.On {
		d.Server = now.sender.Name()
		set, err := s.svc.MailNotes(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		days, err := s.svc.DigestDays(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Notes = views.MailNotesForm{On: set.On, Digest: days, Used: set.Used, Limit: set.Limit}
	}
	var err error
	if d.PushOn, err = s.svc.PushOn(ctx); err == nil {
		d.PushCount, err = s.svc.CountPush(ctx, 0)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if fill != nil {
		fill(&d)
	}
	noStore(w) // 没存成时，刚填的密码还在表单里
	s.render(w, r, status, views.MailAdminPage(s.page(r, i18n.T(ctx, "admin.mail")), d))
}

// mailSave 保存邮件设置。连接的几项变了就先试着发一封，force 是没发出去也要存。
func (s *Server) mailSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	now := s.mailNow.Load()
	verify := r.PostForm.Get("verify") == "1"
	if s.cfg.VerifyLocked() != "" {
		verify = now.set.Verify
	}
	if len(s.cfg.MailLocked()) > 0 {
		if s.cfg.VerifyLocked() == "" {
			set := now.set
			set.Verify = verify
			if !s.storeMail(w, r, set, func() error { return s.cfg.SaveVerify(verify) }, nil) {
				return
			}
		}
		redirect(w, r, "/admin/mail?done=saved")
		return
	}
	if s.baseURL() == "" {
		s.renderMailAdmin(w, r, http.StatusUnprocessableEntity, nil)
		return
	}
	f := views.MailForm{
		Preset: r.PostForm.Get("preset"), Host: strings.TrimSpace(r.PostForm.Get("host")),
		Port: strings.TrimSpace(r.PostForm.Get("port")), Security: r.PostForm.Get("security"),
		User: strings.TrimSpace(r.PostForm.Get("user")), Password: strings.TrimSpace(r.PostForm.Get("password")),
		From: strings.TrimSpace(r.PostForm.Get("from")), Name: strings.TrimSpace(r.PostForm.Get("name")), Verify: verify,
	}
	set, errs := mailSettings(f, now.set)
	if len(errs) > 0 {
		s.renderMailAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.MailData) { d.Form, d.Errors = f, errs })
		return
	}
	next, err := s.newMailConn(set)
	if err != nil {
		s.renderMailAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.MailData) { d.Form, d.Fail = f, err.Error() })
		return
	}
	done := "saved"
	old := now.set
	old.Verify = set.Verify
	if set != old && r.PostForm.Get("force") != "1" {
		if err := s.tryMail(ctx, next, u); err != nil {
			s.renderMailAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.MailData) { d.Form, d.Fail = f, mailErr(ctx, err) })
			return
		}
		done = "tested"
	}
	if s.storeMail(w, r, set, func() error { return s.cfg.SaveMail(set) }, func(d *views.MailData) { d.Form = f }) {
		redirect(w, r, "/admin/mail?done="+done)
	}
}

// mailOff 关掉邮件：服务器、用户名和密码从配置文件里删掉。
func (s *Server) mailOff(w http.ResponseWriter, r *http.Request) {
	if len(s.cfg.MailLocked()) > 0 {
		redirect(w, r, "/admin/mail")
		return
	}
	set := config.MailSettings{Verify: s.mailNow.Load().set.Verify}
	if s.storeMail(w, r, set, func() error { return s.cfg.SaveMail(set) }, nil) {
		redirect(w, r, "/admin/mail?done=off")
	}
}

// storeMail 先写配置文件再换上新设置。写不进去就不换：不然重启以后又变回去，站长还不知道。
func (s *Server) storeMail(w http.ResponseWriter, r *http.Request, set config.MailSettings, save func() error, fill func(*views.MailData)) bool {
	next, err := s.newMailConn(set)
	if err != nil {
		s.serverError(w, r, err)
		return false
	}
	s.confMu.Lock()
	was := s.mailNow.Load().set
	if err = save(); err == nil {
		s.useMail(next)
	}
	s.confMu.Unlock()
	if err != nil {
		s.log.Error("保存邮件设置失败", "err", err)
		s.renderMailAdmin(w, r, http.StatusInternalServerError, func(d *views.MailData) {
			if fill != nil {
				fill(d)
			}
			d.SaveErr = err.Error()
		})
		return false
	}
	s.log.Info("管理员改了邮件设置", "user", currentUser(r.Context()).Username, "server", set.Host, "verify", set.Verify)
	s.noted(r, "mail", forum.SetDiff("smtp", was, set)...)
	return true
}

// mailTest 用现在的设置给管理员自己发一封测试邮件。这里要当场知道结果，所以不在后台发。
func (s *Server) mailTest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	errMsg := ""
	if now := s.mailNow.Load(); now.sender == nil {
		errMsg = i18n.T(ctx, "admin.mail_off")
	} else if err := s.tryMail(ctx, now, u); err != nil {
		errMsg = mailErr(ctx, err)
	}
	if !isHTMX(r) {
		s.renderMailAdmin(w, r, http.StatusOK, func(d *views.MailData) { d.Tested, d.TestErr = true, errMsg })
		return
	}
	s.render(w, r, http.StatusOK, views.MailTestResult(u.Email, errMsg))
}

// tryMail 用 c 给管理员自己发一封测试邮件，等到有结果为止。
func (s *Server) tryMail(ctx context.Context, c *mailConn, u *ent.User) error {
	m, err := s.testMail(ctx, c, u.Username, u.Email)
	if err != nil {
		return err
	}
	smtp := *c.smtp
	smtp.Timeout = mailTryTimeout
	if err := smtp.Send(ctx, m); err != nil {
		s.log.Warn("测试邮件发送失败", "server", smtp.Name(), "err", err)
		return err
	}
	s.log.Info("发了测试邮件", "user", u.Username, "server", smtp.Name())
	return nil
}

// mailErr 把发信的错误写成看的人的语言，后面带上对方的原话。
func mailErr(ctx context.Context, err error) string {
	var e *mail.Error
	if !errors.As(err, &e) {
		return err.Error()
	}
	key := "mail.step." + e.Step
	msg := i18n.T(ctx, key)
	if e.Arg != "" {
		msg = i18n.T(ctx, key, e.Arg)
	}
	if e.Err != nil {
		raw := e.Err.Error()
		var te *textproto.Error
		if errors.As(e.Err, &te) { // 它自己的 Error() 会加引号和反斜杠
			raw = strconv.Itoa(te.Code) + " " + strings.ReplaceAll(strings.ToValidUTF8(te.Msg, "?"), "\n", " ")
		}
		msg += i18n.T(ctx, "mail.step.raw", raw)
	}
	return msg
}

var mailHostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)

// mailSettings 把表单变成设置。选了哪一家就用那一家的服务器和端口，收起来的几项不看。
// now 是现在的设置：密码留空时接着用存着的，但只在服务器和用户名都没变时行。不然拿到管理员会话的人
// 把服务器换成自己的，就能收到存着的密码。
func mailSettings(f views.MailForm, now config.MailSettings) (config.MailSettings, forum.FormError) {
	errs := forum.FormError{}
	p, ok := views.MailPresetOf(f.Preset)
	if !ok {
		return config.MailSettings{}, forum.FormError{"preset": "err.mail_preset"}
	}
	set := config.MailSettings{Host: p.Host, Port: p.Port, User: f.User, Password: f.Password, Verify: f.Verify}
	from := f.From
	switch p.Kind {
	case views.MailOwn:
		from = f.User
		if !mailAddr(from) {
			errs["user"] = "err.mail_address"
		}
	case views.MailKey:
		set.User = p.User
	case views.MailRelay:
		if f.User == "" || badText(f.User) {
			errs["user"] = "err.mail_user"
		}
	default:
		set.Host = f.Host
		if !mailHostRe.MatchString(f.Host) && net.ParseIP(f.Host) == nil {
			errs["host"] = "err.mail_host"
		}
		set.Port = 465
		if f.Port != "" {
			n, err := strconv.Atoi(f.Port)
			if err != nil || n < 1 || n > 65535 {
				errs["port"] = "err.mail_port"
			}
			set.Port = n
		}
		if badText(f.User) {
			errs["user"] = "err.mail_user"
		}
		if from == "" && mailAddr(f.User) {
			from = f.User
		}
	}
	set.Security = config.AutoSecurity(set.Port)
	if p.Kind == views.MailOther && f.Security != "" {
		set.Security = f.Security
		switch {
		case f.Security != mail.TLS && f.Security != mail.StartTLS && f.Security != mail.None:
			errs["security"] = "err.mail_security"
		case f.Security == mail.None && set.User != "" && !mail.IsLocal(set.Host):
			errs["security"] = "err.mail_plain"
		}
	}
	if p.Kind != views.MailOwn && !mailAddr(from) {
		errs["from"] = "err.mail_address"
	}
	if f.Preset == "gmail" {
		set.Password = strings.Join(strings.Fields(f.Password), "") // Google 显示成四个一组，中间的空格不算
	}
	switch {
	case set.User == "":
		set.Password = "" // 不登录
	case badText(set.Password):
		errs["password"] = "err.mail_pass"
	case set.Password != "" || errs["user"] != "" || errs["host"] != "":
	case now.Password == "":
		errs["password"] = "err.mail_pass"
	case !strings.EqualFold(now.Host, set.Host) || now.User != set.User:
		errs["password"] = "err.mail_pass_again"
	default:
		set.Password = now.Password
	}
	if badText(f.Name) || strings.ContainsAny(f.Name, "<>") || utf8.RuneCountInString(f.Name) > 60 {
		errs["name"] = "err.mail_name"
	}
	set.From = from
	if f.Name != "" {
		set.From = mailFromText(f.Name, from)
	}
	return set, errs
}

// mailFromText 拼成 名字 <地址>。名字里有逗号这类符号时要加引号，不然认不出来。
func mailFromText(name, addr string) string {
	plain := name + " <" + addr + ">"
	if a, err := netmail.ParseAddress(plain); err == nil && a.Name == name {
		return plain
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `" <` + addr + ">"
}

// mailAddr 说明 s 是不是一个邮箱地址，不带名字。
func mailAddr(s string) bool {
	a, err := netmail.ParseAddress(s)
	return err == nil && a.Address == s && len(s) <= 254 && !badText(s)
}

// badText 说明里面有换行这类看不见的字符，或者长得不像话。
func badText(s string) bool { return len(s) > 1000 || strings.ContainsFunc(s, unicode.IsControl) }
