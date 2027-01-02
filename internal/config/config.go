// Package config 读取配置。优先级：命令行参数 > 环境变量 > 配置文件 > 默认值。
// 配置文件默认是数据目录里的 config.env，网页安装向导把选好的设置写在那里。
package config

import (
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode/utf8"

	"sunkenstar/internal/ai"
	"sunkenstar/internal/db"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/mail"
	"sunkenstar/internal/oidc"
	"sunkenstar/internal/picscan"
	"sunkenstar/internal/s3"
	"sunkenstar/internal/say"
	"sunkenstar/internal/sms"
	"sunkenstar/internal/theme"
	"sunkenstar/internal/update"
	"sunkenstar/internal/upload"
)

type Config struct {
	Addr     string // 监听地址，例如 :8080 或 127.0.0.1:8080
	DBDriver string // sqlite 或 postgres
	DBDSN    string // 留空时：sqlite 用 DataDir/sunkenstar.db
	DataDir  string // 所有本地数据（SQLite 数据库、上传的图片、备份）都放这里

	SiteName string
	SiteDesc string
	BaseURL  string // 对外访问地址，例如 https://forum.example.com 或装在子路径下的 https://example.com/forum（结尾没有 /）；用于生成链接和跨站请求防护
	Lang     string // 默认界面语言：zh-CN、zh-TW 或 en
	Skin     string // 默认风格，访客可以自己换
	Theme    string // 默认配色，访客可以自己换

	TrustedProxies []netip.Prefix // 只信任这些地址发来的 X-Forwarded-For / X-Forwarded-Proto

	Update       string // 在线升级：manual（默认）、auto、notify、off
	UpdateBackup bool   // 升级前先备份数据库；站长自己另有备份的可以关掉
	UpdateURL    string // 更新源（latest.json 的地址），留空用编译时写入的地址
	UpdateToken  string // 更新源是私有仓库时的访问令牌，只从环境变量读，免得出现在进程列表里

	BackupKeep int // 每天自动备份、保留最近几份；0 表示不自动备份

	// 备份上传到 S3 兼容的对象存储（异地备份）。没设置桶表示不上传。
	// 接口地址、区域、密钥、地址写法没填的，沿用图片那组 SUNKENSTAR_S3_* 设置。
	BackupS3Bucket      string
	BackupS3Endpoint    string
	BackupS3Region      string
	BackupS3AccessKey   string // 只从环境变量或配置文件读
	BackupS3SecretKey   string // 只从环境变量或配置文件读
	BackupS3VirtualHost bool
	backupVHost         string // 配置里写的 SUNKENSTAR_BACKUP_S3_VIRTUAL_HOST，没写时为空，见 settleBackup
	BackupS3Prefix      string // 对象名前缀，默认 backups/
	BackupS3Keep        int    // 远端保留最近几份，默认 30；0 表示从不删除远端的备份
	BackupS3Uploads     bool   // 本地存的图片也传过去（只传远端没有的），默认 true

	Timezone string         // 站点时区（IANA 名字，比如 Asia/Shanghai），签到按它换日；留空用服务器的时区
	Location *time.Location // Timezone 解析出来的时区

	// 大站调这几项，小站用默认值就好。
	GuestCache int // 没登录的人看的首页和版块页存几秒；0 表示不存
	LiveMax    int // 最多多少条实时推送的连接；0 表示不用实时推送
	DBMaxConns int // 最多开几条 PostgreSQL 连接

	UploadMaxMB   int    // 单张图片最大几 MB；0 表示不能上传图片（帖子里照样能贴外链图片）
	FileMaxMB     int    // 帖子里一个附件最大几 MB；0（默认）表示不能传附件
	UploadStorage string // 上传的图片存在哪：local（数据目录，默认）、s3（S3 兼容的对象存储）、imghost（外部图床）
	VideoCovers   bool   // 去视频网站抓视频帖的封面，和上传的图片存在一起（默认 true）

	// S3 兼容的对象存储：AWS S3、Cloudflare R2、Backblaze B2、MinIO、阿里云 OSS、腾讯云 COS……
	S3Endpoint    string // 接口地址，比如 https://<账号>.r2.cloudflarestorage.com；留空表示 AWS S3
	S3Region      string // 区域，R2 填 auto；用 AWS S3 时要填真实区域
	S3Bucket      string
	S3AccessKey   string // 只从环境变量读
	S3SecretKey   string // 只从环境变量读
	S3PublicURL   string // 访客看图片用的地址（桶的公开地址或 CDN），必须是 https
	S3VirtualHost bool   // 用 桶名.接口域名 的地址（阿里云 OSS 这类只支持这种写法的服务要打开）

	// 外部图床：POST 一个 multipart 表单，从返回的 JSON 里取图片地址。
	ImgHostURL    string // 上传接口
	ImgHostField  string // 文件的字段名，默认 file
	ImgHostForm   string // 一起发过去的其他字段，写成 a=1&b=2
	ImgHostHeader string // 一个额外的请求头，一般是令牌，比如 "Authorization: Bearer …"；只从环境变量读
	ImgHostResult string // 返回的 JSON 里图片地址的位置，比如 data.links.url

	// 发邮件（找回密码、验证邮箱）：SMTP。SMTPHost 留空表示不发邮件。后台的"邮件"页能改，见 mail.go。
	SMTPHost     string
	SMTPPort     int    // 默认 587
	SMTPSecurity string // starttls、tls、none；没填时 465 端口用 tls，其他用 starttls
	SMTPUser     string
	SMTPPassword string // 只从环境变量或配置文件读
	MailFrom     string // 发件人，比如 noreply@example.com 或 "沉星 <noreply@example.com>"
	VerifyEmail  bool   // 配好了邮件时，新注册的人要先验证邮箱才能发帖（默认 true）；没配邮件时不起作用

	// 第三方账号登录（OAuth）：在对方网站上建一个 OAuth 应用，填上 ID 和密钥就打开了。密钥只从环境变量或配置文件读。
	OAuthGitHubID      string
	OAuthGitHubSecret  string
	OAuthGoogleID      string
	OAuthGoogleSecret  string
	OAuthDiscordID     string
	OAuthDiscordSecret string
	OAuthQQID          string // QQ 互联的 APP ID 和 APP Key
	OAuthQQSecret      string
	OAuthWeChatID      string // 微信开放平台网站应用的 AppID 和 AppSecret
	OAuthWeChatSecret  string

	// 统一登录（OpenID Connect）：接公司、学校自己的那套账号，见 OIDC。
	OIDCURL    string // 对方的地址，整理过的
	OIDCID     string
	OIDCSecret string
	OIDCName   string // 按钮上写什么，空的写"统一登录"
	OIDCSignup bool   // 不开放注册时，用它第一次来的人也能进

	// 短信登录：填好服务商、密钥和签名就打开了，见 SMS。密钥只从环境变量或配置文件读。
	AIProvider string // 接哪家 AI 看帖子是不是广告，见 ai.Providers
	AIURL      string // 选 other 时的接口地址
	AIKey      string
	AIModel    string // 留空用那一家默认的型号

	PicProvider string // 接哪家图片审核服务，见 picscan.Keys
	PicID       string // 密钥的编号，OpenAI 没有
	PicKey      string
	PicRegion   string // 阿里云的地域，留空是上海

	SMSProvider  string // aliyun、aliyun-sms、tencent，见 sms.Providers
	SMSKeyID     string
	SMSKeySecret string
	SMSSign      string // 短信签名，不带【】
	SMSTemplate  string // 模板编号；阿里云短信认证留空时用它送的 100001
	SMSAppID     string // 腾讯云的 SdkAppId
	SMSParams    string // 模板里的变量：code 或 code,min，留空时按服务商给默认的

	// Cloudflare Turnstile 人机验证：在 Cloudflare 后台建一个小组件，填上 site key 和 secret，
	// 后台的"人机验证"里就能选在哪些地方用。secret 只从环境变量或配置文件读。
	TurnstileSiteKey string
	TurnstileSecret  string

	Args []string // 参数后面剩下的位置参数（比如 restore 后面的备份文件）

	File string            // 配置文件的路径：数据目录里的 config.env，或者 SUNKENSTAR_CONFIG 指定的文件（不一定存在）
	src  map[string]string // 每一项是从哪来的：flag、env、file；没有的是默认值
}

// 配置项的来源，见 Source。
const (
	FromFlag = "flag"
	FromEnv  = "env"
	FromFile = "file"
)

// Source 说明一项配置是从哪来的：FromFlag（命令行参数）、FromEnv（环境变量）、FromFile（配置文件），
// 空字符串表示用的是默认值。key 是环境变量的名字，比如 SUNKENSTAR_SITE_NAME。
// 安装向导用它判断哪些项能在网页上改：命令行和环境变量设置的项写进配置文件也不起作用。
func (c *Config) Source(key string) string { return c.src[key] }

// BackupDir 是备份目录：在线升级前的备份、自动和手动备份都放在这里。
func (c *Config) BackupDir() string { return filepath.Join(c.DataDir, "backups") }

// UploadDir 是本地上传图片的目录。
func (c *Config) UploadDir() string { return filepath.Join(c.DataDir, "uploads") }

// Upload 存储方式。
const (
	StorageLocal   = "local"
	StorageS3      = "s3"
	StorageImgHost = "imghost"
)

// UploadStore 按配置建图片存储。上传关闭（UploadMaxMB 是 0）时也照样建：
// 以前传到对象存储的图片还要靠它跳转过去。
func (c *Config) UploadStore() (upload.Store, error) {
	switch c.UploadStorage {
	case StorageLocal:
		return upload.Local{Dir: c.UploadDir()}, nil
	case StorageS3:
		var miss []string
		for _, f := range []struct{ name, v string }{
			{"SUNKENSTAR_S3_BUCKET", c.S3Bucket},
			{"SUNKENSTAR_S3_ACCESS_KEY_ID", c.S3AccessKey},
			{"SUNKENSTAR_S3_SECRET_ACCESS_KEY", c.S3SecretKey},
			{"SUNKENSTAR_S3_PUBLIC_URL", c.S3PublicURL},
		} {
			if f.v == "" {
				miss = append(miss, f.name)
			}
		}
		if len(miss) > 0 {
			return nil, say.Errorf("图片存到对象存储时还要设置 %s", say.List(miss))
		}
		if c.S3Endpoint == "" && (c.S3Region == "" || c.S3Region == "auto") {
			return nil, say.New("用 AWS S3 时要在 SUNKENSTAR_S3_REGION 填桶所在的区域，比如 us-east-1；其他对象存储要填 SUNKENSTAR_S3_ENDPOINT")
		}
		if c.S3Endpoint != "" {
			if u, err := url.Parse(c.S3Endpoint); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				return nil, say.Errorf("SUNKENSTAR_S3_ENDPOINT 格式不对：%q", c.S3Endpoint)
			}
		}
		// 访客的浏览器从这个地址拿图片；页面的内容安全策略只允许 https 的外链图片。
		if u, err := url.Parse(c.S3PublicURL); err != nil || u.Scheme != "https" || u.Host == "" {
			return nil, say.Errorf("SUNKENSTAR_S3_PUBLIC_URL 要填 https 开头的完整地址：%q", c.S3PublicURL)
		}
		return &upload.S3{
			Endpoint: c.S3Endpoint, VirtualHost: c.S3VirtualHost, Region: c.S3Region, Bucket: c.S3Bucket,
			AccessKey: c.S3AccessKey, SecretKey: c.S3SecretKey, PublicURL: c.S3PublicURL,
		}, nil
	case StorageImgHost:
		if c.ImgHostURL == "" || c.ImgHostResult == "" {
			return nil, say.New("图片传到外部图床时要设置 SUNKENSTAR_IMGHOST_URL 和 SUNKENSTAR_IMGHOST_RESULT")
		}
		if u, err := url.Parse(c.ImgHostURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, say.Errorf("SUNKENSTAR_IMGHOST_URL 格式不对：%q", c.ImgHostURL)
		}
		form, err := url.ParseQuery(c.ImgHostForm)
		if err != nil {
			return nil, say.Errorf("SUNKENSTAR_IMGHOST_FORM 要写成 a=1&b=2：%w", err)
		}
		h := &upload.Host{URL: c.ImgHostURL, Field: c.ImgHostField, Form: form, Result: c.ImgHostResult}
		if c.ImgHostHeader != "" {
			if h.Header, err = upload.ParseHeader(c.ImgHostHeader); err != nil {
				return nil, say.Errorf("SUNKENSTAR_IMGHOST_HEADER 要写成 \"名字: 值\"：%w", err)
			}
		}
		return h, nil
	}
	return nil, say.Errorf("SUNKENSTAR_UPLOAD_STORAGE 不支持 %q（可选 local、s3、imghost）", c.UploadStorage)
}

// OAuthApp 是在第三方网站上建的一个 OAuth 应用。
type OAuthApp struct {
	Provider string // qq、wechat、github、google、discord
	ID       string
	Secret   string
}

// OAuthApps 是配好了的第三方登录，按 QQ、微信、GitHub、Google、Discord 的顺序。
func (c *Config) OAuthApps() []OAuthApp {
	var out []OAuthApp
	for _, a := range c.oauthAll() {
		if a.ID != "" && a.Secret != "" {
			out = append(out, a)
		}
	}
	return out
}

func (c *Config) oauthAll() []OAuthApp {
	return []OAuthApp{
		{"qq", c.OAuthQQID, c.OAuthQQSecret},
		{"wechat", c.OAuthWeChatID, c.OAuthWeChatSecret},
		{"github", c.OAuthGitHubID, c.OAuthGitHubSecret},
		{"google", c.OAuthGoogleID, c.OAuthGoogleSecret},
		{"discord", c.OAuthDiscordID, c.OAuthDiscordSecret},
	}
}

// MaxOIDCName 是统一登录的按钮上最多写几个字：和别的按钮排一行，长了放不下。
const MaxOIDCName = 20

// OIDC 返回统一登录的配置，没设置时返回 nil。
func (c *Config) OIDC() (*oidc.Config, error) {
	if c.OIDCURL+c.OIDCID+c.OIDCSecret == "" {
		return nil, nil
	}
	var miss []string
	for _, n := range [][2]string{{"URL", c.OIDCURL}, {"ID", c.OIDCID}, {"SECRET", c.OIDCSecret}} {
		if n[1] == "" {
			miss = append(miss, "SUNKENSTAR_OAUTH_OIDC_"+n[0])
		}
	}
	if len(miss) > 0 {
		return nil, say.Errorf("用统一登录还要设置 %s", say.List(miss))
	}
	addr, err := oidc.CheckURL(c.OIDCURL)
	if err != nil {
		return nil, fmt.Errorf("SUNKENSTAR_OAUTH_OIDC_URL %w", err)
	}
	if utf8.RuneCountInString(c.OIDCName) > MaxOIDCName {
		return nil, say.Errorf("SUNKENSTAR_OAUTH_OIDC_NAME 最多 %d 个字", MaxOIDCName)
	}
	return &oidc.Config{Issuer: addr, ID: c.OIDCID, Secret: c.OIDCSecret, Callback: c.OAuthCallback("oidc")}, nil
}

// OAuthCallback 是第三方网站登录完跳回来的地址，在对方网站上建应用时要填它。
func (c *Config) OAuthCallback(provider string) string {
	return c.BaseURL + "/oauth/" + provider + "/callback"
}

// SMS 返回短信服务商的配置，没设置时返回 nil。
func (c *Config) SMS() (*sms.Config, error) {
	if c.SMSProvider == "" {
		if c.SMSKeyID+c.SMSKeySecret+c.SMSSign+c.SMSTemplate+c.SMSAppID != "" {
			return nil, say.Errorf("填了短信的设置，还要在 SUNKENSTAR_SMS_PROVIDER 写用的是哪家（可选 %s）", say.List(sms.Providers))
		}
		return nil, nil
	}
	if !slices.Contains(sms.Providers, c.SMSProvider) {
		return nil, say.Errorf("SUNKENSTAR_SMS_PROVIDER 不支持 %q（可选 %s）", c.SMSProvider, say.List(sms.Providers))
	}
	out := &sms.Config{
		Provider: c.SMSProvider, KeyID: c.SMSKeyID, KeySecret: c.SMSKeySecret, Template: c.SMSTemplate, AppID: c.SMSAppID,
		Sign: strings.TrimSpace(strings.Trim(c.SMSSign, "【】")), // 控制台上写着【签名】，照抄过来的也认
	}
	if out.Template == "" && out.Provider == sms.Aliyun {
		out.Template = sms.GiftTemplate
	}
	need := [][2]string{{"KEY_ID", out.KeyID}, {"KEY_SECRET", out.KeySecret}, {"SIGN", out.Sign}, {"TEMPLATE", out.Template}}
	if out.Provider == sms.Tencent {
		need = append(need, [2]string{"APP_ID", out.AppID})
	}
	var miss []string
	for _, n := range need {
		if n[1] == "" {
			miss = append(miss, "SUNKENSTAR_SMS_"+n[0])
		}
	}
	if len(miss) > 0 {
		return nil, say.Errorf("发短信还要设置 %s", say.List(miss))
	}
	var err error
	if out.Params, err = sms.ParseParams(out.Provider, c.SMSParams); err != nil {
		return nil, fmt.Errorf("SUNKENSTAR_SMS_PARAMS %w", err)
	}
	return out, nil
}

// Turnstile 说明 Cloudflare Turnstile 的 site key 和 secret 是不是都配好了。
func (c *Config) Turnstile() bool { return c.TurnstileSiteKey != "" && c.TurnstileSecret != "" }

// checkTurnstile 检查人机验证的配置：site key 和 secret 要成对。
func (c *Config) checkTurnstile() error {
	if (c.TurnstileSiteKey == "") != (c.TurnstileSecret == "") {
		return say.New("SUNKENSTAR_TURNSTILE_SITE_KEY 和 SUNKENSTAR_TURNSTILE_SECRET 要一起设置")
	}
	return nil
}

// checkOAuth 检查第三方登录的配置：ID 和密钥要成对，还要有对外地址（回调地址按它生成）。
func (c *Config) checkOAuth() error {
	for _, a := range c.oauthAll() {
		key := "SUNKENSTAR_OAUTH_" + strings.ToUpper(a.Provider)
		if (a.ID == "") != (a.Secret == "") {
			return say.Errorf("%s_ID 和 %s_SECRET 要一起设置", key, key)
		}
		if a.ID != "" && c.BaseURL == "" {
			return say.Errorf("用第三方账号登录还要设置 SUNKENSTAR_BASE_URL：对方网站登录完跳回来的地址（比如 https://forum.example.com/oauth/%s/callback）按它生成", a.Provider)
		}
	}
	x, err := c.OIDC()
	if err == nil && x != nil && c.BaseURL == "" {
		err = say.Errorf("用第三方账号登录还要设置 SUNKENSTAR_BASE_URL：对方网站登录完跳回来的地址（比如 https://forum.example.com/oauth/%s/callback）按它生成", "oidc")
	}
	return err
}

// Load 解析参数和环境变量。args 不含程序名。
// extra 用来给子命令加自己的参数（比如 upgrade --check）。
func Load(args []string, extra ...func(*flag.FlagSet)) (*Config, error) {
	fs := flag.NewFlagSet("sunkenstar serve", flag.ContinueOnError)
	c := &Config{}
	fs.StringVar(&c.Addr, "addr", env("SUNKENSTAR_ADDR", ":8080"), say.T("监听地址 (SUNKENSTAR_ADDR)"))
	fs.StringVar(&c.DBDriver, "db-driver", env("SUNKENSTAR_DB_DRIVER", "sqlite"), say.T("数据库：sqlite 或 postgres (SUNKENSTAR_DB_DRIVER)"))
	fs.StringVar(&c.DBDSN, "db-dsn", env("SUNKENSTAR_DB_DSN", ""), say.T("数据库连接串 (SUNKENSTAR_DB_DSN)"))
	fs.StringVar(&c.DataDir, "data-dir", env("SUNKENSTAR_DATA_DIR", "./data"), say.T("数据目录 (SUNKENSTAR_DATA_DIR)"))
	fs.StringVar(&c.SiteName, "site-name", env("SUNKENSTAR_SITE_NAME", ""), say.T("站点名称，留空时按访客语言显示默认名 (SUNKENSTAR_SITE_NAME)"))
	fs.StringVar(&c.SiteDesc, "site-desc", env("SUNKENSTAR_SITE_DESC", ""), say.T("站点简介 (SUNKENSTAR_SITE_DESC)"))
	fs.StringVar(&c.BaseURL, "base-url", env("SUNKENSTAR_BASE_URL", ""), say.T("对外访问地址 (SUNKENSTAR_BASE_URL)"))
	fs.StringVar(&c.Lang, "lang", env("SUNKENSTAR_LANG", "zh-CN"), say.T("默认语言：zh-CN、zh-TW（繁体）或 en (SUNKENSTAR_LANG)"))
	fs.StringVar(&c.Skin, "skin", env("SUNKENSTAR_SKIN", theme.DefaultSkin), say.F("默认风格：%s (SUNKENSTAR_SKIN)", say.List(theme.Skins)))
	fs.StringVar(&c.Theme, "theme", env("SUNKENSTAR_THEME", theme.Default), say.F("默认配色：%s (SUNKENSTAR_THEME)", say.List(theme.Names)))
	proxies := fs.String("trusted-proxies", env("SUNKENSTAR_TRUSTED_PROXIES", "127.0.0.1/8,::1/128"), say.T("信任的反向代理地址段，逗号分隔 (SUNKENSTAR_TRUSTED_PROXIES)"))
	fs.StringVar(&c.Update, "update", env("SUNKENSTAR_UPDATE", update.ModeManual), say.F("在线升级：%s (SUNKENSTAR_UPDATE)", say.List(update.Modes)))
	fs.StringVar(&c.UpdateURL, "update-url", env("SUNKENSTAR_UPDATE_URL", update.DefaultFeed), say.T("更新源地址 (SUNKENSTAR_UPDATE_URL)"))
	upBackup := fs.String("update-backup", env("SUNKENSTAR_UPDATE_BACKUP", "true"), say.T("升级前先备份整个数据库；自己另有备份的大站可以填 false (SUNKENSTAR_UPDATE_BACKUP)"))
	c.UpdateToken = os.Getenv("SUNKENSTAR_UPDATE_TOKEN")
	fs.StringVar(&c.Timezone, "timezone", env("SUNKENSTAR_TIMEZONE", ""), say.T("站点时区，比如 Asia/Shanghai，签到按它换日；留空用服务器的时区 (SUNKENSTAR_TIMEZONE)"))
	keep := fs.String("backup-keep", env("SUNKENSTAR_BACKUP_KEEP", "7"), say.T("每天凌晨 3 点自动备份，保留最近几份；0 表示不自动备份 (SUNKENSTAR_BACKUP_KEEP)"))
	fs.StringVar(&c.BackupS3Bucket, "backup-s3-bucket", env("SUNKENSTAR_BACKUP_S3_BUCKET", ""), say.T("每次备份完上传到这个桶（异地备份），留空表示不上传 (SUNKENSTAR_BACKUP_S3_BUCKET)"))
	fs.StringVar(&c.BackupS3Endpoint, "backup-s3-endpoint", env("SUNKENSTAR_BACKUP_S3_ENDPOINT", ""), say.T("备份用的对象存储接口地址，留空沿用 SUNKENSTAR_S3_ENDPOINT (SUNKENSTAR_BACKUP_S3_ENDPOINT)"))
	fs.StringVar(&c.BackupS3Region, "backup-s3-region", env("SUNKENSTAR_BACKUP_S3_REGION", ""), say.T("备份用的对象存储区域，留空沿用 SUNKENSTAR_S3_REGION (SUNKENSTAR_BACKUP_S3_REGION)"))
	bvhost := fs.String("backup-s3-virtual-host", env("SUNKENSTAR_BACKUP_S3_VIRTUAL_HOST", ""), say.T("备份用 桶名.接口域名 的地址，留空沿用 SUNKENSTAR_S3_VIRTUAL_HOST (SUNKENSTAR_BACKUP_S3_VIRTUAL_HOST)"))
	fs.StringVar(&c.BackupS3Prefix, "backup-s3-prefix", env("SUNKENSTAR_BACKUP_S3_PREFIX", "backups/"), say.T("备份在桶里的目录 (SUNKENSTAR_BACKUP_S3_PREFIX)"))
	bkeep := fs.String("backup-s3-keep", env("SUNKENSTAR_BACKUP_S3_KEEP", "30"), say.T("对象存储里保留最近几份备份；0 表示从不删除 (SUNKENSTAR_BACKUP_S3_KEEP)"))
	bup := fs.String("backup-s3-uploads", env("SUNKENSTAR_BACKUP_S3_UPLOADS", "true"), say.T("本地存的图片也传到对象存储，只传那边没有的 (SUNKENSTAR_BACKUP_S3_UPLOADS)"))
	c.BackupS3AccessKey = os.Getenv("SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID")
	c.BackupS3SecretKey = os.Getenv("SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY")
	guest := fs.String("guest-cache", env("SUNKENSTAR_GUEST_CACHE", "10"), say.T("没登录的人看的首页和版块页存几秒再重新生成；0 表示不存 (SUNKENSTAR_GUEST_CACHE)"))
	liveMax := fs.String("live-max", env("SUNKENSTAR_LIVE_MAX", "5000"), say.T("最多多少条实时推送的连接，一个打开着的标签页占一条；0 表示不用实时推送 (SUNKENSTAR_LIVE_MAX)"))
	dbConns := fs.String("db-max-conns", env("SUNKENSTAR_DB_MAX_CONNS", strconv.Itoa(db.PostgresConns)), say.T("最多开几条 PostgreSQL 连接 (SUNKENSTAR_DB_MAX_CONNS)"))
	maxMB := fs.String("upload-max-mb", env("SUNKENSTAR_UPLOAD_MAX_MB", "10"), say.T("单张图片最大几 MB；0 表示不能上传图片 (SUNKENSTAR_UPLOAD_MAX_MB)"))
	fileMB := fs.String("file-max-mb", env("SUNKENSTAR_FILE_MAX_MB", "0"), say.T("帖子里一个附件最大几 MB；0 表示不能传附件 (SUNKENSTAR_FILE_MAX_MB)"))
	covers := fs.String("video-covers", env("SUNKENSTAR_VIDEO_COVERS", "true"), say.T("去视频网站抓视频帖的封面，存到本站；false 表示不抓，列表里不显示封面 (SUNKENSTAR_VIDEO_COVERS)"))
	fs.StringVar(&c.UploadStorage, "upload-storage", env("SUNKENSTAR_UPLOAD_STORAGE", StorageLocal), say.T("图片存在哪：local、s3、imghost (SUNKENSTAR_UPLOAD_STORAGE)"))
	fs.StringVar(&c.S3Endpoint, "s3-endpoint", env("SUNKENSTAR_S3_ENDPOINT", ""), say.T("对象存储的接口地址，留空表示 AWS S3 (SUNKENSTAR_S3_ENDPOINT)"))
	fs.StringVar(&c.S3Region, "s3-region", env("SUNKENSTAR_S3_REGION", "auto"), say.T("对象存储的区域 (SUNKENSTAR_S3_REGION)"))
	fs.StringVar(&c.S3Bucket, "s3-bucket", env("SUNKENSTAR_S3_BUCKET", ""), say.T("桶名 (SUNKENSTAR_S3_BUCKET)"))
	fs.StringVar(&c.S3PublicURL, "s3-public-url", env("SUNKENSTAR_S3_PUBLIC_URL", ""), say.T("访客看图片用的地址 (SUNKENSTAR_S3_PUBLIC_URL)"))
	vhost := fs.String("s3-virtual-host", env("SUNKENSTAR_S3_VIRTUAL_HOST", "false"), say.T("用 桶名.接口域名 的地址 (SUNKENSTAR_S3_VIRTUAL_HOST)"))
	c.S3AccessKey = os.Getenv("SUNKENSTAR_S3_ACCESS_KEY_ID")
	c.S3SecretKey = os.Getenv("SUNKENSTAR_S3_SECRET_ACCESS_KEY")
	fs.StringVar(&c.ImgHostURL, "imghost-url", env("SUNKENSTAR_IMGHOST_URL", ""), say.T("图床的上传接口 (SUNKENSTAR_IMGHOST_URL)"))
	fs.StringVar(&c.ImgHostField, "imghost-field", env("SUNKENSTAR_IMGHOST_FIELD", "file"), say.T("图床接口里文件的字段名 (SUNKENSTAR_IMGHOST_FIELD)"))
	fs.StringVar(&c.ImgHostForm, "imghost-form", env("SUNKENSTAR_IMGHOST_FORM", ""), say.T("一起发给图床的其他字段，写成 a=1&b=2 (SUNKENSTAR_IMGHOST_FORM)"))
	fs.StringVar(&c.ImgHostResult, "imghost-result", env("SUNKENSTAR_IMGHOST_RESULT", ""), say.T("图床返回的 JSON 里图片地址的位置，比如 data.links.url (SUNKENSTAR_IMGHOST_RESULT)"))
	c.ImgHostHeader = os.Getenv("SUNKENSTAR_IMGHOST_HEADER")
	fs.StringVar(&c.SMTPHost, "smtp-host", env("SUNKENSTAR_SMTP_HOST", ""), say.T("发邮件用的 SMTP 服务器，留空表示不发邮件 (SUNKENSTAR_SMTP_HOST)"))
	smtpPort := fs.String("smtp-port", env("SUNKENSTAR_SMTP_PORT", "587"), say.T("SMTP 端口 (SUNKENSTAR_SMTP_PORT)"))
	fs.StringVar(&c.SMTPSecurity, "smtp-security", env("SUNKENSTAR_SMTP_SECURITY", ""), say.F("SMTP 加密方式：%s；没填时 465 端口用 tls，其他用 starttls (SUNKENSTAR_SMTP_SECURITY)", say.List(mail.Securities)))
	fs.StringVar(&c.SMTPUser, "smtp-user", env("SUNKENSTAR_SMTP_USER", ""), say.T("SMTP 用户名 (SUNKENSTAR_SMTP_USER)"))
	fs.StringVar(&c.MailFrom, "mail-from", env("SUNKENSTAR_MAIL_FROM", ""), say.T("发件人 (SUNKENSTAR_MAIL_FROM)"))
	c.SMTPPassword = os.Getenv("SUNKENSTAR_SMTP_PASSWORD")
	fs.StringVar(&c.OAuthGitHubID, "oauth-github-id", env("SUNKENSTAR_OAUTH_GITHUB_ID", ""), say.T("GitHub OAuth 应用的 Client ID，和密钥一起设置就能用 GitHub 账号登录 (SUNKENSTAR_OAUTH_GITHUB_ID)"))
	fs.StringVar(&c.OAuthGoogleID, "oauth-google-id", env("SUNKENSTAR_OAUTH_GOOGLE_ID", ""), say.T("Google OAuth 客户端 ID (SUNKENSTAR_OAUTH_GOOGLE_ID)"))
	fs.StringVar(&c.OAuthDiscordID, "oauth-discord-id", env("SUNKENSTAR_OAUTH_DISCORD_ID", ""), say.T("Discord 应用的 Client ID (SUNKENSTAR_OAUTH_DISCORD_ID)"))
	fs.StringVar(&c.OAuthQQID, "oauth-qq-id", env("SUNKENSTAR_OAUTH_QQ_ID", ""), say.T("QQ 互联网站应用的 APP ID (SUNKENSTAR_OAUTH_QQ_ID)"))
	fs.StringVar(&c.OAuthWeChatID, "oauth-wechat-id", env("SUNKENSTAR_OAUTH_WECHAT_ID", ""), say.T("微信开放平台网站应用的 AppID (SUNKENSTAR_OAUTH_WECHAT_ID)"))
	c.OAuthQQSecret = os.Getenv("SUNKENSTAR_OAUTH_QQ_SECRET")
	c.OAuthWeChatSecret = os.Getenv("SUNKENSTAR_OAUTH_WECHAT_SECRET")
	c.OAuthGitHubSecret = os.Getenv("SUNKENSTAR_OAUTH_GITHUB_SECRET")
	c.OAuthGoogleSecret = os.Getenv("SUNKENSTAR_OAUTH_GOOGLE_SECRET")
	c.OAuthDiscordSecret = os.Getenv("SUNKENSTAR_OAUTH_DISCORD_SECRET")
	fs.StringVar(&c.OIDCURL, "oauth-oidc-url", env("SUNKENSTAR_OAUTH_OIDC_URL", ""), say.T("统一登录（OpenID Connect）的地址，和 ID、密钥一起设置就能用公司、学校自己的那套账号登录 (SUNKENSTAR_OAUTH_OIDC_URL)"))
	fs.StringVar(&c.OIDCID, "oauth-oidc-id", env("SUNKENSTAR_OAUTH_OIDC_ID", ""), say.T("统一登录里给论坛建的应用的 Client ID (SUNKENSTAR_OAUTH_OIDC_ID)"))
	fs.StringVar(&c.OIDCName, "oauth-oidc-name", env("SUNKENSTAR_OAUTH_OIDC_NAME", ""), say.F("统一登录的按钮上写什么，最多 %d 个字 (SUNKENSTAR_OAUTH_OIDC_NAME)", MaxOIDCName))
	oidcSignup := fs.String("oauth-oidc-signup", env("SUNKENSTAR_OAUTH_OIDC_SIGNUP", "false"), say.T("关闭注册或者凭邀请码注册时，用统一登录第一次来的人也能进：true 或 false (SUNKENSTAR_OAUTH_OIDC_SIGNUP)"))
	c.OIDCSecret = os.Getenv("SUNKENSTAR_OAUTH_OIDC_SECRET")
	fs.StringVar(&c.SMSProvider, "sms-provider", env("SUNKENSTAR_SMS_PROVIDER", ""), say.F("用哪家发短信验证码：%s，留空表示没有短信登录 (SUNKENSTAR_SMS_PROVIDER)", say.List(sms.Providers)))
	fs.StringVar(&c.SMSSign, "sms-sign", env("SUNKENSTAR_SMS_SIGN", ""), say.T("短信签名 (SUNKENSTAR_SMS_SIGN)"))
	fs.StringVar(&c.SMSTemplate, "sms-template", env("SUNKENSTAR_SMS_TEMPLATE", ""), say.F("短信模板的编号，aliyun 留空时用 %s (SUNKENSTAR_SMS_TEMPLATE)", sms.GiftTemplate))
	fs.StringVar(&c.SMSAppID, "sms-app-id", env("SUNKENSTAR_SMS_APP_ID", ""), say.T("腾讯云短信应用的 SdkAppId (SUNKENSTAR_SMS_APP_ID)"))
	fs.StringVar(&c.SMSParams, "sms-params", env("SUNKENSTAR_SMS_PARAMS", ""), say.T("模板里有哪些变量：code 或 code,min，留空时 aliyun-sms 是 code，其他是 code,min (SUNKENSTAR_SMS_PARAMS)"))
	fs.StringVar(&c.AIProvider, "ai-provider", env("SUNKENSTAR_AI_PROVIDER", ""), say.F("用哪家 AI 看新人的帖子是不是广告：%s，留空表示不用。在后台的 AI 审查里填更方便 (SUNKENSTAR_AI_PROVIDER)", say.List(ai.Keys())))
	fs.StringVar(&c.AIURL, "ai-url", env("SUNKENSTAR_AI_URL", ""), say.T("ai-provider 是 other 时的接口地址，比如 https://api.example.com/v1 (SUNKENSTAR_AI_URL)"))
	fs.StringVar(&c.AIModel, "ai-model", env("SUNKENSTAR_AI_MODEL", ""), say.T("AI 的型号，留空用那一家默认的 (SUNKENSTAR_AI_MODEL)"))
	c.AIKey = os.Getenv("SUNKENSTAR_AI_KEY")
	fs.StringVar(&c.PicProvider, "image-review-provider", env("SUNKENSTAR_IMAGE_REVIEW_PROVIDER", ""), say.F("用哪家看新发的图片有没有色情内容：%s，留空表示不用。在后台的图片审查里填更方便 (SUNKENSTAR_IMAGE_REVIEW_PROVIDER)", say.List(picscan.Keys())))
	fs.StringVar(&c.PicRegion, "image-review-region", env("SUNKENSTAR_IMAGE_REVIEW_REGION", ""), say.F("图片审查用阿里云时的地域：%s，留空是 %s (SUNKENSTAR_IMAGE_REVIEW_REGION)", say.List(picscan.Regions()), picscan.Regions()[0]))
	c.PicID = os.Getenv("SUNKENSTAR_IMAGE_REVIEW_ID")
	c.PicKey = os.Getenv("SUNKENSTAR_IMAGE_REVIEW_KEY")
	c.SMSKeyID = os.Getenv("SUNKENSTAR_SMS_KEY_ID")
	c.SMSKeySecret = os.Getenv("SUNKENSTAR_SMS_KEY_SECRET")
	fs.StringVar(&c.TurnstileSiteKey, "turnstile-site-key", env("SUNKENSTAR_TURNSTILE_SITE_KEY", ""), say.T("Cloudflare Turnstile 的 site key，和 secret 一起设置以后能在后台打开人机验证 (SUNKENSTAR_TURNSTILE_SITE_KEY)"))
	c.TurnstileSecret = os.Getenv("SUNKENSTAR_TURNSTILE_SECRET")
	verify := fs.String("verify-email", env("SUNKENSTAR_VERIFY_EMAIL", "true"), say.T("配好邮件时，新注册的人要先验证邮箱才能发帖 (SUNKENSTAR_VERIFY_EMAIL)"))
	file := fs.String("config", env("SUNKENSTAR_CONFIG", ""), say.F("配置文件，留空是数据目录里的 %s (SUNKENSTAR_CONFIG)", FileName))
	// 上面这些是配置项；extra 加的是子命令自己的参数（比如 upgrade --check），配置文件里不能写。
	known := map[string]bool{}
	fs.VisitAll(func(f *flag.Flag) { known[f.Name] = true })
	for _, f := range extra {
		f(fs)
	}
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	c.Args = fs.Args()
	if err := c.applyFile(fs, known, *file); err != nil {
		return nil, err
	}

	var err error
	if c.TrustedProxies, err = parsePrefixes(*proxies); err != nil {
		return nil, err
	}
	c.DBDriver = strings.ToLower(strings.TrimSpace(c.DBDriver))
	switch c.DBDriver {
	case "sqlite":
		if c.DBDSN == "" {
			c.DBDSN = filepath.Join(c.DataDir, "sunkenstar.db")
		}
	case "postgres", "postgresql", "pgx":
		c.DBDriver = "postgres"
		if c.DBDSN == "" {
			return nil, say.New("使用 postgres 时必须设置 SUNKENSTAR_DB_DSN，例如 postgres://sunkenstar:密码@127.0.0.1:5432/sunkenstar?sslmode=disable")
		}
	default:
		return nil, say.Errorf("不支持的数据库 %q（可选 sqlite 或 postgres）", c.DBDriver)
	}
	if !theme.ValidSkin(c.Skin) {
		return nil, say.Errorf("没有叫 %q 的风格（可选 %s）", c.Skin, say.List(theme.Skins))
	}
	if !theme.Valid(c.Theme) {
		return nil, say.Errorf("没有叫 %q 的配色（可选 %s）", c.Theme, say.List(theme.Names))
	}
	if err := c.locate(); err != nil {
		return nil, err
	}
	if c.BackupKeep, err = strconv.Atoi(strings.TrimSpace(*keep)); err != nil || c.BackupKeep < 0 {
		return nil, say.Errorf("SUNKENSTAR_BACKUP_KEEP 要填 0 或正整数：%q", *keep)
	}
	if c.GuestCache, err = strconv.Atoi(strings.TrimSpace(*guest)); err != nil || c.GuestCache < 0 || c.GuestCache > 3600 {
		return nil, say.Errorf("SUNKENSTAR_GUEST_CACHE 要填 0 到 3600 的整数（秒）：%q", *guest)
	}
	if c.LiveMax, err = strconv.Atoi(strings.TrimSpace(*liveMax)); err != nil || c.LiveMax < 0 {
		return nil, say.Errorf("SUNKENSTAR_LIVE_MAX 要填 0 或正整数：%q", *liveMax)
	}
	if c.DBMaxConns, err = strconv.Atoi(strings.TrimSpace(*dbConns)); err != nil || c.DBMaxConns < 4 || c.DBMaxConns > 1000 {
		return nil, say.Errorf("SUNKENSTAR_DB_MAX_CONNS 要填 4 到 1000 的整数：%q", *dbConns)
	}
	if c.UploadMaxMB, err = strconv.Atoi(strings.TrimSpace(*maxMB)); err != nil || c.UploadMaxMB < 0 || c.UploadMaxMB > 100 {
		return nil, say.Errorf("SUNKENSTAR_UPLOAD_MAX_MB 要填 0 到 100 的整数：%q", *maxMB)
	}
	if c.FileMaxMB, err = strconv.Atoi(strings.TrimSpace(*fileMB)); err != nil || c.FileMaxMB < 0 || c.FileMaxMB > 100 {
		return nil, say.Errorf("SUNKENSTAR_FILE_MAX_MB 要填 0 到 100 的整数：%q", *fileMB)
	}
	if c.S3VirtualHost, err = strconv.ParseBool(strings.TrimSpace(*vhost)); err != nil {
		return nil, say.Errorf("SUNKENSTAR_S3_VIRTUAL_HOST 要填 true 或 false：%q", *vhost)
	}
	c.UploadStorage = strings.ToLower(strings.TrimSpace(c.UploadStorage))
	if _, err := c.UploadStore(); err != nil {
		return nil, err
	}
	if c.BackupS3Keep, err = strconv.Atoi(strings.TrimSpace(*bkeep)); err != nil || c.BackupS3Keep < 0 {
		return nil, say.Errorf("SUNKENSTAR_BACKUP_S3_KEEP 要填 0 或正整数：%q", *bkeep)
	}
	if c.BackupS3Uploads, err = strconv.ParseBool(strings.TrimSpace(*bup)); err != nil {
		return nil, say.Errorf("SUNKENSTAR_BACKUP_S3_UPLOADS 要填 true 或 false：%q", *bup)
	}
	if v := strings.TrimSpace(*bvhost); v != "" {
		if _, err = strconv.ParseBool(v); err != nil {
			return nil, say.Errorf("SUNKENSTAR_BACKUP_S3_VIRTUAL_HOST 要填 true 或 false：%q", *bvhost)
		}
		c.backupVHost = v
	}
	c.settleBackup()
	c.BackupS3Bucket = strings.TrimSpace(c.BackupS3Bucket)
	c.BackupS3Prefix = backupPrefix(c.BackupS3Prefix)
	if _, err := c.BackupRemote(); err != nil {
		return nil, err
	}
	c.SMTPHost = strings.TrimSpace(c.SMTPHost)
	if c.SMTPPort, err = strconv.Atoi(strings.TrimSpace(*smtpPort)); err != nil {
		return nil, say.Errorf("SUNKENSTAR_SMTP_PORT 要填端口号：%q", *smtpPort)
	}
	if c.VideoCovers, err = strconv.ParseBool(strings.TrimSpace(*covers)); err != nil {
		return nil, say.Errorf("SUNKENSTAR_VIDEO_COVERS 要填 true 或 false：%q", *covers)
	}
	if c.VerifyEmail, err = strconv.ParseBool(strings.TrimSpace(*verify)); err != nil {
		return nil, say.Errorf("SUNKENSTAR_VERIFY_EMAIL 要填 true 或 false：%q", *verify)
	}
	if c.OIDCSignup, err = strconv.ParseBool(strings.TrimSpace(*oidcSignup)); err != nil {
		return nil, say.Errorf("SUNKENSTAR_OAUTH_OIDC_SIGNUP 要填 true 或 false：%q", *oidcSignup)
	}
	c.SMTPSecurity = strings.ToLower(strings.TrimSpace(c.SMTPSecurity))
	if c.SMTPSecurity == "" {
		c.SMTPSecurity = AutoSecurity(c.SMTPPort)
	}
	c.Update = strings.ToLower(strings.TrimSpace(c.Update))
	if !update.ValidMode(c.Update) {
		return nil, say.Errorf("SUNKENSTAR_UPDATE 不支持 %q（可选 %s）", c.Update, say.List(update.Modes))
	}
	if c.UpdateBackup, err = strconv.ParseBool(strings.TrimSpace(*upBackup)); err != nil {
		return nil, say.Errorf("SUNKENSTAR_UPDATE_BACKUP 要填 true 或 false：%q", *upBackup)
	}
	if c.UpdateURL != "" {
		u, err := url.Parse(c.UpdateURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, say.Errorf("SUNKENSTAR_UPDATE_URL 格式不对：%q", c.UpdateURL)
		}
	}
	if !i18n.Valid(c.Lang) {
		return nil, say.Errorf("不支持的语言 %q（可选 zh-CN、zh-TW 或 en）", c.Lang)
	}
	if c.BaseURL != "" {
		base, err := ParseBaseURL(c.BaseURL)
		switch {
		case errors.Is(err, ErrBasePath):
			return nil, say.Errorf("SUNKENSTAR_BASE_URL 的路径只能由字母、数字和 - _ . ~ 组成，比如 https://example.com/forum：%q", c.BaseURL)
		case err != nil:
			return nil, say.Errorf("SUNKENSTAR_BASE_URL 格式不对，要写成 https://forum.example.com 或 https://example.com/forum：%q", c.BaseURL)
		}
		c.BaseURL = base
	}
	if _, err := c.Mailer(); err != nil {
		return nil, err
	}
	for _, p := range []*string{&c.OAuthQQID, &c.OAuthQQSecret, &c.OAuthWeChatID, &c.OAuthWeChatSecret, &c.OAuthGitHubID, &c.OAuthGitHubSecret, &c.OAuthGoogleID, &c.OAuthGoogleSecret, &c.OAuthDiscordID, &c.OAuthDiscordSecret,
		&c.OIDCURL, &c.OIDCID, &c.OIDCSecret, &c.OIDCName, &c.TurnstileSiteKey, &c.TurnstileSecret,
		&c.AIProvider, &c.AIURL, &c.AIKey, &c.AIModel, &c.SMSProvider, &c.SMSKeyID, &c.SMSKeySecret, &c.SMSSign, &c.SMSTemplate, &c.SMSAppID, &c.SMSParams,
		&c.S3AccessKey, &c.S3SecretKey, &c.BackupS3AccessKey, &c.BackupS3SecretKey} {
		*p = strings.TrimSpace(*p)
	}
	if err := c.checkOAuth(); err != nil {
		return nil, err
	}
	if _, err := c.SMS(); err != nil {
		return nil, err
	}
	if _, err := c.AI().Client(); err != nil {
		return nil, err
	}
	if _, err := c.PicReview().Client(); err != nil {
		return nil, err
	}
	if err := c.checkTurnstile(); err != nil {
		return nil, err
	}
	return c, nil
}

// PeekLang 在 Load 之前先看一眼要说哪种语言：参数说明、配置出错的提示也得用它。
// 顺序和 Load 一样：命令行参数、环境变量、配置文件；哪里都没写时返回空字符串。写得不对的不管，留给 Load 去说。
func PeekLang(args []string) string {
	pick := peek(args)
	if v := pick("lang", ""); v != "" {
		return v
	}
	vals, err := readFile(pick("config", filepath.Join(PeekDataDir(args), FileName)))
	if err != nil {
		return ""
	}
	return vals["SUNKENSTAR_LANG"]
}

// PeekDataDir 在 Load 之前先看一眼数据目录在哪：容器里先要去那里找有没有升级上来的新版本。
func PeekDataDir(args []string) string { return peek(args)("data-dir", "./data") }

// peek 只认命令行参数和环境变量，取名字是 name 的那一项，没写就是 def。
func peek(args []string) func(name, def string) string {
	flags := map[string]string{}
	for i, a := range args {
		name, val, ok := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if !strings.HasPrefix(a, "-") || (name != "lang" && name != "data-dir" && name != "config") {
			continue
		}
		if !ok && i+1 < len(args) {
			val = args[i+1]
		}
		flags[name] = val
	}
	return func(name, def string) string {
		if v := flags[name]; v != "" {
			return v
		}
		return env(envKey(name), def)
	}
}

// applyFile 读配置文件，把命令行和环境变量都没设置的项填进去，并记下每一项的来源。
func (c *Config) applyFile(fs *flag.FlagSet, known map[string]bool, path string) error {
	c.File = path
	if c.File == "" {
		c.File = filepath.Join(c.DataDir, FileName)
	}
	vals, err := readFile(c.File)
	if err != nil {
		return err
	}
	c.src = map[string]string{}
	onCmdline := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { onCmdline[f.Name] = true })
	for name := range known {
		key := envKey(name)
		switch {
		case onCmdline[name]:
			c.src[key] = FromFlag
		case os.Getenv(key) != "":
			c.src[key] = FromEnv
		}
	}
	secrets := map[string]*string{
		"SUNKENSTAR_UPDATE_TOKEN":                &c.UpdateToken,
		"SUNKENSTAR_S3_ACCESS_KEY_ID":            &c.S3AccessKey,
		"SUNKENSTAR_S3_SECRET_ACCESS_KEY":        &c.S3SecretKey,
		"SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID":     &c.BackupS3AccessKey,
		"SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY": &c.BackupS3SecretKey,
		"SUNKENSTAR_IMGHOST_HEADER":              &c.ImgHostHeader,
		"SUNKENSTAR_SMTP_PASSWORD":               &c.SMTPPassword,
		"SUNKENSTAR_OAUTH_QQ_SECRET":             &c.OAuthQQSecret,
		"SUNKENSTAR_OAUTH_WECHAT_SECRET":         &c.OAuthWeChatSecret,
		"SUNKENSTAR_OAUTH_GITHUB_SECRET":         &c.OAuthGitHubSecret,
		"SUNKENSTAR_OAUTH_GOOGLE_SECRET":         &c.OAuthGoogleSecret,
		"SUNKENSTAR_OAUTH_DISCORD_SECRET":        &c.OAuthDiscordSecret,
		"SUNKENSTAR_OAUTH_OIDC_SECRET":           &c.OIDCSecret,
		"SUNKENSTAR_AI_KEY":                      &c.AIKey,
		"SUNKENSTAR_IMAGE_REVIEW_ID":             &c.PicID,
		"SUNKENSTAR_IMAGE_REVIEW_KEY":            &c.PicKey,
		"SUNKENSTAR_SMS_KEY_ID":                  &c.SMSKeyID,
		"SUNKENSTAR_SMS_KEY_SECRET":              &c.SMSKeySecret,
		"SUNKENSTAR_TURNSTILE_SECRET":            &c.TurnstileSecret,
	}
	for _, key := range secretKeys {
		if *secrets[key] != "" {
			c.src[key] = FromEnv
		}
	}
	for key, v := range vals {
		name := FlagName(key)
		switch {
		case envOnly[key]:
			return say.Errorf("配置文件 %s 里不能写 %s，请用环境变量或命令行参数设置", c.File, key)
		case secrets[key] != nil:
			if *secrets[key] == "" && v != "" {
				*secrets[key] = v
				c.src[key] = FromFile
			}
		case !strings.HasPrefix(key, "SUNKENSTAR_") || !known[name]:
			return say.Errorf("配置文件 %s 里有不认识的设置 %s（拼写错了？）", c.File, key)
		case c.src[key] != "" || v == "":
			// 命令行或环境变量已经设置了，以它们为准；空值表示用默认值
		default:
			if err := fs.Set(name, v); err != nil {
				return say.Errorf("配置文件 %s 里 %s 的值不对：%w", c.File, key, err)
			}
			c.src[key] = FromFile
		}
	}
	return nil
}

// BackupRemote 返回异地备份用的对象存储；没设置 SUNKENSTAR_BACKUP_S3_BUCKET 时返回 nil。
func (c *Config) BackupRemote() (*s3.Client, error) {
	if c.BackupS3Bucket == "" {
		return nil, nil
	}
	or := func(a, b string) string {
		if a != "" {
			return a
		}
		return b
	}
	cl := &s3.Client{
		Endpoint: or(c.BackupS3Endpoint, c.S3Endpoint), Region: or(c.BackupS3Region, c.S3Region), Bucket: c.BackupS3Bucket,
		AccessKey: or(c.BackupS3AccessKey, c.S3AccessKey), SecretKey: or(c.BackupS3SecretKey, c.S3SecretKey), VirtualHost: c.BackupS3VirtualHost,
	}
	if cl.AccessKey == "" || cl.SecretKey == "" {
		return nil, say.New("备份上传到对象存储时要设置 SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID 和 SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY（和图片共用一组密钥的话，设置 SUNKENSTAR_S3_ACCESS_KEY_ID 和 SUNKENSTAR_S3_SECRET_ACCESS_KEY）")
	}
	if cl.Endpoint == "" && (cl.Region == "" || cl.Region == "auto") {
		return nil, say.New("备份传到 AWS S3 时要在 SUNKENSTAR_BACKUP_S3_REGION 填桶所在的区域，比如 us-east-1；其他对象存储要填 SUNKENSTAR_BACKUP_S3_ENDPOINT")
	}
	if cl.Endpoint != "" {
		if u, err := url.Parse(cl.Endpoint); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, say.Errorf("SUNKENSTAR_BACKUP_S3_ENDPOINT 格式不对：%q", cl.Endpoint)
		}
	}
	if strings.Contains(c.BackupS3Prefix, "..") || strings.ContainsAny(c.BackupS3Prefix, "\\?#") {
		return nil, say.Errorf("SUNKENSTAR_BACKUP_S3_PREFIX 格式不对：%q", c.BackupS3Prefix)
	}
	// 图片桶是公开的（访客直接从那里读图片），备份包里有邮箱和密码哈希，不能放在一起。
	if c.UploadStorage == StorageS3 {
		img := &s3.Client{Endpoint: c.S3Endpoint, Region: c.S3Region, Bucket: c.S3Bucket, VirtualHost: c.S3VirtualHost}
		if img.Same(cl) {
			return nil, ErrSameBucket
		}
	}
	return cl, nil
}

// HTTPS 表示站点是否对外使用 HTTPS（根据 BaseURL 判断）。
func (c *Config) HTTPS() bool { return strings.HasPrefix(c.BaseURL, "https://") }

// ErrBasePath 表示对外地址的路径部分不合要求（见 ParseBaseURL）。
var ErrBasePath = say.New("对外地址的路径不对")

// ParseBaseURL 检查对外地址并整理成 scheme://主机[:端口][/路径] 的样子，结尾不带 /。
// 路径就是装在子路径下时的前缀（比如 /forum）：每一段只能用字母、数字和 - _ . ~，
// 不能有空段、. 和 ..，也不能有百分号编码，这样它在链接、Cookie 的 Path 和反向代理的配置里写法都一样。
// 带用户名密码、查询串、# 片段的不收。路径不对时返回 ErrBasePath。
func ParseBaseURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Opaque != "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(raw, "?#") {
		return "", say.New("对外地址格式不对")
	}
	p := strings.TrimRight(u.Path, "/")
	if u.RawPath != "" || len(p) > 100 {
		return "", ErrBasePath
	}
	if p != "" {
		for _, seg := range strings.Split(p[1:], "/") {
			if seg == "" || seg == "." || seg == ".." || strings.Trim(seg, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.~") != "" {
				return "", ErrBasePath
			}
		}
	}
	return u.Scheme + "://" + u.Host + p, nil
}

// BasePath 是装在子路径下时的路径前缀，比如 /forum；装在域名根上时为空。
func (c *Config) BasePath() string {
	if c.BaseURL == "" {
		return ""
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return ""
	}
	return u.Path
}

// Origin 是对外地址的 scheme://主机[:端口]，不带路径（跨站请求防护、Passkey 按它核对）；没设置对外地址时为空。
func (c *Config) Origin() string {
	if c.BaseURL == "" {
		return ""
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func parsePrefixes(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.Contains(part, "/") {
			addr, err := netip.ParseAddr(part)
			if err != nil {
				return nil, say.Errorf("代理地址 %q 格式不对", part)
			}
			part = netip.PrefixFrom(addr, addr.BitLen()).String()
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, say.Errorf("代理地址段 %q 格式不对", part)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}
