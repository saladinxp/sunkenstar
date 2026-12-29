package views

import (
	"cmp"
	"context"
	"strings"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/theme"
)

// SiteData 是后台的"站名和外观"页。
type SiteData struct {
	Form    config.SiteSettings // Skin 可以是风格包的 ID
	Packs   []theme.Pack
	Locked  map[string]string // 由环境变量或命令行参数定下的几项：字段名 → 在哪里设的
	Errors  map[string]string
	Done    bool
	SaveErr string // 写不进配置文件的原因
	File    string

	Look    forum.Look
	Color   string // 表单里的自选颜色
	CSS     string // 表单里的自定义样式
	Upload  bool   // 能上传图片
	MaxMB   int
	LogoErr string // logo、图标没传成的原因
	Locale  LocaleData
	Base    BaseData
}

// color 是颜色框里先放着的颜色。没选过时放一个中性的蓝，<input type="color"> 不能是空的。
func (d SiteData) color() string {
	if c, ok := theme.Color(d.Color); ok {
		return c
	}
	return "#2f6fd0"
}

// seeName、seeDesc 是右边小样里的站名和简介，没填的显示默认的。
func (d SiteData) seeName(ctx context.Context) string {
	return cmp.Or(d.Form.Name, i18n.T(ctx, "site.name"))
}

func (d SiteData) seeDesc(ctx context.Context) string {
	return cmp.Or(d.Form.Desc, i18n.T(ctx, "site.desc"))
}

// LinksAdminData 是后台的"导航和页脚"页。
type LinksAdminData struct {
	Form   forum.LinksInput
	Errors map[string]string
	Done   bool
}

// linkNames 是一行一个链接的框里填了哪些名字：竖线前面的那一半，和 app.js 里的一样。
func linkNames(text string) []string {
	var out []string
	for line := range strings.Lines(text) {
		name, _, _ := strings.Cut(line, "|")
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// NoticeAdminData 是后台的"公告和关站"页。
type NoticeAdminData struct {
	Form        forum.Notice
	From, Until string // 表单里的时间
	Start, Last string // 表单里选的"什么时候开始"和"显示多久"，没存成时照着填的显示
	State       string // 公告现在：on 正在显示、wait 还没到时间、over 过了时间，没打开是空的
	Clock       time.Time
	Closed      forum.Closed
	Errors      map[string]string
	Done        string // notice、closed：刚存好哪一个
}

// NoticeDays 是"显示多久"里能直接选的几天。
var NoticeDays = []int{1, 3, 7}

func (d NoticeAdminData) start() string {
	switch {
	case d.Start != "":
		return d.Start
	case d.From != "":
		return "at"
	}
	return "now"
}

func (d NoticeAdminData) last() string {
	switch {
	case d.Last != "":
		return d.Last
	case d.Until != "":
		return "at"
	}
	return "ever"
}

func (d NoticeAdminData) members() string {
	if d.Form.Members {
		return "1"
	}
	return ""
}

// foot 是公告保存按钮旁边那句：现在在不在显示，什么时候开始、收掉。
func (d NoticeAdminData) foot(ctx context.Context) string {
	at := func(t time.Time) string {
		return dmDayLabel(ctx, t, d.Clock.Location()) + " " + t.In(d.Clock.Location()).Format("15:04")
	}
	switch d.State {
	case "on":
		if d.Form.Until.IsZero() {
			return i18n.T(ctx, "notice.state_on")
		}
		return i18n.T(ctx, "notice.state_until", at(d.Form.Until))
	case "wait":
		return i18n.T(ctx, "notice.state_wait", at(d.Form.From))
	case "over":
		return i18n.T(ctx, "notice.state_over")
	}
	return i18n.T(ctx, "notice.again")
}
