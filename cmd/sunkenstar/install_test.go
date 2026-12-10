package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sunkenstar"
)

// TestFirstEnv：照示例生成的配置只改该改的几项，读回来就是那几个值。
func TestFirstEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.env")
	if err := os.WriteFile(path, []byte(firstEnv(sunkenstar.EnvExample, 9000, "https://a.example.com/$1")), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := readEnv(path)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"SUNKENSTAR_ADDR":     "127.0.0.1:9000",
		"SUNKENSTAR_DATA_DIR": "/var/lib/sunkenstar",
		"SUNKENSTAR_BASE_URL": "https://a.example.com/$1",
		"SUNKENSTAR_DB_DSN":   "",
	} {
		if got, ok := env[k]; !ok || got != want {
			t.Errorf("%s = %q（有没有：%v），应该是 %q", k, got, ok, want)
		}
	}
	// 示例里的每一行都读得出来，说明没有写坏。
	for line := range strings.Lines(sunkenstar.EnvExample) {
		if k, _, ok := strings.Cut(line, "="); ok && line[0] != '#' {
			if _, ok := env[k]; !ok {
				t.Errorf("少了 %s", k)
			}
		}
	}
	// 服务文件里的位置和安装命令放的一样。
	for _, want := range []string{"ExecStart=" + appDir + "/sunkenstar serve", "EnvironmentFile=-" + envFile, "User=" + serviceUser, "WorkingDirectory=" + stateDir} {
		if !strings.Contains(sunkenstar.ServiceUnit, want) {
			t.Errorf("服务文件里没有 %s", want)
		}
	}
}

func TestReadEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.env")
	if err := os.WriteFile(path, []byte("\n# 说明 A=1\n; B=2\nC=\"x y\"\n D = 'z' \r\nE=a=b\n没有等号\nF=\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := readEnv(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(env) != 4 || env["C"] != "x y" || env["D"] != "z" || env["E"] != "a=b" || env["F"] != `"` {
		t.Fatalf("%q", env)
	}
}

func TestBaseFromDomain(t *testing.T) {
	for in, want := range map[string]string{
		"forum.example.com":        "https://forum.example.com",
		" example.com/forum/ ":     "https://example.com/forum",
		"http://192.168.1.10:8080": "http://192.168.1.10:8080",
	} {
		if got, err := baseFromDomain(in); err != nil || got != want {
			t.Errorf("%q → %q %v，应该是 %q", in, got, err, want)
		}
	}
	for _, in := range []string{"bad domain", "ftp://a.example.com", "https://"} {
		if got, err := baseFromDomain(in); err == nil {
			t.Errorf("%q 应该报错，得到 %q", in, got)
		}
	}
}
