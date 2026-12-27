package views

import (
	"context"
	"net/url"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// UsersAdminData 是后台的用户管理。
type UsersAdminData struct {
	Rows   []forum.UserRow
	Total  int
	Counts map[string]int // 各类几个人，见 forum.UserCounts
	Filter forum.UserFilter
	Result Managed
	Me     *ent.User

	// 添加用户
	Name, Email string
	Errors      map[string]string
	Added, Link string // 刚添加的人，和让他自己设密码的链接（只显示这一次）
}

func (d UsersAdminData) pages() int {
	return max((d.Total+forum.ManagePerPage-1)/forum.ManagePerPage, 1)
}

// url 是同样的筛选、第 page 页的地址。
func (d UsersAdminData) url(page int) string { return usersURL("/admin/users", d.Filter, page) }

// kindURL、sortURL 是只换一类、只换排法的地址，都回到第一页。
func (d UsersAdminData) kindURL(kind string) string {
	d.Filter.Kind = kind
	return d.url(1)
}

func (d UsersAdminData) sortURL(sort string) string {
	d.Filter.Sort = sort
	return d.url(1)
}

func usersURL(path string, f forum.UserFilter, page int) string {
	q := url.Values{}
	put(q, "q", f.Query)
	if f.Kind != "all" {
		put(q, "kind", f.Kind)
	}
	if f.Sort != "new" {
		put(q, "sort", f.Sort)
	}
	return withPage(path, q, page)
}

func (d UsersAdminData) prevURL() string {
	if d.Filter.Page > 1 {
		return d.url(d.Filter.Page - 1)
	}
	return ""
}

func (d UsersAdminData) nextURL() string {
	if d.Filter.Page < d.pages() {
		return d.url(d.Filter.Page + 1)
	}
	return ""
}

// nums 是页头下面的几个数字。
func (d UsersAdminData) nums() []bigNum {
	return []bigNum{{Key: "members.n_all", N: d.Counts["all"]}, {Key: "members.n_week", N: d.Counts["week"]}, {Key: "members.n_restricted", N: d.Counts["restricted"], Bad: true}}
}

// kinds 是列表上面那排标签：一个人都没有的那几类不摆，正在看的留着。
func (d UsersAdminData) kinds() []string {
	var out []string
	for _, k := range forum.UserKinds {
		if k == "all" || k == d.Filter.Kind || d.Counts[k] != 0 {
			out = append(out, k)
		}
	}
	return out
}

// count 是标签上的数字，数到顶的写成 999+，来不及数的是空的。
func (d UsersAdminData) count(kind string) string {
	switch n := d.Counts[kind]; {
	case n < 0:
		return ""
	case kind == "empty" && n >= forum.CountCap:
		return itoa(forum.CountCap-1) + "+"
	default:
		return itoa(n)
	}
}

// 批量处理不了自己、别的管理员和注销了的人，不给勾。
func (d UsersAdminData) canPick(u *ent.User) bool {
	return u.ID != d.Me.ID && u.Role != user.RoleAdmin && !forum.IsDeleted(u)
}

// userActs 是勾上一批以后能做的事。删账号不直接做，先看名单（RemoveUsersPage）。
var userActs = append(append([]string{}, forum.UserActions...), "delete")

// RemoveUsersData 是删账号之前的名单。
type RemoveUsersData struct {
	Rows   []forum.RemoveRow
	Filter forum.UserFilter
}

func (d RemoveUsersData) back() string { return usersURL("/admin/users", d.Filter, d.Filter.Page) }

func (d RemoveUsersData) action() string {
	return usersURL("/admin/users/delete", d.Filter, d.Filter.Page)
}

// split 把能删的和跳过的分开。
func (d RemoveUsersData) split() (ok, skip []forum.RemoveRow) {
	for _, r := range d.Rows {
		if r.Why == forum.RemoveOK {
			ok = append(ok, r)
		} else {
			skip = append(skip, r)
		}
	}
	return ok, skip
}

func (d RemoveUsersData) title(ctx context.Context, ok []forum.RemoveRow) string {
	switch len(ok) {
	case 0:
		return i18n.T(ctx, "remove.heading_none")
	case 1:
		return i18n.T(ctx, "remove.ask", ok[0].User.Username)
	}
	return i18n.T(ctx, "remove.heading", len(ok))
}

// removeWhy 是一个人为什么不能删的短句。
func removeWhy(ctx context.Context, why forum.RemoveWhy) string {
	return i18n.T(ctx, "remove.why_"+string(why))
}

// removeNo 是主页版务卡上"为什么删不了"的整句。
func (d UserData) removeNo(ctx context.Context) string {
	switch d.Why {
	case forum.RemoveAdmin, forum.RemoveBot, forum.RemoveSelf, forum.RemoveGone:
		return i18n.T(ctx, "remove.no_"+string(d.Why))
	}
	s := i18n.T(ctx, "remove.no", removeWhy(ctx, d.Why))
	if d.Why == forum.RemovePosts && d.Stats.Threads+d.Stats.Replies > 0 {
		s = i18n.T(ctx, "remove.no_posts", d.Stats.Threads, d.Stats.Replies)
	}
	return s + i18n.T(ctx, "remove.no_end")
}

// vipNow 是这个人现在的会员：到哪天，或者没有。
func vipNow(ctx context.Context, u *ent.User) string {
	if forum.IsVIP(u, time.Now()) {
		return VIPUntil(ctx, *u.VipUntil, time.Now())
	}
	return i18n.T(ctx, "vip.not_yet")
}

// orText 是 s，空的写成 none。
func orText(s, none string) string {
	if s == "" {
		return none
	}
	return s
}
