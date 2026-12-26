package views

import (
	"cmp"
	"context"
	"strconv"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/shoporder"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// PluginsData 是后台的"官方插件"页。
type PluginsData struct {
	Rows []PluginRow
	At   string // 刚动过的是哪一个
	Msg  string
}

// PluginRow 是一个官方插件。
type PluginRow struct {
	Key  string
	On   bool
	URL  string // 它自己的设置页，没有就空着
	Todo string // 有事等着处理时说一声（翻好的文字）
}

// ShopData 是大家看的商城。
type ShopData struct {
	Rows  []forum.ShopRow
	Owned map[int]int // 每一件换过几回
	Have  map[int]bool
	Key   string // 每次打开页面一个，连点两下"确定"只算一次

	At     int // 没换成的是哪一件
	Err    string
	Input  string
	Reason string // 现在都换不了的原因（邮箱没验证）
	Here   string // 这几张卡放在哪一页，登录以后回来；空的是商城
}

func (d ShopData) here() string { return cmp.Or(d.Here, "/shop") }

// shopLock 是这一件他现在换不了的原因（翻好的文字），换得了时为空。
func (d ShopData) shopLock(ctx context.Context, u *ent.User, r forum.ShopRow) string {
	switch {
	case r.Lost || r.Left == 0:
		return i18n.T(ctx, "shop.gone")
	case u == nil:
		return ""
	case d.Have[r.ID]:
		return i18n.T(ctx, "frame.owned")
	case r.PerUser > 0 && d.Owned[r.ID] >= r.PerUser:
		return i18n.T(ctx, "shop.enough")
	case forum.UserLevel(u).N < r.MinLevel:
		return i18n.T(ctx, "shop.level", r.MinLevel)
	case u.Coins < r.Price:
		return i18n.T(ctx, "shop.short", r.Price-u.Coins)
	}
	return ""
}

// canBuy 表示他现在就能换这一件。
func (d ShopData) canBuy(ctx context.Context, u *ent.User, r forum.ShopRow) bool {
	return u != nil && d.Reason == "" && d.shopLock(ctx, u, r) == ""
}

// short 是只差星砂时还差多少，别的原因换不了的是 0。
func (d ShopData) short(u *ent.User, r forum.ShopRow) int {
	if u == nil || r.Lost || r.Left == 0 || d.Have[r.ID] || r.PerUser > 0 && d.Owned[r.ID] >= r.PerUser || forum.UserLevel(u).N < r.MinLevel {
		return 0
	}
	return max(r.Price-u.Coins, 0)
}

// shopGet 是那个按钮上写的：要花星砂的是"换"，免费的是"领"。
func shopGet(ctx context.Context, r forum.ShopRow) string {
	if r.Price > 0 {
		return i18n.T(ctx, "shop.get")
	}
	return i18n.T(ctx, "shop.take")
}

// shopFacts 是图角上和名字下面的小字：开通几天、还剩几件、每人几件、几级才能换。最要紧的在前。
func shopFacts(ctx context.Context, r forum.ShopRow) []string {
	var out []string
	if string(r.Kind) == forum.ShopVIP {
		out = append(out, i18n.T(ctx, "vip.adds", r.Days))
	}
	if r.Left > 0 {
		out = append(out, i18n.T(ctx, "shop.left", r.Left))
	}
	if r.PerUser > 0 && string(r.Kind) != forum.ShopBadge {
		out = append(out, i18n.T(ctx, "shop.per_user", r.PerUser))
	}
	if r.MinLevel > 0 {
		out = append(out, i18n.T(ctx, "shop.min_level", r.MinLevel))
	}
	return out
}

// ShopOrdersData 是"我换过的"和后台的订单。
type ShopOrdersData struct {
	Rows []*ent.ShopOrder
	Page int
	More bool
	At   int // 刚换到、刚处理的是哪一单
	Msg  string
	Err  string // 没处理成的原因
	Text string // 没处理成时填的回复

	All bool // 后台：看全部，不然只看等处理的
}

func shopOrderDOM(id int) string { return "o" + strconv.Itoa(id) }

func shopStatus(ctx context.Context, o *ent.ShopOrder) string {
	return i18n.T(ctx, "shop.status."+string(o.Status))
}

func shopWaits(o *ent.ShopOrder) bool    { return o.Status == shoporder.StatusWait }
func shopRefunded(o *ent.ShopOrder) bool { return o.Status == shoporder.StatusRefunded }

// intro 是后台订单页顶上那句，只有"等处理"那一页要说。
func (d ShopOrdersData) intro(ctx context.Context) string {
	if d.All {
		return ""
	}
	return i18n.T(ctx, "shop.orders_intro")
}

// pageURL 是 base 的第几页，q 是别的参数。
func (d ShopOrdersData) prev(base string) string {
	if d.Page <= 1 {
		return ""
	}
	return d.pageURL(base, d.Page-1)
}

func (d ShopOrdersData) next(base string) string {
	if !d.More {
		return ""
	}
	return d.pageURL(base, max(d.Page, 1)+1)
}

func (d ShopOrdersData) pageURL(base string, n int) string {
	u := base + "?page=" + strconv.Itoa(n)
	if d.All {
		u += "&all=1"
	}
	return u
}

// ShopAdminData 是后台的商城页。
type ShopAdminData struct {
	On     bool
	Rows   []forum.ShopRow
	Badges []forum.Badge // 能上架的勋章

	Waiting int
	At      int // 说的是哪一件，0 是新的那件
	Msg     string
	In      forum.ShopInput // 没存上时填的

	Errors map[string]string
}

func (d ShopAdminData) bad(id int) bool { return d.At == id && len(d.Errors) > 0 }

func (d ShopAdminData) errAt(ctx context.Context, id int, field string) string {
	if d.At != id {
		return ""
	}
	return errText(ctx, d.Errors, field)
}

// form 是表单里显示的：没存上时是刚填的，不然是存着的。
func (d ShopAdminData) form(r *forum.ShopRow) forum.ShopInput {
	switch {
	case d.bad(shopID(r)):
		return d.In
	case r == nil:
		return forum.ShopInput{Kind: forum.ShopKinds[0], Stock: -1, Days: 30}
	}
	return forum.ShopInput{
		Kind: string(r.Kind), Name: r.Name, About: r.About, Ask: r.Ask, Badge: r.ShopItem.Badge,
		Days: r.Days, Price: r.Price, Stock: r.Stock, PerUser: r.PerUser, MinLevel: r.MinLevel,
	}
}

func shopID(r *forum.ShopRow) int {
	if r == nil {
		return 0
	}
	return r.ID
}

func shopDOM(id int) string {
	if id == 0 {
		return "item-new"
	}
	return "item-" + strconv.Itoa(id)
}

func shopPost(id int, do string) string {
	u := "/admin/plugins/shop/items"
	if id > 0 {
		u += "/" + strconv.Itoa(id)
	}
	if do != "" {
		u += "/" + do
	}
	return u
}

// numOr 是数字框里显示的：0（库存是 -1）表示不限，框里空着。
func numOr(n, none int) string {
	if n == none {
		return ""
	}
	return strconv.Itoa(n)
}

// shopAdminFacts 是后台卡片上那行小字。
func shopAdminFacts(ctx context.Context, r forum.ShopRow) string {
	left := i18n.T(ctx, "shop.left", r.Left)
	switch {
	case r.Lost:
		left = i18n.T(ctx, "shop.lost")
	case r.Asleep:
		left = i18n.T(ctx, "vip.shop_asleep")
	case r.Left < 0:
		left = i18n.T(ctx, "shop.no_limit")
	case r.Left == 0:
		left = i18n.T(ctx, "shop.gone")
	}
	kind := i18n.T(ctx, "shop.kind."+string(r.Kind))
	if string(r.Kind) == forum.ShopVIP {
		kind += " · " + i18n.T(ctx, "vip.adds", r.Days)
	}
	return kind + " · " + i18n.T(ctx, "shop.price_n", r.Price) + " · " + left + " · " + i18n.T(ctx, "shop.sold", r.Sold)
}

// typed 是没换成时填的那段话，再显示一次免得重打。
func (d ShopData) typed(id int) string {
	if d.At == id {
		return d.Input
	}
	return ""
}

func shopCodesLabel(r *forum.ShopRow) string {
	if r == nil {
		return "shop.codes"
	}
	return "shop.codes_more"
}

func (d ShopOrdersData) typed(id int) string {
	if d.At == id {
		return d.Text
	}
	return ""
}
