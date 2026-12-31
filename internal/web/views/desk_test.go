package views

import (
	"context"
	"slices"
	"testing"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/update"
)

// 右边小样里的名字：竖线前面那一半，空行、只有网址的不要。app.js 里也有一份，两边要一样。
func TestLinkNames(t *testing.T) {
	for in, want := range map[string][]string{
		"":                              nil,
		"站规 | /t/1\n\n 公告|/b/news \r\n": {"站规", "公告"},
		"| /t/1\n没有网址":                  {"没有网址"},
		"a | b | c":                     {"a"},
	} {
		if got := linkNames(in); !slices.Equal(got, want) {
			t.Errorf("%q：得到 %q，应为 %q", in, got, want)
		}
	}
}

// 设置页最上面那句，要和下面存着的对得上。
func TestDeskNow(t *testing.T) {
	ctx := i18n.WithLang(context.Background(), "zh")
	store := func(kv ...string) deskNow {
		v := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			v[kv[i]] = kv[i+1]
		}
		return StorageData{Form: ConfForm{V: v}}.now(ctx)
	}
	for name, c := range map[string]struct {
		got         deskNow
		title, text string
	}{
		"存本机、没开附件": {store("kind", config.StorageLocal, "max", "10", "file", "0"), "图片存储在这台服务器上", "单张图片最大 10 MB。附件已关闭。"},
		"存桶里":      {store("kind", config.StorageS3, "bucket", "pics", "max", "0", "file", "20"), "图片存储在对象存储的 pics 里", "当前不允许上传图片。单个附件最大 20 MB。"},
		"桶名没填":     {store("kind", config.StorageS3, "max", "5", "file", "5"), "图片存储在对象存储", "单张图片最大 5 MB。单个附件最大 5 MB。"},
	} {
		if c.got.Title != c.title || c.got.Text != c.text {
			t.Errorf("%s：得到 %q %q", name, c.got.Title, c.got.Text)
		}
	}
}

// 升级页最上面那句。装好了等重启的，不能说"已经是最新版本"。
func TestUpdateNow(t *testing.T) {
	ctx := i18n.WithLang(context.Background(), "zh")
	base := update.Status{Current: "v0.10.0", Enabled: true, CheckedAt: time.Now(), Latest: &update.Manifest{Version: "v0.11.0"}}
	for name, c := range map[string]struct {
		set  func(*update.Status)
		want string
	}{
		"最新的":       {func(s *update.Status) {}, "已经是最新版本"},
		"有新的":       {func(s *update.Status) { s.Available = true }, "发现新版本 v0.11.0"},
		"有新的但这次没查成": {func(s *update.Status) { s.Available = true; s.CheckErr = "timeout" }, "发现新版本 v0.11.0"},
		"没查成":       {func(s *update.Status) { s.CheckErr = "timeout" }, "尚不确定是否有新版本"},
		"没查过":       {func(s *update.Status) { s.CheckedAt = time.Time{} }, "尚未检查过更新"},
		"不检查":       {func(s *update.Status) { s.Enabled = false }, "不检查更新"},
		"等重启": {func(s *update.Status) {
			s.Available = true
			s.Last = &update.Record{Status: update.StatusPending, From: "v0.10.0", To: "v0.11.0"}
		}, "v0.11.0 已安装，重启论坛后生效。"},
	} {
		s := base
		c.set(&s)
		if got := (UpdateData{Status: s}).now(ctx).Title; got != c.want {
			t.Errorf("%s：得到 %q，应为 %q", name, got, c.want)
		}
	}
}
