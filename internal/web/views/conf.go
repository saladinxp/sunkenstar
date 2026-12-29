package views

import (
	"context"
	"strings"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/sms"
	"sunkenstar/internal/update"
)

// ConfForm 是一块存进配置文件的设置（第三方登录、短信、图片存储……）：填的什么、哪几项不对、没存成的原因。
type ConfForm struct {
	V       map[string]string // 名字 → 填的值
	Errors  map[string]string
	Fail    string          // 用新设置试了一下没通过的原因，还没存
	SaveErr string          // 存不进去的原因
	Locked  string          // 用环境变量、启动参数设的几项，空的表示能改
	Has     map[string]bool // 哪几个密钥已经存着了
	On      bool            // 现在开着
}

func (f ConfForm) broken() bool { return len(f.Errors) > 0 || f.Fail != "" || f.SaveErr != "" }

// secretHint 是密钥下面的说明。
func (f ConfForm) secretHint(ctx context.Context, name, hint string) string {
	if f.Has[name] {
		return i18n.T(ctx, "mail.pass_keep")
	}
	return hint
}

// imghostHeaderHint 是图床令牌下面的说明：它可以不填，换了一家再留空就是不用，和别的密钥不一样。
func imghostHeaderHint(ctx context.Context, f ConfForm) string {
	if f.Has["ih_header"] {
		return i18n.T(ctx, "imghost.header_keep")
	}
	return i18n.T(ctx, "imghost.header_hint")
}

// LockedList 把几个设置的名字连成一句。
func LockedList(names []string) string { return strings.Join(names, "、") }

// oauthNames 是对方网站上 ID 和密钥叫什么。
func oauthNames(provider string) (id, secret string) {
	switch provider {
	case forum.QQ:
		return "APP ID", "APP Key"
	case forum.WeChat:
		return "AppID", "AppSecret"
	}
	return "Client ID", "Client secret"
}

// oauthConsole 是去哪里建应用。
var oauthConsole = map[string]string{
	forum.QQ:      "https://connect.qq.com/manage.html",
	forum.WeChat:  "https://open.weixin.qq.com/",
	forum.GitHub:  "https://github.com/settings/developers",
	forum.Google:  "https://console.cloud.google.com/apis/credentials",
	forum.Discord: "https://discord.com/developers/applications",
}

func smsProviders() []string { return sms.Providers }

// StorageData 是后台的"图片存储"。
type StorageData struct {
	Form ConfForm
	Done string
	// MaxLocked、FileLocked、CoversLocked：这几项是用环境变量设的。
	MaxLocked, FileLocked, CoversLocked string
	Clean                               PicCleanData
	CardsOn                             bool // 网址显示成卡片
	Pics                                forum.PicSettings
	PicBoards                           []*ent.Board // 能选参不参加星图的版块
	PicsGood                            int          // 做好了多少张小图
	PicsBusy                            bool         // 正在补以前的
	PicsFew                             int          // 图还不够多、入口没放出来时，要有几张才放
}

var storageKinds = []string{config.StorageLocal, config.StorageS3, config.StorageImgHost}

var storageIcons = map[string]string{config.StorageLocal: "server", config.StorageS3: "cloud", config.StorageImgHost: "link"}

// modeTiles 是每种升级方式的图标和颜色。
var modeTiles = map[string][2]string{"manual": {"up", "blue"}, "auto": {"clock", "ok"}, "notify": {"bell", "plum"}, "off": {"minus", "gray"}}

// calm：没有填错、没存成的，最上面能说现在怎么样。
func (f ConfForm) calm() bool { return len(f.Errors) == 0 && f.Fail == "" && f.SaveErr == "" }

// now 是"图片和附件"最上面那句：图片存在哪，能传多大。
func (d StorageData) now(ctx context.Context) deskNow {
	size := func(key string) string {
		if v := d.Form.V[key]; v != "" && v != "0" {
			return i18n.T(ctx, "store.now_"+key, v)
		}
		return i18n.T(ctx, "store.now_no_"+key)
	}
	k := d.Form.V["kind"]
	title := i18n.T(ctx, "store.now_"+k)
	if k == config.StorageS3 && d.Form.V["bucket"] != "" {
		title = i18n.T(ctx, "store.now_bucket", d.Form.V["bucket"])
	}
	return deskNow{storageIcons[k], "ok", title, sentences(ctx, size("max"), size("file"))}
}

// storageGuide 是各家对象存储的几项怎么填。
var storageGuide = [][4]string{
	{"Cloudflare R2", "https://<ID>.r2.cloudflarestorage.com", "auto", ""},
	{"AWS S3", "", "ap-northeast-1", ""},
	{"Backblaze B2", "https://s3.us-west-004.backblazeb2.com", "us-west-004", ""},
	{"阿里云 OSS", "https://oss-ap-northeast-1.aliyuncs.com", "ap-northeast-1", "1"},
	{"腾讯云 COS", "https://cos.ap-tokyo.myqcloud.com", "ap-tokyo", "1"},
	{"MinIO", "https://minio.example.com", "us-east-1", ""},
}

// BaseData 是"对外网址"那一块。
type BaseData struct {
	Form   ConfForm
	Locked string
	Here   string // 现在打开后台用的域名，和对外网址里的不一样时才有
}

// LocaleData 是"站名和外观"页上的语言和时区。
type LocaleData struct {
	Form                   ConfForm
	LangLocked, ZoneLocked string
	Now                    time.Time // 站点现在几点
}

// Zones 是后台能选的时区，常见的放在前面。
var Zones = []string{
	"Asia/Shanghai", "Asia/Hong_Kong", "Asia/Taipei", "Asia/Macau", "Asia/Tokyo", "Asia/Seoul", "Asia/Singapore", "Asia/Kuala_Lumpur",
	"Asia/Bangkok", "Asia/Ho_Chi_Minh", "Asia/Jakarta", "Asia/Manila", "Asia/Kolkata", "Asia/Dubai",
	"Australia/Sydney", "Pacific/Auckland",
	"Europe/London", "Europe/Paris", "Europe/Berlin", "Europe/Moscow",
	"America/New_York", "America/Chicago", "America/Denver", "America/Los_Angeles", "America/Vancouver", "America/Toronto", "America/Sao_Paulo",
	"UTC",
}

// zoneName 是时区在下拉框里的写法：上海 (UTC+08:00)。没有译名的写原名。
func zoneName(ctx context.Context, z string, now time.Time) string {
	loc, err := time.LoadLocation(z)
	if err != nil {
		return z
	}
	name := z
	if city := i18n.T(ctx, "zone."+z); city != "zone."+z {
		name = city
	}
	return name + " (UTC" + now.In(loc).Format("-07:00") + ")"
}

// zoneList 是下拉框里的时区，现在用的不在里面就加上。
func (d LocaleData) zoneList() []string {
	cur := d.Form.V["timezone"]
	for _, z := range Zones {
		if cur == "" || z == cur {
			return Zones
		}
	}
	return append([]string{cur}, Zones...)
}

// updateModes 是在线升级的几种方式。
func updateModes() []string { return update.Modes }

// BackupConfData 是备份的设置那一块。
type BackupConfData struct {
	Form   ConfForm
	Done   string
	Shared bool // 图片存在对象存储里：接口地址和密钥空着就用那边的

	KeepLocked, RemoteKeepLocked, ImagesLocked string
}

// confLockHint 是输入框下面的说明：用环境变量设的说明改不了。
func confLockHint(ctx context.Context, locked, hint string) string {
	if locked != "" {
		return i18n.T(ctx, "conf.locked_one", locked)
	}
	return hint
}

func first(a, _ string) string  { return a }
func second(_, b string) string { return b }
