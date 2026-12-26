package config

import (
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/mail"
	"sunkenstar/internal/oidc"
	"sunkenstar/internal/upload"
)

func load(t *testing.T, env map[string]string, args ...string) (*Config, error) {
	t.Helper()
	for k, v := range env {
		t.Setenv(k, v)
	}
	return Load(append([]string{"--data-dir", t.TempDir()}, args...))
}

func TestUploadDefaults(t *testing.T) {
	c, err := load(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.UploadMaxMB != 10 || c.FileMaxMB != 0 || c.UploadStorage != StorageLocal {
		t.Fatalf("默认值不对：%d MB，附件 %d MB，%s", c.UploadMaxMB, c.FileMaxMB, c.UploadStorage)
	}
	st, err := c.UploadStore()
	if l, ok := st.(upload.Local); err != nil || !ok || l.Dir != c.UploadDir() {
		t.Fatalf("默认存到数据目录：%#v %v", st, err)
	}
	for _, bad := range []string{"-1", "101", "abc"} {
		if _, err := load(t, nil, "--upload-max-mb", bad); err == nil {
			t.Errorf("--upload-max-mb %s 应该报错", bad)
		}
	}
	if _, err := load(t, nil, "--upload-storage", "ftp"); err == nil {
		t.Error("不认识的存储方式应该报错")
	}
}

func TestUploadS3(t *testing.T) {
	ok := map[string]string{
		"SUNKENSTAR_UPLOAD_STORAGE":       "s3",
		"SUNKENSTAR_S3_ENDPOINT":          "https://acc.r2.cloudflarestorage.com",
		"SUNKENSTAR_S3_BUCKET":            "pics",
		"SUNKENSTAR_S3_ACCESS_KEY_ID":     "ak",
		"SUNKENSTAR_S3_SECRET_ACCESS_KEY": "sk",
		"SUNKENSTAR_S3_PUBLIC_URL":        "https://img.example.com",
	}
	c, err := load(t, ok)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := c.UploadStore()
	s3, isS3 := st.(*upload.S3)
	if !isS3 || s3.Region != "auto" || s3.AccessKey != "ak" || s3.SecretKey != "sk" || s3.VirtualHost {
		t.Fatalf("对象存储配置不对：%#v", st)
	}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range ok {
			m[a] = b
		}
		m[k] = v
		return m
	}
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"少了密钥":             {with("SUNKENSTAR_S3_SECRET_ACCESS_KEY", ""), "SUNKENSTAR_S3_SECRET_ACCESS_KEY"},
		"公开地址不是 https":     {with("SUNKENSTAR_S3_PUBLIC_URL", "http://img.example.com"), "https"},
		"AWS 要填区域":         {with("SUNKENSTAR_S3_ENDPOINT", ""), "SUNKENSTAR_S3_REGION"},
		"VIRTUAL_HOST 写错了": {with("SUNKENSTAR_S3_VIRTUAL_HOST", "maybe"), "SUNKENSTAR_S3_VIRTUAL_HOST"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := load(t, c.env); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("想要包含 %q 的错误，得到 %v", c.want, err)
			}
		})
	}
	t.Run("AWS 填了区域", func(t *testing.T) {
		env := with("SUNKENSTAR_S3_ENDPOINT", "")
		env["SUNKENSTAR_S3_REGION"] = "us-east-1"
		if _, err := load(t, env); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("关掉上传也要检查", func(t *testing.T) {
		// 关掉上传以后，以前存在对象存储的图片还要靠这份配置跳转过去。
		if _, err := load(t, with("SUNKENSTAR_S3_BUCKET", ""), "--upload-max-mb", "0"); err == nil {
			t.Fatal("配置不全应该报错")
		}
	})
}

func TestBackupS3(t *testing.T) {
	c, err := load(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cl, err := c.BackupRemote(); cl != nil || err != nil || c.BackupS3Keep != 30 || c.BackupS3Prefix != "backups/" || !c.BackupS3Uploads {
		t.Fatalf("默认不上传：%v %v keep=%d prefix=%q", cl, err, c.BackupS3Keep, c.BackupS3Prefix)
	}

	// 自己一组设置。
	own := map[string]string{
		"SUNKENSTAR_BACKUP_S3_BUCKET":            "forum-backups",
		"SUNKENSTAR_BACKUP_S3_ENDPOINT":          "https://acc.r2.cloudflarestorage.com",
		"SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID":     "bak-ak",
		"SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY": "bak-sk",
		"SUNKENSTAR_BACKUP_S3_PREFIX":            "/site-a",
		"SUNKENSTAR_BACKUP_S3_KEEP":              "0",
		"SUNKENSTAR_BACKUP_S3_UPLOADS":           "false",
	}
	t.Run("自己一组设置", func(t *testing.T) {
		c, err := load(t, own)
		if err != nil {
			t.Fatal(err)
		}
		cl, _ := c.BackupRemote()
		if cl == nil || cl.Bucket != "forum-backups" || cl.Region != "auto" || cl.AccessKey != "bak-ak" || cl.SecretKey != "bak-sk" ||
			c.BackupS3Prefix != "site-a/" || c.BackupS3Keep != 0 || c.BackupS3Uploads || cl.Name() != "forum-backups @ acc.r2.cloudflarestorage.com" {
			t.Fatalf("备份的对象存储配置不对：%+v prefix=%q keep=%d", cl, c.BackupS3Prefix, c.BackupS3Keep)
		}
		if c.Source("SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY") != FromEnv {
			t.Fatalf("密钥来源应该是环境变量：%q", c.Source("SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY"))
		}
	})

	// 只填桶名：接口地址、区域、密钥、地址写法沿用图片那组。
	img := map[string]string{
		"SUNKENSTAR_UPLOAD_STORAGE":       "s3",
		"SUNKENSTAR_S3_ENDPOINT":          "https://oss.example.com",
		"SUNKENSTAR_S3_REGION":            "cn-east",
		"SUNKENSTAR_S3_VIRTUAL_HOST":      "true",
		"SUNKENSTAR_S3_BUCKET":            "pics",
		"SUNKENSTAR_S3_ACCESS_KEY_ID":     "ak",
		"SUNKENSTAR_S3_SECRET_ACCESS_KEY": "sk",
		"SUNKENSTAR_S3_PUBLIC_URL":        "https://img.example.com",
		"SUNKENSTAR_BACKUP_S3_BUCKET":     "private",
	}
	t.Run("只填桶名", func(t *testing.T) {
		c, err := load(t, img)
		if err != nil {
			t.Fatal(err)
		}
		cl, _ := c.BackupRemote()
		if cl.Endpoint != "https://oss.example.com" || cl.Region != "cn-east" || !cl.VirtualHost || cl.AccessKey != "ak" || cl.ObjectURL("k") != "https://private.oss.example.com/k" {
			t.Fatalf("没填的应该沿用图片的设置：%+v", cl)
		}
	})

	with := func(base map[string]string, kv ...string) map[string]string {
		m := map[string]string{}
		for a, b := range base {
			m[a] = b
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"和图片同一个桶":  {with(img, "SUNKENSTAR_BACKUP_S3_BUCKET", "pics"), "同一个桶"},
		"没有密钥":     {with(own, "SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY", ""), "SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY"},
		"AWS 要填区域": {with(own, "SUNKENSTAR_BACKUP_S3_ENDPOINT", ""), "SUNKENSTAR_BACKUP_S3_REGION"},
		"接口地址不对":   {with(own, "SUNKENSTAR_BACKUP_S3_ENDPOINT", "ftp://x"), "SUNKENSTAR_BACKUP_S3_ENDPOINT"},
		"保留份数不对":   {with(own, "SUNKENSTAR_BACKUP_S3_KEEP", "-1"), "SUNKENSTAR_BACKUP_S3_KEEP"},
		"图片传不传不对":  {with(own, "SUNKENSTAR_BACKUP_S3_UPLOADS", "maybe"), "SUNKENSTAR_BACKUP_S3_UPLOADS"},
		"地址写法不对":   {with(own, "SUNKENSTAR_BACKUP_S3_VIRTUAL_HOST", "maybe"), "SUNKENSTAR_BACKUP_S3_VIRTUAL_HOST"},
		"前缀里有 ..":  {with(own, "SUNKENSTAR_BACKUP_S3_PREFIX", "a/../b"), "SUNKENSTAR_BACKUP_S3_PREFIX"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := load(t, c.env); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("想要包含 %q 的错误，得到 %v", c.want, err)
			}
		})
	}
	t.Run("AWS 填了区域", func(t *testing.T) {
		c, err := load(t, with(own, "SUNKENSTAR_BACKUP_S3_ENDPOINT", "", "SUNKENSTAR_BACKUP_S3_REGION", "eu-west-1"))
		if err != nil {
			t.Fatal(err)
		}
		if cl, _ := c.BackupRemote(); cl.ObjectURL("k") != "https://forum-backups.s3.eu-west-1.amazonaws.com/k" {
			t.Fatalf("AWS 地址不对：%s", cl.ObjectURL("k"))
		}
	})
	t.Run("密钥写在配置文件里", func(t *testing.T) {
		dir := t.TempDir()
		f := filepath.Join(dir, "config.env")
		os.WriteFile(f, []byte("SUNKENSTAR_BACKUP_S3_BUCKET=b\nSUNKENSTAR_BACKUP_S3_ENDPOINT=https://x.example.com\nSUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID=fa\nSUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY=fs\n"), 0o600)
		c, err := Load([]string{"--data-dir", dir})
		if err != nil {
			t.Fatal(err)
		}
		if cl, _ := c.BackupRemote(); cl == nil || cl.AccessKey != "fa" || cl.SecretKey != "fs" {
			t.Fatalf("配置文件里的密钥没读到：%+v", cl)
		}
	})
}

func TestUploadImgHost(t *testing.T) {
	env := map[string]string{
		"SUNKENSTAR_UPLOAD_STORAGE": "imghost",
		"SUNKENSTAR_IMGHOST_URL":    "https://img.example.com/api/v1/upload",
		"SUNKENSTAR_IMGHOST_FORM":   "strategy_id=1&album_id=2",
		"SUNKENSTAR_IMGHOST_HEADER": "Authorization: Bearer tok",
		"SUNKENSTAR_IMGHOST_RESULT": "data.links.url",
	}
	c, err := load(t, env)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := c.UploadStore()
	h, ok := st.(*upload.Host)
	if !ok || h.Field != "file" || h.Form.Get("album_id") != "2" || h.Header.Get("Authorization") != "Bearer tok" || h.Result != "data.links.url" {
		t.Fatalf("图床配置不对：%#v", st)
	}
	env["SUNKENSTAR_IMGHOST_RESULT"] = ""
	if _, err := load(t, env); err == nil {
		t.Fatal("没写结果路径应该报错")
	}
	env["SUNKENSTAR_IMGHOST_RESULT"] = "data.url"
	env["SUNKENSTAR_IMGHOST_HEADER"] = "no colon here"
	if _, err := load(t, env); err == nil || !strings.Contains(err.Error(), "SUNKENSTAR_IMGHOST_HEADER") {
		t.Fatalf("请求头格式不对应该报错：%v", err)
	}
}

func TestMail(t *testing.T) {
	c, err := load(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m, err := c.Mailer(); m != nil || err != nil {
		t.Fatalf("默认不发邮件：%v %v", m, err)
	}

	ok := map[string]string{
		"SUNKENSTAR_BASE_URL":      "https://forum.example.com:8443/",
		"SUNKENSTAR_SMTP_HOST":     "smtp.example.com",
		"SUNKENSTAR_SMTP_USER":     "apikey",
		"SUNKENSTAR_SMTP_PASSWORD": "秘密",
		"SUNKENSTAR_MAIL_FROM":     "noreply@example.com",
	}
	with := func(kv ...string) map[string]string {
		m := map[string]string{}
		for k, v := range ok {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	c, err = load(t, ok)
	if err != nil {
		t.Fatal(err)
	}
	m, err := c.Mailer()
	if err != nil {
		t.Fatal(err)
	}
	if m.Host != "smtp.example.com" || m.Port != 587 || m.Security != mail.StartTLS ||
		m.User != "apikey" || m.Password != "秘密" || m.From.Address != "noreply@example.com" || m.From.Name != "" ||
		m.Hello != "forum.example.com" {
		t.Fatalf("配置不对：%+v", m)
	}
	if !c.VerifyEmail {
		t.Error("默认要求验证邮箱")
	}
	if c, _ := load(t, with("SUNKENSTAR_VERIFY_EMAIL", "false")); c == nil || c.VerifyEmail {
		t.Error("SUNKENSTAR_VERIFY_EMAIL=false 应该关掉验证")
	}

	// 465 端口默认一连上就加密；显式填的加密方式优先。
	c, _ = load(t, with("SUNKENSTAR_SMTP_PORT", "465", "SUNKENSTAR_MAIL_FROM", "沉星 <noreply@example.com>"))
	if m, _ := c.Mailer(); m.Security != mail.TLS || m.From.Name != "沉星" {
		t.Errorf("465 端口：%+v", m)
	}
	c, _ = load(t, with("SUNKENSTAR_SMTP_PORT", "465", "SUNKENSTAR_SMTP_SECURITY", "STARTTLS"))
	if m, _ := c.Mailer(); m.Security != mail.StartTLS {
		t.Errorf("显式填的加密方式：%+v", m)
	}
	// 本机的邮件中转可以不加密，带密码也行。
	if _, err := load(t, with("SUNKENSTAR_SMTP_HOST", "127.0.0.1", "SUNKENSTAR_SMTP_PORT", "25", "SUNKENSTAR_SMTP_SECURITY", "none")); err != nil {
		t.Errorf("本机不加密：%v", err)
	}

	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"没有站点地址":   {with("SUNKENSTAR_BASE_URL", ""), "SUNKENSTAR_BASE_URL"},
		"没有发件人":    {with("SUNKENSTAR_MAIL_FROM", ""), "SUNKENSTAR_MAIL_FROM"},
		"发件人格式不对":  {with("SUNKENSTAR_MAIL_FROM", "不是地址"), "SUNKENSTAR_MAIL_FROM"},
		"端口不是数字":   {with("SUNKENSTAR_SMTP_PORT", "abc"), "SUNKENSTAR_SMTP_PORT"},
		"端口超出范围":   {with("SUNKENSTAR_SMTP_PORT", "70000"), "SUNKENSTAR_SMTP_PORT"},
		"不认识的加密方式": {with("SUNKENSTAR_SMTP_SECURITY", "ssl3"), "SUNKENSTAR_SMTP_SECURITY"},
		"不加密连外面":   {with("SUNKENSTAR_SMTP_SECURITY", "none"), "明文"},
		"验证邮箱填错":   {with("SUNKENSTAR_VERIFY_EMAIL", "要"), "SUNKENSTAR_VERIFY_EMAIL"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := load(t, c.env); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("应该报 %q，实际 %v", c.want, err)
			}
		})
	}
}

func TestConfigFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`# 注释
SUNKENSTAR_SITE_NAME="沉星 \"测试\" 站"
SUNKENSTAR_SITE_DESC='一个 #不是注释 的简介'
export SUNKENSTAR_LANG=en   # 行尾注释
SUNKENSTAR_SKIN=nano
SUNKENSTAR_THEME=ice
SUNKENSTAR_BASE_URL=https://forum.example.com/
SUNKENSTAR_SMTP_PASSWORD="p@ss word"
SUNKENSTAR_UPLOAD_MAX_MB=
`)
	t.Setenv("SUNKENSTAR_THEME", "teal")
	c, err := Load([]string{"--data-dir", dir, "--skin", "clean"})
	if err != nil {
		t.Fatal(err)
	}
	if c.File != path {
		t.Errorf("File = %q", c.File)
	}
	for _, x := range []struct{ got, want, src, key string }{
		{c.SiteName, `沉星 "测试" 站`, FromFile, "SUNKENSTAR_SITE_NAME"},
		{c.SiteDesc, "一个 #不是注释 的简介", FromFile, "SUNKENSTAR_SITE_DESC"},
		{c.Lang, "en", FromFile, "SUNKENSTAR_LANG"},
		{c.Skin, "clean", FromFlag, "SUNKENSTAR_SKIN"}, // 命令行优先
		{c.Theme, "teal", FromEnv, "SUNKENSTAR_THEME"}, // 环境变量优先
		{c.BaseURL, "https://forum.example.com", FromFile, "SUNKENSTAR_BASE_URL"},
		{c.SMTPPassword, "p@ss word", FromFile, "SUNKENSTAR_SMTP_PASSWORD"},
		{c.DBDriver, "sqlite", "", "SUNKENSTAR_DB_DRIVER"}, // 默认值
		{strconv.Itoa(c.UploadMaxMB), "10", "", "SUNKENSTAR_UPLOAD_MAX_MB"},
		{c.DataDir, dir, FromFlag, "SUNKENSTAR_DATA_DIR"},
	} {
		if x.got != x.want || c.Source(x.key) != x.src {
			t.Errorf("%s = %q（来自 %q），想要 %q（来自 %q）", x.key, x.got, c.Source(x.key), x.want, x.src)
		}
	}

	// 环境变量里的密钥优先
	t.Setenv("SUNKENSTAR_SMTP_PASSWORD", "from-env")
	if c, err = Load([]string{"--data-dir", dir}); err != nil || c.SMTPPassword != "from-env" || c.Source("SUNKENSTAR_SMTP_PASSWORD") != FromEnv {
		t.Errorf("密钥：%v %q %q", err, c.SMTPPassword, c.Source("SUNKENSTAR_SMTP_PASSWORD"))
	}

	// 用 SUNKENSTAR_CONFIG 指定别的文件；文件不存在不算错
	other := filepath.Join(t.TempDir(), "other.env")
	t.Setenv("SUNKENSTAR_CONFIG", other)
	if c, err = Load([]string{"--data-dir", dir}); err != nil || c.File != other || c.SiteName != "" {
		t.Errorf("SUNKENSTAR_CONFIG：%v %q %q", err, c.File, c.SiteName)
	}
	t.Setenv("SUNKENSTAR_CONFIG", "")

	// 配置文件里的值也要通过检查；写错的地方要说清楚
	for _, x := range []struct{ file, want string }{
		{"SUNKENSTAR_SKIN=nope\n", "nope"},
		{"SUNKENSTAR_SIET_NAME=x\n", "不认识的设置 SUNKENSTAR_SIET_NAME"},
		{"OTHER_THING=x\n", "不认识的设置 OTHER_THING"},
		{"SUNKENSTAR_DATA_DIR=/tmp\n", "不能写 SUNKENSTAR_DATA_DIR"},
		{"SUNKENSTAR_LOG_LEVEL=debug\n", "不能写 SUNKENSTAR_LOG_LEVEL"},
		{"# ok\nSUNKENSTAR_SITE_NAME=\"没闭合\n", "第 2 行：双引号没有闭合"},
		{"SUNKENSTAR_SITE_NAME='x' y\n", "引号后面还有别的内容"},
		{"just text\n", "第 1 行：要写成 名字=值"},
		{"SUNKENSTAR_BACKUP_KEEP=-1\n", "SUNKENSTAR_BACKUP_KEEP"},
	} {
		write(x.file)
		if _, err := Load([]string{"--data-dir", dir}); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%q：错误 %v，想要包含 %q", x.file, err, x.want)
		}
	}

	// 子命令自己的参数不能从配置文件里来
	write("SUNKENSTAR_CHECK=true\n")
	var check bool
	if _, err := Load([]string{"--data-dir", dir}, func(fs *flag.FlagSet) { fs.BoolVar(&check, "check", false, "") }); err == nil || check {
		t.Errorf("子命令参数：%v %v", err, check)
	}
}

func TestSaveFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	path := filepath.Join(dir, FileName)
	if err := SaveFile(path, []Setting{
		{"SUNKENSTAR_SITE_NAME", "沉星 论坛"},
		{"SUNKENSTAR_SITE_DESC", ""}, // 空值不写
		{"SUNKENSTAR_DB_DSN", `postgres://u:p"a$s#w\rd@127.0.0.1:5432/db?sslmode=disable`},
		{"SUNKENSTAR_LANG", "en"},
	}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("权限 %v", st.Mode().Perm())
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), "# 沉星") || strings.Contains(string(b), "SITE_DESC") {
		t.Errorf("新文件：\n%s", b)
	}
	vals, err := readFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if vals["SUNKENSTAR_SITE_NAME"] != "沉星 论坛" || vals["SUNKENSTAR_DB_DSN"] != `postgres://u:p"a$s#w\rd@127.0.0.1:5432/db?sslmode=disable` || vals["SUNKENSTAR_LANG"] != "en" {
		t.Errorf("读回来：%q", vals)
	}

	// 手动加的注释和别的设置原样保留；已有的项原地改，重复的删掉；值为空的删掉
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("\n# 我自己加的\nSUNKENSTAR_BACKUP_KEEP=3\nSUNKENSTAR_LANG=zh-CN\n")
	f.Close()
	if err := SaveFile(path, []Setting{{"SUNKENSTAR_LANG", "en"}, {"SUNKENSTAR_SITE_NAME", ""}, {"SUNKENSTAR_SKIN", "nano"}}); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	got := string(b)
	for _, want := range []string{"# 我自己加的\n", "SUNKENSTAR_BACKUP_KEEP=3\n", "SUNKENSTAR_SKIN=nano\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("没有 %q：\n%s", want, got)
		}
	}
	if strings.Count(got, "SUNKENSTAR_LANG=") != 1 || strings.Contains(got, "SITE_NAME") || strings.Index(got, "SUNKENSTAR_LANG=en") > strings.Index(got, "# 我自己加的") {
		t.Errorf("改值：\n%s", got)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("留下了临时文件：%v", ents)
	}
	c, err := Load([]string{"--data-dir", dir})
	if err != nil {
		t.Fatal(err)
	}
	if c.Lang != "en" || c.Skin != "nano" || c.BackupKeep != 3 {
		t.Errorf("Load：%q %q %d", c.Lang, c.Skin, c.BackupKeep)
	}
}

func TestQuote(t *testing.T) {
	for _, v := range []string{"plain", "沉星", "a b", " lead", "trail ", `q"uote`, "sin'gle", "ha#sh", `back\slash`, "dol$lar", "tab\tx", "new\nline", "x=y&z?w"} {
		k, got, ok, err := parseLine("K=" + quote(v))
		want := strings.ReplaceAll(v, "\r", "")
		if err != nil || !ok || k != "K" || got != want {
			t.Errorf("%q → %q → %q %v", v, quote(v), got, err)
		}
	}
}

func TestTimezone(t *testing.T) {
	c, err := load(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Location != time.Local {
		t.Fatalf("没填时区时用服务器的时区，得到 %v", c.Location)
	}
	c, err = load(t, map[string]string{"SUNKENSTAR_TIMEZONE": " Asia/Shanghai "})
	if err != nil || c.Location.String() != "Asia/Shanghai" {
		t.Fatalf("Asia/Shanghai：%v %v", c, err)
	}
	for _, bad := range []string{"Mars/Base", "Local", "+08:00"} {
		if _, err := load(t, nil, "--timezone", bad); err == nil {
			t.Errorf("--timezone %s 应该报错", bad)
		}
	}
}

func TestOIDC(t *testing.T) {
	c, err := load(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if x, err := c.OIDC(); x != nil || err != nil || c.OIDCSignup {
		t.Fatalf("默认不开统一登录：%+v %v", x, err)
	}
	set := func(kv ...string) map[string]string {
		m := map[string]string{
			"SUNKENSTAR_BASE_URL": "https://forum.example.com", "SUNKENSTAR_OAUTH_OIDC_URL": " https://sso.example.com/application/o/forum/ ",
			"SUNKENSTAR_OAUTH_OIDC_ID": " forum ", "SUNKENSTAR_OAUTH_OIDC_SECRET": "s\n", "SUNKENSTAR_OAUTH_OIDC_NAME": " 公司账号 ", "SUNKENSTAR_OAUTH_OIDC_SIGNUP": "1",
		}
		for i := 0; i < len(kv); i += 2 {
			m["SUNKENSTAR_"+kv[i]] = kv[i+1]
		}
		return m
	}
	c, err = load(t, set())
	if err != nil {
		t.Fatal(err)
	}
	want := oidc.Config{Issuer: "https://sso.example.com/application/o/forum", ID: "forum", Secret: "s", Callback: "https://forum.example.com/oauth/oidc/callback"}
	if x, err := c.OIDC(); err != nil || *x != want || c.OIDCName != "公司账号" || !c.OIDCSignup {
		t.Fatalf("%+v %v", x, err)
	}
	for name, x := range map[string][2]string{
		"没有对外网址": {"BASE_URL", ""}, "没有 ID": {"OAUTH_OIDC_ID", ""}, "没有密钥": {"OAUTH_OIDC_SECRET", ""}, "没有地址": {"OAUTH_OIDC_URL", ""},
		"地址是外面的 http": {"OAUTH_OIDC_URL", "http://sso.example.com"}, "名字太长": {"OAUTH_OIDC_NAME", strings.Repeat("长", 21)}, "不是真假值": {"OAUTH_OIDC_SIGNUP", "也许"},
	} {
		if _, err := load(t, set(x[0], x[1])); err == nil || !strings.Contains(err.Error(), "SUNKENSTAR_"+x[0]) {
			t.Errorf("%s：%v", name, err)
		}
	}
	if _, err := load(t, nil, "--oauth-oidc-secret", "x"); err == nil {
		t.Error("命令行里不能写密钥")
	}
}

func TestOAuth(t *testing.T) {
	c, err := load(t, nil)
	if err != nil || len(c.OAuthApps()) != 0 {
		t.Fatalf("默认不开第三方登录：%v %v", c.OAuthApps(), err)
	}
	t.Run("配好", func(t *testing.T) {
		c, err := load(t, map[string]string{
			"SUNKENSTAR_BASE_URL":             "https://forum.example.com/",
			"SUNKENSTAR_OAUTH_DISCORD_ID":     " 123 ",
			"SUNKENSTAR_OAUTH_DISCORD_SECRET": "d-secret\n",
			"SUNKENSTAR_OAUTH_GITHUB_ID":      "gh-id",
			"SUNKENSTAR_OAUTH_GITHUB_SECRET":  " gh-secret ",
		})
		if err != nil {
			t.Fatal(err)
		}
		apps := c.OAuthApps()
		if len(apps) != 2 || apps[0] != (OAuthApp{"github", "gh-id", "gh-secret"}) || apps[1] != (OAuthApp{"discord", "123", "d-secret"}) {
			t.Fatalf("按 GitHub、Google、Discord 的顺序：%+v", apps)
		}
		if got := c.OAuthCallback("github"); got != "https://forum.example.com/oauth/github/callback" {
			t.Errorf("回调地址 %q", got)
		}
	})
	t.Run("QQ 和微信", func(t *testing.T) {
		c, err := load(t, map[string]string{
			"SUNKENSTAR_BASE_URL":            "https://forum.example.com",
			"SUNKENSTAR_OAUTH_GITHUB_ID":     "gh-id",
			"SUNKENSTAR_OAUTH_GITHUB_SECRET": "gh-secret",
			"SUNKENSTAR_OAUTH_WECHAT_ID":     " wx123 ",
			"SUNKENSTAR_OAUTH_WECHAT_SECRET": " wx-secret ",
			"SUNKENSTAR_OAUTH_QQ_ID":         "101",
			"SUNKENSTAR_OAUTH_QQ_SECRET":     "qq-secret",
		})
		if err != nil {
			t.Fatal(err)
		}
		if apps := c.OAuthApps(); len(apps) != 3 || apps[0] != (OAuthApp{"qq", "101", "qq-secret"}) || apps[1] != (OAuthApp{"wechat", "wx123", "wx-secret"}) {
			t.Fatalf("QQ、微信排在前面：%+v", apps)
		}
	})
	t.Run("密钥只能用环境变量或配置文件", func(t *testing.T) {
		if _, err := load(t, nil, "--oauth-github-secret", "x"); err == nil {
			t.Error("命令行里不能写密钥")
		}
	})
	t.Run("ID 和密钥要成对", func(t *testing.T) {
		_, err := load(t, map[string]string{"SUNKENSTAR_BASE_URL": "https://forum.example.com", "SUNKENSTAR_OAUTH_GOOGLE_ID": "g"})
		if err == nil || !strings.Contains(err.Error(), "SUNKENSTAR_OAUTH_GOOGLE_SECRET") {
			t.Errorf("缺密钥：%v", err)
		}
	})
	t.Run("要有对外地址", func(t *testing.T) {
		_, err := load(t, map[string]string{"SUNKENSTAR_OAUTH_GITHUB_ID": "a", "SUNKENSTAR_OAUTH_GITHUB_SECRET": "b"})
		if err == nil || !strings.Contains(err.Error(), "SUNKENSTAR_BASE_URL") {
			t.Errorf("缺对外地址：%v", err)
		}
	})
	t.Run("配置文件", func(t *testing.T) {
		dir := t.TempDir()
		body := "SUNKENSTAR_BASE_URL=https://forum.example.com\nSUNKENSTAR_OAUTH_GOOGLE_ID=g-id\nSUNKENSTAR_OAUTH_GOOGLE_SECRET=g-secret\n"
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load([]string{"--data-dir", dir})
		if err != nil {
			t.Fatal(err)
		}
		if apps := c.OAuthApps(); len(apps) != 1 || apps[0].Secret != "g-secret" || c.Source("SUNKENSTAR_OAUTH_GOOGLE_SECRET") != FromFile {
			t.Errorf("从配置文件读：%+v", apps)
		}
	})
}

func TestTurnstile(t *testing.T) {
	c, err := load(t, nil)
	if err != nil || c.Turnstile() {
		t.Fatalf("默认不开人机验证：%v", err)
	}
	t.Run("配好", func(t *testing.T) {
		c, err := load(t, map[string]string{"SUNKENSTAR_TURNSTILE_SITE_KEY": " site-key ", "SUNKENSTAR_TURNSTILE_SECRET": "secret"})
		if err != nil {
			t.Fatal(err)
		}
		if !c.Turnstile() || c.TurnstileSiteKey != "site-key" || c.TurnstileSecret != "secret" {
			t.Errorf("配好了：%q %q", c.TurnstileSiteKey, c.TurnstileSecret)
		}
	})
	t.Run("要成对", func(t *testing.T) {
		_, err := load(t, map[string]string{"SUNKENSTAR_TURNSTILE_SITE_KEY": "k"})
		if err == nil || !strings.Contains(err.Error(), "SUNKENSTAR_TURNSTILE_SECRET") {
			t.Errorf("缺 secret：%v", err)
		}
	})
	t.Run("secret 不能写在命令行里", func(t *testing.T) {
		if _, err := load(t, nil, "--turnstile-secret", "x"); err == nil {
			t.Error("命令行里不能写 secret")
		}
	})
	t.Run("配置文件", func(t *testing.T) {
		dir := t.TempDir()
		body := "SUNKENSTAR_TURNSTILE_SITE_KEY=file-key\nSUNKENSTAR_TURNSTILE_SECRET=file-secret\n"
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load([]string{"--data-dir", dir})
		if err != nil {
			t.Fatal(err)
		}
		if !c.Turnstile() || c.TurnstileSecret != "file-secret" || c.Source("SUNKENSTAR_TURNSTILE_SECRET") != FromFile || c.Source("SUNKENSTAR_TURNSTILE_SITE_KEY") != FromFile {
			t.Errorf("从配置文件读：%q %q", c.TurnstileSiteKey, c.TurnstileSecret)
		}
	})
}

// TestBaseURL 测对外地址：结尾的 / 去掉，可以带子路径；路径的写法不对、带查询串和片段的不收。
func TestBaseURL(t *testing.T) {
	for in, want := range map[string]struct{ base, path, origin string }{
		"https://forum.example.com":            {"https://forum.example.com", "", "https://forum.example.com"},
		"https://forum.example.com/":           {"https://forum.example.com", "", "https://forum.example.com"},
		"http://127.0.0.1:8080":                {"http://127.0.0.1:8080", "", "http://127.0.0.1:8080"},
		"https://example.com/forum":            {"https://example.com/forum", "/forum", "https://example.com"},
		"https://example.com/forum/":           {"https://example.com/forum", "/forum", "https://example.com"},
		"https://example.com:8443/a/b-c_d.e~f": {"https://example.com:8443/a/b-c_d.e~f", "/a/b-c_d.e~f", "https://example.com:8443"},
	} {
		c, err := load(t, map[string]string{"SUNKENSTAR_BASE_URL": in})
		if err != nil {
			t.Errorf("%s：%v", in, err)
			continue
		}
		if c.BaseURL != want.base || c.BasePath() != want.path || c.Origin() != want.origin {
			t.Errorf("%s → %q %q %q", in, c.BaseURL, c.BasePath(), c.Origin())
		}
	}
	for in, msg := range map[string]string{
		"forum.example.com":              "格式不对",
		"ftp://example.com":              "格式不对",
		"https://":                       "格式不对",
		"https://u:p@example.com":        "格式不对",
		"https://example.com/?a=1":       "格式不对",
		"https://example.com/forum?":     "格式不对",
		"https://example.com/forum#top":  "格式不对",
		"https://example.com/forum#":     "格式不对",
		"https://example.com//forum":     "路径",
		"https://example.com/a//b":       "路径",
		"https://example.com/../forum":   "路径",
		"https://example.com/./forum":    "路径",
		"https://example.com/论坛":         "路径",
		"https://example.com/fo%6Frum":   "路径",
		"https://example.com/my%20forum": "路径",
		"https://example.com/a b":        "路径",
		"https://example.com/a:b":        "路径",
	} {
		_, err := load(t, map[string]string{"SUNKENSTAR_BASE_URL": in})
		if err == nil || !strings.Contains(err.Error(), msg) || !strings.Contains(err.Error(), "SUNKENSTAR_BASE_URL") {
			t.Errorf("%s 应该报“%s”：%v", in, msg, err)
		}
	}
	var c Config
	if c.BasePath() != "" || c.Origin() != "" {
		t.Error("没设置对外地址时前缀和来源都是空的")
	}
}

// TestBigSite 测给大站调的几项：默认值、能改、填错了说清楚是哪一项。
func TestBigSite(t *testing.T) {
	for _, k := range []string{"SUNKENSTAR_GUEST_CACHE", "SUNKENSTAR_LIVE_MAX", "SUNKENSTAR_DB_MAX_CONNS"} {
		t.Setenv(k, "") // 留空和没设置一样
	}
	c, err := load(t, nil)
	if err != nil || c.GuestCache != 10 || c.LiveMax != 5000 || c.DBMaxConns != 20 {
		t.Fatalf("默认值：%+v %v", c, err)
	}
	c, err = load(t, map[string]string{"SUNKENSTAR_GUEST_CACHE": "0", "SUNKENSTAR_LIVE_MAX": " 20000 ", "SUNKENSTAR_DB_MAX_CONNS": "80"})
	if err != nil || c.GuestCache != 0 || c.LiveMax != 20000 || c.DBMaxConns != 80 {
		t.Fatalf("改了以后：%+v %v", c, err)
	}
	for k, bad := range map[string][]string{
		"SUNKENSTAR_GUEST_CACHE":  {"-1", "10s", "3601"},
		"SUNKENSTAR_LIVE_MAX":     {"-1", "很多"},
		"SUNKENSTAR_DB_MAX_CONNS": {"0", "3", "1001", "x"},
	} {
		for _, v := range bad {
			t.Run(k+"="+v, func(t *testing.T) {
				if _, err := load(t, map[string]string{k: v}); err == nil || !strings.Contains(err.Error(), k) {
					t.Errorf("应该报错：%v", err)
				}
			})
		}
	}
}
