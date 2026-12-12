package views

import "sunkenstar/internal/config"

// SiteData 是后台的"站名和外观"页。
type SiteData struct {
	Form    config.SiteSettings
	Locked  map[string]string // 由环境变量或命令行参数定下的几项：字段名 → 在哪里设的
	Errors  map[string]string
	Done    bool
	SaveErr string // 写不进配置文件的原因
	File    string
}
