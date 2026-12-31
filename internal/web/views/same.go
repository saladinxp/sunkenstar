package views

import (
	"context"
	"fmt"
	"math"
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

// errs 是查不了的几句原因，填错的在前。
func (d SameData) errs(ctx context.Context) (out []string) {
	for _, field := range []string{"a", "b", "form"} {
		if s := errText(ctx, d.Errors, field); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// pool 是用户那一页画成什么样（见 poolGap）和下面的话。
func (d SameData) pool(ctx context.Context) (kind string, say sameSay) {
	switch a := d.Answer; {
	case len(d.Errors) > 0:
		return "blank", sameSay{i18n.T(ctx, "same.fail"), "", "is-bad"}
	case a == nil:
		return "blank", sameSay{i18n.T(ctx, "same.blank"), i18n.T(ctx, "same.blank_text"), ""}
	case a.No:
		kind = "far"
	case a.Sure, a.Level == forum.SameLikely:
		kind = "near"
	case a.Level == forum.SameMaybe:
		kind = "mid"
	default:
		kind = "far"
	}
	return kind, answerSay(ctx, d.Answer)
}

// modSay 是版主那一页的结论。
func (d SameData) modSay(ctx context.Context) sameSay {
	switch {
	case len(d.Errors) > 0:
		return sameSay{i18n.T(ctx, "same.fail"), "", "is-bad"}
	case d.Proof != nil:
		return proofSay(ctx, d.Proof)
	case d.Alone && len(d.Mates) == 0:
		title, text := emptySay(i18n.T(ctx, "same.alone_none", d.UserA.Username))
		return sameSay{title, text, ""}
	case d.Alone:
		return sameSay{i18n.T(ctx, "same.alone", len(d.Mates)), i18n.T(ctx, "same.alone_text"), ""}
	}
	return sameSay{i18n.T(ctx, "same.mod_blank"), i18n.T(ctx, "same.mod_blank_text"), ""}
}

// poolGap 是涟漪的圆心离正中多远：很像的靠在一起，没看出来的隔得远。样式里 .tw-pool 的 --d 是同一组数，改了要一起改。
var poolGap = map[string]int{"near": 88, "mid": 124, "blank": 150, "far": 190}

type ring struct {
	R  int
	Op string
}

// poolRings 是一圈圈的涟漪，越往外越淡。
var poolRings = []ring{{78, ".42"}, {108, ".37"}, {142, ".33"}, {180, ".28"}, {222, ".23"}, {268, ".19"}, {318, ".14"}, {372, ".09"}}

func poolX(kind string) [2]int { return [2]int{600 - poolGap[kind], 600 + poolGap[kind]} }

// poolLens 是两圈涟漪重叠的那一块，只有像的才染上颜色。
func poolLens(kind string) string {
	if kind != "near" && kind != "mid" {
		return ""
	}
	const r = 180
	d := poolGap[kind]
	h := int(math.Round(math.Sqrt(float64(r*r - d*d))))
	return fmt.Sprintf("M600 %dA%d %d 0 0 1 600 %dA%d %d 0 0 1 600 %dz", 198-h, r, r, 198+h, r, r, 198-h)
}

// sameItem 是一条证据。Tone 决定线和卡片的样子：red 最有力，gold 可以去看，blue 只供参考，void 查到了但不算数，off 没查到，ask 还没查。
type sameItem struct {
	Icon, Tone, Title, Text, Tag string
	Threads                      []*ent.Thread
	More                         int
}

const (
	sameTalkIcon = "M5 6h9v6H9l-3 2.500V12H5zM11 15h4l3 2.500V15h1V9h-2"
	sameNetIcon  = "M12 3.500a8.500 8.500 0 1 0 0 17 8.500 8.500 0 1 0 0-17zM3.500 12h17M12 3.500c2.500 2.500 3.500 5.300 3.500 8.500s-1 6-3.500 8.500c-2.500-2.500-3.500-5.300-3.500-8.500s1-6 3.500-8.500z"
)

// sameItems 是三条证据：同一个浏览器、同一个帖子、同一个网络。e 是空的时候写会查什么。
func sameItems(ctx context.Context, e *forum.SameEvidence) []sameItem {
	t := func(key string, args ...any) string { return i18n.T(ctx, key, args...) }
	if e == nil {
		return []sameItem{
			{Icon: samePC, Tone: "ask", Title: t("same.ask_browser")},
			{Icon: sameTalkIcon, Tone: "ask", Title: t("same.ask_talk")},
			{Icon: sameNetIcon, Tone: "ask", Title: t("same.ask_net")},
		}
	}
	pc := sameItem{Icon: samePC, Tone: "off", Title: t("same.ev_browser_no"), Text: t("same.ev_browser_no_hint")}
	switch {
	case e.Browsers > 0:
		pc = sameItem{Icon: samePC, Tone: "red", Title: t("same.ev_browser"), Text: browserText(ctx, e), Tag: t("same.tag_top")}
	case e.Public:
		pc = sameItem{Icon: samePC, Tone: "void", Title: t("same.ev_browser"), Text: browserText(ctx, e), Tag: t("same.tag_void")}
	}
	talk := sameItem{Icon: sameTalkIcon, Tone: "off", Title: t("same.ev_talk_no")}
	if e.Talks > 0 {
		talk = sameItem{Icon: sameTalkIcon, Tone: "gold", Title: t("same.ev_talk", e.Talks), Tag: t("same.tag_odd"), Threads: e.Threads, More: e.Talks - len(e.Threads)}
	}
	net := sameItem{Icon: sameNetIcon, Tone: "off", Title: t("same.ev_net_no", forum.NetDays), Text: t("same.ev_net_no_hint", forum.NetMax)}
	if e.NetDays > 0 {
		net = sameItem{Icon: sameNetIcon, Tone: "blue", Title: t("same.ev_net", forum.NetDays, e.NetDays), Text: t("same.ev_net_hint"), Tag: t("same.tag_ref")}
	}
	return []sameItem{pc, talk, net}
}

// cordPath 是第 i 根线：从头像正中拉到第 i 张卡的边上，三张卡一样高。
func cordPath(i int) string {
	y := 50 + 100*i
	return fmt.Sprintf("M0 150C60 150 40 %d 100 %d", y, y)
}

// orbitMax 是只填一个名字时，周围最多画几个号，再多的列在下面。
const orbitMax = 6

// orbitAt 是周围几个号的位置（百分比）。样式里 .tw-sat.is-p0 起是同一组数，改了要一起改。
var orbitAt = [orbitMax][2]int{{24, 26}, {76, 24}, {71, 76}, {29, 78}, {11, 58}, {89, 56}}

func orbitLine(i int) string { return fmt.Sprintf("M50 50L%d %d", orbitAt[i][0], orbitAt[i][1]) }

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

// sameSay 是一个结果：大字、说明和颜色：is-red 像，is-mid 说不准，is-ok 版主说了不是，is-bad 查不了；没看出来的是空的，
// 不用绿的，免得让人当成"可以放心付款"。
type sameSay struct{ Title, Text, Class string }

// answerSay 是给用户看的结果。
func answerSay(ctx context.Context, a *forum.SameAnswer) sameSay {
	t := func(key string) string { return i18n.T(ctx, key) }
	switch {
	case a.Sure:
		return sameSay{t("same.sure"), t("same.likely_text"), "is-red"}
	case a.No:
		return sameSay{t("same.no"), t("same.no_text"), "is-ok"}
	case a.Level == forum.SameLikely:
		return sameSay{t("same.likely"), t("same.likely_text"), "is-red"}
	case a.Level == forum.SameMaybe:
		return sameSay{t("same.maybe"), t("same.maybe_text"), "is-mid"}
	}
	return sameSay{t("same.none"), t("same.none_text"), ""}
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
			return sameSay{t("same.no"), i18n.T(ctx, "same.said_no", who, when), "is-ok"}
		}
		if e.Pair.Shown {
			return sameSay{t("same.sure_mod"), i18n.T(ctx, "same.said_shown", who, when), "is-red"}
		}
		return sameSay{t("same.sure_mod"), i18n.T(ctx, "same.said_yes", who, when), "is-red"}
	}
	switch proofBars(e) {
	case 3:
		if e.Talks > 0 {
			return sameSay{t("same.surely"), t("same.why_talk"), "is-red"}
		}
		return sameSay{t("same.surely"), t("same.why_switch"), "is-red"}
	case 2:
		return sameSay{t("same.likely"), t("same.why_browser"), "is-red"}
	case 1:
		return sameSay{t("same.maybe"), t("same.why_net"), "is-mid"}
	}
	return sameSay{t("same.none"), t("same.why_none"), ""}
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
