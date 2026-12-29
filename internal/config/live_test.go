package config

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"sunkenstar/internal/i18n"
	"testing"
)

// 每一项都能改、能写进文件，重启以后还是那样；改回默认的从文件里删掉。
func TestLiveSaveAndReload(t *testing.T) {
	dir := t.TempDir()
	load := func() *Config {
		t.Helper()
		c, err := Load([]string{"--data-dir", dir})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := load()
	if err := os.WriteFile(c.File, []byte("# 注释\nSUNKENSTAR_SITE_NAME=沉星\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		KeyBaseURL:               "https://forum.example.com/bbs",
		"SUNKENSTAR_OAUTH_QQ_ID": "1", "SUNKENSTAR_OAUTH_QQ_SECRET": "a", "SUNKENSTAR_OAUTH_WECHAT_ID": "2", "SUNKENSTAR_OAUTH_WECHAT_SECRET": "b",
		"SUNKENSTAR_OAUTH_GITHUB_ID": "3", "SUNKENSTAR_OAUTH_GITHUB_SECRET": `c "#\`, "SUNKENSTAR_OAUTH_GOOGLE_ID": "4", "SUNKENSTAR_OAUTH_GOOGLE_SECRET": "d",
		"SUNKENSTAR_OAUTH_DISCORD_ID": "5", "SUNKENSTAR_OAUTH_DISCORD_SECRET": "e",
		"SUNKENSTAR_OAUTH_OIDC_URL": "https://sso.example.com/realms/a", "SUNKENSTAR_OAUTH_OIDC_ID": "6", "SUNKENSTAR_OAUTH_OIDC_SECRET": "f",
		"SUNKENSTAR_OAUTH_OIDC_NAME": "公司账号", "SUNKENSTAR_OAUTH_OIDC_SIGNUP": "true",
		"SUNKENSTAR_SMS_PROVIDER": "tencent", "SUNKENSTAR_SMS_KEY_ID": "k", "SUNKENSTAR_SMS_KEY_SECRET": "s", "SUNKENSTAR_SMS_SIGN": "沉星",
		"SUNKENSTAR_SMS_TEMPLATE": "12", "SUNKENSTAR_SMS_APP_ID": "1400", "SUNKENSTAR_SMS_PARAMS": "code",
		"SUNKENSTAR_TURNSTILE_SITE_KEY": "site", "SUNKENSTAR_TURNSTILE_SECRET": "sec",
		KeyUploadMax: "25", KeyFileMax: "30", KeyVideoCovers: "false", "SUNKENSTAR_UPLOAD_STORAGE": "s3",
		"SUNKENSTAR_S3_ENDPOINT": "https://s3.example.com", "SUNKENSTAR_S3_REGION": "r1", "SUNKENSTAR_S3_BUCKET": "img", "SUNKENSTAR_S3_ACCESS_KEY_ID": "ak",
		"SUNKENSTAR_S3_SECRET_ACCESS_KEY": "sk", "SUNKENSTAR_S3_PUBLIC_URL": "https://img.example.com", "SUNKENSTAR_S3_VIRTUAL_HOST": "true",
		"SUNKENSTAR_IMGHOST_URL": "https://h.example.com/up", "SUNKENSTAR_IMGHOST_FIELD": "source", "SUNKENSTAR_IMGHOST_FORM": "a=1&b=2",
		"SUNKENSTAR_IMGHOST_HEADER": "Authorization: Bearer x", "SUNKENSTAR_IMGHOST_RESULT": "data.url",
		KeyBackupKeep: "3", KeyBackupS3Keep: "0", KeyBackupUploads: "false",
		"SUNKENSTAR_BACKUP_S3_BUCKET": "bak", "SUNKENSTAR_BACKUP_S3_ENDPOINT": "https://b.example.com", "SUNKENSTAR_BACKUP_S3_REGION": "r2",
		"SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID": "bak-ak", "SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY": "bak-sk",
		"SUNKENSTAR_BACKUP_S3_VIRTUAL_HOST": "false", "SUNKENSTAR_BACKUP_S3_PREFIX": "a/b/",
		KeyLang: "en", KeyTimezone: "Asia/Tokyo", KeyUpdate: "notify", KeyUpdateBackup: "false",
	}
	var set, clear []Setting
	var keys []string
	for k := range liveFields {
		v, ok := want[k]
		if !ok {
			t.Fatalf("这里没测 %s", k)
		}
		set, clear, keys = append(set, Setting{k, v}), append(clear, Setting{k, ""}), append(keys, k)
	}
	n, err := c.With(set)
	if err != nil {
		t.Fatal(err)
	}
	if c.Value(KeyLang) != "zh-CN" || c.UploadStorage != StorageLocal {
		t.Error("With 不该动原来的那份")
	}
	if err := n.Save(keys...); err != nil {
		t.Fatal(err)
	}
	got := load()
	for k, v := range want {
		if n.Value(k) != v || got.Value(k) != v {
			t.Errorf("%s：改完 %q，重启以后 %q，想要 %q", k, n.Value(k), got.Value(k), v)
		}
	}
	// 图片那边把桶名写在前面，备份明写了不要：重启以后不能跟着图片那边变。
	if n.BackupS3VirtualHost || got.BackupS3VirtualHost || !got.S3VirtualHost {
		t.Error("备份的桶地址写法不对")
	}
	if got.Location.String() != "Asia/Tokyo" || n.Location.String() != "Asia/Tokyo" {
		t.Errorf("时区：%v %v", n.Location, got.Location)
	}

	if n, err = got.With(clear); err != nil {
		t.Fatal(err)
	}
	if err := n.Save(keys...); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(c.File)
	if s := string(b); strings.Count(s, "SUNKENSTAR_") != 1 || !strings.Contains(s, "# 注释\nSUNKENSTAR_SITE_NAME=沉星") {
		t.Errorf("都改回默认以后：\n%s", s)
	}
	fresh := load()
	for k, f := range liveFields {
		if fresh.Value(k) != f.def || n.Value(k) != f.def {
			t.Errorf("%s 的默认：%q %q，表里写的 %q", k, fresh.Value(k), n.Value(k), f.def)
		}
	}
}

// 备份的目录写 / 是放在桶的最外面，重启以后不能又变回 backups/。
func TestLiveBackupPrefix(t *testing.T) {
	dir := t.TempDir()
	c, err := Load([]string{"--data-dir", dir})
	if err != nil {
		t.Fatal(err)
	}
	const key = "SUNKENSTAR_BACKUP_S3_PREFIX"
	for in, want := range map[string]string{"/": "", "": "backups/", "x": "x/", "/x/y/": "x/y/"} {
		n, err := c.With([]Setting{{key, in}})
		if err != nil {
			t.Fatal(err)
		}
		if err := n.Save(key); err != nil {
			t.Fatal(err)
		}
		got, err := Load([]string{"--data-dir", dir})
		if err != nil {
			t.Fatal(err)
		}
		if n.BackupS3Prefix != want || got.BackupS3Prefix != want {
			t.Errorf("%q：%q，重启以后 %q，想要 %q", in, n.BackupS3Prefix, got.BackupS3Prefix, want)
		}
	}
}

func TestLiveRefuses(t *testing.T) {
	c, err := load(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, set := range map[string][]Setting{
		"不能改的":       {{"SUNKENSTAR_DB_DSN", "x"}},
		"只有 ID":      {{"SUNKENSTAR_TURNSTILE_SITE_KEY", "x"}},
		"没有对外网址":     {{"SUNKENSTAR_OAUTH_QQ_ID", "1"}, {"SUNKENSTAR_OAUTH_QQ_SECRET", "2"}},
		"统一登录没有密钥":   {{"SUNKENSTAR_OAUTH_OIDC_URL", "https://sso.example.com"}, {"SUNKENSTAR_OAUTH_OIDC_ID", "1"}},
		"图片太大":       {{KeyUploadMax, "101"}},
		"附件太大":       {{KeyFileMax, "101"}},
		"不是数字":       {{KeyBackupKeep, "三"}},
		"没这种语言":      {{KeyLang, "fr"}},
		"没这个时区":      {{KeyTimezone, "Mars/Base"}},
		"没这种升级方式":    {{KeyUpdate, "yes"}},
		"升级前备份填错":    {{KeyUpdateBackup, "maybe"}},
		"对象存储没填全":    {{"SUNKENSTAR_UPLOAD_STORAGE", "s3"}},
		"短信没填全":      {{"SUNKENSTAR_SMS_PROVIDER", "aliyun"}},
		"没有这种存法":     {{"SUNKENSTAR_UPLOAD_STORAGE", "ftp"}},
		"不是 true":    {{KeyVideoCovers, "也许"}},
		"备份的写法不是真假值": {{"SUNKENSTAR_BACKUP_S3_VIRTUAL_HOST", "也许"}},
	} {
		if n, err := c.With(set); err == nil {
			t.Errorf("%s：不该通过 %+v", name, n)
		}
	}
	if n, err := c.With([]Setting{{KeyLang, "zh-TW"}}); err != nil || n.Lang != "zh-TW" {
		t.Errorf("繁体中文：%v", err)
	}
	if err := c.Save("SUNKENSTAR_DB_DSN"); err == nil {
		t.Error("别的设置不能从这里存")
	}

	s3 := []Setting{
		{"SUNKENSTAR_S3_ENDPOINT", "https://s3.example.com"}, {"SUNKENSTAR_S3_ACCESS_KEY_ID", "a"}, {"SUNKENSTAR_S3_SECRET_ACCESS_KEY", "b"},
		{"SUNKENSTAR_S3_PUBLIC_URL", "https://img.example.com"}, {"SUNKENSTAR_S3_BUCKET", "one"}, {"SUNKENSTAR_BACKUP_S3_BUCKET", "one"},
	}
	if _, err := c.With(s3); err != nil {
		t.Errorf("图片存在本机时，这个桶没人用：%v", err)
	}
	if _, err := c.With(append(s3, Setting{"SUNKENSTAR_UPLOAD_STORAGE", "s3"})); !errors.Is(err, ErrSameBucket) {
		t.Errorf("备份和图片放一个桶：%v", err)
	}
}

// 用环境变量、启动参数设的不写进文件。
func TestLiveLocked(t *testing.T) {
	c, err := load(t, map[string]string{"SUNKENSTAR_TURNSTILE_SITE_KEY": "env-site", "SUNKENSTAR_TURNSTILE_SECRET": "env-secret"}, "--update", "off")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.Locked(append([]string{KeyUpdate, KeyLang}, TurnstileKeys...)...), " "); got != "--update SUNKENSTAR_TURNSTILE_SITE_KEY SUNKENSTAR_TURNSTILE_SECRET" {
		t.Errorf("锁住的：%q", got)
	}
	n, err := c.With([]Setting{{KeyLang, "en"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Save(append([]string{KeyUpdate, KeyLang}, TurnstileKeys...)...); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(c.File); strings.Contains(string(b), "env-") || strings.Contains(string(b), "UPDATE") || !strings.Contains(string(b), "SUNKENSTAR_LANG=en") {
		t.Errorf("文件：\n%s", b)
	}
}

// 后台能改的每一项都会记进管理日志（web/setlog.go），日志里要有名字。
func TestSetLogWords(t *testing.T) {
	ctx := i18n.WithLang(context.Background(), i18n.EN)
	need := func(key string) {
		t.Helper()
		if i18n.T(ctx, key) == key {
			t.Errorf("文案里没有 %s", key)
		}
	}
	for k := range liveFields {
		k = strings.ToLower(strings.TrimPrefix(k, "SUNKENSTAR_"))
		if v, ok := strings.CutPrefix(k, "oauth_"); ok {
			_, field, _ := strings.Cut(v, "_")
			k = "oauth_" + field
		}
		need("setlog.conf." + k)
	}
	for prefix, v := range map[string]any{"smtp": MailSettings{}, "aiconn": AISettings{}, "site": SiteSettings{}} {
		typ := reflect.TypeOf(v)
		for i := range typ.NumField() {
			need("setlog." + prefix + "." + strings.ToLower(typ.Field(i).Name))
		}
	}
}
