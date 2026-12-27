package views

import (
	"context"
	"strconv"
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

// 经验和星砂页上的两组。
var (
	expFields  = []string{"exp_checkin", "exp_streak", "exp_thread", "exp_reply", "exp_comment", "exp_cap"}
	coinFields = []string{"coin_checkin", "coin_week", "coin_level", "coin_salvage", "coin_featured", "tip_cap"}
)

// Num 是填进数字框里的写法。
func Num(n int) string { return strconv.Itoa(n) }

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
