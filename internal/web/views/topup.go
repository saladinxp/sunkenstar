package views

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// bigNum 是后台页头下面的一个大数字，Bad 的不是 0 时用红的写。
type bigNum struct {
	Key string // 文案的键，左边的小图标也按它找，见 numIcons
	N   int
	Bad bool
	Of  string // 数字后面跟着的小字，比如 %
}

// numIcons 是各个数字左边的小图标，加一个数字要在这里配一个（TestNumIcons 查）。
var numIcons = map[string]string{
	"admin.boards":         "M12 4l8 4-8 4-8-4zM4 12l8 4 8-4M4 16l8 4 8-4",
	"admin.threads":        "M5 5h14v11H10l-4 3.5V16H5zM8.5 9h7M8.5 12h4.5",
	"api.n_ok":             "M12 9.5a4.2 4.2 0 1 0 0 5h2v-1.8l1.6 1.8 1.6-1.8 1.6 1.8 2.2-2.5-2-2.5zM8 12v.1",
	"api.n_old":            "M4.5 7h15M9.5 7V4.8h5V7M6.5 7l.9 12.2h9.2L17.5 7",
	"api.n_soon":           "M12 20a8 8 0 1 0 0-16 8 8 0 0 0 0 16zM12 7.5V12l3 2",
	"hook.n_bad":           "M12 4.5L20.5 19h-17zM12 10v4.5M12 17v.3",
	"hook.n_on":            "M10 14a4 4 0 0 0 6 .4l2.5-2.5a4 4 0 0 0-5.7-5.7L11.5 7.5M14 10a4 4 0 0 0-6-.4l-2.5 2.5a4 4 0 0 0 5.7 5.7l1.3-1.3",
	"hook.n_sent":          "M4.5 11.5L20 4.5l-6.5 15-2.5-6z",
	"log.n_sets":           "M4 7h9M17 7h3M4 17h3M11 17h9M15 9.2a2.2 2.2 0 1 0 0-4.4 2.2 2.2 0 0 0 0 4.4zM9 19.2a2.2 2.2 0 1 0 0-4.4 2.2 2.2 0 0 0 0 4.4z",
	"log.n_today":          "M12 20a8 8 0 1 0 0-16 8 8 0 0 0 0 16zM12 7.5V12l3 2",
	"log.n_week":           "M5 6.5h14V19H5zM5 10.5h14M8.5 4v4M15.5 4v4",
	"members.n_all":        "M9 11a3.3 3.3 0 1 0 0-6.6A3.3 3.3 0 0 0 9 11zM3.2 19c.5-3.2 2.8-5 5.8-5s5.3 1.8 5.8 5M15.5 5a3 3 0 0 1 0 5.7M17.5 14.3c1.9.7 3 2.3 3.3 4.7",
	"members.n_restricted": "M12 20a8 8 0 1 0 0-16 8 8 0 0 0 0 16zM6.5 6.5l11 11",
	"members.n_week":       "M10 11a3.3 3.3 0 1 0 0-6.6A3.3 3.3 0 0 0 10 11zM4.2 19c.5-3.2 2.8-5 5.8-5 1.5 0 2.9.5 3.9 1.3M18 13.5v6M15 16.5h6",
	"note.seen_n":          "M3.5 12S6.5 6.5 12 6.5 20.5 12 20.5 12 17.5 17.5 12 17.5 3.5 12 3.5 12zM12 14.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5z",
	"note.sent_n":          "M6.5 16.5V11a5.5 5.5 0 0 1 11 0v5.5l1.5 1.5H5zM10 20.5h4",
	"shop.n_on":            "M5.5 8.5h13L19.5 20h-15zM9 8.5V7a3 3 0 0 1 6 0v1.5",
	"shop.n_sold":          "M4.5 9.5h15v4h-15zM6 13.5h12V20H6zM12 9.5V20M12 9.5S8.5 9 8.5 6.8 11.5 5 12 9.5c.5-4.5 3.5-4.7 3.5-2.7S12 9.5 12 9.5",
	"shop.n_wait":          "M12 20a8 8 0 1 0 0-16 8 8 0 0 0 0 16zM12 7.5V12l3 2",
	"signin.n_on":          "M14 4h5v16h-5M4 12h11M11 8l4 4-4 4",
	"signin.n_only":        "M6 11h12v9H6zM8.5 11V8a3.5 3.5 0 0 1 7 0v3",
	"signin.n_users":       "M9 11a3.3 3.3 0 1 0 0-6.6A3.3 3.3 0 0 0 9 11zM3.2 19c.5-3.2 2.8-5 5.8-5s5.3 1.8 5.8 5M15.5 5a3 3 0 0 1 0 5.7M17.5 14.3c1.9.7 3 2.3 3.3 4.7",
	"topup.n_coins":        "M12 4c.8 5 2.2 7 8 8-5.8 1-7.2 3-8 8-.8-5-2.2-7-8-8 5.8-1 7.2-3 8-8z",
	"topup.n_left":         "M4.5 8h15v3a1.5 1.5 0 0 0 0 3v3h-15v-3a1.5 1.5 0 0 0 0-3zM13.5 8v9",
	"topup.n_used":         "M5 12.5l4.5 4.5L19 7.5",
	"vip.n_now":            "M4.5 8l3.7 3.3L12 6l3.8 5.3L19.5 8l-1.3 9.5H5.8z",
	"vip.n_soon":           "M12 20a8 8 0 1 0 0-16 8 8 0 0 0 0 16zM12 7.5V12l3 2",
	"welcome.replied_n":    "M9 7l-5 5 5 5M4 12h10a6 6 0 0 1 6 6",
	"welcome.sent_n":       "M4 6h16v12H4zM4 7l8 6 8-6",
}

// TopupBox 是钱包页上"充值"那一块。
type TopupBox struct {
	Shop   forum.TopupShop
	Verify bool   // 还没验证邮箱，不能充
	Msg    string // 刚充好
	Err    string // 没充成的原因
	Code   string // 没充成时填的
}

// TopupAdminData 是后台"星砂充值"。
type TopupAdminData struct {
	On     bool
	Sum    forum.TopupSum
	Rows   []forum.TopupRow
	Page   int
	More   bool
	Shop   forum.TopupShop
	Now    time.Time
	Msg    string
	Errors map[string]string
	Form   url.Values // 生成一批没成时填的
	Find   *TopupFound

	At           int             // 刚动过的那一批
	AtMsg, AtErr string          // 写在它上面的话
	Open         *TopupBatchData // 点开着的一批
	ShopMsg      string          // "去哪买"存好了
}

func (d TopupAdminData) findCode() string {
	if d.Find == nil {
		return ""
	}
	return d.Find.Code
}

// TopupFound 是查一个码的结果，Use 是空的就是没有这个码。
type TopupFound struct {
	Code  string
	Use   *forum.TopupUse
	Batch *forum.TopupRow
}

func (d TopupAdminData) typed(name, def string) string {
	if d.Form == nil {
		return def
	}
	return d.Form.Get(name)
}

func (d TopupAdminData) prev() string { return topupPage("/admin/plugins/topup", d.Page-1, d.Page > 1) }
func (d TopupAdminData) next() string { return topupPage("/admin/plugins/topup", d.Page+1, d.More) }

// TopupBatchData 是点开的一批里面的。
type TopupBatchData struct {
	Row   forum.TopupRow
	Fresh []string // 没用过的码
	Used  []forum.TopupUse
	Page  int // 用过的第几页
	More  bool
}

func (d TopupBatchData) prev() string { return d.usedPage(d.Page-1, d.Page > 1) }
func (d TopupBatchData) next() string { return d.usedPage(d.Page+1, d.More) }

func (d TopupBatchData) usedPage(n int, ok bool) string {
	if !ok {
		return ""
	}
	return TopupAt(d.Row.ID, "used", strconv.Itoa(n))
}

// TopupAt 是列表里点开着第 id 批的地址，在第几页由服务器去找。
func TopupAt(id int, more ...string) string {
	q := url.Values{"at": {strconv.Itoa(id)}}
	for i := 0; i+1 < len(more); i += 2 {
		q.Set(more[i], more[i+1])
	}
	return "/admin/plugins/topup?" + q.Encode() + "#" + topupDOM(id)
}

func topupPage(base string, n int, ok bool) string {
	if !ok {
		return ""
	}
	return base + "?page=" + strconv.Itoa(n)
}

func topupURL(id int) string { return "/admin/plugins/topup/" + strconv.Itoa(id) }

func topupDOM(id int) string { return "batch-" + strconv.Itoa(id) }

// topupName 是一批叫什么：填了备注用备注，没填写面值和几个。
func topupName(ctx context.Context, r forum.TopupRow) string {
	if r.Name != "" {
		return r.Name
	}
	return i18n.T(ctx, "topup.batch", strconv.Itoa(r.Amount), r.Count)
}

func topupNums(t forum.TopupSum) []bigNum {
	return []bigNum{{Key: "topup.n_left", N: t.Left}, {Key: "topup.n_used", N: t.Used}, {Key: "topup.n_coins", N: t.Coins}}
}

// topupGoes 是"去哪买"的地址怎么写：外面的只写域名。
func topupGoes(t forum.TopupShop) string {
	if u, err := url.Parse(t.URL); err == nil && u.Host != "" {
		return u.Host
	}
	return t.URL
}

// topupLife 是券右上角那几个字：停用了、过期了、用完了，还有几天，或者一直有效。
func topupLife(ctx context.Context, r forum.TopupRow, now time.Time) string {
	if st := topupState(r, now); st != "" {
		return i18n.T(ctx, "topup.state."+st)
	}
	if r.ExpiresAt == nil {
		return i18n.T(ctx, "topup.forever")
	}
	if n := vipDays(ctx, *r.ExpiresAt, now); n > 0 {
		return i18n.T(ctx, "topup.days_left", n)
	}
	return i18n.T(ctx, "vip.left_today")
}

// topupState 是一批现在怎么样："off" 停用了，"expired" 过期了，"out" 用完了，空的是还能用。
func topupState(r forum.TopupRow, now time.Time) string {
	switch {
	case r.Left() == 0:
		return "out"
	case r.Off:
		return "off"
	case r.ExpiresAt != nil && !now.Before(*r.ExpiresAt):
		return "expired"
	}
	return ""
}

// topupFacts 是一批的那行小字：谁什么时候生成的，什么时候过期。
func topupFacts(ctx context.Context, r forum.TopupRow) string {
	var out []string
	if r.By != nil {
		out = append(out, userName(ctx, r.By))
	}
	out = append(out, i18n.T(ctx, "topup.made_at", bakTime(ctx, r.CreatedAt)))
	if r.ExpiresAt != nil {
		out = append(out, i18n.T(ctx, "topup.until", bakTime(ctx, *r.ExpiresAt)))
	}
	return strings.Join(out, " · ")
}
