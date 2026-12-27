package config

// 站名、简介和默认外观可以在后台改，存在配置文件里，马上生效，不用重启。

// SiteSettings 是站点的门面。
type SiteSettings struct {
	Name  string // 空的按访客语言显示默认名
	Desc  string
	Skin  string `log:"word:skin."`  // 默认风格
	Theme string `log:"word:theme."` // 默认配色
}

// siteKeys 是表单字段和配置项的对应关系。
var siteKeys = []struct {
	field, key string
	get        func(SiteSettings) string
}{
	{"site_name", "SUNKENSTAR_SITE_NAME", func(s SiteSettings) string { return s.Name }},
	{"site_desc", "SUNKENSTAR_SITE_DESC", func(s SiteSettings) string { return s.Desc }},
	{"skin", "SUNKENSTAR_SKIN", func(s SiteSettings) string { return s.Skin }},
	{"theme", "SUNKENSTAR_THEME", func(s SiteSettings) string { return s.Theme }},
}

// Site 是启动时的站点设置。后台改过以后以 Server 里那份为准。
func (c *Config) Site() SiteSettings {
	return SiteSettings{Name: c.SiteName, Desc: c.SiteDesc, Skin: c.Skin, Theme: c.Theme}
}

// SiteLocked 是由环境变量或命令行参数定下、后台改不了的几项：字段名 → 在哪里设的。
func (c *Config) SiteLocked() map[string]string {
	out := map[string]string{}
	for _, k := range siteKeys {
		if n := c.lockedBy(k.key); n != "" {
			out[k.field] = n
		}
	}
	return out
}

// SaveSite 把站点设置写进配置文件，锁住的几项不写。
func (c *Config) SaveSite(s SiteSettings) error {
	var out []Setting
	for _, k := range siteKeys {
		if c.lockedBy(k.key) == "" {
			out = append(out, Setting{k.key, k.get(s)})
		}
	}
	return SaveFile(c.File, out)
}
