package config

import (
	"sunkenstar/internal/picscan"
	"sunkenstar/internal/say"
	"sunkenstar/internal/version"
)

// PicSettings 是接哪一家图片审核服务。启动时从配置里来（Config.PicReview），后台的"图片审查"页改的也是这几项。
// 查哪些图、怎么处理这些不在这里，存在数据库里（见 forum.PicReview）。
type PicSettings struct {
	Provider string `log:"word:picreview.p."` // 留空表示不用
	ID       string `log:"secret"`            // OpenAI 没有
	Key      string `log:"secret"`
	Region   string `log:"word:picreview.r.|cn-shanghai"` // 只有阿里云有，留空是上海
}

// picKeys 当成一组，理由同 aiKeys。
var picKeys = []string{"SUNKENSTAR_IMAGE_REVIEW_PROVIDER", "SUNKENSTAR_IMAGE_REVIEW_ID", "SUNKENSTAR_IMAGE_REVIEW_KEY", "SUNKENSTAR_IMAGE_REVIEW_REGION"}

// PicReview 是配置里接哪一家。
func (c *Config) PicReview() PicSettings {
	return PicSettings{Provider: c.PicProvider, ID: c.PicID, Key: c.PicKey, Region: c.PicRegion}
}

// PicLocked 是用环境变量或命令行参数设的那几项，同 MailLocked。
func (c *Config) PicLocked() []string {
	var out []string
	for _, k := range picKeys {
		if n := c.lockedBy(k); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// SavePicReview 把接哪一家写进配置文件。Provider 为空时这几项都从文件里删掉。
func (c *Config) SavePicReview(p PicSettings) error {
	vals := map[string]string{}
	if p.Provider != "" {
		vals = map[string]string{
			"SUNKENSTAR_IMAGE_REVIEW_PROVIDER": p.Provider, "SUNKENSTAR_IMAGE_REVIEW_ID": p.ID,
			"SUNKENSTAR_IMAGE_REVIEW_KEY": p.Key, "SUNKENSTAR_IMAGE_REVIEW_REGION": p.Region,
		}
	}
	out := make([]Setting, len(picKeys))
	for i, k := range picKeys {
		out[i] = Setting{k, vals[k]}
	}
	return SaveFile(c.File, out)
}

// Client 按设置建客户端。没选哪一家时返回 nil, nil。
func (p PicSettings) Client() (*picscan.Client, error) {
	if p.Provider == "" {
		if p.ID+p.Key+p.Region != "" {
			return nil, say.Errorf("填了图片审查的设置，还要在 SUNKENSTAR_IMAGE_REVIEW_PROVIDER 写用的是哪家（可选 %s）", say.List(picscan.Keys()))
		}
		return nil, nil
	}
	c, err := picscan.New(picscan.Settings{Provider: p.Provider, ID: p.ID, Key: p.Key, Region: p.Region}, "SunkenStar/"+version.Version)
	if err != nil {
		return nil, say.Errorf("SUNKENSTAR_IMAGE_REVIEW_ 开头的设置不对：%w", err)
	}
	return c, nil
}
