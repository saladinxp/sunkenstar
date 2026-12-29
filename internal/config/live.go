package config

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/i18n"
	"sunkenstar/internal/say"
	"sunkenstar/internal/update"
)

// 后台能改、存下来马上换上的几组设置：对外网址、第三方登录、短信、人机验证、图片存储、备份、语言和时区、在线升级的方式。
// 一项一项地改（With），改完用启动时的那套规矩检查，再写进配置文件（Save）。
//
// 邮件、AI、站名各有自己的结构（mail.go、ai.go、site.go），不走这里。

// 每一组有哪几项。密钥和它要发给谁在同一组里：有一项是用环境变量或命令行设的，后台就整组都不能改。
var (
	SMSKeys = []string{
		"SUNKENSTAR_SMS_PROVIDER", "SUNKENSTAR_SMS_KEY_ID", "SUNKENSTAR_SMS_KEY_SECRET", "SUNKENSTAR_SMS_SIGN",
		"SUNKENSTAR_SMS_TEMPLATE", "SUNKENSTAR_SMS_APP_ID", "SUNKENSTAR_SMS_PARAMS",
	}
	TurnstileKeys = []string{"SUNKENSTAR_TURNSTILE_SITE_KEY", "SUNKENSTAR_TURNSTILE_SECRET"}
	S3Keys        = []string{
		"SUNKENSTAR_S3_ENDPOINT", "SUNKENSTAR_S3_REGION", "SUNKENSTAR_S3_BUCKET", "SUNKENSTAR_S3_ACCESS_KEY_ID",
		"SUNKENSTAR_S3_SECRET_ACCESS_KEY", "SUNKENSTAR_S3_PUBLIC_URL", "SUNKENSTAR_S3_VIRTUAL_HOST",
	}
	ImgHostKeys = []string{
		"SUNKENSTAR_IMGHOST_URL", "SUNKENSTAR_IMGHOST_FIELD", "SUNKENSTAR_IMGHOST_FORM",
		"SUNKENSTAR_IMGHOST_HEADER", "SUNKENSTAR_IMGHOST_RESULT",
	}
	StorageKeys  = append([]string{"SUNKENSTAR_UPLOAD_STORAGE"}, append(slices.Clone(S3Keys), ImgHostKeys...)...)
	BackupS3Keys = []string{
		"SUNKENSTAR_BACKUP_S3_BUCKET", "SUNKENSTAR_BACKUP_S3_ENDPOINT", "SUNKENSTAR_BACKUP_S3_REGION",
		"SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID", "SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY",
		"SUNKENSTAR_BACKUP_S3_VIRTUAL_HOST", "SUNKENSTAR_BACKUP_S3_PREFIX",
	}
)

const (
	KeyBaseURL       = "SUNKENSTAR_BASE_URL"
	KeyUploadMax     = "SUNKENSTAR_UPLOAD_MAX_MB"
	KeyFileMax       = "SUNKENSTAR_FILE_MAX_MB"
	KeyVideoCovers   = "SUNKENSTAR_VIDEO_COVERS"
	KeyBackupKeep    = "SUNKENSTAR_BACKUP_KEEP"
	KeyBackupS3Keep  = "SUNKENSTAR_BACKUP_S3_KEEP"
	KeyBackupUploads = "SUNKENSTAR_BACKUP_S3_UPLOADS"
	KeyLang          = "SUNKENSTAR_LANG"
	KeyTimezone      = "SUNKENSTAR_TIMEZONE"
	KeyUpdate        = "SUNKENSTAR_UPDATE"
	KeyUpdateBackup  = "SUNKENSTAR_UPDATE_BACKUP"
	KeyDBDriver      = "SUNKENSTAR_DB_DRIVER"
	KeyDBDSN         = "SUNKENSTAR_DB_DSN"
)

// OAuthKeys 是一个第三方登录的两项：应用的 ID 和密钥。
func OAuthKeys(provider string) []string {
	k := "SUNKENSTAR_OAUTH_" + strings.ToUpper(provider)
	return []string{k + "_ID", k + "_SECRET"}
}

// OIDCKeys 是统一登录的几项。
var OIDCKeys = []string{
	"SUNKENSTAR_OAUTH_OIDC_URL", "SUNKENSTAR_OAUTH_OIDC_ID", "SUNKENSTAR_OAUTH_OIDC_SECRET",
	"SUNKENSTAR_OAUTH_OIDC_NAME", "SUNKENSTAR_OAUTH_OIDC_SIGNUP",
}

// liveField 是能在后台改的一项：怎么读、怎么改、默认是什么。写进配置文件时，和默认一样的不写。
type liveField struct {
	get func(*Config) string
	set func(*Config, string) error
	def string
}

func liveText(at func(*Config) *string, def string) liveField {
	return liveField{
		get: func(c *Config) string { return *at(c) },
		set: func(c *Config, v string) error {
			if v = strings.TrimSpace(v); v == "" {
				v = def
			}
			*at(c) = v
			return nil
		},
		def: def,
	}
}

func liveNum(at func(*Config) *int, lo, hi int, def string) liveField {
	return liveField{
		get: func(c *Config) string { return strconv.Itoa(*at(c)) },
		set: func(c *Config, v string) error {
			if v == "" {
				v = def
			}
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil || n < lo || n > hi {
				return say.Errorf("要填 %d 到 %d 的整数：%q", lo, hi, v)
			}
			*at(c) = n
			return nil
		},
		def: def,
	}
}

func liveBool(at func(*Config) *bool, def string) liveField {
	return liveField{
		get: func(c *Config) string { return strconv.FormatBool(*at(c)) },
		set: func(c *Config, v string) error {
			if v == "" {
				v = def
			}
			b, err := strconv.ParseBool(strings.TrimSpace(v))
			if err != nil {
				return say.Errorf("要填 true 或 false：%q", v)
			}
			*at(c) = b
			return nil
		},
		def: def,
	}
}

// liveMaxKeep 是后台能填的保留份数的上限。
const liveMaxKeep = 100000

var liveFields = map[string]liveField{
	KeyBaseURL: {
		get: func(c *Config) string { return c.BaseURL },
		set: func(c *Config, v string) (err error) {
			if v != "" {
				v, err = ParseBaseURL(v)
			}
			if err == nil {
				c.BaseURL = v
			}
			return err
		},
	},

	"SUNKENSTAR_OAUTH_QQ_ID":          liveText(func(c *Config) *string { return &c.OAuthQQID }, ""),
	"SUNKENSTAR_OAUTH_QQ_SECRET":      liveText(func(c *Config) *string { return &c.OAuthQQSecret }, ""),
	"SUNKENSTAR_OAUTH_WECHAT_ID":      liveText(func(c *Config) *string { return &c.OAuthWeChatID }, ""),
	"SUNKENSTAR_OAUTH_WECHAT_SECRET":  liveText(func(c *Config) *string { return &c.OAuthWeChatSecret }, ""),
	"SUNKENSTAR_OAUTH_GITHUB_ID":      liveText(func(c *Config) *string { return &c.OAuthGitHubID }, ""),
	"SUNKENSTAR_OAUTH_GITHUB_SECRET":  liveText(func(c *Config) *string { return &c.OAuthGitHubSecret }, ""),
	"SUNKENSTAR_OAUTH_GOOGLE_ID":      liveText(func(c *Config) *string { return &c.OAuthGoogleID }, ""),
	"SUNKENSTAR_OAUTH_GOOGLE_SECRET":  liveText(func(c *Config) *string { return &c.OAuthGoogleSecret }, ""),
	"SUNKENSTAR_OAUTH_DISCORD_ID":     liveText(func(c *Config) *string { return &c.OAuthDiscordID }, ""),
	"SUNKENSTAR_OAUTH_DISCORD_SECRET": liveText(func(c *Config) *string { return &c.OAuthDiscordSecret }, ""),
	"SUNKENSTAR_OAUTH_OIDC_URL":       liveText(func(c *Config) *string { return &c.OIDCURL }, ""),
	"SUNKENSTAR_OAUTH_OIDC_ID":        liveText(func(c *Config) *string { return &c.OIDCID }, ""),
	"SUNKENSTAR_OAUTH_OIDC_SECRET":    liveText(func(c *Config) *string { return &c.OIDCSecret }, ""),
	"SUNKENSTAR_OAUTH_OIDC_NAME":      liveText(func(c *Config) *string { return &c.OIDCName }, ""),
	"SUNKENSTAR_OAUTH_OIDC_SIGNUP":    liveBool(func(c *Config) *bool { return &c.OIDCSignup }, "false"),

	"SUNKENSTAR_SMS_PROVIDER":   liveText(func(c *Config) *string { return &c.SMSProvider }, ""),
	"SUNKENSTAR_SMS_KEY_ID":     liveText(func(c *Config) *string { return &c.SMSKeyID }, ""),
	"SUNKENSTAR_SMS_KEY_SECRET": liveText(func(c *Config) *string { return &c.SMSKeySecret }, ""),
	"SUNKENSTAR_SMS_SIGN":       liveText(func(c *Config) *string { return &c.SMSSign }, ""),
	"SUNKENSTAR_SMS_TEMPLATE":   liveText(func(c *Config) *string { return &c.SMSTemplate }, ""),
	"SUNKENSTAR_SMS_APP_ID":     liveText(func(c *Config) *string { return &c.SMSAppID }, ""),
	"SUNKENSTAR_SMS_PARAMS":     liveText(func(c *Config) *string { return &c.SMSParams }, ""),

	"SUNKENSTAR_TURNSTILE_SITE_KEY": liveText(func(c *Config) *string { return &c.TurnstileSiteKey }, ""),
	"SUNKENSTAR_TURNSTILE_SECRET":   liveText(func(c *Config) *string { return &c.TurnstileSecret }, ""),

	KeyUploadMax:                      liveNum(func(c *Config) *int { return &c.UploadMaxMB }, 0, 100, "10"),
	KeyFileMax:                        liveNum(func(c *Config) *int { return &c.FileMaxMB }, 0, 100, "0"),
	KeyVideoCovers:                    liveBool(func(c *Config) *bool { return &c.VideoCovers }, "true"),
	"SUNKENSTAR_UPLOAD_STORAGE":       liveText(func(c *Config) *string { return &c.UploadStorage }, StorageLocal),
	"SUNKENSTAR_S3_ENDPOINT":          liveText(func(c *Config) *string { return &c.S3Endpoint }, ""),
	"SUNKENSTAR_S3_REGION":            liveText(func(c *Config) *string { return &c.S3Region }, "auto"),
	"SUNKENSTAR_S3_BUCKET":            liveText(func(c *Config) *string { return &c.S3Bucket }, ""),
	"SUNKENSTAR_S3_ACCESS_KEY_ID":     liveText(func(c *Config) *string { return &c.S3AccessKey }, ""),
	"SUNKENSTAR_S3_SECRET_ACCESS_KEY": liveText(func(c *Config) *string { return &c.S3SecretKey }, ""),
	"SUNKENSTAR_S3_PUBLIC_URL":        liveText(func(c *Config) *string { return &c.S3PublicURL }, ""),
	"SUNKENSTAR_S3_VIRTUAL_HOST":      liveBool(func(c *Config) *bool { return &c.S3VirtualHost }, "false"),
	"SUNKENSTAR_IMGHOST_URL":          liveText(func(c *Config) *string { return &c.ImgHostURL }, ""),
	"SUNKENSTAR_IMGHOST_FIELD":        liveText(func(c *Config) *string { return &c.ImgHostField }, "file"),
	"SUNKENSTAR_IMGHOST_FORM":         liveText(func(c *Config) *string { return &c.ImgHostForm }, ""),
	"SUNKENSTAR_IMGHOST_HEADER":       liveText(func(c *Config) *string { return &c.ImgHostHeader }, ""),
	"SUNKENSTAR_IMGHOST_RESULT":       liveText(func(c *Config) *string { return &c.ImgHostResult }, ""),

	KeyBackupKeep:                            liveNum(func(c *Config) *int { return &c.BackupKeep }, 0, liveMaxKeep, "7"),
	KeyBackupS3Keep:                          liveNum(func(c *Config) *int { return &c.BackupS3Keep }, 0, liveMaxKeep, "30"),
	KeyBackupUploads:                         liveBool(func(c *Config) *bool { return &c.BackupS3Uploads }, "true"),
	"SUNKENSTAR_BACKUP_S3_BUCKET":            liveText(func(c *Config) *string { return &c.BackupS3Bucket }, ""),
	"SUNKENSTAR_BACKUP_S3_ENDPOINT":          liveText(func(c *Config) *string { return &c.BackupS3Endpoint }, ""),
	"SUNKENSTAR_BACKUP_S3_REGION":            liveText(func(c *Config) *string { return &c.BackupS3Region }, ""),
	"SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID":     liveText(func(c *Config) *string { return &c.BackupS3AccessKey }, ""),
	"SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY": liveText(func(c *Config) *string { return &c.BackupS3SecretKey }, ""),
	"SUNKENSTAR_BACKUP_S3_VIRTUAL_HOST": {
		get: func(c *Config) string { return c.backupVHost },
		set: func(c *Config, v string) error {
			if _, err := strconv.ParseBool(v); err != nil && v != "" {
				return say.Errorf("要填 true 或 false：%q", v)
			}
			c.backupVHost = v
			return nil
		},
	},
	"SUNKENSTAR_BACKUP_S3_PREFIX": {
		get: func(c *Config) string {
			if c.BackupS3Prefix == "" {
				return "/" // 空的写进文件里会当成没写，用回默认的
			}
			return c.BackupS3Prefix
		},
		set: func(c *Config, v string) error {
			if strings.TrimSpace(v) == "" {
				v = defaultBackupPrefix
			}
			c.BackupS3Prefix = backupPrefix(v)
			return nil
		},
		def: defaultBackupPrefix,
	},

	KeyLang:         liveText(func(c *Config) *string { return &c.Lang }, "zh-CN"),
	KeyTimezone:     liveText(func(c *Config) *string { return &c.Timezone }, ""),
	KeyUpdate:       liveText(func(c *Config) *string { return &c.Update }, update.ModeManual),
	KeyUpdateBackup: liveBool(func(c *Config) *bool { return &c.UpdateBackup }, "true"),
}

const defaultBackupPrefix = "backups/"

// settleBackup 定下备份用哪种写法的桶地址：没写明就跟图片那组一样。
func (c *Config) settleBackup() {
	c.BackupS3VirtualHost = c.S3VirtualHost
	if b, err := strconv.ParseBool(c.backupVHost); err == nil {
		c.BackupS3VirtualHost = b
	}
}

// backupPrefix 把备份在桶里的目录整理成 backups/ 的样子。写 / 表示放在桶的最外面。
func backupPrefix(v string) string {
	v = strings.TrimLeft(strings.TrimSpace(v), "/")
	if v != "" && !strings.HasSuffix(v, "/") {
		v += "/"
	}
	return v
}

// Value 是一项设置现在的值。只认后台能改的那些。
func (c *Config) Value(key string) string { return liveFields[key].get(c) }

// Locked 是 keys 里用环境变量或命令行参数设的几项（写成 SUNKENSTAR_S3_BUCKET 或 --s3-bucket），没有就返回空。
// 它们比配置文件优先，在后台改了重启以后又会变回去。
func (c *Config) Locked(keys ...string) []string {
	var out []string
	for _, k := range keys {
		if n := c.lockedBy(k); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// With 返回改了几项以后的配置，c 不变。值为空表示用默认的。改出来的配置启动不了时返回错误。
func (c *Config) With(set []Setting) (*Config, error) {
	n := *c
	for _, x := range set {
		f, ok := liveFields[x.Key]
		if !ok {
			return nil, say.Errorf("后台不能改 %s", x.Key)
		}
		if err := f.set(&n, x.Value); err != nil {
			return nil, fmt.Errorf("%s %w", x.Key, err)
		}
	}
	n.settleBackup()
	if err := n.checkLive(); err != nil {
		return nil, err
	}
	return &n, nil
}

// checkLive 检查后台能改的几组设置，规矩和启动时一样：存下来的配置重启以后一定还能用。
func (c *Config) checkLive() error {
	if _, err := c.UploadStore(); err != nil {
		return err
	}
	if _, err := c.BackupRemote(); err != nil {
		return err
	}
	if err := c.checkOAuth(); err != nil {
		return err
	}
	if _, err := c.SMS(); err != nil {
		return err
	}
	if err := c.checkTurnstile(); err != nil {
		return err
	}
	if !update.ValidMode(c.Update) {
		return say.Errorf("%s 不支持 %q（可选 %s）", KeyUpdate, c.Update, say.List(update.Modes))
	}
	if !i18n.Valid(c.Lang) {
		return say.Errorf("不支持的语言 %q（可选 zh-CN、zh-TW 或 en）", c.Lang)
	}
	return c.locate()
}

// locate 按时区的名字找到时区。
func (c *Config) locate() (err error) {
	c.Timezone = strings.TrimSpace(c.Timezone)
	c.Location = time.Local
	if c.Timezone == "" {
		return nil
	}
	// 程序里带了时区数据库（time/tzdata），不带 /usr/share/zoneinfo 的最小镜像里也能用。
	if c.Location, err = time.LoadLocation(c.Timezone); err != nil || c.Timezone == "Local" {
		return say.Errorf("SUNKENSTAR_TIMEZONE 要填 IANA 时区名，比如 Asia/Shanghai、UTC：%q", c.Timezone)
	}
	return nil
}

// Save 把 keys 这几项现在的值写进配置文件。用环境变量或命令行设的不写（不能把环境变量里的密钥抄到文件里），
// 和默认一样的从文件里删掉。
func (c *Config) Save(keys ...string) error {
	var out []Setting
	for _, k := range keys {
		f, ok := liveFields[k]
		if !ok {
			return say.Errorf("后台不能改 %s", k)
		}
		if c.lockedBy(k) != "" {
			continue
		}
		v := f.get(c)
		if v == f.def {
			v = ""
		}
		out = append(out, Setting{k, v})
	}
	return SaveFile(c.File, out)
}

// ErrSameBucket 表示备份要放的桶就是存图片的那个。
var ErrSameBucket = say.New("备份不能和图片放在同一个桶里：图片桶是公开的，备份里有用户的邮箱和密码哈希。请另建一个不公开的桶，填到 SUNKENSTAR_BACKUP_S3_BUCKET")
