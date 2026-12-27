package forum

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/i18n"
)

// 每一项记进管理日志的设置都要有名字（setlog.<代号>），选项也要有字，不然日志里会露出代号。
func TestSetLogWords(t *testing.T) {
	ctx := i18n.WithLang(context.Background(), i18n.EN) // 英文没有的会退回中文，中文没有的退回键
	need := func(where, key string) {
		t.Helper()
		if i18n.T(ctx, key) == key {
			t.Errorf("%s：文案里没有 %s", where, key)
		}
	}
	for prefix, v := range map[string]any{
		"words": WordRules{}, "review": ReviewSettings{}, "captcha": CaptchaSettings{}, "look": Look{}, "links": SiteLinks{}, "notice": Notice{},
		"closed": Closed{}, "hero": HeroArt{}, "hours": HoursSettings{}, "report_hide": ReportHide{}, "points": Points{}, "rules": Rules{},
		"ai": AISettings{}, "vip": VIPSettings{}, "topup": TopupShop{}, "hooks": Webhook{}, "board": boardFacts{},
	} {
		typ := reflect.TypeOf(v)
		for i := range typ.NumField() {
			f := typ.Field(i)
			if !f.IsExported() || f.Tag.Get("log") == "-" {
				continue
			}
			need(typ.Name(), "setlog."+prefix+"."+setName(f))
		}
	}
	// 直接写在代码里的代号
	code := regexp.MustCompile(`(?:did\(|OnOff\(|ListChange\(|Key: |return )"([a-z_]+\.[a-z_0-9]+)"`)
	n := 0
	for _, dir := range []string{".", "../web"} {
		fs, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range fs {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			src := string(b)
			for _, m := range code.FindAllStringSubmatch(src, -1) {
				if strings.Contains(m[0], "return") && !strings.HasPrefix(m[1], "shop.") {
					continue
				}
				need(f, "setlog."+m[1])
				n++
			}
		}
	}
	if n < 40 {
		t.Errorf("只在代码里找到 %d 个代号，查找的写法是不是过时了", n)
	}
	for _, p := range Plugins {
		need("Plugins", "setlog.plugin."+p)
	}
	for _, a := range LogActions() {
		if a == modlog.ActionThreadMerge { // 以前有过、现在不做了的操作，老日志里还有
			continue
		}
		need("LogActions", "log."+string(a))
	}
	for _, k := range []string{
		"review.mode.off", "review.mode.new", "review.mode.all", "captcha.kind.auto", "captcha.kind.image", "captcha.kind.turnstile",
		"hero.layout." + HeroSide, "hero.layout." + HeroCover, "hero.focus.top", "hero.focus.center", "hero.focus.bottom",
		"ai.act_" + AIHide, "ai.act_" + AIFlag, "access.opt_all", "access.opt_members", "access.opt_vip", "access.opt_staff", "access.opt_trusted",
	} {
		need("选项", k)
	}
	for _, c := range Palette {
		need("版块颜色", "admin.color."+c)
	}
}

func TestLogActionsComplete(t *testing.T) {
	b, err := os.ReadFile("../ent/schema/modlog.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	src = src[strings.Index(src, `field.Enum("action")`):strings.Index(src, `field.Int("thread_id")`)]
	all := regexp.MustCompile(`"([a-z0-9_]+)"`).FindAllStringSubmatch(src, -1)[1:]
	have := map[string]bool{}
	for _, a := range LogActions() {
		have[string(a)] = true
	}
	for _, m := range all {
		if !have[m[1]] {
			t.Errorf("LogActions 里漏了 %s", m[1])
		}
	}
	if len(all) != len(have) {
		t.Errorf("表里有 %d 种操作，LogActions 有 %d 种", len(all), len(have))
	}
}

func TestSetDiff(t *testing.T) {
	at := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	got := SetDiff("x", struct {
		On     bool     `json:"on"`
		N      int      `json:"n"`
		Text   string   `json:"text,omitempty"`
		Pass   string   `log:"secret"`
		CSS    string   `log:"long"`
		Mode   string   `json:"mode" log:"word:m.|auto"`
		List   []string `json:"list"`
		At     time.Time
		Hidden string `log:"-"`
		Same   string
	}{N: 1, Text: "旧", List: []string{"a", "b"}, Hidden: "1", Same: "s"}, struct {
		On     bool     `json:"on"`
		N      int      `json:"n"`
		Text   string   `json:"text,omitempty"`
		Pass   string   `log:"secret"`
		CSS    string   `log:"long"`
		Mode   string   `json:"mode" log:"word:m.|auto"`
		List   []string `json:"list"`
		At     time.Time
		Hidden string `log:"-"`
		Same   string
	}{On: true, N: 2, Text: "新", Pass: "hunter2", CSS: "body{}", Mode: "image", List: []string{"b", "c"}, At: at, Hidden: "2", Same: "s"})
	want := []SetChange{
		{Key: "x.on", Kind: SetBool, New: "1"},
		{Key: "x.n", Old: "1", New: "2"},
		{Key: "x.text", Old: "旧", New: "新"},
		{Key: "x.pass", Kind: SetSecret, New: "1"},
		{Key: "x.css", Kind: SetLong, New: "1"},
		{Key: "x.mode", Kind: SetWord, Old: "m.auto", New: "m.image"},
		{Key: "x.list", Kind: SetList, Old: "a", New: "c"},
		{Key: "x.at", Kind: SetTime, New: "2026-12-27T09:00:00Z"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("不对：\n%+v\n%+v", got, want)
	}
	if strings.Contains(encodeChanges(got), "hunter2") {
		t.Error("密码写进日志了")
	}
	if c, ok := ListChange("l", []string{"a", "b"}, []string{"b", "a"}); !ok || c.Kind != SetLong {
		t.Errorf("只换了顺序：%+v %v", c, ok)
	}
	many := make([]string, 20)
	for i := range many {
		many[i] = strings.Repeat("字", 300)
	}
	c, _ := ListChange("l", nil, many)
	if !strings.HasSuffix(c.New, "\n+12") {
		t.Errorf("太多时没写还有几个：%q", c.New[len(c.New)-20:])
	}
	// 再长也读得回来
	big := make([]SetChange, 60)
	for i := range big {
		big[i] = SetChange{Key: "x.text", Old: strings.Repeat("旧", 500), New: strings.Repeat("新", 500)}
	}
	detail := encodeChanges(big)
	if len(detail) > 4000 {
		t.Errorf("太长了：%d", len(detail))
	}
	if ch := LogChanges(&ent.ModLog{Action: modlog.ActionSetting, Detail: detail}); len(ch) == 0 {
		t.Error("截短以后读不回来")
	}
}
