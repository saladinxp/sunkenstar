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

// bigNum 是后台横幅上的一个大数字，Bad 的不是 0 时用红的写。
type bigNum struct {
	Key string // 文案的键
	N   int
	Bad bool
	Of  string // 数字后面跟着的小字，比如 %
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
	out = append(out, i18n.T(ctx, "topup.made_at", bakTime(r.CreatedAt)))
	if r.ExpiresAt != nil {
		out = append(out, i18n.T(ctx, "topup.until", bakTime(*r.ExpiresAt)))
	}
	return strings.Join(out, " · ")
}
