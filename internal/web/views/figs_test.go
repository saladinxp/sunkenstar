package views

import (
	"os"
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
