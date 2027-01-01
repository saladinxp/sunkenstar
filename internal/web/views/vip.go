package views

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 会员（官方插件，见 forum 包 vip.go）在页面上的样子。

type vipKey struct{}

// VIPLook 是渲染时要知道的：站长给会员起的名字（空的是没起），插件开没开。
type VIPLook struct {
	Name string
	On   bool
	Zone *time.Location // 到期日期按站点时区写
}

// WithVIP 放进 context：名字在很多小地方都要用（版块的小锁、名字旁边的标志），不一个个传。
func WithVIP(ctx context.Context, f func(context.Context) VIPLook) context.Context {
	return context.WithValue(ctx, vipKey{}, f)
}

func vipLook(ctx context.Context) VIPLook {
	if f, ok := ctx.Value(vipKey{}).(func(context.Context) VIPLook); ok {
		return f(ctx)
	}
	return VIPLook{}
}

// VIPName 是会员在这个站叫什么。
func VIPName(ctx context.Context) string {
	if n := vipLook(ctx).Name; n != "" {
		return n
	}
	return i18n.T(ctx, "vip.name")
}

// vipDate 是到哪一天。
func vipDate(ctx context.Context, t time.Time) string {
	return dayText(ctx, t)
}

// VIPUntil 是"到期：哪一天"，或者"一直有效"。
func VIPUntil(ctx context.Context, t, now time.Time) string {
	if forum.VIPForever(t, now) {
		return i18n.T(ctx, "vip.forever")
	}
	return i18n.T(ctx, "vip.until", vipDate(ctx, t))
}

// vipDays 是到期那天离今天几天，按站点时区的日子算，和写出来的日期对得上：今天到期的是 0。
func vipDays(ctx context.Context, t, now time.Time) int {
	z := vipLook(ctx).Zone
	if z == nil {
		z = time.UTC
	}
	day := func(t time.Time) time.Time {
		y, m, d := t.In(z).Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	}
	return int(day(t).Sub(day(now)) / (24 * time.Hour))
}

// vipLeft 是还剩多久：今天就到期的说不到一天。
func vipLeft(ctx context.Context, t, now time.Time) string {
	if forum.VIPForever(t, now) {
		return ""
	}
	if n := vipDays(ctx, t, now); n > 0 {
		return i18n.T(ctx, "vip.left", n)
	}
	return i18n.T(ctx, "vip.left_today")
}

// vipSky 是会员页上那幅夜海画成哪一种（lighthouse.templ）。
type vipSky string

const (
	skyNone vipSky = "none" // 没开通、没登录
	skyOn   vipSky = "on"
	skyLast vipSky = "last" // 今天到期
	skyLong vipSky = "long" // 永久有效
	skyOver vipSky = "over" // 已经到期
)

// lit 说明灯塔亮不亮：现在是会员的亮。
func (k vipSky) lit() bool { return k == skyOn || k == skyLast || k == skyLong }

// ship 是船在哪里。
func (k vipSky) ship() int {
	switch k {
	case skyLast:
		return 470
	case skyOver:
		return 506
	case skyLong:
		return 380
	}
	return 150
}

// route 是船往灯塔去的那条路，不用画的时候是空的。
func (k vipSky) route() string {
	switch k {
	case skyOn:
		return "M158 250Q380 264 586 246"
	case skyLast:
		return "M478 250Q536 256 586 246"
	}
	return ""
}

// nightStars 是天上的星：横、竖、多大。
var nightStars = [][3]float64{
	{60, 40, 1.4}, {130, 84, 1}, {214, 30, 1.2}, {300, 70, 1.6}, {372, 26, 1}, {440, 92, 1.2}, {520, 40, 1.5}, {590, 76, 1}, {700, 44, 1.3},
	{250, 120, .9}, {486, 128, 1}, {90, 130, 1.1}, {180, -30, 1.6}, {330, -54, 1.2}, {470, -26, 1.5}, {620, -60, 1.3}, {264, -110, 1.4}, {540, -120, 1.6},
}

// VIPNoteText 是通知页顶上那条提醒，没有要说的时是空的。app 是哪个外接应用做的（见 forum.VIPNoteApp）。
func VIPNoteText(ctx context.Context, u *ent.User, app string) string {
	if u == nil || u.VipNote == "" {
		return ""
	}
	name, now := VIPName(ctx), time.Now()
	note := u.VipNote
	if app == "" && note == forum.VIPByApp {
		note = forum.VIPGiven // 应用已经删了
	}
	switch note {
	case forum.VIPAppBack:
		switch {
		case app == "":
			return ""
		case !forum.IsVIP(u, now):
			return i18n.T(ctx, "vip.note_back_over", app, name)
		case forum.VIPForever(*u.VipUntil, now):
			return i18n.T(ctx, "vip.note_back_long", app, name)
		}
		return i18n.T(ctx, "vip.note_back", app, name, vipDate(ctx, *u.VipUntil))
	case forum.VIPByApp:
		if forum.IsVIP(u, now) && !forum.VIPForever(*u.VipUntil, now) {
			return i18n.T(ctx, "vip.note_app", app, name, vipDate(ctx, *u.VipUntil))
		}
		note = forum.VIPGiven
		fallthrough
	case forum.VIPGiven, forum.VIPSoon:
		// 说的时候已经到期了的（隔了很久才来看），不再说"快到期"。
		if !forum.IsVIP(u, now) {
			return i18n.T(ctx, "vip.note_ended", name)
		}
		if forum.VIPForever(*u.VipUntil, now) {
			return i18n.T(ctx, "vip.note_given_long", name)
		}
		return i18n.T(ctx, "vip.note_"+note, name, vipDate(ctx, *u.VipUntil))
	case forum.VIPOver, forum.VIPTaken:
		return i18n.T(ctx, "vip.note_"+note, name)
	}
	return ""
}

// ---- 会员版块里的图 ----
//
// 图片的地址（/uploads/年/月/哈希.png）谁拿到都能打开，还会被 CDN 一直存着，在原地址上加检查没有用。
// 所以会员版块（还有指定的人才能看的版块）的页面上不出现原来的地址，换成 /p/{楼层}/img/{记号}：每次打开都查一遍看不看得到那层楼。
// 记号是原地址的哈希，从它推不出原地址。

var (
	// storedPicRe 是论坛自己存的图片的地址：站内的，或者从浏览器里复制来带着域名的。
	storedPicRe = regexp.MustCompile(`(?:https?://[A-Za-z0-9.:\[\]-]+)?(?:/[A-Za-z0-9._~-]+)*/uploads/[0-9]{4}/[0-9]{2}/[0-9a-f]{32}\.(?:jpg|png|gif|webp)`)
	// guardRe 前半段是表情、贴纸：全站共用的，不用换。
	guardRe = regexp.MustCompile(`<img class="(?:emoji|sticker)"[^>]*>|` + storedPicRe.String())
)

// picToken 是图片地址 src 的记号。
func picToken(src string) string {
	sum := sha256.Sum256([]byte(src))
	return hex.EncodeToString(sum[:12])
}

// guarded 表示主题 t 里的图要换地址。不知道它在哪个版块时也换：多查一遍，不会漏。
func guarded(t *ent.Thread) bool {
	return t != nil && (t.Edges.Board == nil || forum.PicsGuarded(t.Edges.Board))
}

// guardBody 把正文 h 里论坛自己存的图换成 post 这层楼要查过才给的地址。
func guardBody(t *ent.Thread, post *ent.Post, h string) string {
	if !guarded(t) || !strings.Contains(h, "/uploads/") {
		return h
	}
	return guardRe.ReplaceAllStringFunc(h, func(m string) string {
		if m[0] == '<' {
			return m
		}
		return "/p/" + strconv.Itoa(post.ID) + "/img/" + picToken(m)
	})
}

// threadPic 是主题 t 的封面、缩略图 src 在页面上的地址。
func threadPic(t *ent.Thread, src string) string {
	if !guarded(t) || storedPicRe.FindString(src) != src || src == "" {
		return src
	}
	return "/t/" + strconv.Itoa(t.ID) + "/img/" + picToken(src)
}

// FindPic 在正文 h 里找记号是 token 的那张图，返回原来的地址，没有时是空的。
func FindPic(h, token string) string {
	for _, m := range guardRe.FindAllString(h, -1) {
		if m[0] != '<' && picToken(m) == token {
			return m
		}
	}
	return ""
}

// FindThreadPic 和 FindPic 一样，找的是主题的封面和缩略图。
func FindThreadPic(t *ent.Thread, token string) string {
	for _, src := range []string{t.VideoCover, t.VideoThumb, t.ImageThumb} {
		if src != "" && picToken(src) == token {
			return src
		}
	}
	return ""
}

// ---- 页面 ----

// VIPGateData 是"会员才能看"那一页。
type VIPGateData struct {
	Board  *ent.Board
	Thread *ent.Thread // 打开的不是主题时是空的
	Now    time.Time
}

// ended 表示他以前是会员，已经到期了。
func (d VIPGateData) ended(u *ent.User) bool {
	return u != nil && u.VipUntil != nil && !forum.IsVIP(u, d.Now)
}

// VIPData 是"会员"页。
type VIPData struct {
	Set    forum.VIPSettings
	Boards []*ent.Board // 会员版块
	Shop   ShopData     // 只有会员那几件；商城没开时是空的
	Now    time.Time
}

// sky 是 u 的会员卡画成哪一种。
func (d VIPData) sky(ctx context.Context, u *ent.User) vipSky {
	switch {
	case u == nil || u.VipUntil == nil:
		return skyNone
	case !forum.IsVIP(u, d.Now):
		return skyOver
	case forum.VIPForever(*u.VipUntil, d.Now):
		return skyLong
	case vipDays(ctx, *u.VipUntil, d.Now) < 1:
		return skyLast
	}
	return skyOn
}

// how 是"查看开通方式"跳到哪里：能用星砂兑换的去那几档，不能的看站长写的说明，都没有时是空的。
func (d VIPData) how() string {
	switch {
	case len(d.Shop.Rows) > 0:
		return "#get"
	case d.Set.About != "":
		return "#about"
	}
	return ""
}

// vipNext 是现在换最便宜的一档，会从哪天算到哪天。
type vipNext struct {
	Renew    bool // 还没到期，往后加
	From, To string
}

// next 没有能换的、一直有效的时是空的。
func (d VIPData) next(ctx context.Context, u *ent.User) *vipNext {
	if len(d.Shop.Rows) == 0 || u != nil && u.VipUntil != nil && forum.VIPForever(*u.VipUntil, d.Now) {
		return nil
	}
	x, from := &vipNext{Renew: forum.IsVIP(u, d.Now)}, d.Now
	if x.Renew {
		from = *u.VipUntil
	}
	to := from.AddDate(0, 0, d.Shop.Rows[0].Days)
	x.From, x.To = vipDate(ctx, from), vipDate(ctx, to)
	if to.Sub(d.Now) < 360*24*time.Hour { // 一年以内的不写年份
		x.From, x.To = x.From[len("2006-"):], x.To[len("2006-"):]
	}
	return x
}

// VIPAdminData 是后台的"会员"。
type VIPAdminData struct {
	On     bool
	Set    forum.VIPSettings
	Users  []*ent.User
	Total  int
	Soon   int // 七天内到期的
	Page   int
	More   bool
	Boards []*ent.Board
	Items  []forum.ShopRow // 商城里能换会员的
	Shop   bool            // 商城开着
	Hosted bool            // 图存在（或者存过）外部图床上，那些图挡不住
	Now    time.Time

	Msg    string
	To     string // 给谁开通，从个人主页点过来时填好
	Days   string
	Errors map[string]string
	Who    int    // 刚动过的那个会员
	WhoMsg string // 写在他那一行上面的话
	SetMsg string // 名字和说明存好了
}

func (d VIPAdminData) nums() []bigNum {
	return []bigNum{{Key: "vip.n_now", N: d.Total}, {Key: "vip.n_soon", N: d.Soon, Bad: true}}
}

// vipChoices 是开通几天能直接点的几样，最后一个是一直有效。
var vipChoices = []int{30, 90, 365, forum.MaxVIPDays}

func vipChoice(ctx context.Context, n int) string {
	switch n {
	case 365:
		return i18n.T(ctx, "vip.days_year")
	case forum.MaxVIPDays:
		return i18n.T(ctx, "vip.forever")
	}
	return i18n.T(ctx, "vip.days_n", n)
}

// vipGive 是一张"开通几天"的表单。
type vipGive struct {
	Pick  int    // 点着的那一样，0 是自己填
	Other string // 自己填的
	Long  bool   // 他已经一直有效了，没什么可加的
	Attrs templ.Attributes
}

// give 是给 u 加天数的表单，u 是空的时是给新的人开通。
func (d VIPAdminData) give(ctx context.Context, u *ent.User) vipGive {
	f, days := vipGive{Pick: vipChoices[0]}, d.Now
	if u != nil {
		days, f.Long = *u.VipUntil, forum.VIPForever(*u.VipUntil, d.Now)
	} else if n, err := strconv.Atoi(d.Days); err != nil || !slices.Contains(vipChoices, n) {
		f.Pick, f.Other = 0, d.Days
	} else {
		f.Pick = n
	}
	f.Attrs = dateAttrs(ctx, days)
	f.Attrs["data-vip-give"] = true
	f.Attrs["data-forever"] = i18n.T(ctx, "vip.days_never")
	f.Attrs["data-long"] = strconv.Itoa(forum.MaxVIPDays)
	f.Attrs["data-until"] = i18n.T(ctx, "vip.days_until")
	if u == nil {
		f.Attrs["data-until"] = i18n.T(ctx, "vip.days_to")
		f.Attrs["data-do"] = i18n.T(ctx, "vip.give_n")
		f.Attrs["data-do-long"] = i18n.T(ctx, "vip.give_do")
	}
	return f
}

// vipWhen 是一个会员那行小字：哪天到期，提醒过他没有。
func vipWhen(ctx context.Context, u *ent.User, now time.Time) string {
	if forum.VIPForever(*u.VipUntil, now) {
		return i18n.T(ctx, "vip.never")
	}
	s := i18n.T(ctx, "vip.ends", NiceDate(ctx, *u.VipUntil))
	if u.VipStage > 0 {
		s = i18n.T(ctx, "vip.warned", s)
	}
	return s
}

func (d VIPAdminData) prev() string { return topupPage(vipAdminURL, d.Page-1, d.Page > 1) }
func (d VIPAdminData) next() string { return topupPage(vipAdminURL, d.Page+1, d.More) }

const vipAdminURL = "/admin/plugins/vip"

func vipGiveURL(name string) string { return vipAdminURL + "?to=" + url.QueryEscape(name) + "#give" }

// viewOptions 是版块"谁能看"能选的：会员插件没开时不列会员，本来就是会员版块的除外。
func viewOptions(ctx context.Context, now string) []string {
	var out []string
	for _, v := range forum.ViewAccesses {
		if string(v) != "vip" || now == "vip" || vipLook(ctx).On {
			out = append(out, string(v))
		}
	}
	return out
}

// viewLabel 是"谁能看"里一个选项写的字。
func viewLabel(ctx context.Context, v string) string {
	if v == "vip" {
		return i18n.T(ctx, "vip.board_opt", VIPName(ctx))
	}
	return i18n.T(ctx, accessKey(v))
}
