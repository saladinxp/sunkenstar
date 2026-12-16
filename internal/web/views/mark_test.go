package views

import (
	"strings"
	"testing"
)

// 站标三个阶段各有各的样子；一页上会出现好几个，里面不能有 id。
func TestMark(t *testing.T) {
	seen := map[string]Stage{}
	for _, st := range []Stage{StageDormant, StageGlimmer, StageAwake} {
		var b strings.Builder
		if err := Mark(st, 34).Render(t.Context(), &b); err != nil {
			t.Fatal(err)
		}
		html := b.String()
		for _, want := range []string{`mark-` + string(st), `width="34"`, `class="mark-bg"`, `class="mark-star"`, `class="mark-sea"`} {
			if !strings.Contains(html, want) {
				t.Errorf("%s 的站标里没有 %s", st, want)
			}
		}
		if strings.Contains(html, " id=") || strings.Contains(html, "url(") {
			t.Errorf("%s 的站标里不能有 id：%s", st, html)
		}
		_, shape, _ := strings.Cut(html, `class="mark-bg"`)
		if old, ok := seen[shape]; ok {
			t.Errorf("%s 和 %s 的站标一样", st, old)
		}
		seen[shape] = st
	}
}
