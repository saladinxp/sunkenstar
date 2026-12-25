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
	Rows   []forum.TopupRow
	Page   int
	More   bool
	Shop   forum.TopupShop
	Now    time.Time
	Msg    string
	Errors map[string]string
	Form   url.Values // 生成一批没成时填的
	Find   *TopupFound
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

// TopupBatchData 是其中一批。
type TopupBatchData struct {
	Row      forum.TopupRow
	Fresh    []string // 没用过的码
	Used     []forum.TopupUse
	Page     int
	More     bool
	Now      time.Time
	Msg, Err string
}

func (d TopupBatchData) prev() string { return topupPage(topupURL(d.Row.ID), d.Page-1, d.Page > 1) }
func (d TopupBatchData) next() string { return topupPage(topupURL(d.Row.ID), d.Page+1, d.More) }

func topupPage(base string, n int, ok bool) string {
	if !ok {
		return ""
	}
	return base + "?page=" + strconv.Itoa(n)
}

func topupURL(id int) string { return "/admin/plugins/topup/" + strconv.Itoa(id) }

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
