package config

import (
	"strings"
	"testing"

	"sunkenstar/internal/mail"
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
	if c.UploadMaxMB != 10 || c.UploadStorage != StorageLocal {
		t.Fatalf("默认值不对：%d MB，%s", c.UploadMaxMB, c.UploadStorage)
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
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := load(t, c.env); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("应该报 %q，实际 %v", c.want, err)
			}
		})
	}
}
