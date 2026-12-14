package theme

import (
	"fmt"
	"regexp"
	"testing"
)

func TestColor(t *testing.T) {
	for in, want := range map[string]string{"#AbC": "#aabbcc", " #1E88E5 ": "#1e88e5", "1e88e5": "", "#12345": "", "#gggggg": "", "": "", "#+12345": "", "red": ""} {
		if got, ok := Color(in); got != want || ok != (want != "") {
			t.Errorf("Color(%q) = %q，%v；应该是 %q", in, got, ok, want)
		}
	}
}

var varRe = regexp.MustCompile(`--([ld]-[a-z0-9-]+): (#[0-9a-f]{6});`)

// TestCustomReadable：不管站长选什么颜色，文字、按钮、链接在白天和黑夜都要看得清。
func TestCustomReadable(t *testing.T) {
	try := func(hex string) {
		v := map[string]rgb{}
		for _, m := range varRe.FindAllStringSubmatch(CustomCSS(hex), -1) {
			v[m[1]] = parseRGB(m[2])
		}
		if len(v) != 18 {
			t.Fatalf("%s：配出来 %d 个颜色，应该是 18 个\n%s", hex, len(v), CustomCSS(hex))
		}
		for _, m := range []string{"l-", "d-"} {
			for _, c := range []struct {
				fg, bg string
				min    float64
			}{
				{"ink", "bg", 7}, {"ink", "card", 7}, {"ink-2", "bg", 4.5}, {"ink-2", "card", 4.5}, {"ink-3", "card", 4.5},
				{"accent", "card", 4.5}, {"accent", "bg", 4.5}, {"on-accent", "accent", 4.5},
			} {
				if got := contrast(v[m+c.fg], v[m+c.bg]); got < c.min-.02 {
					t.Errorf("%s：%s%s 在 %s%s 上的对比度只有 %.2f，要 %.1f", hex, m, c.fg, m, c.bg, got, c.min)
				}
			}
		}
	}
	for r := 0; r <= 255; r += 51 {
		for g := 0; g <= 255; g += 51 {
			for b := 0; b <= 255; b += 51 {
				try(fmt.Sprintf("#%02x%02x%02x", r, g, b))
			}
		}
	}
	if CustomCSS("red") != "" || CustomCSS("") != "" {
		t.Error("不对的颜色不该有样式")
	}
}
