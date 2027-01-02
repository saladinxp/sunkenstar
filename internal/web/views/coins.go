package views

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/a-h/templ"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// ---- 星砂、打赏、头像框 ----

// frameClass 是头像上戴的框：没戴时为空，戴了是 " fr fr-<代号>"，接在 avatarClass 后面。
func frameClass(u *ent.User) string {
	if k := forum.WornFrame(u); k != "" {
		return " fr fr-" + k
	}
	return ""
}

func frameName(ctx context.Context, key string) string { return i18n.T(ctx, "frame."+key+".name") }

// coinDelta 是流水里的数：得到的带 +，花掉的用真正的减号。
func coinDelta(n int) string {
	if n > 0 {
		return "+" + strconv.Itoa(n)
	}
	return "−" + strconv.Itoa(-n)
}

func tipURL(postID int) string    { return fmt.Sprintf("/p/%d/tip", postID) }
func coinsURL(name string) string { return userURL(name) + "/coins" }

// TipState 是楼层上打赏按钮要知道的事：看的人的余额、今天还能打赏多少、谁打赏过，以及刚打赏完的提示。
type TipState struct {
	Balance int
	Left    int
	Tippers []forum.Tipper
	Note    string // 刚做完的事或者出错的原因（i18n 已经翻好的文字）
	Err     bool
}

// sand 是一句话里花掉星砂以后会变的数，交给 i18n.T，再用 sandText 显示。Kind：have 余额，left 今天还能打赏多少，
// most 这次最多能押（加）多少。一页上有好几处，在一处花掉以后脚本照 data-have、data-tips、data-room 把别处的也改过来。
type sand struct {
	Kind string
	N    int
}

// Format 不管语言包里写的是什么，都写成"␀哪一种␀数␀"，sandParts 照着拆开。
func (x sand) Format(f fmt.State, _ rune) { fmt.Fprintf(f, "\x00%s\x00%d\x00", x.Kind, x.N) }

type sandPart struct{ Kind, Text string } // Kind 是空的就是普通的字

func sandParts(text string) []sandPart {
	var out []sandPart
	xs := strings.Split(text, "\x00")
	for i := 0; i < len(xs); i++ {
		switch {
		case i%3 == 1 && i+1 < len(xs):
			out = append(out, sandPart{xs[i], xs[i+1]})
			i++
		case xs[i] != "":
			out = append(out, sandPart{"", xs[i]})
		}
	}
	return out
}

// haveAttr 是写着 u 余额的属性，没登录的没有。
func haveAttr(u *ent.User) templ.Attributes {
	if u == nil {
		return nil
	}
	return templ.Attributes{"data-have": itoa(u.Coins)}
}

// tipOff 表示这个数额现在点不了：余额不够或者超过了今天剩下的额度。
func (st TipState) tipOff(amount int) bool { return amount > st.Balance || amount > st.Left }

// canTip 表示能给这层楼打赏：登录了、没被禁言、不是自己的楼层、楼层和主题都没删、作者没注销。
func (v Viewer) canTip(t *ent.Thread, p *ent.Post) bool {
	return v.User != nil && !v.Muted && t.DeletedAt == nil && p.DeletedAt == nil && p.AuthorID != v.User.ID &&
		!forum.IsDeleted(p.Edges.Author)
}

func (v Viewer) tipState(p *ent.Post) TipState {
	st := TipState{Left: v.TipLeft, Tippers: v.Tippers[p.ID]}
	if v.User != nil {
		st.Balance = v.User.Coins
	}
	return st
}

// tipShown 是表态那一排里显示的打赏总数：能打赏的人看操作栏里的按钮（上面有数），其他人（游客、楼主自己）看这里。
func (v Viewer) tipShown(t *ent.Thread, p *ent.Post) int {
	if v.canTip(t, p) {
		return 0
	}
	return p.TipTotal
}

// WalletData 是钱包页。
type WalletData struct {
	User   *ent.User
	Owned  map[string]bool
	Badges map[string]bool // 有的勋章（看能不能领靠勋章的头像框）
	Logs   []*ent.CoinLog
	Users  map[int]*ent.User // 流水里提到的人
	Anon   map[int]int       // 流水里提到的、在匿名主题里的楼层：楼层 ID → 主题 ID（打赏的对方显示成代号）
	Posts  map[int]*ent.Post // 流水里提到的楼层（带主题），删掉的不在
	More   bool
	Page   int
	Tipped int       // 今天打赏出去多少
	Notice string    // 刚做完的事（翻好的文字）
	Err    string    // 出错的原因（翻好的文字）
	ErrAt  string    // 出错的是哪个头像框
	Topup  *TopupBox // "充值"那一块，插件没开时是空的
}

// frameLock 是这个头像框还不能买的原因（翻好的文字），能买时为空。
func (d WalletData) frameLock(ctx context.Context, f forum.Frame) string {
	if f.MinLevel > 0 && forum.UserLevel(d.User).N < f.MinLevel {
		if f.LevelGift() {
			return i18n.T(ctx, "frame.need_level_gift", f.MinLevel)
		}
		return i18n.T(ctx, "frame.need_level", f.MinLevel)
	}
	if f.Badge != "" && !d.Badges[f.Badge] {
		return i18n.T(ctx, "frame.need_badge", i18n.T(ctx, "badge."+f.Badge+".name"))
	}
	return ""
}

func (d WalletData) worn(f forum.Frame) bool { return forum.WornFrame(d.User) == f.Key }

// previewClass 是钱包页上试戴的头像：自己的头像戴上这个框。
func (d WalletData) previewClass(f forum.Frame) string {
	return userAv(d.User) + " av-lg fr fr-" + f.Key
}

// coinLogText 是一条流水说的是什么。打赏的是匿名主题里的楼层时，对方写成他在那个主题里的代号。
func coinLogText(ctx context.Context, l *ent.CoinLog, users map[int]*ent.User, anon map[int]int) string {
	other := func() string {
		if l.OtherID != nil && l.PostID != nil {
			if tid, ok := anon[*l.PostID]; ok {
				return whoID(ctx, tid, *l.OtherID).Name
			}
		}
		if l.OtherID != nil {
			if u := users[*l.OtherID]; u != nil {
				return userName(ctx, u)
			}
		}
		return i18n.T(ctx, "coinlog.someone")
	}
	switch l.Reason {
	case coinlog.ReasonStreak, coinlog.ReasonLevel:
		return i18n.T(ctx, "coinlog."+string(l.Reason), l.Note)
	case coinlog.ReasonTipIn, coinlog.ReasonTipOut, coinlog.ReasonBountyIn:
		return i18n.T(ctx, "coinlog."+string(l.Reason), other())
	case coinlog.ReasonFrame:
		return i18n.T(ctx, "coinlog.frame", frameName(ctx, l.Note))
	case coinlog.ReasonBet, coinlog.ReasonBetWin:
		return i18n.T(ctx, "coinlog."+string(l.Reason), l.Note)
	case coinlog.ReasonShop:
		if l.Amount > 0 {
			return i18n.T(ctx, "coinlog.shop_back")
		}
	}
	return i18n.T(ctx, "coinlog."+string(l.Reason))
}

// coinLogPost 是流水提到的楼层（还在的话）。
func (d WalletData) coinLogPost(l *ent.CoinLog) *ent.Post {
	if l.PostID == nil {
		return nil
	}
	return d.Posts[*l.PostID]
}

func walletPrev(d WalletData) string {
	if d.Page <= 1 {
		return ""
	}
	return fmt.Sprintf("/wallet?page=%d#logs", d.Page-1)
}

func walletNext(d WalletData) string {
	if !d.More {
		return ""
	}
	return fmt.Sprintf("/wallet?page=%d#logs", d.Page+1)
}
