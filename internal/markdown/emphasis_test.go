package markdown

import (
	"strings"
	"testing"
)

// 挨着中文标点的粗体、斜体、删除线。
func TestEmphasisCJK(t *testing.T) {
	for src, want := range map[string]string{
		// 中文标点在里面，后面紧跟着字
		"**注意：**这里":     "<strong>注意：</strong>这里",
		"看**《雾港》**很好":   "看<strong>《雾港》</strong>很好",
		"他说**“好”**了":    "他说<strong>“好”</strong>了",
		"~~（作废）~~继续":    "<del>（作废）</del>继续",
		"*强调。*后面":       "<em>强调。</em>后面",
		"***很重要！***真的":  "<strong>很重要！</strong></em>真的",
		"价格**(含税)**是":   "价格<strong>(含税)</strong>是",
		"**一**、**二、**三": "<strong>一</strong>、<strong>二、</strong>三",
		"**「はい」**と言った":  "<strong>「はい」</strong>と言った",
		"**注意：** 这里":    "<strong>注意：</strong> 这里",
		// 本来就认的不变
		"**好**的":     "<strong>好</strong>的",
		"**重点**：看这里": "<strong>重点</strong>：看这里",
		"**foo**bar": "<strong>foo</strong>bar",
		"~一条~":       "<del>一条</del>",
		"_斜体_":       "<em>斜体</em>",
		// 波浪线当语气词、价格后缀用
		"~~好耶~ 取消了~~":        "<del>好耶~ 取消了</del>",
		"~~优惠 50~ 元~~":       "<del>优惠 50~ 元</del>",
		"~好耶~~ 取消了~":         "<del>好耶~~ 取消了</del>",
		"||**“x”**||字":       "<strong>“x”</strong></span>字",
		"[**《书》**的链接](/t/1)": "<strong>《书》</strong>的链接</a>",
		"**粗的*又斜的，*还是粗的**":   "<strong>粗的<em>又斜的，</em>还是粗的</strong>",
	} {
		h, err := Render(src)
		if err != nil || !strings.Contains(h, want) {
			t.Errorf("%s → %q，应该有 %q（%v）", src, h, want, err)
		}
		if in, _, err := RenderInline(src, nil); err != nil || !strings.Contains(in, want) {
			t.Errorf("楼中楼 %s → %q，应该有 %q（%v）", src, in, want, err)
		}
	}
	// 这些不是强调，原样显示
	for _, src := range []string{
		"a * b * c", "3 * 4 = 12，5 * 6 = 30", "** 空格 **", "a**(b)**c", "foo**\"bar\"**baz",
		"~~~", "~~测试~", "~测试~~", "snake_case_name", "`**注意：**`", "\\*\\*注意：\\*\\*这里",
	} {
		h, _ := Render(src)
		if strings.Contains(h, "<strong>") || strings.Contains(h, "<em>") || strings.Contains(h, "<del>") {
			t.Errorf("%s 不该变成强调：%s", src, h)
		}
	}
}
