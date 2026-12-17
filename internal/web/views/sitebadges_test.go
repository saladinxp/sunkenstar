package views

import (
	"testing"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 后台能选的每个图案都画了、中英文都有名字；画了的也都能选。
func TestSiteGlyphs(t *testing.T) {
	for _, g := range forum.BadgeGlyphs {
		if len(siteGlyphs[g].paths) == 0 {
			t.Errorf("图案 %s 没有画", g)
		}
		key := "sitebadge.glyph." + g
		for _, l := range i18n.Supported {
			if i18n.T(i18n.WithLang(t.Context(), l.Code), key) == key {
				t.Errorf("图案 %s 没有名字（%s）", g, l.Code)
			}
		}
	}
	if len(siteGlyphs) != len(forum.BadgeGlyphs) {
		t.Errorf("画了 %d 个，能选的有 %d 个", len(siteGlyphs), len(forum.BadgeGlyphs))
	}
}
