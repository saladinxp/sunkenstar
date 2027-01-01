package views

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/shopitem"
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
	case vipEnough(u, r):
		return i18n.T(ctx, "vip.forever")
	case r.PerUser > 0 && d.Owned[r.ID] >= r.PerUser:
		return i18n.T(ctx, "shop.enough")
	case forum.UserLevel(u).N < r.MinLevel:
		return i18n.T(ctx, "shop.level", r.MinLevel)
	case u.Coins < r.Price:
		return i18n.T(ctx, "shop.short", r.Price-u.Coins)
	}
	return ""
}

// vipEnough 表示这一件是开通会员的，而他的会员一直有效，不用再换。
func vipEnough(u *ent.User, r forum.ShopRow) bool {
	now := time.Now()
	return string(r.Kind) == forum.ShopVIP && forum.IsVIP(u, now) && forum.VIPForever(*u.VipUntil, now)
}

// canBuy 表示他现在就能换这一件。
func (d ShopData) canBuy(ctx context.Context, u *ent.User, r forum.ShopRow) bool {
	return u != nil && d.Reason == "" && d.shopLock(ctx, u, r) == ""
}

// short 是只差星砂时还差多少，别的原因换不了的是 0。
func (d ShopData) short(u *ent.User, r forum.ShopRow) int {
	if u == nil || r.Lost || r.Left == 0 || d.Have[r.ID] || vipEnough(u, r) || r.PerUser > 0 && d.Owned[r.ID] >= r.PerUser || forum.UserLevel(u).N < r.MinLevel {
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
	if x := propFact(ctx, r); x != "" {
		out = append(out, x)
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

// propFact 是用在帖子上的道具最要紧的一样：一天一次、亮几天。别的商品是空的。
func propFact(ctx context.Context, r forum.ShopRow) string {
	switch string(r.Kind) {
	case forum.ShopBump:
		return i18n.T(ctx, "prop.fact_bump")
	case forum.ShopTint:
		return i18n.T(ctx, "prop.fact_tint", r.Days)
	}
	return ""
}

// ShopOrdersData 是"我换过的"和后台的订单。
type ShopOrdersData struct {
	On   bool // 商城开着，只有后台用
	Rows []*ent.ShopOrder
	Page int
	More bool
	At   int // 刚换到、刚处理的是哪一单
	Msg  string
	Err  string // 没处理成的原因
	Text string // 没处理成时填的回复

	All   bool            // 后台：看全部，不然只看等处理的
	Items []forum.ShopRow // 后台：全部商品，页头下面的数字用
}

// shopNums 是后台页头下面的三个数：上架的、等着处理的、一共换走的。
func shopNums(rows []forum.ShopRow, waiting int) []bigNum {
	on, sold := 0, 0
	for _, r := range rows {
		if !r.Off {
			on++
		}
		sold += r.Sold
	}
	return []bigNum{{Key: "shop.n_on", N: on}, {Key: "shop.n_wait", N: waiting, Bad: true}, {Key: "shop.n_sold", N: sold}}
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
	Upload  bool            // 能传图
	MaxMB   int

	Errors map[string]string
	PicErr string // 图没收下的原因（翻好的文字）
	Cut    bool   // 图太大，后面填的没收到，In 不能用
}

// 图怎么放，表单里 pic 的三种。
const (
	ShopPicNone = "none" // 自带的图案
	ShopPicIcon = "icon" // 自己的图放中间
	ShopPicFull = "full" // 自己的图铺满上半块
)

func shopPicOf(r forum.ShopRow) string {
	switch {
	case r.Image == "":
		return ShopPicNone
	case r.ImageFull:
		return ShopPicFull
	}
	return ShopPicIcon
}

// shopArtClass 是放图的那一块：每种东西底色不一样，图铺满时不画底纹。
func shopArtClass(r forum.ShopRow) string {
	c := "sh-art sh-" + string(r.Kind)
	if shopPicOf(r) == ShopPicFull {
		c += " sh-full"
	}
	return c
}

// shopLooks 是要画的几种样子：上架新的时还没定是哪一种，每一种都画上，选了哪种显示哪种（app.css 的 .sh-only-…）。
func shopLooks(r forum.ShopRow, fresh bool) []forum.ShopRow {
	if !fresh {
		return []forum.ShopRow{r}
	}
	out := make([]forum.ShopRow, len(forum.ShopKinds))
	for i, k := range forum.ShopKinds {
		it := *r.ShopItem
		it.Kind = shopitem.Kind(k)
		out[i] = r
		out[i].ShopItem = &it
	}
	return out
}

func shopOnly(r forum.ShopRow, fresh bool) string {
	if fresh {
		return " sh-only-" + string(r.Kind)
	}
	return ""
}

// shopSeenClass 是"商城里看到的"那块图：自带的图案和自己的图都在里面，sh-mine 时显示自己的。
func shopSeenClass(r forum.ShopRow, fresh bool) string {
	c := shopArtClass(r) + shopOnly(r, fresh)
	if r.Image != "" {
		c += " sh-mine"
	}
	return c
}

// shopOptClass 是选图时一格里的样子，how 是这一格的放法。
func shopOptClass(r forum.ShopRow, how string, fresh bool) string {
	c := "sh-art sh-" + string(r.Kind) + shopOnly(r, fresh)
	if how == ShopPicFull {
		c += " sh-full"
	}
	return c
}

// seen 把表单里的 in 变成商城里的一件，好画"商城里看到的"。
func (d ShopAdminData) seen(in forum.ShopInput, r *forum.ShopRow) forum.ShopRow {
	out := forum.ShopRow{Left: in.Stock, ShopItem: &ent.ShopItem{
		Kind: shopitem.Kind(in.Kind), Name: in.Name, About: in.About, Days: in.Days, Price: in.Price,
		PerUser: in.PerUser, MinLevel: in.MinLevel, Image: in.Image, ImageFull: in.ImageFull,
	}}
	if in.Kind == forum.ShopCodes {
		out.Left = -1
		if r != nil {
			out.Left = r.Left
		}
	}
	for i, b := range d.Badges {
		if b.Site == in.Badge || i == 0 && in.Badge == 0 {
			out.Emblem = b
		}
	}
	return out
}

// shopFormAttrs 是给脚本用的几句话，填着数字时"商城里看到的"跟着变。
func shopFormAttrs(ctx context.Context, r forum.ShopRow) templ.Attributes {
	return templ.Attributes{
		"data-kind": string(r.Kind), "data-pic": shopPicOf(r), "data-codes": strconv.Itoa(r.Left),
		"data-days": i18n.T(ctx, "vip.adds"), "data-left": i18n.T(ctx, "shop.left"),
		"data-per": i18n.T(ctx, "shop.per_user"), "data-level": i18n.T(ctx, "shop.min_level"),
		"data-lasts": i18n.T(ctx, "prop.fact_tint"), "data-daily": i18n.T(ctx, "prop.fact_bump"),
	}
}

func (d ShopAdminData) bad(id int) bool { return d.At == id && (len(d.Errors) > 0 || d.PicErr != "") }

// wrong 是没存上时表单最上面说的那句：哪几样填得不对。图的事写在选图那里，就在它下面。
func (d ShopAdminData) wrong(ctx context.Context, id int) string {
	if !d.bad(id) {
		return ""
	}
	var out []string
	for _, k := range []string{"kind", "image", "name", "about", "badge", "codes", "ask", "days", "price", "stock", "per_user", "min_level"} {
		if x := errText(ctx, d.Errors, k); x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return strings.Join(out, " ")
}

func (d ShopAdminData) errAt(ctx context.Context, id int, field string) string {
	if d.At != id {
		return ""
	}
	return errText(ctx, d.Errors, field)
}

// form 是表单里显示的：没存上时是刚填的，不然是存着的。
func (d ShopAdminData) form(r *forum.ShopRow) forum.ShopInput {
	switch {
	case d.bad(shopID(r)) && !d.Cut:
		return d.In
	case r == nil:
		return forum.ShopInput{Kind: forum.ShopKinds[0], Stock: -1, Days: 30}
	}
	return forum.ShopInput{
		Kind: string(r.Kind), Name: r.Name, About: r.About, Ask: r.Ask, Badge: r.ShopItem.Badge,
		Days: r.Days, Price: r.Price, Stock: r.Stock, PerUser: r.PerUser, MinLevel: r.MinLevel,
		Image: r.Image, ImageFull: r.ImageFull,
	}
}

// has 表示这种已经上架了一件，不能再来一件（只有道具这样）。
func (d ShopAdminData) has(kind string) bool {
	return forum.IsProp(kind) && slices.ContainsFunc(d.Rows, func(r forum.ShopRow) bool { return string(r.Kind) == kind })
}

// shopPreset 是选中这一种时替站长填上的名字、说明、价钱和几天，填过的不动（app.js）。
func shopPreset(ctx context.Context, kind string) templ.Attributes {
	switch kind {
	case forum.ShopBump:
		return templ.Attributes{"data-name": i18n.T(ctx, "prop.bump_name"), "data-about": i18n.T(ctx, "prop.bump_about"), "data-price": "20"}
	case forum.ShopTint:
		return templ.Attributes{"data-name": i18n.T(ctx, "prop.tint_name"), "data-about": i18n.T(ctx, "prop.tint_about"), "data-price": "30", "data-days": "3"}
	}
	return nil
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

// shopKindTags 是后台一行里的小标签：哪一种、还剩几件。
func shopKindTags(ctx context.Context, r forum.ShopRow) []string {
	kind := i18n.T(ctx, "shop.kind."+string(r.Kind))
	if string(r.Kind) == forum.ShopVIP {
		kind += " " + i18n.T(ctx, "vip.adds", r.Days)
	}
	out := []string{kind}
	if x := propFact(ctx, r); x != "" {
		out = append(out, x)
	}
	switch {
	case forum.IsProp(string(r.Kind)):
	case r.Left < 0:
		out = append(out, i18n.T(ctx, "shop.no_limit"))
	case r.Left > 0:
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

// shopBroken 是现在谁都换不了的原因，换得了时为空。
func shopBroken(ctx context.Context, r forum.ShopRow) string {
	switch {
	case r.Lost:
		return i18n.T(ctx, "shop.lost")
	case r.Asleep:
		return i18n.T(ctx, "vip.shop_asleep")
	case r.Left == 0:
		return i18n.T(ctx, "shop.gone")
	}
	return ""
}

// shopOrderRow 是订单上那一件，画小图用：东西删了、换了图的按现在的来，删了就用自带的图案。
func shopOrderRow(o *ent.ShopOrder) forum.ShopRow {
	it := &ent.ShopItem{Kind: shopitem.Kind(o.Kind)}
	if x := o.Edges.Item; x != nil {
		it.Image, it.ImageFull = x.Image, x.ImageFull
	}
	return forum.ShopRow{ShopItem: it}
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
