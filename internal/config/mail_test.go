package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 存下来再读出来要一模一样，密码里有引号、井号、反斜杠也不变；别的设置和注释不动。
func TestSaveMail(t *testing.T) {
	dir := t.TempDir()
	load := func(args ...string) *Config {
		t.Helper()
		c, err := Load(append([]string{"--data-dir", dir, "--base-url", "https://forum.example.com"}, args...))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := load()
	if m := c.Mail(); m != (MailSettings{Port: 587, Security: "starttls", Verify: true}) || c.MailLocked() != nil || c.VerifyLocked() != "" {
		t.Fatalf("没配时：%+v %v", m, c.MailLocked())
	}
	if err := os.WriteFile(c.File, []byte("# 注释\nSUNKENSTAR_SITE_NAME=沉星\nSUNKENSTAR_SMTP_SECURITY=none\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, m := range []MailSettings{
		{Host: "smtp.qq.com", Port: 465, Security: "tls", User: "1@qq.com", Password: `a "b" #c \d $e 'f'`, From: `"Acme, Inc." <1@qq.com>`, Verify: true},
		{Host: "smtp.example.com", Port: 2525, Security: "starttls", User: "u", Password: "p", From: "沉星 <a@example.com>"},
		{Host: "smtp.example.com", Port: 587, Security: "tls", From: "a@example.com", Verify: true},
		{Host: "127.0.0.1", Port: 25, Security: "none", From: "a@example.com", Verify: true},
	} {
		if err := load().SaveMail(m); err != nil {
			t.Fatal(err)
		}
		if got := load().Mail(); got != m {
			t.Errorf("实际 %+v\n想要 %+v", got, m)
		}
	}
	if err := load().SaveMail(MailSettings{Verify: true}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(c.File)
	if s := string(b); strings.Contains(s, "SMTP") || strings.Contains(s, "MAIL") || !strings.Contains(s, "# 注释\nSUNKENSTAR_SITE_NAME=沉星") {
		t.Errorf("关掉以后：\n%s", s)
	}
}

func TestMailLocked(t *testing.T) {
	t.Setenv("SUNKENSTAR_SMTP_PASSWORD", "x")
	t.Setenv("SUNKENSTAR_SMTP_USER", "") // Docker 的 .env 里留空的不算设过
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("SUNKENSTAR_MAIL_FROM=a@example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load([]string{"--data-dir", dir, "--base-url", "https://forum.example.com", "--smtp-host", "smtp.example.com", "--verify-email=false"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.MailLocked(), " "); got != "--smtp-host SUNKENSTAR_SMTP_PASSWORD" {
		t.Errorf("MailLocked = %q", got)
	}
	if c.VerifyLocked() != "--verify-email" {
		t.Errorf("VerifyLocked = %q", c.VerifyLocked())
	}
	// --verify-email 锁着时 SaveMail 不写它。
	if err := c.SaveMail(MailSettings{Host: "h", Port: 25, Security: "starttls", From: "a@b.c"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(c.File); strings.Contains(string(b), "VERIFY") {
		t.Errorf("锁着的验证开关不该写进文件：\n%s", b)
	}
}
