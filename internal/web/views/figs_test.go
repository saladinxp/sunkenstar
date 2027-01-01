package views

import (
	"context"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ai"
)

// 票上最多画十个孔。用过就至少填一个，没用完就至少空一个，不然看着像用完了。
func TestInviteHoles(t *testing.T) {
	for _, c := range []struct{ uses, most, holes, used int }{
		{0, 1, 1, 0}, {1, 1, 1, 1}, {3, 5, 5, 3}, {10, 10, 10, 10},
		{0, 50, 10, 0}, {1, 50, 10, 1}, {25, 50, 10, 5}, {49, 50, 10, 9}, {50, 50, 10, 10}, {999, 1000, 10, 9},
		{0, 0, 0, 0},
	} {
		used := 0
		holes := inviteHoles(c.uses, c.most)
		for _, x := range holes {
			if x {
				used++
			}
		}
		if len(holes) != c.holes || used != c.used {
			t.Errorf("%d/%d：%d 个孔填了 %d 个，应该是 %d 个填 %d 个", c.uses, c.most, len(holes), used, c.holes, c.used)
		}
	}
}

// 插座有几个、线从哪个插座出来写在样式里，服务商多了少了要一起改。
func TestAISockets(t *testing.T) {
	b, err := os.ReadFile("../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	css, n := string(b), len(ai.Providers)
	if want := ".rb-strip { display: grid; grid-template-columns: repeat(" + strconv.Itoa(n) + ","; !strings.Contains(css, want) {
		t.Errorf("服务商有 %d 家，app.css 里没有 %s", n, want)
	}
	for i := 1; i <= n; i++ {
		k := strconv.Itoa(i)
		if i > 1 && !strings.Contains(css, ".rb.is-k"+k+", .is-off:has(:nth-of-type("+k+") > :checked) { --k: "+strconv.Itoa(i-1)+"; }") {
			t.Errorf("app.css 里没有插头移到第 %d 个插座的那条", i)
		}
		if !strings.Contains(css, ".is-off:has(:nth-of-type("+k+") > :checked)) .rb-wires path:nth-child("+k+")") {
			t.Errorf("app.css 里没有第 %d 根线的那条", i)
		}
	}
	if more := ".is-k" + strconv.Itoa(n+1); strings.Contains(css, more) {
		t.Errorf("app.css 里多了 %s", more)
	}
}

func TestAIFigClass(t *testing.T) {
	first, last := ai.Providers[0].Key, ai.Providers[len(ai.Providers)-1].Key
	for _, c := range []struct {
		d    AIData
		want string
	}{
		{AIData{}, "is-off"},
		{AIData{Provider: first, LastErr: "上次的"}, "is-off"},
		{AIData{On: true, Provider: first}, "is-on is-k1"},
		{AIData{On: true, Provider: last, LastErr: "连不上"}, "is-on is-k" + strconv.Itoa(len(ai.Providers)) + " is-bad"},
	} {
		if got := c.d.figClass(); got != c.want {
			t.Errorf("%q，应该是 %q", got, c.want)
		}
	}
}

// 潜水钟的三种样子：没接上、接上了、上次没问成。打勾和"已暂时隐藏"只有接上了、问得成时才有，不然会让人以为还在查。
func TestAIFig(t *testing.T) {
	ref := regexp.MustCompile(`url\(#([\w-]+)\)`)
	for _, c := range []struct {
		name      string
		d         AIData
		beam, tag bool
	}{
		{"没接上", AIData{}, false, false},
		{"接上了", AIData{On: true, Provider: ai.Providers[0].Key}, true, true},
		{"没问成", AIData{On: true, Provider: ai.Providers[0].Key, LastErr: "连不上"}, false, false},
	} {
		var b strings.Builder
		if err := aiFig(c.d).Render(context.Background(), &b); err != nil {
			t.Fatal(err)
		}
		html := b.String()
		if got := strings.Contains(html, `id="rb-beam"`); got != c.beam {
			t.Errorf("%s：有没有照下来的光：%v", c.name, got)
		}
		if got := strings.Count(html, `class="rb-ok"`); (got == 2) != c.tag || got%2 != 0 {
			t.Errorf("%s：打了 %d 个勾", c.name, got)
		}
		if got := strings.Contains(html, `class="rb-bell"`); got != c.tag {
			t.Errorf("%s：广告那条标没标：%v", c.name, got)
		}
		for _, m := range ref.FindAllStringSubmatch(html, -1) {
			if n := strings.Count(html, ` id="`+m[1]+`"`); n != 1 {
				t.Errorf("%s：图里用到 #%s，有 %d 个", c.name, m[1], n)
			}
		}
	}
}

// 波浪要从画布最左边一直画到最右边，不然宽屏上会断。
func TestSeaWave(t *testing.T) {
	for _, step := range []int{92, 108, 120, 144} {
		if x := -800 + step*(1+strings.Count(seaWave(0, 9, step), "t")); x < 1700 {
			t.Errorf("半个波长 %d 的只画到 %d", step, x)
		}
	}
}
