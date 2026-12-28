package views

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// APIData 是后台的"API 令牌"页。
type APIData struct {
	Rows   []*ent.APIToken // 带着是谁的
	Now    time.Time
	Site   string // 站名
	URL    string // 站点对外地址，不带最后的斜杠
	HTTPS  bool   // 令牌不会明文在网上走：是 HTTPS，或者就在本机
	Msg    string // 刚做完的事
	Form   APIForm
	Errors map[string]string

	Token string        // 刚生成的令牌，只在这一次显示
	Fresh *ent.APIToken // 刚生成的是哪个
}

// APIForm 是生成令牌的表单。
type APIForm struct {
	Name    string
	Scopes  []string
	Days    int
	OwnName bool // 用名字单独开一个机器人账号来发帖
}

func (f APIForm) on(scope string) bool { return slices.Contains(f.Scopes, scope) }

// apiSoon 是还剩多久算快到期。默认只给 7 天，再长的话刚生成就在提醒了。
const apiSoon = 3 * 24 * time.Hour

func (d APIData) soon(x *ent.APIToken) bool {
	return x.ExpiresAt != nil && !forum.APITokenExpired(x, d.Now) && x.ExpiresAt.Sub(d.Now) <= apiSoon
}

func (d APIData) nums() []bigNum {
	ok, soon, old := 0, 0, 0
	for _, x := range d.Rows {
		switch {
		case forum.APITokenExpired(x, d.Now):
			old++
		case d.soon(x):
			soon++
			ok++
		default:
			ok++
		}
	}
	return []bigNum{{Key: "api.n_ok", N: ok}, {Key: "api.n_soon", N: soon}, {Key: "api.n_old", N: old}}
}

// tone 是这张卡的颜色：快到期的橙、过期的灰，别的跟着头像。
func (d APIData) tone(x *ent.APIToken) string {
	switch {
	case forum.APITokenExpired(x, d.Now):
		return "ak-old"
	case d.soon(x):
		return "ak-soon"
	}
	name := x.Name
	if x.Edges.Poster != nil {
		name = x.Edges.Poster.Username
	}
	return "ak-" + appColor(name)
}

// life 是还剩百分之几，画成头像外面那一圈。
func (d APIData) life(x *ent.APIToken) int {
	switch {
	case x.ExpiresAt == nil:
		return 100
	case forum.APITokenExpired(x, d.Now):
		return 0
	}
	all := x.ExpiresAt.Sub(x.CreatedAt)
	if all <= 0 {
		return 100
	}
	return min(100, max(2, int(100*x.ExpiresAt.Sub(d.Now)/all)))
}

// apiLeft 是卡片右上角的还剩多久：一个数和单位，或者一个词。
type apiLeft struct{ Big, Unit, Small string }

func (d APIData) left(ctx context.Context, x *ent.APIToken) apiLeft {
	switch {
	case x.ExpiresAt == nil:
		return apiLeft{Big: i18n.T(ctx, "api.ever"), Small: i18n.T(ctx, "api.ever_sub")}
	case forum.APITokenExpired(x, d.Now):
		return apiLeft{Big: i18n.T(ctx, "inv.status.expired"), Small: x.ExpiresAt.Local().Format("2006-01-02")}
	}
	h := x.ExpiresAt.Sub(d.Now)
	if h < 24*time.Hour {
		return apiLeft{Big: strconv.Itoa(max(1, int(h/time.Hour))), Unit: i18n.T(ctx, "api.hours"), Small: i18n.T(ctx, "api.left")}
	}
	return apiLeft{Big: strconv.Itoa(int((h + 12*time.Hour) / (24 * time.Hour))), Unit: i18n.T(ctx, "api.days"), Small: i18n.T(ctx, "api.left")}
}

// apiSpeaks 是用它发的帖子显示谁的名字。
func apiSpeaks(ctx context.Context, x *ent.APIToken) string {
	if x.Edges.Poster != nil {
		return i18n.T(ctx, "api.as_row", x.Edges.Poster.Username)
	}
	if slices.Contains(forum.TokenScopes(x), forum.ScopePost) {
		return i18n.T(ctx, "api.as_row", userName(ctx, x.Edges.User))
	}
	return i18n.T(ctx, "api.no_post")
}

// apiLast 是上次什么时候、从哪里用的。
func apiLast(ctx context.Context, x *ent.APIToken) string {
	at := i18n.RelTime(ctx, *x.LastUsedAt)
	if x.LastIP == "" {
		return i18n.T(ctx, "app.use_ago", at)
	}
	return i18n.T(ctx, "api.last_from", at, x.LastIP)
}

// DocURL、MCPURL 是说明书和 MCP 端点的地址。
func (d APIData) DocURL() string { return d.URL + "/api/v1" }
func (d APIData) MCPURL() string { return d.URL + "/api/mcp" }

// handoff 是整段发给 AI 的话：地址、说明书在哪、令牌、能做什么。
func (d APIData) handoff(ctx context.Context) string {
	lines := []string{
		i18n.T(ctx, "api.msg.hello", d.Site, d.URL+"/"),
		i18n.T(ctx, "api.msg.doc", d.DocURL()),
		i18n.T(ctx, "api.msg.token", d.Token),
		i18n.T(ctx, "api.msg.can", scopeText(ctx, d.Fresh)),
	}
	if p := d.Fresh.Edges.Poster; p != nil {
		lines = append(lines, i18n.T(ctx, "api.msg.as", p.Username))
	}
	if d.Fresh.ExpiresAt != nil {
		lines = append(lines, i18n.T(ctx, "api.msg.until", bakTime(*d.Fresh.ExpiresAt)))
	}
	return strings.Join(lines, "\n")
}

// handoffAround 是那段话里令牌前面和后面的字，页面上令牌要标出来。
func (d APIData) handoffAround(ctx context.Context) (before, after string) {
	before, after, _ = strings.Cut(d.handoff(ctx), d.Token)
	return before, after
}

// mcpCommand 是在 Claude Code 里接上 MCP 端点的命令。
func (d APIData) mcpCommand() string {
	return "claude mcp add --transport http sunkenstar " + d.MCPURL() + ` --header "Authorization: Bearer ` + d.Token + `"`
}

// scopeText 是一个令牌能做的事，连成一句。
func scopeText(ctx context.Context, x *ent.APIToken) string {
	out := []string{i18n.T(ctx, "api.scope.read")}
	for _, k := range forum.TokenScopes(x) {
		out = append(out, i18n.T(ctx, "api.scope."+k))
	}
	return strings.Join(out, i18n.T(ctx, "api.sep"))
}

func apiDaysText(ctx context.Context, n int) string {
	switch n {
	case 0:
		return i18n.T(ctx, "inv.never")
	case 1:
		return i18n.T(ctx, "api.day")
	case 365:
		return i18n.T(ctx, "api.year")
	}
	return i18n.T(ctx, "api.days_n", n)
}

func deleteAPIURL(id int) string { return "/admin/api/" + strconv.Itoa(id) + "/delete" }

// apiMade 是谁什么时候生成的。久了以后时间是日期，数字和汉字中间空一格。
func apiMade(ctx context.Context, x *ent.APIToken) string {
	at := i18n.RelTime(ctx, x.CreatedAt)
	if c := at[len(at)-1]; '0' <= c && c <= '9' {
		at += " "
	}
	return i18n.T(ctx, "api.made", userName(ctx, x.Edges.User), at)
}
