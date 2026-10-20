package markdown

import (
	"slices"
	"strings"
	"testing"
)

func TestParseDice(t *testing.T) {
	good := map[string]string{
		"":        "1d100",
		"20":      "1d20",
		"d6":      "1d6",
		"D6":      "1d6",
		"3d6":     "3d6",
		"2d10+5":  "2d10+5",
		"1d20-1":  "1d20-1",
		"2d6+0":   "2d6",
		"20d1000": "20d1000",
	}
	for in, want := range good {
		d, ok := ParseDice(in)
		if !ok || d.String() != want {
			t.Errorf("ParseDice(%q) = %v %v，应该是 %s", in, d.String(), ok, want)
		}
	}
	for _, in := range []string{"abc", "0d6", "21d6", "1d1", "1d1001", "2+3", "d", "1d6+1001", "1d6*2", "-1d6", "1d6+", "１d6"} {
		if d, ok := ParseDice(in); ok {
			t.Errorf("ParseDice(%q) 不该认，得到 %s", in, d)
		}
	}
}

func TestDiceLines(t *testing.T) {
	src := "先掷一个\n/roll 2d6+3\n再来\n\n/roll\n\n> /roll 1d6\n\n- /roll 1d6\n\n`/roll 1d6`\n\n这句里 /roll 1d6 不算\n\n/ROLL d20\n\n/roll 99d6\n\n/roll abc"
	dice, bad := DiceLines(src)
	got := make([]string, len(dice))
	for i, d := range dice {
		got[i] = d.String()
	}
	if want := []string{"2d6+3", "1d100", "1d20"}; !slices.Equal(got, want) {
		t.Errorf("骰子 %v，应该是 %v", got, want)
	}
	if bad != 2 {
		t.Errorf("写法不对的有 %d 行，应该是 2", bad)
	}
	// /rolling 不是命令，/roll 后面两段也不是
	if dice, bad := DiceLines("/rolling\n/roll 1d6 1d6"); len(dice) != 0 || bad != 0 {
		t.Errorf("不该认：%v %d", dice, bad)
	}
}

func TestRenderDice(t *testing.T) {
	rolls := []Roll{
		{Dice: Dice{N: 2, Sides: 6, Mod: 3}, Faces: []int{4, 1}},
		{Dice: Dice{N: 1, Sides: 100}, Faces: []int{57}},
	}
	out, _, err := RenderPost("看我的\n/roll 2d6+3\n/roll\n/roll 1d20-2", nil, rolls)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<p>看我的</p>\n<div class=\"dice\" data-dice=\"2d6+3\">",
		`<span class="dice-expr">2d6+3</span><span class="dice-faces"><span class="die">4</span><span class="die">1</span></span><span class="dice-mod">+3</span><span class="dice-eq">=</span><b class="dice-total">8</b></div>`,
		// 一个骰子不加减：只有点数，没有总和
		`<div class="dice" data-dice="1d100">` + diceIcon + `<span class="dice-expr">1d100</span><span class="dice-faces"><span class="die">57</span></span></div>`,
		// 第三个没给结果：问号
		`<div class="dice dice-pending" data-dice="1d20-2">` + diceIcon + `<span class="dice-expr">1d20-2</span><span class="dice-faces"><span class="die">?</span></span><span class="dice-mod">−2</span><span class="dice-eq">=</span><b class="dice-total">?</b></div>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("渲染结果里没有 %q\n%s", want, out)
		}
	}
	// 写法和结果对不上（编辑时改了）不用那个结果
	out, _, _ = RenderPost("/roll 3d6", nil, rolls[:1])
	if !strings.Contains(out, "dice-pending") {
		t.Errorf("写法对不上时应该是问号：%s", out)
	}
	// 不走 RenderPost 的渲染也认骰子，点数是问号
	out, _ = Render("/roll d6")
	if !strings.Contains(out, `<div class="dice dice-pending" data-dice="1d6">`) {
		t.Errorf("Render 没认出骰子：%s", out)
	}
	if r := (Roll{Dice: Dice{N: 2, Sides: 6, Mod: -3}, Faces: []int{1, 1}}); r.Total() != -1 {
		t.Errorf("Total = %d", r.Total())
	}
}
