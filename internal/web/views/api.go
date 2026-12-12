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
