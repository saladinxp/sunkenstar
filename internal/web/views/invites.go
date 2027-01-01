package views

import (
	"context"
	"net/url"
	"strconv"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// InvitesData 是后台的"注册和邀请"页。
type InvitesData struct {
	Mode   string // 现在的注册方式
	Rows   []forum.InviteRow
	Total  int
	Page   int
	Now    time.Time
	Origin string     // 站点对外地址，拼邀请链接
	Fresh  int        // 刚生成了几个（列表第一页最上面的几个），大于 0 时上面放一个框列出它们的链接
	Msg    string     // 刚做完的事
	Form   url.Values // 生成表单出错时填过的东西，原样放回去
	Errors map[string]string
}

// InviteLink 是邀请链接：打开就是注册页，邀请码已经填好。
func (d InvitesData) InviteLink(code string) string {
	return d.Origin + "/register?invite=" + url.QueryEscape(forum.FormatInvite(code))
}

// FreshRows 是刚生成的那几个。
func (d InvitesData) FreshRows() []forum.InviteRow {
	if d.Page != 1 || d.Fresh <= 0 {
		return nil
	}
	return d.Rows[:min(d.Fresh, len(d.Rows))]
}

// freshLinks 是刚生成的邀请链接，一行一个，方便整段复制。
func (d InvitesData) freshLinks() string {
	s := ""
	for i, r := range d.FreshRows() {
		if i > 0 {
			s += "\n"
		}
		s += d.InviteLink(r.Code)
	}
	return s
}

func (d InvitesData) status(r forum.InviteRow) string { return forum.InviteStatus(r.Invite, d.Now) }

func (d InvitesData) pages() int {
	return max(1, (d.Total+forum.InvitesPerPage-1)/forum.InvitesPerPage)
}

func (d InvitesData) prevURL() string {
	if d.Page <= 1 {
		return ""
	}
	return "/admin/invites?page=" + strconv.Itoa(d.Page-1)
}

func (d InvitesData) nextURL() string {
	if d.Page >= d.pages() {
		return ""
	}
	return "/admin/invites?page=" + strconv.Itoa(d.Page+1)
}

// formValue 是生成表单里一格的值：出错重新显示时用填过的，第一次打开用默认值。
func (d InvitesData) formValue(name, def string) string {
	if d.Form == nil {
		return def
	}
	return d.Form.Get(name)
}

// inviteHoles 是票上的孔，用掉的是 true。能用的次数多于十次时只画十个，按比例填：
// 用过一次就至少填一个，没用完就至少空一个。
func inviteHoles(uses, most int) []bool {
	n := min(most, 10)
	if most > n && uses > 0 {
		uses = max(uses*n/most, 1)
	}
	out := make([]bool, max(n, 0))
	for i := range out {
		out[i] = i < uses
	}
	return out
}

// inviteExpiry 是"有效期"一栏：不过期、还有几天（几小时）、过期那天的日期。
func inviteExpiry(ctx context.Context, r forum.InviteRow, now time.Time) string {
	if r.ExpiresAt == nil {
		return i18n.T(ctx, "inv.never")
	}
	left := r.ExpiresAt.Sub(now)
	switch {
	case left <= 0:
		return dayText(ctx, *r.ExpiresAt)
	case left < 24*time.Hour:
		if h := int(left.Hours()); h > 1 {
			return i18n.T(ctx, "inv.hours_left", h)
		}
		return i18n.T(ctx, "inv.hours_left_one")
	}
	// 不满一天按一天算：明天这时候过期的写"还有 1 天"。
	if days := int((left + 24*time.Hour - time.Second) / (24 * time.Hour)); days > 1 {
		return i18n.T(ctx, "inv.days_left", days)
	}
	return i18n.T(ctx, "inv.days_left_one")
}

func revokeInviteURL(id int) string { return "/admin/invites/" + strconv.Itoa(id) + "/revoke" }

// closed 说注册页该不该显示"不开放注册"：第一个人（站长）总能注册。
func (d AuthData) closed() bool { return !d.FirstUser && d.Mode == forum.RegisterClosed }

// needInvite 说注册表单要不要填邀请码。
func (d AuthData) needInvite() bool { return !d.FirstUser && d.Mode == forum.RegisterInvite }

// inviteHint 是邀请码输入框下面的话：从邀请链接带来的说一声，没有的告诉他去哪要。
func inviteHint(ctx context.Context, value string) string {
	if value != "" {
		return i18n.T(ctx, "reg.invite_filled")
	}
	return i18n.T(ctx, "reg.invite_hint")
}
