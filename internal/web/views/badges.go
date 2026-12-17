package views

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 勋章的样子：六边形的珐琅章，成色（铜、银、金）决定颜色，中间是线条小图。没拿到的是灰的虚线框；
// 隐藏勋章没拿到时中间是问号。小图画在 24×24 的格子里，模板里缩放到章面中间。

// medalGlyph 是章面中间的小图：几条线，加上可选的一个数字（签到天数、骰子点数）。
type medalGlyph struct {
	paths []string
	text  string
	die   bool // 二十面骰：数字放在中间的三角面里
}

var medalGlyphs = map[string]medalGlyph{
	forum.BadgePioneer: {paths: []string{"M4.5 17 3.5 8l4.8 3.8L12 5.5l3.7 6.3L20.5 8l-1 9z", "M5.5 20h13"}},
	forum.BadgeFirstThread: {paths: []string{
		"M12 20.5v-8.5", "M12 12c0-3.9 2.9-6.5 7-6.5 0 4-2.9 6.5-7 6.5z", "M12 14.5c-.4-2.9-2.6-4.8-6-4.8 0 3.1 2.3 4.8 6 4.8z", "M7.5 20.5h9",
	}},
	forum.BadgeChatterbox: {paths: []string{
		"M4 4.5h10a1.5 1.5 0 0 1 1.5 1.5v5.5A1.5 1.5 0 0 1 14 13H8.5L5.5 15.5V13H4a1.5 1.5 0 0 1-1.5-1.5V6A1.5 1.5 0 0 1 4 4.5z",
		"M18 9h1.5A1.5 1.5 0 0 1 21 10.5V16a1.5 1.5 0 0 1-1.5 1.5H19v2.5l-3-2.5h-4.5a1.5 1.5 0 0 1-1.5-1.5v-.5",
	}},
	forum.BadgePopular: {paths: []string{"M12 20s-7.5-4.6-7.5-10.2A4.1 4.1 0 0 1 12 7.4a4.1 4.1 0 0 1 7.5 2.4C19.5 15.4 12 20 12 20z"}},
	forum.BadgeHotMaker: {paths: []string{
		"M12 21c-3.8 0-6.5-2.6-6.5-6.2 0-3.4 2.4-5 3.6-8.3.6 1.7 1.6 2.7 2.6 3.1-.2-2.8.9-5.4 3.2-7.1-.1 3.2 1.4 4.9 2.7 6.6 1 1.3 1.9 2.9 1.9 5.2C19.5 18.4 16 21 12 21z",
		"M12 21c-1.6 0-2.8-1.2-2.8-2.8 0-1.9 1.6-2.6 2.3-4.4 1.6 1.3 3.3 2.6 3.3 4.4 0 1.6-1.2 2.8-2.8 2.8z",
	}},
	forum.BadgeSofa: {paths: []string{
		"M5.5 11V8.5a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2V11",
		"M3 13a2 2 0 0 1 4 0v1.5h10V13a2 2 0 0 1 4 0v4a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1z", "M6 18v2", "M18 18v2",
	}},
	forum.BadgeRoundFloor: {paths: []string{"M5 21V8.5L12 4l7 4.5V21", "M5 12.5h14", "M5 16.5h14", "M10.2 21v-2.5h3.6V21", "M3.5 21h17"}},
	forum.BadgeStreak7:    calendarGlyph("7"),
	forum.BadgeStreak30:   calendarGlyph("30"),
	forum.BadgeStreak100:  calendarGlyph("100"),
	forum.BadgePollster:   {paths: []string{"M4.5 13.5h3.5v6H4.5z", "M10.25 5.5h3.5v14h-3.5z", "M16 9.5h3.5v10H16z", "M3 19.5h18"}},
	forum.BadgeLucky: {paths: []string{
		"M3.5 9.5h17v3.5h-17z", "M5 13v7.5h14V13", "M12 9.5v11",
		"M12 9.5C10.6 6 6.5 5.3 6.5 7.8S10 9.5 12 9.5zm0 0c1.4-3.5 5.5-4.2 5.5-1.7S14 9.5 12 9.5z",
	}},
	forum.BadgeCrit:     dieGlyph("20"),
	forum.BadgeFumble:   dieGlyph("1"),
	forum.BadgeNightOwl: {paths: []string{"M19.5 14.5A7.8 7.8 0 0 1 9.5 4.5a7.8 7.8 0 1 0 10 10z", "M16.5 3.5l.7 1.6 1.6.7-1.6.7-.7 1.6-.7-1.6-1.6-.7 1.6-.7z"}},
	forum.BadgeFeatured: {paths: []string{"M7 4h10l4.5 5.5L12 20.5 2.5 9.5z", "M2.5 9.5h19", "M9.5 4 8 9.5l4 11 4-11L14.5 4"}},
	forum.BadgeSalvaged: {paths: []string{
		"M12 3l1.7 3.5 3.8.5-2.8 2.7.7 3.8L12 11.7l-3.4 1.8.7-3.8-2.8-2.7 3.8-.5z",
		"M3 16.5c1.5 0 1.5-1.2 3-1.2s1.5 1.2 3 1.2 1.5-1.2 3-1.2 1.5 1.2 3 1.2 1.5-1.2 3-1.2 1.5 1.2 3 1.2",
		"M5 20.5c1.5 0 1.5-1.2 3-1.2s1.5 1.2 3 1.2 1.5-1.2 3-1.2 1.5 1.2 3 1.2 1.5-1.2 3-1.2",
	}},
}

func calendarGlyph(n string) medalGlyph {
	return medalGlyph{paths: []string{"M4 7a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2z", "M4 10h16", "M8.5 3v4", "M15.5 3v4"}, text: n}
}

// dieGlyph 是二十面骰：外面一圈六边形，中间一个三角面，三角面的角连到六边形的角上。
func dieGlyph(n string) medalGlyph {
	return medalGlyph{paths: []string{
		"M12 2.5l8.2 4.75v9.5L12 21.5l-8.2-4.75v-9.5z", "M12 6.6l5.6 9.4H6.4z",
		"M12 2.5v4.1", "M20.2 16.75 17.6 16", "M3.8 16.75 6.4 16",
	}, text: n, die: true}
}

// secretGlyph 是没拿到的隐藏勋章：一个问号。
var secretGlyph = medalGlyph{paths: []string{"M9.2 9.2a2.9 2.9 0 1 1 4.3 2.5c-.9.5-1.5 1.2-1.5 2.2v.8", "M12 17.8v.2"}}

// medalOf 是章面中间画什么。
func medalOf(b forum.Badge, on bool) medalGlyph {
	if !on && b.Secret {
		return secretGlyph
	}
	if b.Glyph != "" {
		return siteGlyphs[b.Glyph]
	}
	return medalGlyphs[b.Key]
}

// medalTextY 和 medalTextSize 是章面上数字的位置和大小：日历的数字在格子里，骰子的在正中。
func medalTextY(g medalGlyph) string {
	if g.die {
		return "14.6"
	}
	return "18.6"
}

func medalTextSize(g medalGlyph) string {
	switch {
	case g.die:
		return "5"
	case len(g.text) >= 3:
		return "5.6"
	}
	return "7"
}

// medalClass 是章的 class：成色，没拿到时变灰，太小时省掉内圈和数字。
func medalClass(b forum.Badge, size int, on bool) string {
	c := "md md-" + b.Tier.String()
	if !on {
		c += " md-off"
	}
	if size < 24 {
		c += " md-sm"
	}
	return c
}

// badgeName 是勋章的名字，没拿到的隐藏勋章是问号。
func badgeName(ctx context.Context, b forum.Badge, on bool) string {
	if !on && b.Secret {
		return i18n.T(ctx, "badge.secret_name")
	}
	if b.Site > 0 {
		return b.Name
	}
	return i18n.T(ctx, "badge."+b.Key+".name")
}

// badgeDesc 是怎么拿到这枚勋章，没拿到的隐藏勋章不说。
func badgeDesc(ctx context.Context, b forum.Badge, on bool) string {
	if !on && b.Secret {
		return i18n.T(ctx, "badge.secret_desc")
	}
	if b.Site > 0 {
		if b.About == "" {
			return i18n.T(ctx, "badge.site_desc")
		}
		return b.About
	}
	return i18n.T(ctx, "badge."+b.Key+".desc")
}

func tierName(ctx context.Context, t forum.BadgeTier) string {
	return i18n.T(ctx, "badge.tier."+t.String())
}

// badgeTitles 是楼层头部小勋章的提示：名字用"·"连起来。
func badgeTitles(ctx context.Context, bs []forum.Badge) string {
	names := make([]string, len(bs))
	for i, b := range bs {
		names[i] = badgeName(ctx, b, true)
	}
	return strings.Join(names, " · ")
}

func badgesURL(name string) string { return userURL(name) + "?tab=badges" }

// badgeCell 是勋章墙上的一格。
type badgeCell struct {
	forum.Badge
	On     bool
	Earned forum.EarnedBadge
}

// badgeGroup 是勋章墙上的一组。
type badgeGroup struct {
	Key   string
	Cells []badgeCell
	On    int // 这一组拿到了几枚
}

func (d UserData) badgesTab() bool { return d.Tab == "badges" }

// badgeGroups 把全部勋章按组排好，标上拿到没有。
func (d UserData) badgeGroups() []badgeGroup {
	got := make(map[string]forum.EarnedBadge, len(d.Badges))
	for _, e := range d.Badges {
		got[e.Key] = e
	}
	all := append(slices.Clone(d.SiteBadges), forum.Badges...)
	var out []badgeGroup
	for _, g := range forum.BadgeGroups {
		bg := badgeGroup{Key: g}
		for _, b := range all {
			if b.Group != g {
				continue
			}
			e, on := got[b.Key]
			bg.Cells = append(bg.Cells, badgeCell{Badge: b, On: on, Earned: e})
			if on {
				bg.On++
			}
		}
		if len(bg.Cells) > 0 { // 没做过本站的勋章时没有那一组
			out = append(out, bg)
		}
	}
	return out
}

// tierCount 是拿到了几枚这个成色的勋章。
func (d UserData) tierCount(t forum.BadgeTier) int {
	n := 0
	for _, e := range d.Badges {
		if e.Tier == t {
			n++
		}
	}
	return n
}

// stripBadges 是资料卡上的一排勋章：成色高的在前，最多 n 枚。
func (d UserData) stripBadges(n int) []forum.EarnedBadge {
	bs := make([]forum.EarnedBadge, 0, len(d.Badges))
	for _, t := range []forum.BadgeTier{forum.TierGold, forum.TierSilver, forum.TierBronze} {
		for _, e := range d.Badges {
			if e.Tier == t {
				bs = append(bs, e)
			}
		}
	}
	if len(bs) > n {
		bs = bs[:n]
	}
	return bs
}

// StripMax 是资料卡上最多放几枚勋章，多的显示"+N"。
const StripMax = 8

// badgeGoal 是没拿到的勋章的进度：攒到了多少、要多少。不用攒数量的勋章 ok 为 false。
func (d UserData) badgeGoal(c badgeCell) (cur, goal int, ok bool) {
	if c.On || c.Goal == 0 || d.Progress == nil {
		return 0, 0, false
	}
	return min(d.Progress[c.Key], c.Goal), c.Goal, true
}

func holdersText(ctx context.Context, n int) string {
	if n == 0 {
		return i18n.T(ctx, "badge.holders_none")
	}
	return i18n.T(ctx, "badge.holders", n)
}

func badgeAt(ctx context.Context, e forum.EarnedBadge) string {
	return i18n.T(ctx, "badge.earned_on", e.At.Format("2006-01-02"))
}

func progressText(cur, goal int) string { return strconv.Itoa(cur) + " / " + strconv.Itoa(goal) }
