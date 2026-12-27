package config

import (
	"sunkenstar/internal/ai"
	"sunkenstar/internal/say"
	"sunkenstar/internal/version"
)

// AISettings 是接哪一家 AI。启动时从配置里来（Config.AI），后台的"AI 审查"页改的也是这几项。
// 查哪些人、一天查几条这些不在这里，存在数据库里（见 forum.AISettings）。
type AISettings struct {
	Provider string `log:"word:ai.p."` // 留空表示不用
	URL      string // 只有选 other 时才有
	Key      string `log:"secret"`
	Model    string // 留空用那一家默认的
}

// aiKeys 和 mailKeys 一样当成一组：密钥只会发给和它一起设的那一家，有一项是用环境变量或命令行设的，后台就都不能改。
var aiKeys = []string{"SUNKENSTAR_AI_PROVIDER", "SUNKENSTAR_AI_URL", "SUNKENSTAR_AI_KEY", "SUNKENSTAR_AI_MODEL"}

// AI 是配置里接哪一家 AI。
func (c *Config) AI() AISettings {
	return AISettings{Provider: c.AIProvider, URL: c.AIURL, Key: c.AIKey, Model: c.AIModel}
}

// AILocked 是用环境变量或命令行参数设的那几项，同 MailLocked。
func (c *Config) AILocked() []string {
	var out []string
	for _, k := range aiKeys {
		if n := c.lockedBy(k); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// SaveAI 把接哪一家写进配置文件。Provider 为空时这几项都从文件里删掉。
func (c *Config) SaveAI(a AISettings) error {
	vals := map[string]string{}
	if a.Provider != "" {
		vals = map[string]string{
			"SUNKENSTAR_AI_PROVIDER": a.Provider, "SUNKENSTAR_AI_URL": a.URL,
			"SUNKENSTAR_AI_KEY": a.Key, "SUNKENSTAR_AI_MODEL": a.Model,
		}
	}
	out := make([]Setting, len(aiKeys))
	for i, k := range aiKeys {
		out[i] = Setting{k, vals[k]}
	}
	return SaveFile(c.File, out)
}

// Client 按设置建客户端。没选哪一家时返回 nil, nil。
func (a AISettings) Client() (*ai.Client, error) {
	if a.Provider == "" {
		if a.Key+a.URL+a.Model != "" {
			return nil, say.Errorf("填了 AI 的设置，还要在 SUNKENSTAR_AI_PROVIDER 写用的是哪家（可选 %s）", say.List(ai.Keys()))
		}
		return nil, nil
	}
	c, err := ai.New(a.Provider, a.URL, a.Key, a.Model, "SunkenStar/"+version.Version)
	if err != nil {
		return nil, say.Errorf("SUNKENSTAR_AI_ 开头的设置不对：%w", err)
	}
	return c, nil
}
