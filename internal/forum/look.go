package forum

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/theme"
)

// 站点的门面里，跟着数据走的几项（换服务器、恢复备份时一起搬）：自选颜色、logo、自定义样式、
// 导航和页脚的链接、公告、关站。站名和默认风格在配置文件里，见 config.SiteSettings。

const (
	lookKey   = "look"
	linksKey  = "links"
	noticeKey = "notice"
	closedKey = "closed"

	MaxCSS         = 50_000 // 自定义样式最多多少字节
	maxLinkText    = 20
	maxLinkURL     = 500
	MaxNavLinks    = 8
	MaxFootLinks   = 12
	MaxFriends     = 60
	maxFootText    = 60
	MaxNoticeRunes = 300
)

// loadJSON 读一个存成 JSON 的设置到 v。没设置过时 v 不动；内容坏了时返回错误。
func (s *Service) loadJSON(ctx context.Context, key string, v any) error {
	raw, err := s.setting(ctx, key)
	if err != nil || raw == "" {
		return err
	}
	return json.Unmarshal([]byte(raw), v)
}

// saveJSON 保存一个设置，只有管理员能改。empty 为真时删掉这一行。page 和 ch 是记进管理日志的，见 saveSettings。
func (s *Service) saveJSON(ctx context.Context, actor *ent.User, page string, ch []SetChange, key string, v any, empty bool) error {
	value, err := encodeJSON(v, empty)
	if err != nil {
		return err
	}
	return s.saveSettings(ctx, actor, page, ch, key, value)
}

// encodeJSON 把设置写成 JSON，empty 时是空的（那一行会删掉）。
func encodeJSON(v any, empty bool) (string, error) {
	if empty {
		return "", nil
	}
	b, err := json.Marshal(v)
	return string(b), err
}

// Look 是站长自己配的外观。
type Look struct {
	Color    string `json:"color,omitempty"`           // 自选颜色 #rrggbb，空的是没选过
	Logo     string `json:"logo,omitempty" log:"long"` // 页头的 logo，空的用沉星的站标
	LogoOnly bool   `json:"logo_only,omitempty"`       // logo 里已经有站名了，旁边不再写
	Icon     string `json:"icon,omitempty" log:"long"` // 浏览器标签上的小图标
	CSS      string `json:"css,omitempty" log:"long"`  // 自定义样式
}

// Look 读站长配的外观。
func (s *Service) Look(ctx context.Context) (l Look, err error) {
	err = s.loadJSON(ctx, lookKey, &l)
	return l, err
}

// SetLook 保存外观。图片地址只能是传到本站的图，或者 https 的外链（图床、对象存储）。
func (s *Service) SetLook(ctx context.Context, actor *ent.User, l Look) error {
	fe := FormError{}
	if l.Color != "" {
		c, ok := theme.Color(l.Color)
		if !ok {
			fe["color"] = "err.color"
		}
		l.Color = c
	}
	if l.Logo != "" && !HeroImageOK(l.Logo) {
		fe["logo"] = "err.hero_image"
	}
	if l.Icon != "" && !HeroImageOK(l.Icon) {
		fe["icon"] = "err.hero_image"
	}
	l.CSS = strings.TrimSpace(normalizeBody(l.CSS))
	if len(l.CSS) > MaxCSS {
		fe["css"] = "err.css_long"
	}
	if len(fe) > 0 {
		return fe
	}
	old, _ := s.Look(ctx)
	return s.saveJSON(ctx, actor, "site", SetDiff("look", old, l), lookKey, l, l == Look{})
}

// SiteLink 是导航、页脚、友情链接里的一个链接。
type SiteLink struct {
	Text string `json:"text"`
	URL  string `json:"url"` // 站内的 /t/1，或者 http、https 的网址；页脚还能写 mailto:
}

// Outside 表示要离开本站。
func (l SiteLink) Outside() bool { return !strings.HasPrefix(l.URL, "/") }

// SiteLinks 是页头、页脚上站长加的东西。
type SiteLinks struct {
	Nav       []SiteLink `json:"nav,omitempty"`
	Foot      []SiteLink `json:"foot,omitempty"`
	Friends   []SiteLink `json:"friends,omitempty"`   // 友情链接，在首页最下面
	ICP       string     `json:"icp,omitempty"`       // ICP 备案号
	Police    string     `json:"police,omitempty"`    // 公安联网备案号
	Copyright string     `json:"copyright,omitempty"` // 版权说明，比如 © 2026 沉星
}

// PoliceCode 是公安备案号里的数字，查询页的地址要用。
func (l SiteLinks) PoliceCode() string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, l.Police)
}

// SiteLinks 读站长加的链接。
func (s *Service) SiteLinks(ctx context.Context) (l SiteLinks, err error) {
	err = s.loadJSON(ctx, linksKey, &l)
	return l, err
}

// LinksInput 是表单里填的：每行一个"文字 | 网址"。
type LinksInput struct {
	Nav, Foot, Friends     string
	ICP, Police, Copyright string
}

// Input 把存着的变回表单的写法。
func (l SiteLinks) Input() LinksInput {
	text := func(ls []SiteLink) string {
		var b strings.Builder
		for _, x := range ls {
			b.WriteString(x.Text + " | " + x.URL + "\n")
		}
		return b.String()
	}
	return LinksInput{Nav: text(l.Nav), Foot: text(l.Foot), Friends: text(l.Friends), ICP: l.ICP, Police: l.Police, Copyright: l.Copyright}
}

// SetSiteLinks 保存链接。
func (s *Service) SetSiteLinks(ctx context.Context, actor *ent.User, in LinksInput) error {
	fe := FormError{}
	parse := func(field, text string, max int) []SiteLink {
		out, key := parseLinks(text, max)
		if key != "" {
			fe[field] = key
		}
		return out
	}
	line := func(field, v string) string {
		v = strings.TrimSpace(v)
		if utf8.RuneCountInString(v) > maxFootText || strings.ContainsFunc(v, unicode.IsControl) {
			fe[field] = "err.foot_text"
		}
		return v
	}
	l := SiteLinks{
		Nav: parse("nav", in.Nav, MaxNavLinks), Foot: parse("foot", in.Foot, MaxFootLinks), Friends: parse("friends", in.Friends, MaxFriends),
		ICP: line("icp", in.ICP), Police: line("police", in.Police), Copyright: line("copyright", in.Copyright),
	}
	if l.Police != "" && l.PoliceCode() == "" {
		fe["police"] = "err.police"
	}
	if len(fe) > 0 {
		return fe
	}
	empty := len(l.Nav)+len(l.Foot)+len(l.Friends) == 0 && l.ICP+l.Police+l.Copyright == ""
	old, _ := s.SiteLinks(ctx)
	return s.saveJSON(ctx, actor, "links", SetDiff("links", old, l), linksKey, l, empty)
}

// parseLinks 读每行一个的"文字 | 网址"。竖线全角的也认；errKey 不为空时有写错的。
func parseLinks(text string, max int) (out []SiteLink, errKey string) {
	for line := range strings.Lines(normalizeBody(text)) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		i := strings.IndexAny(line, "|｜")
		if i < 0 {
			return out, "err.link_line"
		}
		_, w := utf8.DecodeRuneInString(line[i:])
		l := SiteLink{Text: strings.TrimSpace(line[:i]), URL: strings.TrimSpace(line[i+w:])}
		if l.Text == "" || utf8.RuneCountInString(l.Text) > maxLinkText || strings.ContainsFunc(l.Text, unicode.IsControl) {
			return out, "err.link_text"
		}
		if !linkOK(l.URL) {
			return out, "err.link_url"
		}
		out = append(out, l)
	}
	if len(out) > max {
		return out, "err.link_many"
	}
	return out, ""
}

// linkOK 判断 v 能不能当链接：站内路径、http 和 https 的网址、mailto。
func linkOK(v string) bool {
	if strings.HasPrefix(v, "/") {
		return len(v) <= maxLinkURL && !strings.HasPrefix(v, "//") && !strings.ContainsAny(v, "\\") &&
			!strings.ContainsFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	}
	if a, ok := strings.CutPrefix(v, "mailto:"); ok {
		return len(v) <= maxLinkURL && strings.Count(a, "@") == 1 && !strings.ContainsFunc(a, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	}
	return webURL(v, maxLinkURL, "http", "https")
}

// Notice 是页头下面的公告。
type Notice struct {
	On       bool      `json:"on,omitempty"`
	Text     string    `json:"text,omitempty"`
	LinkText string    `json:"link_text,omitempty"`
	LinkURL  string    `json:"link_url,omitempty"`
	Warn     bool      `json:"warn,omitempty"`   // 重要：换一种显眼的颜色，也不能关掉
	From     time.Time `json:"from,omitzero"`    // 什么时候开始显示，零值是现在就显示
	Until    time.Time `json:"until,omitzero"`   // 显示到什么时候，零值是一直显示
	Members  bool      `json:"members,omitzero"` // 只给登录的人看
}

// ID 跟着内容变：改了公告，关掉过的人也会再看到。
func (n Notice) ID() string {
	sum := sha256.Sum256([]byte(n.Text + "\x00" + n.LinkText + "\x00" + n.LinkURL))
	return hex.EncodeToString(sum[:5])
}

// Showing 表示 now 这个时候该不该显示。
func (n Notice) Showing(now time.Time) bool {
	return n.On && n.Text != "" && !now.Before(n.From) && (n.Until.IsZero() || now.Before(n.Until))
}

// Notice 读公告的设置。
func (s *Service) Notice(ctx context.Context) (n Notice, err error) {
	err = s.loadJSON(ctx, noticeKey, &n)
	return n, err
}

// SetNotice 保存公告。
func (s *Service) SetNotice(ctx context.Context, actor *ent.User, n Notice) error {
	fe := FormError{}
	n.Text = strings.Join(strings.Fields(n.Text), " ")
	n.LinkText, n.LinkURL = strings.TrimSpace(n.LinkText), strings.TrimSpace(n.LinkURL)
	switch {
	case n.Text == "" && n.On:
		fe["text"] = "err.notice_empty"
	case utf8.RuneCountInString(n.Text) > MaxNoticeRunes || strings.ContainsFunc(n.Text, unicode.IsControl):
		fe["text"] = "err.notice_long"
	}
	if n.LinkURL != "" && !linkOK(n.LinkURL) {
		fe["link_url"] = "err.link_url"
	}
	if utf8.RuneCountInString(n.LinkText) > maxLinkText || strings.ContainsFunc(n.LinkText, unicode.IsControl) {
		fe["link_text"] = "err.link_text"
	}
	if n.LinkURL == "" && n.LinkText != "" && fe["link_url"] == "" {
		fe["link_url"] = "err.link_url"
	}
	if !n.Until.IsZero() && !n.Until.After(n.From) {
		fe["until"] = "err.notice_until"
	}
	if len(fe) > 0 {
		return fe
	}
	old, _ := s.Notice(ctx)
	return s.saveJSON(ctx, actor, "notice", SetDiff("notice", old, n), noticeKey, n, n == Notice{})
}

// Closed 是关站维护：只有管理员能进，别人看到一页说明。
type Closed struct {
	On   bool   `json:"on,omitempty"`
	Text string `json:"text,omitempty"` // 为什么关、什么时候开，空的用默认那句
}

// Closed 读关站的设置。
func (s *Service) Closed(ctx context.Context) (c Closed, err error) {
	err = s.loadJSON(ctx, closedKey, &c)
	return c, err
}

// SetClosed 打开或者结束关站维护。
func (s *Service) SetClosed(ctx context.Context, actor *ent.User, c Closed) error {
	c.Text = strings.TrimSpace(normalizeBody(c.Text))
	if utf8.RuneCountInString(c.Text) > MaxNoticeRunes {
		return FormError{"closed_text": "err.notice_long"}
	}
	old, _ := s.Closed(ctx)
	return s.saveJSON(ctx, actor, "notice", SetDiff("closed", old, c), closedKey, c, c == Closed{})
}
