package theme

import "testing"

func TestParseLight(t *testing.T) {
	const css = `:root, [data-theme="rose"] {
  --l-bg: #f7efec; --l-glow-a: rgba(1, 2, 3, .2);
  --l-card: #fffaf8; --l-ink: #2d1b1e; --l-ink-2: #6e5053; --l-ink-3: #806567;
  --l-accent: #9a4e58; --l-accent-2: #d48f78; --l-on-accent: #fffaf8;
  --d-bg: #120a0d; --d-accent: #f0bfae;
}
[data-theme="half"] { --l-bg: #ffffff; }`
	l, ok := ParseLight(css, "rose")
	want := Light{Bg: "#f7efec", Card: "#fffaf8", Ink: "#2d1b1e", Ink2: "#6e5053", Ink3: "#806567", Accent: "#9a4e58", OnAccent: "#fffaf8", Line: "#ebd8d8", Sea: "#b47b82"}
	if !ok || l != want {
		t.Fatalf("读出来是 %+v", l)
	}
	for _, name := range []string{"half", "nope"} {
		if _, ok := ParseLight(css, name); ok {
			t.Errorf("%s 不全，不该算数", name)
		}
	}
	// 自选颜色配出来的那套也读得出来
	if l, ok := ParseLight(CustomCSS("#1e88e5"), Custom); !ok || l.Accent == "" || l.Accent == l.Bg {
		t.Errorf("自选颜色读出来是 %+v", l)
	}
}
