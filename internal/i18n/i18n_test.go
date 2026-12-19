package i18n

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"testing"
)

// 几种语言的键必须一致，防止漏翻。繁体少了的话跑一遍 go run ./tools/zhtw。
func TestCatalogsHaveSameKeys(t *testing.T) {
	for lang, c := range catalogs {
		for k := range zh {
			if _, ok := c[k]; !ok {
				t.Errorf("%s missing %q", lang, k)
			}
		}
		for k := range c {
			if _, ok := zh[k]; !ok {
				t.Errorf("zh missing %q (in %s)", k, lang)
			}
		}
	}
	for _, l := range Supported {
		if !Valid(l.Code) || catalogs[l.Code] == nil {
			t.Errorf("%s 没有文案表", l.Code)
		}
	}
}

// 繁体里的 %s、{name}、网址和简体的一样、顺序也一样，反引号的个数也一样：转换没有碰到它们。
func TestTraditionalKeepsVerbs(t *testing.T) {
	re := regexp.MustCompile(`%(?:\[\d+\])?[-+0-9.]*[a-zA-Z%]|\{[a-z_]+\}|https?://[\w./:?=&%-]+|` + "`")
	for k, s := range zh {
		if a, b := re.FindAllString(s, -1), re.FindAllString(tw[k], -1); !slices.Equal(a, b) {
			t.Errorf("%s：简体有 %q，繁体有 %q", k, a, b)
		}
	}
}

func TestDetect(t *testing.T) {
	for _, c := range []struct{ cookie, accept, want string }{
		{"", "", EN},
		{"", "zh-CN,zh;q=0.9,en;q=0.8", ZH},
		{"", "zh", ZH},
		{"", "zh-SG", ZH},
		{"", "zh-TW,zh;q=0.9,en;q=0.8", TW},
		{"", "zh-HK", TW},
		{"", "zh-Hant-HK,zh-Hant;q=0.9", TW},
		{"", "zh-Hant", TW},
		{"", "zh-Hans-HK", ZH}, // 在香港用简体的
		{"", "zh-MO", TW},
		{"", "fr-FR,zh-TW;q=0.5", TW},
		{"", "en-US,zh-TW;q=0.5", EN},
		{"zh-TW", "zh-CN", TW},
		{"zh-CN", "zh-TW", ZH},
		{"xx", "zh-TW", TW},
	} {
		r, _ := http.NewRequest("GET", "/", nil)
		if c.cookie != "" {
			r.AddCookie(&http.Cookie{Name: "lang", Value: c.cookie})
		}
		r.Header.Set("Accept-Language", c.accept)
		if got := Detect(r, EN); got != c.want {
			t.Errorf("cookie %q、Accept-Language %q：得到 %s，应该是 %s", c.cookie, c.accept, got, c.want)
		}
	}
}

func TestTraditional(t *testing.T) {
	ctx := WithLang(context.Background(), TW)
	if got := T(ctx, "nav.login"); got != "登入" {
		t.Errorf("登录是 %q", got)
	}
	if got := Text(ctx, "小米浏览器"); got != "小米瀏覽器" {
		t.Errorf("设备名是 %q", got)
	}
	if got := Text(ctx, "没有这一条"); got != "没有这一条" {
		t.Errorf("没生成过的应该原样返回，得到 %q", got)
	}
	if got := Text(WithLang(ctx, ZH), "小米浏览器"); got != "小米浏览器" {
		t.Errorf("简体页面上是 %q", got)
	}
	if !Chinese(ctx) || Chinese(WithLang(ctx, EN)) || !Chinese(context.Background()) {
		t.Error("Chinese 不对")
	}
	if !slices.ContainsFunc(Supported, func(l struct{ Code, Name string }) bool { return l.Code == TW }) {
		t.Error("页脚里没有繁体")
	}
}
