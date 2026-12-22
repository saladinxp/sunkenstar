package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sunkenstar"
	"sunkenstar/internal/config"
	"sunkenstar/internal/say"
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

// TestEnvExamples：中英文两份配置示例只有说明不一样，配置项、默认值和先后都要一样。
func TestEnvExamples(t *testing.T) {
	keys := func(text string) (out []string) {
		for line := range strings.Lines(text) {
			if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
				out = append(out, line)
			}
		}
		return out
	}
	if zh, en := keys(sunkenstar.EnvExample), keys(sunkenstar.EnvExampleEN); len(zh) < 50 || !slices.Equal(zh, en) {
		t.Errorf(".env.example 和 .env.example.en 对不上：\n%q\n%q", zh, en)
	}
}

// TestPrintSetup：没选过语言时安装提示中英文各说一遍，选过的只说那一种。
func TestPrintSetup(t *testing.T) {
	defer say.Use("")
	cfg := &config.Config{Addr: ":8080"}
	for _, c := range []struct {
		lang   string
		both   bool
		zh, en bool
	}{{"", true, true, true}, {"zh-CN", false, true, false}, {"en", false, false, true}} {
		say.Use(c.lang)
		var b strings.Builder
		printSetup(&b, cfg, "AAAA-BBBB-CCCC", "/data/setup-code.txt", c.both)
		out := b.String()
		if zh := strings.Contains(out, "安装码：AAAA-BBBB-CCCC"); zh != c.zh {
			t.Errorf("%q 有没有中文：%v\n%s", c.lang, zh, out)
		}
		if en := strings.Contains(out, "Setup code: AAAA-BBBB-CCCC (also in /data/setup-code.txt)"); en != c.en {
			t.Errorf("%q 有没有英文：%v\n%s", c.lang, en, out)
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
