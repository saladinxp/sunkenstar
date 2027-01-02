package views

import (
	"context"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// ---- 竞猜帖 ----

// wagerURL 是竞猜卡提交的地址（下注；后面加 /close、/settle、/void 是封盘、开奖、作废）。
func wagerURL(threadID int) string { return "/t/" + strconv.Itoa(threadID) + "/wager" }

// wagerQuestion 是竞猜卡的标题：写了问题用问题，没写用主题标题。
func wagerQuestion(t *ent.Thread, wv *forum.WagerView) string {
	if wv.Wager.Question != "" {
		return wv.Wager.Question
	}
	return t.Title
}

// wagerTime 是"12月25日 20:00" / "Dec 25, 20:00"（已经是站点时区的时间）。
func wagerTime(ctx context.Context, t time.Time) string {
	if isEN(ctx) {
		return t.Format("Jan 2, 15:04")
	}
	return t.Format("1月2日 15:04")
}

// wagerStatus 是竞猜卡标题下面的状态：还在收注时是封盘时间，之后是已封盘、已开奖、已作废。
func wagerStatus(ctx context.Context, wv *forum.WagerView) string {
	switch {
	case wv.Settled():
		return i18n.T(ctx, "wager.settled")
	case wv.Void():
		return i18n.T(ctx, "wager.void")
	case wv.Taking:
		return i18n.T(ctx, "wager.left", wagerTime(ctx, wv.Closes))
	case wv.Stopped:
		return i18n.T(ctx, "wager.paused")
	}
	return i18n.T(ctx, "wager.closed")
}

// wagerOdds 是一个选项的赔率"×1.80"，没人押时为空。
func wagerOdds(wv *forum.WagerView, o *ent.WagerOption) string {
	if x := wv.Odds(o); x > 0 {
		return strconv.FormatFloat(x, 'f', 2, 64)
	}
	return ""
}

// wagerMine 表示看的人押的是这个选项。
func wagerMine(wv *forum.WagerView, o *ent.WagerOption) bool {
	return wv.Mine != nil && wv.Mine.OptionID == o.ID
}

// wagerWin 表示这个选项是开奖选出来的。
func wagerWin(wv *forum.WagerView, o *ent.WagerOption) bool {
	return wv.Winner != nil && wv.Winner.ID == o.ID
}

// wagerPickable 表示下注时能选这个选项：没押过时都能选，押过以后只能加注同一个。
func wagerPickable(wv *forum.WagerView, o *ent.WagerOption) bool {
	return wv.Mine == nil || wv.Mine.OptionID == o.ID
}

// wagerDefault 是下注框里默认填的数：押过就是 10（加注），没押过也是 10，余额或上限不够时是能押的最多。
func wagerDefault(wv *forum.WagerView) int { return max(min(10, wv.MaxBet), 1) }

// wagerRoom 是不管余额，看的人这个竞猜还能押多少。
func wagerRoom(wv *forum.WagerView) int {
	if wv.Mine == nil {
		return forum.WagerMaxBet
	}
	return forum.WagerMaxBet - wv.Mine.Amount
}

// wagerOptionText 是看的人押的那个选项的文字。
func wagerOptionText(wv *forum.WagerView) string {
	if wv.Mine == nil {
		return ""
	}
	for _, o := range wv.Options {
		if o.ID == wv.Mine.OptionID {
			return o.Text
		}
	}
	return ""
}

// wagerResult 是竞猜卡下面关于看的人自己的那句话：押了什么，开奖以后赢了多少、退回多少。
func wagerResult(ctx context.Context, wv *forum.WagerView) string {
	m := wv.Mine
	switch {
	case m == nil:
		return ""
	case wv.Void() || (wv.Settled() && wv.Winner != nil && wv.Winner.Pool == 0):
		return i18n.T(ctx, "wager.you_refund", m.Payout)
	case wv.Settled() && m.OptionID == wv.Winner.ID:
		return i18n.T(ctx, "wager.you_won", m.Payout)
	case wv.Settled():
		return i18n.T(ctx, "wager.you_lost", m.Amount)
	}
	return i18n.T(ctx, "wager.you_bet", wagerOptionText(wv), m.Amount)
}

// wagerNote 是竞猜卡下面的说明：结果怎么样、为什么不能押、还没登录。没有要说的返回 ""。
func wagerNote(ctx context.Context, wv *forum.WagerView, v Viewer, t *ent.Thread) string {
	switch {
	case wv.Void():
		return i18n.T(ctx, "wager.void_note")
	case wv.Settled() && wv.Winner != nil && wv.Winner.Pool == 0:
		return i18n.T(ctx, "wager.no_winner")
	case wv.Stopped:
		return i18n.T(ctx, "wager.off")
	case !wv.Taking || wv.CanBet:
		return ""
	case v.User == nil:
		return i18n.T(ctx, "wager.login")
	case v.User.ID == t.AuthorID:
		return i18n.T(ctx, "wager.owner_note")
	case v.Muted:
		return i18n.T(ctx, "wager.muted")
	case wv.Mine != nil && wv.Mine.Amount >= forum.WagerMaxBet:
		return i18n.T(ctx, "wager.full")
	case wv.MaxBet == 0:
		return i18n.T(ctx, "wager.poor")
	}
	return i18n.T(ctx, "wager.cant")
}

// wagerErr 表示竞猜那几项有错（发帖页把"加个竞猜"展开）。
func wagerErr(errs map[string]string) bool {
	for k := range errs {
		if strings.HasPrefix(k, "wager") {
			return true
		}
	}
	return false
}
