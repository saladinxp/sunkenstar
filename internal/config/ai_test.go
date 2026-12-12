package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 存下来再读出来要一模一样；关掉以后几项都从文件里删掉，别的设置不动。
func TestSaveAI(t *testing.T) {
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
	if cl, err := c.AI().Client(); c.AI() != (AISettings{}) || c.AILocked() != nil || cl != nil || err != nil {
		t.Fatalf("没配时：%+v %v %v", c.AI(), cl, err)
	}
	if err := os.WriteFile(c.File, []byte("# 注释\nSUNKENSTAR_SITE_NAME=沉星\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, a := range []AISettings{
		{Provider: "deepseek", Key: `sk-"a" #b\c`},
		{Provider: "claude", Key: "sk-ant", Model: "claude-haiku-5-5"},
		{Provider: "other", URL: "http://127.0.0.1:11434/v1", Model: "qwen3:8b"},
	} {
		if err := load().SaveAI(a); err != nil {
			t.Fatal(err)
		}
		if got := load().AI(); got != a {
			t.Errorf("实际 %+v\n想要 %+v", got, a)
		}
	}
	if err := load().SaveAI(AISettings{Key: "留着的"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(c.File)
	if s := string(b); strings.Contains(s, "SUNKENSTAR_AI") || !strings.Contains(s, "# 注释\nSUNKENSTAR_SITE_NAME=沉星") {
		t.Errorf("关掉以后：\n%s", s)
	}
}

func TestAILocked(t *testing.T) {
	t.Setenv("SUNKENSTAR_AI_KEY", " sk-1\n") // 粘贴时带上的空格换行不算
	t.Setenv("SUNKENSTAR_AI_URL", "")
	c, err := Load([]string{"--data-dir", t.TempDir(), "--ai-provider", "openai"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.AILocked(), " "); got != "--ai-provider SUNKENSTAR_AI_KEY" {
		t.Errorf("AILocked = %q", got)
	}
	if c.AI().Key != "sk-1" {
		t.Errorf("Key = %q", c.AI().Key)
	}
}

// 配错了要在启动时说清楚，密钥不能写在命令行里（ps 看得到）。
func TestAIInvalid(t *testing.T) {
	for _, args := range [][]string{
		{"--ai-provider", "gemini"},
		{"--ai-provider", "deepseek"}, // 没有密钥
		{"--ai-provider", "other", "--ai-url", "http://api.example.com/v1", "--ai-model", "m"},
		{"--ai-provider", "other", "--ai-url", "https://api.example.com/v1"},
		{"--ai-model", "gpt"}, // 没说是哪一家
	} {
		if _, err := Load(append([]string{"--data-dir", t.TempDir()}, args...)); err == nil || !strings.Contains(err.Error(), "SUNKENSTAR_AI_") {
			t.Errorf("%v：%v", args, err)
		}
	}
	if _, err := Load([]string{"--data-dir", t.TempDir(), "--ai-key", "sk-1"}); err == nil {
		t.Error("密钥不能写在命令行里")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("SUNKENSTAR_AI_KEY=sk-secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load([]string{"--data-dir", dir}); err == nil || strings.Contains(err.Error(), "sk-secret") {
		t.Errorf("只有密钥：%v", err)
	}
}
