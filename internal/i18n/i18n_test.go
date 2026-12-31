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

// 界面用正式的书面语，不写聊天的口气。左边是口语词，右边是该怎么说；整张表和理由见 docs/develop.md 的“加文案”。
var spoken = []struct{ re, say string }{
	{`\bTA\b`, "该用户、对方"},
	{`大家|别人|人家`, "所有用户、其他用户、他人"},
	{`好了|弄成|没弄|弄好|搞|没成`, "已保存、已完成；操作失败"},
	{`(会儿|一阵子|等一下|等等再)`, "稍后、当前"},
	{`看看|试试|试一下|看一下|点一下|想一下`, "查看、测试、点击"},
	{`连不上|打不开|用不了|看不到|收不到|发不出|认不出|找不回`, "无法连接、无法打开、无法使用……"},
	{`的话(?:[，。；：、,]|$)|要是`, "如果、如需"},
	{`不用(?:[^户]|$)|用不着`, "无需、不必"},
	{`就行|就好|就成`, "即可"},
	{`多半|老是|好几|一大堆|压根|反正`, "通常、经常、多个"},
	{`藏起来|锁上|解开|去掉|删掉|关掉|换掉|撤掉|清掉|收起来`, "隐藏、锁定、解锁、移除、删除、关闭"},
	{`马上|顺手|照样|随便`, "立即、同时、仍然"},
	{`[^网酒]吧|[呢啊哦啦嘛咱啥]|哪儿|这儿|那儿`, "不带语气词"},
}

// 每日话题是给人聊天的题目，敏感词的例子是广告里的原话，都不算。
var spokenOK = map[string]bool{"topics.default": true, "topics.placeholder": true, "words.flag_ph": true}

func TestFormalChinese(t *testing.T) {
	texts := map[string]string{}
	for k, s := range zh {
		if !spokenOK[k] {
			texts[k] = s
		}
	}
	for s := range twTexts { // 接口文档的中文写在代码里，生成繁体时收在这里
		texts["代码里的“"+s+"”"] = s
	}
	for _, w := range spoken {
		re := regexp.MustCompile(w.re)
		for k, s := range texts {
			if m := re.FindString(s); m != "" {
				t.Errorf("%s 里的“%s”太口语，换成书面的说法（%s）：%s", k, m, w.say, s)
			}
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
