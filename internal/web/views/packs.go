package views

import (
	"context"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/theme"
)

// PacksData 是后台的"风格包"页。
type PacksData struct {
	Packs forum.Packs
	Msg   string
	Err   string // 没装上的原因
}

// packLine 是名字下面那一行：基于哪种风格、版本、作者。
func packLine(ctx context.Context, k theme.Pack) string {
	s := i18n.T(ctx, "pack.base", i18n.T(ctx, "skin."+k.Base))
	if k.Version != "" {
		s += " · " + k.Version
	}
	if k.Author != "" {
		s += " · " + k.Author
	}
	return s
}

func packDeleteURL(id string) string { return "/admin/site/packs/" + id + "/delete" }
