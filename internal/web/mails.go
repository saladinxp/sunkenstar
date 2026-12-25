package web

import (
	"bytes"
	"context"
	"html/template"
	"net/url"
	"strings"
	"time"

	"sunkenstar/internal/i18n"
	"sunkenstar/internal/mail"
	"sunkenstar/internal/theme"
)

// mailBody 是一封通知邮件的内容：称呼、几段话、一个按钮、按钮下面的几段话。
// 纯文本和 HTML 两个版本都从它生成，内容保持一致。
type mailBody struct {
	Lang     string
	Subject  string
	Site     string
	SiteURL  string
	SiteHost string
	Hello    string
	Paras    []string
	Button   string
	Link     string
	LinkHint string
	After    []string
	Footer   string

	Color theme.Light // 跟着站点的默认配色

	Items            []string   // 几段话下面的清单
	Links            []mailLink // 几个帖子，一个一行，点标题去看
	OffText, OffLink string     // 最下面的退订，只有提醒邮件、热帖邮件有
}

// mailLink 是信里的一个帖子，Note 是标题下面的小字。
type mailLink struct{ Text, Note, URL string }

// 邮件里只能用内联样式。颜色跟着站点的默认配色，用浅色的那套，深色模式的邮箱客户端会自己处理。
var mailHTML = template.Must(template.New("mail").Parse(`<!DOCTYPE html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Subject}}</title>
</head>
<body style="margin:0;padding:0;background:{{.Color.Bg}};">
<div style="max-width:520px;margin:0 auto;padding:32px 18px;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI','PingFang SC','Hiragino Sans GB','Microsoft YaHei',Roboto,sans-serif;color:{{.Color.Ink}};font-size:15px;line-height:1.75;">
<p style="margin:0 0 16px;font-size:14px;font-weight:700;letter-spacing:.12em;color:{{.Color.Accent}};">{{.Site}}</p>
<div style="background:{{.Color.Card}};border:1px solid {{.Color.Line}};border-radius:14px;padding:26px 24px;">
<p style="margin:0 0 14px;">{{.Hello}}</p>
{{range .Paras}}<p style="margin:0 0 14px;">{{.}}</p>
{{end}}{{if .Items}}<ul style="margin:0 0 14px;padding:0 0 0 20px;">
{{range .Items}}<li style="margin:0 0 6px;overflow-wrap:anywhere;">{{.}}</li>
{{end}}</ul>
{{end}}{{range $i, $x := .Links}}<p style="margin:0;padding:12px 0;{{if $i}}border-top:1px solid {{$.Color.Line}};{{end}}line-height:1.6;overflow-wrap:anywhere;"><a href="{{.URL}}" style="color:{{$.Color.Ink}};font-weight:600;text-decoration:none;">{{.Text}}</a><br><span style="font-size:13px;color:{{$.Color.Ink3}};">{{.Note}}</span></p>
{{end}}{{if .Link}}<p style="margin:22px 0;"><a href="{{.Link}}" style="display:inline-block;background:{{.Color.Accent}};color:{{.Color.OnAccent}};text-decoration:none;padding:11px 24px;border-radius:9px;font-weight:600;">{{.Button}}</a></p>
<p style="margin:0 0 14px;font-size:13px;color:{{.Color.Ink3}};">{{.LinkHint}}<br><a href="{{.Link}}" style="color:{{.Color.Accent}};word-break:break-all;">{{.Link}}</a></p>
{{end}}{{range .After}}<p style="margin:0 0 14px;color:{{$.Color.Ink2}};">{{.}}</p>
{{end}}</div>
<p style="margin:16px 4px 0;font-size:12px;color:{{.Color.Ink3}};">{{.Footer}} · <a href="{{.SiteURL}}" style="color:{{.Color.Ink3}};">{{.SiteHost}}</a>{{if .OffLink}}<br><a href="{{.OffLink}}" style="color:{{.Color.Ink3}};">{{.OffText}}</a>{{end}}</p>
</div>
</body>
</html>
`))

func (b mailBody) text() string {
	var sb strings.Builder
	sb.WriteString(b.Hello + "\n\n")
	for _, p := range b.Paras {
		sb.WriteString(p + "\n\n")
	}
	for i, x := range b.Items {
		sb.WriteString("- " + x + "\n")
		if i == len(b.Items)-1 {
			sb.WriteString("\n")
		}
	}
	for _, x := range b.Links {
		sb.WriteString(x.Text + "\n" + x.Note + "\n" + x.URL + "\n\n")
	}
	if b.Link != "" {
		if len(b.Links) > 0 { // 上面已经有一排链接了，写明白这个是去哪的
			sb.WriteString(b.Button + "\n")
		}
		sb.WriteString(b.Link + "\n\n")
	}
	for _, p := range b.After {
		sb.WriteString(p + "\n\n")
	}
	sb.WriteString("-- \n" + b.Footer + "\n" + b.SiteURL + "\n")
	if b.OffLink != "" {
		sb.WriteString(b.OffText + "\n" + b.OffLink + "\n")
	}
	return sb.String()
}

// newMail 填好每封邮件都一样的部分。
func (s *Server) newMail(ctx context.Context, name, subjectKey string) mailBody {
	site := s.site().Name
	if site == "" {
		site = i18n.T(ctx, "site.name")
	}
	host := s.baseURL()
	if u, err := url.Parse(s.baseURL()); err == nil && u.Host != "" {
		host = u.Host
	}
	return mailBody{
		Color:    s.light(ctx),
		Lang:     i18n.Lang(ctx),
		Subject:  i18n.T(ctx, subjectKey, site),
		Site:     site,
		SiteURL:  s.baseURL(),
		SiteHost: host,
		Hello:    i18n.T(ctx, "mail.hello", name),
		LinkHint: i18n.T(ctx, "mail.link_hint"),
		Footer:   i18n.T(ctx, "mail.footer", site),
	}
}

func (b mailBody) message(to string) (mail.Message, error) {
	var h bytes.Buffer
	if err := mailHTML.Execute(&h, b); err != nil {
		return mail.Message{}, err
	}
	return mail.Message{To: to, Subject: b.Subject, Text: b.text(), HTML: h.String()}, nil
}

// resetMail 是找回密码的邮件。链接只用配置的站点地址生成（见 config.Mailer）。
func (s *Server) resetMail(ctx context.Context, name, to, token string) (mail.Message, error) {
	b := s.newMail(ctx, name, "mail.reset.subj")
	b.Paras = []string{i18n.T(ctx, "mail.reset.body", b.Site)}
	b.Button = i18n.T(ctx, "mail.reset.btn")
	b.Link = s.baseURL() + "/reset/" + url.PathEscape(token)
	b.After = []string{i18n.T(ctx, "mail.reset.skip")}
	return b.message(to)
}

// verifyMail 是验证邮箱的邮件。
func (s *Server) verifyMail(ctx context.Context, name, to, token string) (mail.Message, error) {
	b := s.newMail(ctx, name, "mail.verify.subj")
	b.Paras = []string{i18n.T(ctx, "mail.verify.body", b.Site)}
	b.Button = i18n.T(ctx, "mail.verify.btn")
	b.Link = s.baseURL() + "/verify/" + url.PathEscape(token)
	b.After = []string{i18n.T(ctx, "mail.verify.ttl"), i18n.T(ctx, "mail.verify.skip")}
	return b.message(to)
}

// loginLinkMail 是邮件登录的信。next 是登录以后回到的站内页面，带在链接后面（令牌在路径里）。
func (s *Server) loginLinkMail(ctx context.Context, name, to, token, next string) (mail.Message, error) {
	b := s.newMail(ctx, name, "mail.login.subj")
	b.Paras = []string{i18n.T(ctx, "mail.login.body", b.Site)}
	b.Button = i18n.T(ctx, "mail.login.btn")
	b.Link = s.baseURL() + "/login/email/" + url.PathEscape(token)
	if next != "" && next != "/" {
		b.Link += "?next=" + url.QueryEscape(next)
	}
	b.After = []string{i18n.T(ctx, "mail.login.skip")}
	return b.message(to)
}

// passwordChangedMail 是改好密码以后的提醒：万一不是本人改的，本人能马上知道。
func (s *Server) passwordChangedMail(ctx context.Context, name, to, ip string, at time.Time) (mail.Message, error) {
	b := s.newMail(ctx, name, "mail.pw.subj")
	if ip == "" {
		ip = "?"
	}
	b.Paras = []string{
		i18n.T(ctx, "mail.pw.body", at.UTC().Format("2006-01-02 15:04 UTC"), ip),
		i18n.T(ctx, "mail.pw.ok"),
		i18n.T(ctx, "mail.pw.warn"),
	}
	b.Button = i18n.T(ctx, "mail.pw.btn")
	b.Link = s.baseURL() + "/forgot"
	return b.message(to)
}

// securityMailOf 是两步验证打开、关掉、用掉恢复码以后的提醒。key 是 mail.2fa_on 这样的 i18n 前缀。
func (s *Server) securityMailOf(ctx context.Context, name, to, key, ip string, at time.Time) (mail.Message, error) {
	b := s.newMail(ctx, name, key+".subj")
	if ip == "" {
		ip = "?"
	}
	when := at.UTC().Format("2006-01-02 15:04 UTC")
	if key == "mail.2fa_admin" {
		b.Paras = []string{i18n.T(ctx, key+".body", when)} // 管理员的 IP 不用告诉他
	} else {
		b.Paras = []string{i18n.T(ctx, key+".body", when, ip)}
	}
	b.Paras = append(b.Paras, i18n.T(ctx, "mail.2fa.ok"), i18n.T(ctx, "mail.2fa.warn"))
	b.Button = i18n.T(ctx, "mail.2fa.btn")
	b.Link = s.baseURL() + "/forgot"
	return b.message(to)
}

// testMail 是后台"发测试邮件"发的信，from 是用来发它的设置（可能还没存下来）。
func (s *Server) testMail(ctx context.Context, from *mailConn, name, to string) (mail.Message, error) {
	b := s.newMail(ctx, name, "mail.test.subj")
	b.Paras = []string{
		i18n.T(ctx, "mail.test.body"),
		i18n.T(ctx, "mail.test.info", from.sender.Name(), from.from),
	}
	return b.message(to)
}
