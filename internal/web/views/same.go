package views

import (
	"context"
	"net/url"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 是不是同一个人（见 forum 包 same.go）的几处：用户自己查、版主查、帖子里的标和提醒。

// SameData 是查的页面，用户的和版主的共用。
type SameData struct {
	A, B         string // 输入框里的名字
	UserA, UserB *ent.User
	Errors       map[string]string

	Answer *forum.SameAnswer // 用户查出来的
	Left   int               // 今天还能查几次

	Proof *forum.SameEvidence // 版主看到的证据
	Alone bool                // 版主只填了一个名字：列出很像他的号
	Mates []forum.Mate
	Set   forum.SameSet
	Saved bool
}

func (d SameData) err(ctx context.Context, field string) string { return errText(ctx, d.Errors, field) }

// sameURL 是用户查 a 和 b 的地址，b 可以空着。
func sameURL(a, b string) string { return "/same?" + sameQuery(a, b) }

// sameModURL 是版主查的地址。
func sameModURL(a, b string) string { return "/admin/same?" + sameQuery(a, b) }

// sameAskURL 是主页和私信里"查查 TA"去的地方：版主去看得到证据的那一页，次数不限。
func sameAskURL(me *ent.User, name string) string {
	if forum.CanModerate(me) {
		return sameModURL(name, "")
	}
	return sameURL(name, "")
}

func sameQuery(a, b string) string {
	q := url.Values{"a": {a}}
	put(q, "b", b)
	return q.Encode()
}

// sameSay 是一个结果：大字、说明和底色。
type sameSay struct{ Title, Text, Class string }

// answerSay 是给用户看的结果。
func answerSay(ctx context.Context, a *forum.SameAnswer) sameSay {
	t := func(key string) string { return i18n.T(ctx, key) }
	switch {
	case a.Sure:
		return sameSay{t("same.sure"), t("same.likely_text"), ""}
	case a.No:
		return sameSay{t("same.no"), t("same.no_text"), "is-none"}
	case a.Level == forum.SameLikely:
		return sameSay{t("same.likely"), t("same.likely_text"), ""}
	case a.Level == forum.SameMaybe:
		return sameSay{t("same.maybe"), t("same.maybe_text"), "is-mid"}
	}
	return sameSay{t("same.none"), t("same.none_text"), "is-none"}
}

// proofBars 是版主看到的把握，0 到 3。
func proofBars(e *forum.SameEvidence) int {
	switch {
	case e.Level == forum.SameLikely && e.Browsers > 0 && (e.Switches > 1 || e.Talks > 0), e.Pair != nil && e.Pair.Same:
		return 3
	case e.Level == forum.SameLikely:
		return 2
	case e.Level == forum.SameMaybe:
		return 1
	}
	return 0
}

// proofSay 是给版主看的结果。
func proofSay(ctx context.Context, e *forum.SameEvidence) sameSay {
	t := func(key string) string { return i18n.T(ctx, key) }
	if e.Pair != nil {
		who, when := t("user.gone"), i18n.RelTime(ctx, e.Pair.CreatedAt)
		if e.By != nil && !forum.IsDeleted(e.By) {
			who = e.By.Username
		}
		if !e.Pair.Same {
			return sameSay{t("same.no"), i18n.T(ctx, "same.said_no", who, when), "is-none"}
		}
		if e.Pair.Shown {
			return sameSay{t("same.sure_mod"), i18n.T(ctx, "same.said_shown", who, when), ""}
		}
		return sameSay{t("same.sure_mod"), i18n.T(ctx, "same.said_yes", who, when), ""}
	}
	switch proofBars(e) {
	case 3:
		if e.Talks > 0 {
			return sameSay{t("same.surely"), t("same.why_talk"), ""}
		}
		return sameSay{t("same.surely"), t("same.why_switch"), ""}
	case 2:
		return sameSay{t("same.likely"), t("same.why_browser"), ""}
	case 1:
		return sameSay{t("same.maybe"), t("same.why_net"), "is-mid"}
	}
	return sameSay{t("same.none"), t("same.why_none"), "is-none"}
}

// browserText 是"一共换过 6 次号，最快的一次隔了 2 分钟"。用着时十分钟记一次，隔得更短的只能说不到十分钟。
func browserText(ctx context.Context, e *forum.SameEvidence) string {
	if e.Browsers == 0 {
		return i18n.T(ctx, "same.browser_public", e.Shared)
	}
	s := i18n.T(ctx, "same.switches", e.Switches)
	if e.Fastest < 15*time.Minute {
		s = i18n.T(ctx, "same.switches_quick", e.Switches)
	}
	if e.Shared > 2 {
		s += i18n.T(ctx, "same.browser_more", e.Shared)
	}
	return s
}

// tradeWhere 是另一个号在哪里说的："夜里来 · 2 天前，也在这个版块"。
func tradeWhere(ctx context.Context, t *ent.Thread, o forum.TradeOther) string {
	name := o.User.Username
	switch {
	case o.Here > 0:
		return i18n.T(ctx, "trade.at_here", name, o.Here)
	case o.Thread.BoardID == t.BoardID && o.Floor == 1:
		return i18n.T(ctx, "trade.at_board", name, i18n.RelTime(ctx, o.At))
	case o.Floor == 1:
		return i18n.T(ctx, "trade.at_other", name, i18n.RelTime(ctx, o.At), boardName(o.Thread.Edges.Board))
	}
	return i18n.T(ctx, "trade.at_reply", name, i18n.RelTime(ctx, o.At))
}

// tradeNew 是"3 天前注册，头一次发帖"。
func tradeNew(ctx context.Context, w *forum.TradeWatch) string {
	s := i18n.T(ctx, "trade.new_today")
	if w.Days > 0 {
		s = i18n.T(ctx, "trade.new_days", w.Days)
	}
	if w.First {
		s += i18n.T(ctx, "trade.new_first")
	}
	return s
}

// tradeSure 表示列出来的都是版主确认过的。
func tradeSure(w *forum.TradeWatch) bool {
	for _, o := range w.Others {
		if !o.Sure() {
			return false
		}
	}
	return true
}

func (d NewThreadData) anyTrade() bool {
	for _, b := range d.Boards {
		if b.Trade {
			return true
		}
	}
	return false
}

func (d NewThreadData) tradeSelected() bool {
	b := d.chosen()
	return b != nil && b.Trade
}

func shillURL(id int) string { return threadURL(id) + "?shill=1#replies" }

// maxShillStrips 是结果条最多列几个号，别的在楼层上标着。
const maxShillStrips = 5

// samePC 是一台电脑。
const samePC = "M3.500 4.500h17v12h-17zM9 20h6M12 16.500V20"

// tradeHref 是另一个号说话的地方：它开的主题，或者它回的那一层。
func tradeHref(t *ent.Thread, o forum.TradeOther) string {
	if o.Here == 0 && o.Floor == 1 {
		return threadURL(o.Thread.ID)
	}
	return floorURL(o.Thread.ID, o.Floor)
}
