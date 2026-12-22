package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestPeekLang：参数、环境变量、配置文件依次看；写坏了的不报错。
func TestPeekLang(t *testing.T) {
	for _, k := range []string{"SUNKENSTAR_LANG", "SUNKENSTAR_DATA_DIR", "SUNKENSTAR_CONFIG"} {
		t.Setenv(k, "")
	}
	t.Chdir(t.TempDir())
	write := func(path, text string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	check := func(want string, args ...string) {
		t.Helper()
		if got := PeekLang(args); got != want {
			t.Errorf("PeekLang(%q) = %q，应该是 %q", args, got, want)
		}
	}
	check("")
	check("", "serve", "--addr", ":1")
	check("", "serve", "--lang")
	check("en", "serve", "--lang", "en")
	check("en", "-lang=en")
	check("", "import", "lang", "en")

	dir := t.TempDir()
	write(filepath.Join(dir, FileName), "# 说明\nSUNKENSTAR_LANG=en\n")
	other := write(filepath.Join(dir, "other.env"), "SUNKENSTAR_LANG=\"zh-TW\"\n")
	bad := write(filepath.Join(dir, "bad.env"), "这一行不对\n")
	check("en", "serve", "--data-dir", dir)
	check("zh-CN", "serve", "--data-dir", dir, "--lang", "zh-CN")
	check("zh-TW", "serve", "--data-dir="+dir, "--config="+other)
	check("", "serve", "--config", bad)

	write(filepath.Join("data", FileName), "SUNKENSTAR_LANG=en\n")
	check("en", "serve") // 默认的数据目录
	t.Setenv("SUNKENSTAR_LANG", "zh-TW")
	check("zh-TW", "serve")
	check("en", "serve", "--lang", "en")
}
