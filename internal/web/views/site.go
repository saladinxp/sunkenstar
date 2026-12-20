package views

import (
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/forum"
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

// LinksAdminData 是后台的"导航和页脚"页。
type LinksAdminData struct {
	Form   forum.LinksInput
	Errors map[string]string
	Done   bool
}

// NoticeAdminData 是后台的"公告和关站"页。
type NoticeAdminData struct {
	Form        forum.Notice
	From, Until string // 表单里的时间
	State       string // 公告现在：on 正在显示、wait 还没到时间、over 过了时间，没打开是空的
	Clock       time.Time
	Closed      forum.Closed
	Errors      map[string]string
	Done        string // notice、closed：刚存好哪一个
}
