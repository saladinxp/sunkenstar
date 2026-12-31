package views

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// 头像的位置写在样式里，涟漪和连线画在 SVG 里，两边是同一组数。
func TestSamePlaces(t *testing.T) {
	css, err := os.ReadFile("../static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{fmt.Sprintf(".tw-pool { --d: %d;", poolGap["blank"])}
	for _, kind := range []string{"near", "mid", "far"} {
		want = append(want, fmt.Sprintf(".tw-pool.is-%s { --d: %d; }", kind, poolGap[kind]))
	}
	for i, at := range orbitAt {
		want = append(want, fmt.Sprintf(".tw-sat.is-p%d { --x: %d%%; --y: %d%%; }", i, at[0], at[1]))
	}
	for _, s := range want {
		if !strings.Contains(string(css), s) {
			t.Errorf("app.css 里没有 %q，和 same.go 里的数对不上", s)
		}
	}
}

func TestSameItems(t *testing.T) {
	tones := func(e *forum.SameEvidence) (out string) {
		for _, it := range sameItems(context.Background(), e) {
			out += it.Tone + " "
		}
		return strings.TrimSpace(out)
	}
	for _, c := range []struct {
		name, want string
		e          *forum.SameEvidence
	}{
		{"还没查", "ask ask ask", nil},
		{"都没查到", "off off off", &forum.SameEvidence{}},
		{"都查到了", "red gold blue", &forum.SameEvidence{Browsers: 1, Switches: 2, Shared: 2, Talks: 1, Threads: []*ent.Thread{{ID: 1}}, NetDays: 4}},
		{"公用电脑不算数", "void off off", &forum.SameEvidence{Public: true, Shared: 30}},
	} {
		if got := tones(c.e); got != c.want {
			t.Errorf("%s：%q，应该是 %q", c.name, got, c.want)
		}
	}
}

func TestSamePool(t *testing.T) {
	for _, c := range []struct {
		name, kind, class string
		d                 SameData
	}{
		{"还没填", "blank", "", SameData{}},
		{"填错了", "blank", "is-bad", SameData{Errors: map[string]string{"a": "err.same_missing"}}},
		{"很可能", "near", "is-red", SameData{Answer: &forum.SameAnswer{Level: forum.SameLikely}}},
		{"版主确认了", "near", "is-red", SameData{Answer: &forum.SameAnswer{Level: forum.SameLikely, Sure: true}}},
		{"可能", "mid", "is-mid", SameData{Answer: &forum.SameAnswer{Level: forum.SameMaybe}}},
		{"没看出来", "far", "", SameData{Answer: &forum.SameAnswer{}}},
		{"版主说不是", "far", "is-ok", SameData{Answer: &forum.SameAnswer{No: true}}},
	} {
		if kind, say := c.d.pool(context.Background()); kind != c.kind || say.Class != c.class {
			t.Errorf("%s：画成 %q %q，应该是 %q %q", c.name, kind, say.Class, c.kind, c.class)
		}
	}
}
