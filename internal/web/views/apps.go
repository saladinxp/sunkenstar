package views

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// AppsData 是后台的"外接应用"页。
type AppsData struct {
	Rows   []forum.AppRow
	Badges []forum.Badge // 能选"只能发这几枚"
	Site   string        // 论坛地址，教人怎么填
	HTTPS  bool

	Key string // 刚生成的密钥，只在这一次的页面上显示
	At  int    // 说的是哪一个，0 是新的那个
	Msg string
	In  forum.AppInput // 没存上时填的

	Errors map[string]string

	Faces  map[int]AppFace // 露着面的那几个：预览、最近有没有答好
	FaceAt int             // 露面的设置没存上的是哪一个，Face 是当时填的
	Face   forum.FaceInput
}

func (d AppsData) bad(id int) bool { return d.At == id && len(d.Errors) > 0 }

func (d AppsData) errAt(ctx context.Context, id int, field string) string {
	if d.At != id {
		return ""
	}
	return errText(ctx, d.Errors, field)
}

// wrong 是填错的几处合起来的一句，放在表单最上面：填错的那格可能在很下面，不滚下去看不到。
func (d AppsData) wrong(ctx context.Context, id int) string {
	if !d.bad(id) {
		return ""
	}
	var out []string
	for _, k := range []string{"cap", "vip_cap", "name", "home", "about", "callbacks"} {
		if x := errText(ctx, d.Errors, k); x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return strings.Join(out, " ")
}

// form 是表单里显示的：没存上时是刚填的，不然是存着的。
func (d AppsData) form(a *ent.App) forum.AppInput {
	switch {
	case d.bad(appID(a)):
		return d.In
	case a == nil:
		return forum.AppInput{}
	}
	return forum.AppInput{
		Name: a.Name, About: a.About, HomeURL: a.HomeURL, Callbacks: a.Callbacks,
		Scopes: forum.AppScopesOf(a), CoinCap: a.CoinCap, VIPCap: a.VipCap, Badges: forum.AppBadges(a),
	}
}

func appID(a *ent.App) int {
	if a == nil {
		return 0
	}
	return a.ID
}

func appDOM(id int) string {
	if id == 0 {
		return "app-new"
	}
	return "app-" + itoa(id)
}

func appPost(id int, act string) string {
	u := "/admin/apps"
	if id != 0 {
		u += "/" + itoa(id)
	}
	if act != "" {
		u += "/" + act
	}
	return u
}

// appCan 是应用能做的事，一样一个。
func appCan(ctx context.Context, a *ent.App) []string {
	var out []string
	if a.Callbacks != "" {
		out = append(out, i18n.T(ctx, "app.can_login"))
	}
	for _, x := range forum.AppScopesOf(a) {
		out = append(out, i18n.T(ctx, ScopeKey(x)))
	}
	if len(out) == 0 {
		return []string{i18n.T(ctx, "app.can_none")}
	}
	return out
}

// appUse 是一行最右边写的：停用了、今天给了多少，都没有就写上次什么时候用的。
func appUse(ctx context.Context, a forum.AppRow) (big, small string) {
	switch {
	case a.Disabled:
		return i18n.T(ctx, "hook.is_off"), appLast(ctx, a.App)
	case a.VIPDays > 0:
		return i18n.T(ctx, "app.use_vip_n", a.VIPDays, a.VipCap), i18n.T(ctx, "app.use_vip")
	case a.Added > 0 || a.Taken > 0:
		return "+" + strconv.Itoa(a.Added) + " / −" + strconv.Itoa(a.Taken), i18n.T(ctx, "app.use_coins")
	case a.LastUsedAt == nil:
		return "—", i18n.T(ctx, "app.use_never")
	}
	return i18n.RelTime(ctx, *a.LastUsedAt), i18n.T(ctx, "app.use_last")
}

func appLast(ctx context.Context, a *ent.App) string {
	if a.LastUsedAt == nil {
		return i18n.T(ctx, "app.use_never")
	}
	return i18n.T(ctx, "app.use_ago", i18n.RelTime(ctx, *a.LastUsedAt))
}

// appCols 把能做的事分成两列，各排各的：有的打开以后多出几行，另一列不跟着空一块。
func appCols() (out [2][]string) {
	for i, k := range forum.AppScopes {
		out[i%2] = append(out[i%2], k)
	}
	return out
}

// appColor 是应用那个字头的颜色，和头像一样按名字定。
func appColor(name string) string { return strings.TrimPrefix(avatarClass(name), "av ") }

// ScopeKey 是一样权限的名字（i18n 键）。API 令牌也有的那几样，外接应用用同一个说法。
func ScopeKey(scope string) string {
	if slices.Contains(forum.APIScopes, scope) {
		return "api.scope." + scope
	}
	return "app.scope." + scope
}

func appHost(a *ent.App) string {
	u, err := url.Parse(a.HomeURL)
	if err != nil {
		return a.HomeURL
	}
	return u.Host
}

func hasScope(in forum.AppInput, k string) bool { return slices.Contains(in.Scopes, k) }

func hasBadgeID(in forum.AppInput, id int) bool { return slices.Contains(in.Badges, id) }

// ConnectData 是"用论坛账号登录某某应用"的同意页。
type ConnectData struct {
	App    *ent.App
	Again  bool // 以前同意过，应用现在多要了东西
	Site   string
	Fields [][2]string
}

// grantCan 是用户同意过让应用做的事，一句话。
func grantCan(ctx context.Context, g *ent.AppGrant) string {
	out := []string{i18n.T(ctx, "grant.profile")}
	for _, x := range forum.GrantScopes {
		if forum.GrantHas(g, x) {
			out = append(out, i18n.T(ctx, "grant."+x))
		}
	}
	return strings.Join(out, i18n.T(ctx, "hook.sep"))
}

// TitleOf 是一个人的头衔：自己取的，没有就是等级的名字。
func TitleOf(ctx context.Context, u *ent.User) string {
	if u.Title != "" {
		return u.Title
	}
	return levelName(ctx, forum.LevelOf(u.Exp).N)
}
