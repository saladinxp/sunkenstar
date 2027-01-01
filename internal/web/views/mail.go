package views

import (
	"context"
	"fmt"
	netmail "net/mail"
	"strconv"
	"strings"

	"sunkenstar/internal/config"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/mail"
)

// MailPreset 是后台"邮件"页上能直接选的一家：服务器和端口替站长填好，只问他有的东西。
type MailPreset struct {
	Key  string // i18n 是 mail.p.<Key> 和 mail.p.<Key>_tip
	Kind string // 要填哪几项，见下面的 Mail 常量
	Host string
	Port int
	User string // 固定的用户名（Resend 是 resend）
}

// 表单按 Kind 决定显示哪几项（app.css 里用 :has 判断，不用脚本）。
const (
	MailOwn   = "own"   // 邮箱：用户名就是发件地址
	MailKey   = "key"   // 发信服务，用户名固定，填密钥和发件地址
	MailRelay = "relay" // 发信服务，填登录名、密钥和发件地址
	MailOther = "other" // 都自己填
)

// MailPresets 是能直接选的几家，"其他"在最后。
var MailPresets = []MailPreset{
	{Key: "qq", Kind: MailOwn, Host: "smtp.qq.com", Port: 465},
	{Key: "163", Kind: MailOwn, Host: "smtp.163.com", Port: 465},
	{Key: "126", Kind: MailOwn, Host: "smtp.126.com", Port: 465},
	{Key: "exmail", Kind: MailOwn, Host: "smtp.exmail.qq.com", Port: 465},
	{Key: "gmail", Kind: MailOwn, Host: "smtp.gmail.com", Port: 465},
	{Key: "aliyun", Kind: MailOwn, Host: "smtpdm.aliyun.com", Port: 465},
	{Key: "resend", Kind: MailKey, Host: "smtp.resend.com", Port: 465, User: "resend"},
	{Key: "brevo", Kind: MailRelay, Host: "smtp-relay.brevo.com", Port: 587},
	{Key: MailOther, Kind: MailOther},
}

// MailPresetOf 按名字找，没有时第二个返回值是 false。
func MailPresetOf(key string) (MailPreset, bool) {
	for _, p := range MailPresets {
		if p.Key == key {
			return p, true
		}
	}
	return MailPreset{}, false
}

// MailForm 是"邮件"页的表单。
type MailForm struct {
	Preset   string
	Host     string
	Port     string
	Security string // 空是自动：465 端口一连上就加密，其他用 STARTTLS
	User     string
	Password string // 只有刚填了、没存成时才有；存着的密码从不放回页面上
	From     string // 发件地址
	Name     string // 发件人名字
	Verify   bool
}

// NewMailForm 按现在的设置填表单。没配过时先选中 first 那一家。
func NewMailForm(m config.MailSettings, first string) MailForm {
	f := MailForm{Preset: first, Verify: m.Verify}
	if m.Host == "" {
		return f
	}
	f.Preset, f.User = MailOther, m.User
	if a, err := netmail.ParseAddress(m.From); err == nil {
		f.From, f.Name = a.Address, a.Name
	}
	auto := m.Security == config.AutoSecurity(m.Port)
	for _, p := range MailPresets {
		if strings.EqualFold(p.Host, m.Host) && p.Port == m.Port && auto &&
			(p.User == "" || p.User == m.User) && (p.Kind != MailOwn || f.From == m.User) {
			f.Preset = p.Key
			return f
		}
	}
	f.Host, f.Port = m.Host, strconv.Itoa(m.Port)
	if !auto {
		f.Security = m.Security
	}
	return f
}

// mailSecurities 是"加密方式"能选的，i18n 是 mail.sec.<名字>，空的是 mail.sec.auto。
var mailSecurities = []string{"", mail.TLS, mail.StartTLS, mail.None}

func mailSecKey(s string) string {
	if s == "" {
		s = "auto"
	}
	return "mail.sec." + s
}

// MailData 是后台的"邮件"页。
type MailData struct {
	On     bool
	Server string // smtp.example.com:587
	From   string // 发件人
	To     string // 测试邮件发到哪（管理员自己的邮箱）

	NoBase       bool     // 没设对外网址，配不了邮件
	Locked       []string // 用环境变量或命令行设的发信设置，这里不能改
	VerifyLocked string   // 要不要验证邮箱也是那样设的
	File         string   // 设置存在哪个文件里
	Site         string   // 站名，没填发件人名字时用它

	Form    MailForm
	HasPass bool // 存着密码，留空就是不改
	Errors  map[string]string
	Fail    string // 保存前试着发信，没发出去的原因
	SaveErr string // 写配置文件失败
	Done    string // 刚做完什么：tested、saved、off
	Tested  bool   // 刚点了"发测试邮件"（没开脚本时）
	TestErr string

	Notes    MailNotesForm // 提醒邮件
	NotesErr string

	PushOn    bool // 推送开着
	PushCount int  // 全站几台设备开着推送
}

// MailNotesForm 是后台的"提醒邮件"。
type MailNotesForm struct {
	On          bool
	Digest      int // 热帖邮件：多少天没来才发，0 是没打开
	Used, Limit int
	Text        string // 填的数量，没填错时是空的
}

func (f MailNotesForm) limit() string {
	if f.Text != "" {
		return f.Text
	}
	return strconv.Itoa(f.Limit)
}

// days 是"多久没来"那个下拉框选着的。
func (f MailNotesForm) days() int {
	if f.Digest == 0 {
		return forum.DigestDaysDefault
	}
	return f.Digest
}

func (d MailData) locked() string { return strings.Join(d.Locked, "、") }

// by 是图上那句"谁在寄邮件"：认得的服务器写那一家的名字，不认得的写服务器。看的是存着的，不是表单里正在填的。
func (d MailData) by(ctx context.Context) string {
	host := d.Server
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	for _, p := range MailPresets {
		if p.Host != "" && strings.EqualFold(p.Host, host) {
			return i18n.T(ctx, "mail.p."+p.Key)
		}
	}
	return host
}

// verifyForm、noteForm 是图上两个开关各属于哪张表单，没配好、不能改的时候是空的。
func (d MailData) verifyForm() string {
	if !d.On || d.NoBase || d.VerifyLocked != "" {
		return ""
	}
	return "mail-form"
}

func (d MailData) noteForm() string {
	if !d.On {
		return ""
	}
	return "notes-form"
}

// bottleAt 是漂流瓶（bottles.templ）的 transform。
func bottleAt(x, y, turn int, size float64) string {
	return fmt.Sprintf("translate(%d %d) rotate(%d) scale(%g)", x, y, turn, size)
}

func (d MailData) passHint(ctx context.Context) string {
	if d.HasPass {
		return i18n.T(ctx, "mail.pass_keep")
	}
	return ""
}

func noteErr(ctx context.Context, key string) string {
	if key == "" {
		return ""
	}
	return i18n.T(ctx, key)
}

// NoteLines 是提醒邮件里的清单，一行一件事：谁做了什么、在哪个帖子；然后是谁发了私信。
func NoteLines(ctx context.Context, n *forum.MailNote) []string {
	var out []string
	for _, x := range n.Items {
		t := x.Edges.Post.Edges.Thread
		out = append(out, i18n.T(ctx, "mail.note.line", notifWho(ctx, x), i18n.T(ctx, notifKindKey(x)), t.Title))
	}
	for _, u := range n.Chats {
		out = append(out, i18n.T(ctx, "mail.note.dm", who(ctx, nil, u).Name))
	}
	return out
}

// NoteSubject 是只有一件事时的标题：直接写那件事，太长就截短。
func NoteSubject(line, site string) string {
	if r := []rune(line); len(r) > 60 {
		line = strings.TrimSpace(string(r[:59])) + "…"
	}
	return line + " · " + site
}
