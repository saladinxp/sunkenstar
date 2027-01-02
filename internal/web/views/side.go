package views

import (
	"context"
	"strings"

	"github.com/a-h/templ"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// sideItem 是菜单里的一页。Mark 是右边的数字或者小圆点，没有就是 nil。
type sideItem struct {
	Key, URL, Label string
	Mark            templ.Component
}

// sideGroup 是后台菜单里的一个大类，Items 是它下面的几页，第一页就是点开大类看到的。Gap 是和上面的隔开一点。
type sideGroup struct {
	Key, Title string
	Gap        bool
	Mark       templ.Component
	Items      []sideItem
}

// sideNow 是 here 这一页在哪一类里。"全部功能"那一页不在哪一类。
func sideNow(ctx context.Context, groups []sideGroup, here string) sideGroup {
	for _, g := range groups {
		for _, it := range g.Items {
			if it.Key == here {
				return g
			}
		}
	}
	return sideGroup{Key: "find", Title: i18n.T(ctx, "find.heading")}
}

// adminGroups 是后台的菜单。每一项是单独的一页，加新的后台页面时在这里加一行；一类最多五页（TestAdminMenu 查），再多菜单就太长了。加了页也要在 i18n 里写 find.<Key>（"找设置"搜的就是它）。
func adminGroups(ctx context.Context, p Page) []sideGroup {
	t := func(key string) string { return i18n.T(ctx, key) }
	return []sideGroup{
		{Key: "home", Title: t("admin.group.home"), Items: []sideItem{
			{Key: "", URL: "/admin", Label: t("admin.overview")},
			{Key: "stats", URL: "/admin/stats", Label: t("stats.heading")},
		}},
		{Key: "mod", Title: t("admin.group.todo"), Gap: true, Mark: modMark(p), Items: []sideItem{
			{Key: "reports", URL: "/admin/reports", Label: t("mod.tab.reports"), Mark: openReports(p)},
			{Key: "queue", URL: "/admin/review", Label: t("mod.tab.review"), Mark: heldMark(p)},
			{Key: "bans", URL: "/admin/bans", Label: t("mod.tab.bans")},
			{Key: "log", URL: "/admin/log", Label: t("mod.tab.log")},
			{Key: "same", URL: "/admin/same", Label: t("mod.tab.same")},
			{Key: "rephide", URL: "/admin/report-hide", Label: t("rephide.heading")},
		}},
		{Key: "people", Title: t("admin.group.manage"), Items: []sideItem{
			{Key: "users", URL: "/admin/users", Label: t("members.heading")},
			{Key: "posts", URL: "/admin/posts", Label: t("mod.tab.posts")},
			{Key: "ip", URL: "/admin/ip", Label: t("ipban.heading")},
			{Key: "notify", URL: "/admin/notify", Label: t("note.heading")},
		}},
		{Key: "content", Title: t("admin.group.content"), Gap: true, Items: []sideItem{
			{Key: "boards", URL: "/admin/boards", Label: t("admin.boards_page")},
			{Key: "front", URL: "/admin/front", Label: t("admin.front")},
			{Key: "emoji", URL: "/admin/emoji", Label: t("emoji.admin.heading")},
			{Key: "badges", URL: "/admin/badges", Label: t("sitebadge.heading")},
			{Key: "points", URL: "/admin/points", Label: t("points.heading")},
		}},
		{Key: "join", Title: t("admin.group.join"), Items: []sideItem{
			{Key: "invites", URL: "/admin/invites", Label: t("inv.heading")},
			{Key: "register", URL: "/admin/register", Label: t("rules.register")},
			{Key: "welcome", URL: "/admin/welcome", Label: t("welcome.heading")},
			{Key: "signin", URL: "/admin/signin", Label: t("admin.signin")},
			{Key: "captcha", URL: "/admin/captcha", Label: t("captcha.heading")},
		}},
		{Key: "rules", Title: t("admin.group.rules"), Items: []sideItem{
			{Key: "review", URL: "/admin/review/settings", Label: t("review.heading")},
			{Key: "ai", URL: "/admin/ai", Label: t("ai.heading")},
			{Key: "picreview", URL: "/admin/picreview", Label: t("picreview.heading")},
			{Key: "words", URL: "/admin/words", Label: t("words.heading")},
			{Key: "hours", URL: "/admin/hours", Label: t("hours.heading")},
			{Key: "pace", URL: "/admin/pace", Label: t("rules.pace")},
		}},
		{Key: "site", Title: t("admin.group.site"), Items: []sideItem{
			{Key: "site", URL: "/admin/site", Label: t("admin.site_page")},
			{Key: "links", URL: "/admin/links", Label: t("links.heading")},
			{Key: "notice", URL: "/admin/notice", Label: t("notice.heading")},
			{Key: "hooks", URL: "/admin/webhooks", Label: t("hook.heading")},
			{Key: "policies", URL: "/admin/policies", Label: t("policy.admin_heading")},
		}},
		{Key: "plugins", Title: t("admin.group.plugins"), Items: []sideItem{
			{Key: "plugins", URL: "/admin/plugins", Label: t("plugin.heading")},
			{Key: "apps", URL: "/admin/apps", Label: t("app.heading")},
		}},
		{Key: "system", Title: t("admin.group.system"), Gap: true, Mark: updateDot(p), Items: []sideItem{
			{Key: "update", URL: "/admin/update", Label: t("admin.update_page"), Mark: updateDot(p)},
			{Key: "database", URL: "/admin/database", Label: t("dbs.heading")},
			{Key: "backup", URL: "/admin/backup", Label: t("admin.backup_page")},
			{Key: "mail", URL: "/admin/mail", Label: t("admin.mail")},
			{Key: "storage", URL: "/admin/storage", Label: t("store.heading")},
			{Key: "api", URL: "/admin/api", Label: t("api.heading")},
		}},
	}
}

// AdminFound 是"找设置"找到的一类和里面的几页。
type AdminFound struct {
	Title string
	Icon  string
	Pages []AdminPageHit
}

// AdminPageHit 是找到的一页，Text 是这一页能做什么。
type AdminPageHit struct{ URL, Label, Text string }

// FindAdmin 在后台所有页里找：每个词都要在页名、大类或者说明里出现，中文英文都认。q 是空的就全列出来。
func FindAdmin(ctx context.Context, q string) []AdminFound {
	terms := strings.Fields(strings.ToLower(q))
	langs := make([][]sideGroup, len(i18n.Supported))
	for i, l := range i18n.Supported {
		langs[i] = adminGroups(i18n.WithLang(ctx, l.Code), Page{})
	}
	var out []AdminFound
	for i, g := range adminGroups(ctx, Page{}) {
		f := AdminFound{Title: g.Title, Icon: g.Key}
		for j, it := range g.Items {
			text := i18n.T(ctx, findTextKey(it.Key))
			hay := ""
			for k, l := range i18n.Supported {
				lg := langs[k][i]
				hay += strings.ToLower(lg.Title+" "+lg.Items[j].Label+" "+i18n.T(i18n.WithLang(ctx, l.Code), findTextKey(it.Key))) + "\n"
			}
			ok := true
			for _, w := range terms {
				ok = ok && strings.Contains(hay, w)
			}
			if ok {
				f.Pages = append(f.Pages, AdminPageHit{URL: it.URL, Label: it.Label, Text: text})
			}
		}
		if len(f.Pages) > 0 {
			out = append(out, f)
		}
	}
	return out
}

func findTextKey(page string) string {
	if page == "" {
		page = "home"
	}
	return "find." + page
}

// modNavKey 是版务页在后台菜单里的哪一项。
func modNavKey(on ModTab) string {
	if on == TabReview {
		return "queue"
	}
	return string(on)
}

// AdminCheck 是后台概况里"运行状况"的一行：State 是 ok、warn（要去看看）或者 off（没打开）。
type AdminCheck struct {
	Key                     string // 哪一样，挑图标用
	Label, Text, URL, State string
}

// SettingsTab 是账号设置里的一页。
type SettingsTab string

const (
	SetAccount  SettingsTab = "account"
	SetLogin    SettingsTab = "login"
	SetSecurity SettingsTab = "security"
	SetPrivacy  SettingsTab = "privacy"
	SetData     SettingsTab = "data"
)

// SettingsTabs 是除了首页以外的几页，每页一个地址：/settings/login……
var SettingsTabs = []SettingsTab{SetLogin, SetSecurity, SetPrivacy, SetData}

// settingsURL 是 sec 这一节（password、devices……）的地址。
func settingsURL(sec string) string {
	return "/settings/" + string(SettingsTabOf(sec)) + "#" + sec
}

// SettingsTabOf 是 sec 这一节在哪一页上。
func SettingsTabOf(sec string) SettingsTab {
	switch sec {
	case "password", "passkeys", "phone", "oauth":
		return SetLogin
	case "twofactor", "devices", "apps":
		return SetSecurity
	case "privacy", "push", "notice", "blocked":
		return SetPrivacy
	case "data", "delete":
		return SetData
	}
	return SetAccount
}

func settingsItems(ctx context.Context) []sideItem {
	items := []sideItem{{Key: string(SetAccount), URL: "/settings", Label: i18n.T(ctx, "settings.tab.account")}}
	for _, t := range SettingsTabs {
		items = append(items, sideItem{Key: string(t), URL: "/settings/" + string(t), Label: i18n.T(ctx, "settings.tab."+string(t))})
	}
	return items
}

// settingsRow 是账号设置首页的一行：这一节是什么、现在是什么样，点了去那一页。Warn 是建议去弄一下。
type settingsRow struct {
	Icon        templ.Component
	Label, Text string
	URL         string
	Warn        bool
}

// rows 是账号设置首页的一览。没开的登录方式不列。
func (d SettingsData) rows(ctx context.Context, p Page) []settingsRow {
	t := func(key string, args ...any) string { return i18n.T(ctx, key, args...) }
	pick := func(ok bool, yes, no string) string {
		if ok {
			return yes
		}
		return no
	}
	var out []settingsRow
	if canSetAvatar(p, p.User) {
		out = append(out, settingsRow{Icon: cameraIcon(18), Label: t("avatar.label"), Text: pick(p.User.Avatar != "", t("avatar.row_on"), t("avatar.row_off")), URL: avatarURL(p.User.Username)})
	}
	if !d.Rename.Off {
		text := p.User.Username
		if !d.Rename.Next.IsZero() {
			text += " · " + t("rename.next", dateText(d.Rename.Next, d.Loc))
		}
		out = append(out, settingsRow{Icon: lineIcon("M3.5 5.5h17v13h-17zM7 15.5c.5-1.6 1.6-2.4 3-2.4s2.5.8 3 2.4M10 11a1.6 1.6 0 1 0 0-3.2A1.6 1.6 0 0 0 10 11M15.5 9.5h2.5M15.5 13h2.5", 18), Label: t("auth.username"), Text: text, URL: "/settings/username"})
	}
	out = append(out,
		settingsRow{Icon: lockIcon(), Label: t("password.heading"), Text: pick(d.HasPassword, t("settings.set"), t("settings.unset")), URL: settingsURL("password"), Warn: !d.HasPassword},
	)
	if d.Phone.Enabled || d.Phone.Linked != nil {
		text := t("oauth.not_linked")
		if d.Phone.Linked != nil {
			text = d.Phone.Linked.Login
		}
		out = append(out, settingsRow{Icon: phoneIcon(18), Label: t("oauth.phone"), Text: text, URL: settingsURL("phone")})
	}
	if len(d.OAuth) > 0 {
		var names []string
		for _, row := range d.OAuth {
			if row.Linked != nil && !row.Moved {
				names = append(names, ProviderLabel(ctx, row.Provider))
			}
		}
		text := t("oauth.not_linked")
		if len(names) > 0 {
			text = strings.Join(names, t("settings.comma"))
		}
		out = append(out, settingsRow{Icon: linkIcon(), Label: t("oauth.heading"), Text: text, URL: settingsURL("oauth")})
	}
	if d.PasskeyOK || len(d.Passkeys) > 0 {
		text := t("settings.unset")
		if n := len(d.Passkeys); n > 0 {
			text = t("settings.count", n)
		}
		out = append(out, settingsRow{Icon: passkeyIcon(), Label: "Passkey", Text: text, URL: settingsURL("passkeys")})
	}
	out = append(out,
		settingsRow{Icon: phoneLockIcon(), Label: t("2fa.heading"), Text: pick(d.TwoFactor != nil, t("2fa.on"), t("settings.2fa_unset")), URL: settingsURL("twofactor"), Warn: d.TwoFactor == nil && p.CanMod()},
		settingsRow{Icon: deviceIcon(false, 18), Label: t("device.heading"), Text: t("settings.devices", len(d.Devices)+d.MoreDevices), URL: settingsURL("devices")},
		settingsRow{Icon: envelopeIcon(17), Label: t("settings.dm_heading"), Text: pick(p.User.DmOpen, t("settings.dm_open"), t("settings.dm_closed")), URL: settingsURL("privacy")},
	)
	if d.PushKey != "" {
		text := t("push.row_off")
		if d.PushCount > 0 {
			text = t("push.row_on", d.PushCount)
		}
		out = append(out, settingsRow{Icon: phoneIcon(18), Label: t("push.heading"), Text: text, URL: settingsURL("push")})
	}
	if d.NoticeMail || d.DigestDays > 0 {
		out = append(out, settingsRow{Icon: bellIcon(17), Label: t("note.mail_heading"), Text: pick(d.NoticeMail && p.User.NoticeMail || d.DigestDays > 0 && forum.WantsDigest(p.User), t("note.row_on"), t("note.row_off")), URL: settingsURL("notice")})
	}
	out = append(out,
		settingsRow{Icon: blockIcon(), Label: t("block.heading"), Text: pick(len(d.Blocked) > 0, t("settings.people", len(d.Blocked)), t("settings.nobody")), URL: settingsURL("blocked")},
		settingsRow{Icon: boxIcon(), Label: t("data.heading"), Text: t("settings.data_row"), URL: settingsURL("data")},
	)
	return out
}
