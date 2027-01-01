package views

import (
	"context"
	"net/url"
	"slices"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 本站的勋章能选的图案：线条小图，和自动发的那些一样画在 24×24 的格子里。有几个直接用它们的。
var siteGlyphs = map[string]medalGlyph{
	"star": {paths: []string{"M12 3.5l2.6 5.4 5.9.8-4.3 4.1 1 5.9L12 16.9l-5.2 2.8 1-5.9L3.5 9.7l5.9-.8z"}},
	"trophy": {paths: []string{
		"M7.5 4h9v6a4.5 4.5 0 0 1-9 0z", "M7.5 6h-3a3 3 0 0 0 3.2 3.6", "M16.5 6h3a3 3 0 0 1-3.2 3.6", "M12 14.5v3.5", "M10 18h4", "M8.5 20.5h7",
	}},
	"crown": medalGlyphs[forum.BadgePioneer],
	"ribbon": {paths: []string{
		"M12 3.5a5 5 0 1 0 0 10 5 5 0 0 0 0-10z", "M8.8 12.6 7.5 20.5l4.5-2.6 4.5 2.6-1.3-7.9",
	}},
	"shield": {paths: []string{"M12 3.5 5 6v5.5c0 4.2 2.8 7.4 7 9 4.2-1.6 7-4.8 7-9V6z", "M9 11.8l2.2 2.2 4-4.2"}},
	"flag":   {paths: []string{"M6 20.5V4", "M6 5c2-1.2 4-1.2 6 0s4 1.2 6 0v8c-2 1.2-4 1.2-6 0s-4-1.2-6 0"}},
	"rocket": {paths: []string{
		"M12 3c3 2.2 4.5 5 4.5 8.5L15 16H9l-1.5-4.5C7.5 8 9 5.2 12 3z", "M12 8.3a1.7 1.7 0 1 0 0 3.4 1.7 1.7 0 0 0 0-3.4z",
		"M7.6 11.5 5 14.5V18l3.5-2", "M16.4 11.5 19 14.5V18l-3.5-2", "M12 18.5V21",
	}},
	"flame":  medalGlyphs[forum.BadgeHotMaker],
	"heart":  medalGlyphs[forum.BadgePopular],
	"gem":    medalGlyphs[forum.BadgeFeatured],
	"gift":   medalGlyphs[forum.BadgeLucky],
	"sprout": medalGlyphs[forum.BadgeFirstThread],
	"moon":   medalGlyphs[forum.BadgeNightOwl],
	"chat":   medalGlyphs[forum.BadgeChatterbox],
	"book":   {paths: []string{"M12 6.5C10 5 7.5 4.5 4 4.8v13c3.5-.3 6 .2 8 1.7 2-1.5 4.5-2 8-1.7v-13c-3.5-.3-6 .2-8 1.7z", "M12 6.5v13"}},
	"pen":    {paths: []string{"M4.5 19.5l1-4L16 5a2.1 2.1 0 0 1 3 3L8.5 18.5z", "M14 7l3 3"}},
	"camera": {paths: []string{
		"M4 8.5A1.5 1.5 0 0 1 5.5 7H8l1.5-2.5h5L16 7h2.5A1.5 1.5 0 0 1 20 8.5v9a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 17.5z",
		"M12 9.5a3.3 3.3 0 1 0 0 6.6 3.3 3.3 0 0 0 0-6.6z",
	}},
	"music": {paths: []string{
		"M9 17.5V6l10-2v11.5", "M9 9.5l10-2", "M9 17.5a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0z", "M19 15.5a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0z",
	}},
	"game": {paths: []string{
		"M7.5 7.5h9a5 5 0 0 1 4.9 6l-.6 2.8a2.3 2.3 0 0 1-4 1L15 15H9l-1.8 2.3a2.3 2.3 0 0 1-4-1l-.6-2.8a5 5 0 0 1 4.9-6z",
		"M8.5 9.7v3.2", "M6.9 11.3h3.2", "M15.5 10.3v.1", "M17.3 12.3v.1",
	}},
	"bug": {paths: []string{
		"M12 8.5a4.5 4.5 0 0 1 4.5 4.5v2.5a4.5 4.5 0 0 1-9 0V13A4.5 4.5 0 0 1 12 8.5z", "M9 8.9a3 3 0 0 1 6 0", "M12 12v8",
		"M7.5 13H4", "M16.5 13H20", "M7.8 10.3 5 8", "M16.2 10.3 19 8", "M7.9 17l-2.7 2.5", "M16.1 17l2.7 2.5",
	}},
	"wrench": {paths: []string{"M19.8 7.2l-3 3-2.9-.9-.9-2.9 3-3a5 5 0 0 0-6.5 6.3L4 15.2a2.2 2.2 0 0 0 0 3.1l1.7 1.7a2.2 2.2 0 0 0 3.1 0l5.5-5.5a5 5 0 0 0 5.5-7.3z"}},
	"anchor": {paths: []string{
		"M12 7.5v13", "M12 3a2.25 2.25 0 1 0 0 4.5A2.25 2.25 0 0 0 12 3z", "M8.5 10.5h7", "M4.5 13.5c.3 4 3.2 7 7.5 7s7.2-3 7.5-7",
		"M3 15.5l1.5-2.2 2.2 1.6", "M21 15.5l-1.5-2.2-2.2 1.6",
	}},
}

// SiteBadgesData 是后台的"勋章"页。
type SiteBadgesData struct {
	Items   []forum.Badge
	Holders map[string]int
	Open    int                 // 选中的是哪一枚，没说、说错了时是刚动过的那枚，再没有就是第一枚
	New     bool                // 做一枚新的
	Edit    bool                // 改选中的这一枚
	People  []forum.BadgeHolder // 选中的那一枚都发给了谁
	To      string              // 从某个人的主页过来时，发给谁先填上
	Upload  bool                // 能不能传图
	MaxMB   int

	At     int                  // 出错的、刚动过的是哪一枚，0 是新做的
	In     forum.SiteBadgeInput // 出错时原样留着填的
	Give   string               // 发勋章出错时留着填的名字
	Errors map[string]string
	PicErr string // 图没传上是为什么，已经翻译好
	Msg    string // 做完了说一声
}

func (d SiteBadgesData) errAt(ctx context.Context, id int, key string) string {
	if d.At != id || d.Errors[key] == "" {
		return ""
	}
	return i18n.T(ctx, d.Errors[key])
}

// form 是一枚勋章（id 是 0 时是新的）的表单里填着什么。
func (d SiteBadgesData) form(b forum.Badge) forum.SiteBadgeInput {
	if d.At == b.Site && d.formBad() {
		return d.In
	}
	if b.Site == 0 {
		return forum.SiteBadgeInput{Tier: forum.TierGold.String(), Glyph: forum.BadgeGlyphs[0]}
	}
	return forum.SiteBadgeInput{Name: b.Name, About: b.About, Tier: b.Tier.String(), Glyph: b.Glyph, Image: b.Image}
}

// formBad 说明出错的是做、改勋章的表单，不是发勋章的。
func (d SiteBadgesData) formBad() bool {
	return d.PicErr != "" || len(d.Errors) > 0 && d.Errors["to"] == ""
}

// giveTo 是"发给谁"里先填着的。
func (d SiteBadgesData) giveTo(b forum.Badge) string {
	if d.At == b.Site && d.Give != "" {
		return d.Give
	}
	return d.To
}

var badgeTiers = []forum.BadgeTier{forum.TierGold, forum.TierSilver, forum.TierBronze}

// glyphBadge 是选图案时每一格里的样子。成色跟着表单里选的变（见 app.css 的 .sb-form:has）。
func glyphBadge(g string) forum.Badge { return forum.Badge{Site: -1, Tier: forum.TierGold, Glyph: g} }

func siteBadgeID(b forum.Badge) string { return "badge-" + itoa(b.Site) }

// siteBadgeSave 是表单存到哪里：新的和改的不一样。
func siteBadgeSave(id int) string {
	if id == 0 {
		return "/admin/badges"
	}
	return siteBadgeURL(id, "")
}

func siteBadgeURL(id int, act string) string {
	u := "/admin/badges/" + itoa(id)
	if act != "" {
		u += "/" + act
	}
	return u
}

// SiteBadgeURL 是后台"勋章"页上选中了那一枚。to 是从谁的主页过来的，换一枚时还留着。
func SiteBadgeURL(id int, to string) string {
	u := "/admin/badges?open=" + itoa(id)
	if to != "" {
		u += "&to=" + url.QueryEscape(to)
	}
	return u
}

// siteBadgeBack 是表单下面的"返回"：改的回到那一枚，新做的回到宝箱。
func siteBadgeBack(b forum.Badge) string {
	if b.Site == 0 {
		return "/admin/badges"
	}
	return SiteBadgeURL(b.Site, "")
}

// Pick 定下选中的是哪一枚，一枚都没有时是 0。
func (d *SiteBadgesData) Pick() {
	has := func(id int) bool {
		return slices.ContainsFunc(d.Items, func(b forum.Badge) bool { return b.Site == id })
	}
	switch {
	case has(d.Open):
	case has(d.At):
		d.Open = d.At
	case len(d.Items) > 0:
		d.Open = d.Items[0].Site
	default:
		d.Open = 0
	}
}

// now 是选中的那一枚。
func (d SiteBadgesData) now() forum.Badge {
	for _, b := range d.Items {
		if b.Site == d.Open {
			return b
		}
	}
	return forum.Badge{}
}

// view 是这一页正在做什么：new 做新的（一枚都没有时也是），edit 改选中的那枚，空的是看宝箱。
func (d SiteBadgesData) view() string {
	switch {
	case len(d.Items) == 0 || d.New:
		return "new"
	case d.Edit:
		return "edit"
	}
	return ""
}

// formID 是表单的 id：新做的是 new-badge，改的和那一枚一样。
func (d SiteBadgesData) formID(b forum.Badge) string {
	if b.Site == 0 {
		return "new-badge"
	}
	return siteBadgeID(b)
}
