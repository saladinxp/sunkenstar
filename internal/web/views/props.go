package views

import (
	"context"
	"time"

	"github.com/a-h/templ"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// PropsData 是帖子页上"用道具"那一块，只有楼主自己有（见 forum/props.go）。
type PropsData struct {
	forum.Props
	Key  string // 每次打开页面一个，连点两下只算一次
	At   string // 没用成的是哪一样
	Err  string // 没用成的原因
	Pick string // 选的颜色
	Done string // 刚用好时说的话
}

// canProp 表示标题旁边有"用道具"。
func (d ThreadData) canProp() bool {
	v := d.Viewer
	return d.Props.Any() && v.User != nil && !v.Muted && v.Denied == nil
}

// tintClass 是标题上了颜色时的类名，没有时是空的。
func tintClass(t *ent.Thread) string {
	if c := forum.TintOf(t, time.Now()); c != "" {
		return "tt tt-" + c
	}
	return ""
}

func tintAttrs(t *ent.Thread) templ.Attributes {
	if c := tintClass(t); c != "" {
		return templ.Attributes{"class": c}
	}
	return nil
}

// pick 是一开始选着的颜色：刚选的、现在亮着的，都没有就是深海。
func (d ThreadData) pick() string {
	if d.Props.Pick != "" {
		return d.Props.Pick
	}
	if c := forum.TintOf(d.Thread, time.Now()); c != "" {
		return c
	}
	return "blue"
}

// propRule 是名字下面那句：一天一次、亮几天。
func (d ThreadData) propRule(ctx context.Context, it *ent.ShopItem) string {
	switch {
	case string(it.Kind) == forum.ShopBump:
		return i18n.T(ctx, "prop.bump_rule")
	case tintClass(d.Thread) != "":
		return i18n.T(ctx, "prop.tint_more", NiceDate(ctx, *d.Thread.TintUntil), it.Days)
	}
	return i18n.T(ctx, "prop.tint_rule", it.Days)
}

// propLock 是这一样现在用不了的原因，用得了时为空。星砂不够的另外说（propShort）。
func (d ThreadData) propLock(ctx context.Context, it *ent.ShopItem) string {
	bump := string(it.Kind) == forum.ShopBump
	switch {
	case bump && d.Thread.Pinned:
		return i18n.T(ctx, "prop.pinned")
	case bump && d.Props.BumpedToday:
		return i18n.T(ctx, "prop.today")
	case bump && d.Props.BumpsLeft == 0:
		return i18n.T(ctx, "prop.limit", forum.BumpPerDay)
	case forum.UserLevel(d.Viewer.User).N < it.MinLevel:
		return i18n.T(ctx, "shop.level", it.MinLevel)
	}
	return ""
}

func (d ThreadData) propShort(it *ent.ShopItem) int {
	return max(it.Price-d.Viewer.User.Coins, 0)
}
