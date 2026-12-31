package views

import (
	"context"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// RegisterRulesData 是后台的注册规则，填的什么原样放回去。
type RegisterRulesData struct {
	Names, MailOnly, MailDeny, PerIP string
	Errors                           map[string]string
	Rename                           string // 用户多久能自己改一次名，forum.RenameChoices 里的一个
	Preset                           bool   // 名单是自带的那一份，站长还没存过
	Saved                            bool
}

// namesHint 是用户名名单底下的说明，还是自带的那一份时多说一句。
func (d RegisterRulesData) namesHint(ctx context.Context) string {
	if d.Preset {
		return i18n.T(ctx, "rules.names_hint") + i18n.T(ctx, "rules.names_preset")
	}
	return i18n.T(ctx, "rules.names_hint")
}

// NumbersData 是一页都是数字的表单（发帖限制、经验和星砂）。
type NumbersData struct {
	Values map[string]string
	Errors map[string]string
	Saved  bool
}

// PaceFields 是发帖限制那几个数字在表单里的名字。
var PaceFields = []string{"wait", "gap", "threads", "replies", "edit"}

// paceOff 是没有限制的那几项（填 0、没填、填错的），写成样式名 no-wait、no-gap 这样，图上照着换成不限制的画法。
// 页面脚本改数字时算法一样（app.js 的 data-tl-form）。
func (d NumbersData) paceOff() string {
	var off []string
	for _, name := range PaceFields {
		if n, err := strconv.Atoi(d.Values[name]); err != nil || n <= 0 {
			off = append(off, "no-"+name)
		}
	}
	return strings.Join(off, " ")
}

// maxHeads 是"多人举报"上排着几个小人，再多的选"更多"自己填。
const maxHeads = 8

const headPath = "M15 3.200a6 6 0 0 1 3.300 11c5.700 1.300 8.700 5 8.700 10.300v2.500q0 2-2 2H5q-2 0-2-2v-2.500c0-5.300 3-9 8.700-10.300a6 6 0 0 1 3.300-11z"

// people 是选中的人数，不是数字时是 -1。
func (d NumbersData) people() int {
	n, err := strconv.Atoi(d.Values["people"])
	if err != nil {
		return -1
	}
	return n
}

// morePeople 表示人数不在那排小人里，是自己填的（填错的也算，好把填的原样放回去）。
func (d NumbersData) morePeople() bool {
	n := d.people()
	return n != 0 && (n < forum.MinReportHide || n > maxHeads)
}

// typedPeople 是"更多"那个框里的数：自己填过的照填的，没填过的先给个 10。
func (d NumbersData) typedPeople(more bool) string {
	if more {
		return d.Values["people"]
	}
	return "10"
}

// 经验和星砂页上的两组。
var (
	expFields  = []string{"exp_checkin", "exp_streak", "exp_thread", "exp_reply", "exp_comment", "exp_cap"}
	coinFields = []string{"coin_checkin", "coin_week", "coin_level", "coin_salvage", "coin_featured", "tip_cap"}
)

// Num 是填进数字框里的写法。
func Num(n int) string { return strconv.Itoa(n) }

// OnOff 是开关在 Values 里的写法，和表单交上来的一样。
func OnOff(on bool) string {
	if on {
		return "1"
	}
	return ""
}

// pointHint 写着默认是多少，签到那几样再说明一句怎么算。
func pointHint(ctx context.Context, name string) string {
	p := forum.DefaultPoints
	def := i18n.T(ctx, "points.default", *p.Field(name))
	switch name {
	case "exp_streak", "exp_cap", "coin_week", "coin_level":
		return sentences(ctx, i18n.T(ctx, "points."+name+"_hint"), def)
	}
	return def
}

// IPBanData 是后台的封 IP 页。
type IPBanData struct {
	Bans []forum.IPBan
	Mine string // 管理员自己现在的 IP
	Now  time.Time

	Net, Duration, Note string
	Read                bool
	Errors              map[string]string
	Done                string // ban、unban：刚做完的事
}

// now 是最上面那句：现在拦着几个。
func (d IPBanData) now(ctx context.Context) deskNow {
	n := 0
	for _, b := range d.Bans {
		if !b.Expired(d.Now) {
			n++
		}
	}
	if n == 0 {
		return deskNow{"ok", "ok", i18n.T(ctx, "ipban.now_none"), i18n.T(ctx, "ipban.now_text")}
	}
	return deskNow{"ban", "red", i18n.T(ctx, "ipban.now_on", n), i18n.T(ctx, "ipban.now_text")}
}

// kind 是表单里选的哪一种。
func (d IPBanData) kind() string {
	if d.Read {
		return "read"
	}
	return "all"
}

// ipUntil 是到什么时候。
func (d IPBanData) ipUntil(ctx context.Context, b forum.IPBan) string {
	switch {
	case b.Until == nil:
		return i18n.T(ctx, "ipban.forever")
	case b.Expired(d.Now):
		return i18n.T(ctx, "ipban.expired")
	}
	return i18n.T(ctx, "ipban.until", b.Until.In(d.Now.Location()).Format("2006-01-02 15:04"))
}
