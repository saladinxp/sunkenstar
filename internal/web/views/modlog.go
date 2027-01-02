package views

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 管理日志页：页头、分类、找的条件、一天一段。连着做的同一件事并成一条，不然批量处理一次就占满一屏。

// ModLogData 是管理日志页。
type ModLogData struct {
	Logs   []*ent.ModLog
	More   bool // 还有更早的
	Gone   map[int]bool
	Filter forum.LogFilter
	Days   int            // 最近多少天，0 是不限
	Counts map[string]int // 各类几条
	Actors []*ent.User    // 做过操作的人
	Of     *ent.User      // 只看对着他的（从版务卡点过来的）
	Loc    *time.Location

	// 页头下面的数字：今天、这七天、这七天改过几次设置
	Today, Week, Sets int
	// 这一页头一天和末一天各有几条（中间几天都在这一页里，数得出来）
	First, Last int
}

// LogDays 是"多久以内"能选的几种，0 是不限。
var LogDays = []int{0, 1, 7, 30, 90, 365}

func (d ModLogData) nums() []bigNum {
	out := []bigNum{{Key: "log.n_today", N: d.Today}, {Key: "log.n_week", N: d.Week}}
	if d.Filter.Settings {
		out = append(out, bigNum{Key: "log.n_sets", N: d.Sets})
	}
	return out
}

func (d ModLogData) kinds() []string {
	return slices.DeleteFunc(slices.Clone(forum.LogKinds), func(k string) bool { return k == forum.LogSetting && !d.Filter.Settings })
}

// url 是同样的条件、换一类、从哪一条往前看的地址。
func (d ModLogData) url(kind string, before int) string {
	q := url.Values{}
	if kind != forum.LogAll {
		q.Set("kind", kind)
	}
	put(q, "q", d.Filter.Query)
	if d.Filter.By > 0 {
		q.Set("by", strconv.Itoa(d.Filter.By))
	}
	if d.Filter.Of > 0 {
		q.Set("of", strconv.Itoa(d.Filter.Of))
	}
	if d.Days > 0 {
		q.Set("days", strconv.Itoa(d.Days))
	}
	if before > 0 {
		q.Set("before", strconv.Itoa(before))
	}
	return withPage("/admin/log", q, 1)
}

func (d ModLogData) olderURL() string {
	return d.url(d.Filter.Kind, d.Logs[len(d.Logs)-1].ID)
}

// filtered 是有没有加条件（分类不算）。
func (d ModLogData) filtered() bool {
	return d.Filter.Query != "" || d.Filter.By > 0 || d.Filter.Of > 0 || d.Days > 0
}

// logDay 是一天。
type logDay struct {
	At   time.Time
	N    int
	Rows []logRow
}

// logRow 是一条，或者并在一起的几条（最新的在前）。
type logRow []*ent.ModLog

func (r logRow) one() *ent.ModLog { return r[0] }

func (d ModLogData) days() []logDay {
	var out []logDay
	for len(d.Logs) > 0 {
		n := 1
		day := dmDay(d.Logs[0].CreatedAt, d.Loc)
		for n < len(d.Logs) && dmDay(d.Logs[n].CreatedAt, d.Loc) == day {
			n++
		}
		out = append(out, logDay{At: d.Logs[0].CreatedAt, N: n, Rows: joinLogs(d.Logs[:n])})
		d.Logs = d.Logs[n:]
	}
	if len(out) > 0 {
		out[0].N = max(out[0].N, d.First)
		last := &out[len(out)-1]
		last.N = max(last.N, d.Last)
	}
	return out
}

// joinLogs 把连着做的同一件事并到一起：同一个人、同一种操作、前后不超过半小时，并且
//   - 对着不同的人，说明一样（批量处理、一次添加几个人）；
//   - 同一个主题里的几层楼，说明一样；
//   - 不同的主题，说明一样（批量处理）；
//   - 后台同一页的设置，十秒以内（一次保存分两处存的）。
func joinLogs(logs []*ent.ModLog) []logRow {
	var out []logRow
	for i, l := range logs {
		if i+1 < len(logs) && withAdd(l, logs[i+1]) {
			continue
		}
		if n := len(out); n > 0 && canJoin(out[n-1], l) {
			out[n-1] = append(out[n-1], l)
			continue
		}
		out = append(out, logRow{l})
	}
	return out
}

// withAdd 是添加用户时顺手生成的那条设密码的链接，和"添加用户"是一件事，不另外列。
func withAdd(l, prev *ent.ModLog) bool {
	return l.Action == modlog.ActionUserResetLink && prev.Action == modlog.ActionUserAdd && l.ActorID == prev.ActorID &&
		l.TargetUserID != nil && prev.TargetUserID != nil && *l.TargetUserID == *prev.TargetUserID && l.CreatedAt.Sub(prev.CreatedAt) < 10*time.Second
}

func canJoin(r logRow, l *ent.ModLog) bool {
	a, z := r[0], r[len(r)-1]
	gap := z.CreatedAt.Sub(l.CreatedAt)
	if a.ActorID != l.ActorID || a.Action != l.Action || gap > 30*time.Minute {
		return false
	}
	if l.Action == modlog.ActionSetting {
		return a.Subject == l.Subject && gap <= 10*time.Second
	}
	if a.Detail != l.Detail && l.Action != modlog.ActionUserDelete || logLongText(l) || (a.ThreadID == nil) != (l.ThreadID == nil) {
		return false
	}
	switch {
	case l.ThreadID == nil:
		return l.TargetUserID != nil && !slices.ContainsFunc(r, func(x *ent.ModLog) bool { return x.TargetUserID == nil || *x.TargetUserID == *l.TargetUserID })
	case l.Floor != nil: // 同一个主题里的几层
		return a.Floor != nil && *a.ThreadID == *l.ThreadID
	}
	return a.Floor == nil && !slices.ContainsFunc(r, func(x *ent.ModLog) bool { return *x.ThreadID == *l.ThreadID })
}

// logArrow 是说明写成"旧的 → 新的"的几种，值是那一项叫什么（文案键）。
var logArrow = map[modlog.Action]string{
	modlog.ActionThreadMove:  "log.f_board",
	modlog.ActionThreadTag:   "log.f_tag",
	modlog.ActionUserTitle:   "log.f_title",
	modlog.ActionUserRole:    "log.f_role",
	modlog.ActionUserCoins:   "coin.name",
	modlog.ActionUserName:    "auth.username",
	modlog.ActionSectionEdit: "log.f_name",
}

// title 是做了什么："禁言 7 天""删了 4 条回复"。
func (r logRow) title(ctx context.Context) string {
	l := r.one()
	name := i18n.T(ctx, logKey(l))
	if len(r) > 1 && l.Floor != nil {
		if key := "log.many." + string(l.Action); i18n.T(ctx, key) != key {
			return i18n.T(ctx, key, len(r))
		}
		return name + " · " + i18n.T(ctx, "log.count", len(r))
	}
	if dur, _, ok := punish(l); ok {
		return i18n.T(ctx, "log.for", name, i18n.T(ctx, "ban.dur."+dur))
	}
	return name
}

// punish 是禁言、封禁的时长和理由。
func punish(l *ent.ModLog) (dur, reason string, ok bool) {
	if l.Action != modlog.ActionUserMute && l.Action != modlog.ActionUserBan {
		return "", "", false
	}
	dur, reason, _ = strings.Cut(l.Detail, " · ")
	return dur, reason, slices.Contains(forum.BanDurations, dur)
}

// target 是对着谁：人名、主题标题、版块名、后台的哪一页。几个人、几个主题的写有几个。
func (r logRow) target(ctx context.Context, gone map[int]bool) (text, href string) {
	l := r.one()
	switch {
	case l.Action == modlog.ActionSetting:
		return adminPageName(ctx, l.Subject)
	case len(r) > 1 && l.ThreadID == nil:
		return i18n.T(ctx, "log.people", len(r)), ""
	case len(r) > 1 && l.Floor == nil:
		return i18n.T(ctx, "log.threads", len(r)), ""
	}
	return logTarget(l, gone)
}

// adminPageName 是后台一页的名字和地址，日志里存的是它在菜单里的代号。
func adminPageName(ctx context.Context, key string) (name, url string) {
	for _, g := range adminGroups(ctx, Page{}) {
		for _, it := range g.Items {
			if it.Key == key {
				return it.Label, it.URL
			}
		}
	}
	if slices.Contains(forum.Plugins, key) {
		return i18n.T(ctx, "plugin."+key), "/admin/plugins/" + key
	}
	return key, ""
}

// changes 是从什么改成了什么。
func (r logRow) changes(ctx context.Context) []logChange {
	l := r.one()
	switch l.Action {
	case modlog.ActionSetting, modlog.ActionBoardEdit:
		var out []logChange
		for i := len(r) - 1; i >= 0; i-- { // 先存的在前
			for _, c := range forum.LogChanges(r[i]) {
				out = append(out, setChangeText(ctx, c))
			}
		}
		return out
	case modlog.ActionThreadEdit:
		if l.Detail == "" && l.Subject == "" { // 主题彻底删除了
			return nil
		}
		return []logChange{{Name: i18n.T(ctx, "log.f_title2"), Old: []string{l.Detail}, New: []string{l.Subject}, Arrow: true}}
	}
	key := logArrow[l.Action]
	old, now, ok := strings.Cut(l.Detail, " → ")
	if key == "" || !ok {
		return nil
	}
	switch l.Action {
	case modlog.ActionUserRole:
		old, now = i18n.T(ctx, roleLabel(user.Role(old))), i18n.T(ctx, roleLabel(user.Role(now)))
	case modlog.ActionUserCoins:
		now, _, _ = strings.Cut(now, "：")
	case modlog.ActionUserTitle, modlog.ActionThreadTag: // 没有的存成 -
		none := func(v string) string {
			if v == "-" {
				return i18n.T(ctx, "log.empty_value")
			}
			return v
		}
		old, now = none(old), none(now)
	}
	return []logChange{{Name: i18n.T(ctx, key), Old: []string{old}, New: []string{now}, Arrow: true}}
}

// why 是理由、说明，没有要说的就是空的。
func (r logRow) why(ctx context.Context) string {
	l := r.one()
	switch l.Action {
	case modlog.ActionSetting, modlog.ActionBoardEdit, modlog.ActionThreadEdit:
		return ""
	case modlog.ActionUserDelete:
		if len(r) > 1 { // 编号写在每个人名字后面
			return ""
		}
	case modlog.ActionUserCoins:
		_, note, _ := strings.Cut(l.Detail, "：")
		return note
	}
	if logLongText(l) {
		return ""
	}
	if _, _, ok := strings.Cut(l.Detail, " → "); ok && logArrow[l.Action] != "" {
		return ""
	}
	if _, reason, ok := punish(l); ok {
		return reason
	}
	return logDetail(ctx, l)
}

// floors 是并在一起的几层楼，从小到大。
func (r logRow) floors() string {
	if len(r) < 2 || r[0].Floor == nil {
		return ""
	}
	var fs []int
	for _, l := range r {
		fs = append(fs, *l.Floor)
	}
	slices.Sort(fs)
	return forum.FloorsText(slices.Compact(fs))
}

// tags 是并在一起的几个人、几个主题。
func (r logRow) tags(gone map[int]bool) []logTag {
	if len(r) < 2 || r[0].Floor != nil || r[0].Action == modlog.ActionSetting {
		return nil
	}
	out := make([]logTag, len(r))
	for i, l := range r {
		out[i].Person = l.ThreadID == nil
		out[i].Name, out[i].URL = logTarget(l, gone)
		if l.Action == modlog.ActionUserDelete {
			out[i].Note = l.Detail
		}
	}
	return out
}

type logTag struct {
	Name, URL string
	Note      string
	Person    bool
}

// logChange 是一项改动写成的字。Old、New 有好几个的是名单：去掉的和加上的。
type logChange struct {
	Name     string
	Old, New []string
	Arrow    bool // 中间画箭头
}

// setChangeText 把日志里存的一项设置写成看得懂的字。
func setChangeText(ctx context.Context, c forum.SetChange) logChange {
	out := logChange{Name: i18n.T(ctx, "setlog."+c.Key)}
	if c.Of != "" {
		out.Name = c.Of + " · " + out.Name
	}
	one := func(v string) []string {
		if v == "" {
			return nil
		}
		return []string{v}
	}
	switch c.Kind {
	case forum.SetDid:
		out.Old, out.New = one(c.Old), one(c.New)
		out.Arrow = c.Old != "" && c.New != ""
	case forum.SetBool:
		on := func(v string) []string {
			if v == "" {
				return []string{i18n.T(ctx, "log.off")}
			}
			return []string{i18n.T(ctx, "log.on")}
		}
		out.Old, out.New, out.Arrow = on(c.Old), on(c.New), true
	case forum.SetSecret, forum.SetLong:
		key := "log.changed"
		if c.Kind == forum.SetSecret {
			key = "log.replaced"
		}
		switch {
		case c.New == "":
			key = "log.cleared"
		case c.Old == "":
			key = "log.filled"
		}
		out.New = []string{i18n.T(ctx, key)}
	case forum.SetList:
		out.Old, out.New = setItemTexts(ctx, c.Old), setItemTexts(ctx, c.New)
	default:
		show := func(v string) []string {
			switch {
			case v == "":
				return []string{i18n.T(ctx, "log.empty_value")}
			case c.Kind == forum.SetWord:
				return []string{i18n.T(ctx, v)}
			case c.Kind == forum.SetTime:
				if t, err := time.Parse(time.RFC3339, v); err == nil {
					return []string{bakTime(ctx, t)}
				}
			}
			return []string{v}
		}
		out.Old, out.New, out.Arrow = show(c.Old), show(c.New), true
	}
	return out
}

// setItemTexts 把名单拆成一个一个，太多时末尾的 "+3" 写成"还有 3 个"。
func setItemTexts(ctx context.Context, v string) []string {
	if v == "" {
		return nil
	}
	list := strings.Split(v, "\n")
	if n, ok := strings.CutPrefix(list[len(list)-1], "+"); ok {
		if n, err := strconv.Atoi(n); err == nil {
			list[len(list)-1] = i18n.T(ctx, "log.more", n)
		}
	}
	return list
}

// logLook 是一种操作的颜色和图标。
func logLook(a modlog.Action) (color, icon string) {
	switch a {
	case modlog.ActionSetting:
		return "gold", "gear"
	case modlog.ActionNoticeSend, modlog.ActionNoticeRecall:
		return "gold", "bell"
	case modlog.ActionUserSame, modlog.ActionUserSameNo, modlog.ActionUserSameUndo:
		return "gold", "same"
	case modlog.ActionUserMute:
		return "red", "mute"
	case modlog.ActionUserBan:
		return "red", "ban"
	case modlog.ActionUserPurge, modlog.ActionUserDelete, modlog.ActionThreadPurge, modlog.ActionPostPurge:
		return "red", "bin"
	case modlog.ActionUserUnban, modlog.ActionUserVerify, modlog.ActionReviewApprove, modlog.ActionHelpAccept:
		icon = "check"
	case modlog.ActionUserAdd:
		icon = "add"
	case modlog.ActionUserName, modlog.ActionUserTitle, modlog.ActionUserEmail, modlog.ActionThreadEdit, modlog.ActionPostEdit:
		icon = "name"
	case modlog.ActionThreadPin, modlog.ActionThreadUnpin:
		icon = "pin"
	case modlog.ActionThreadLock, modlog.ActionThreadUnlock, modlog.ActionThreadTimer, modlog.ActionThreadTimerOff, modlog.ActionThreadAutoLock,
		modlog.ActionThreadAutoUnlock, modlog.ActionUser2faOff, modlog.ActionUserResetLink:
		icon = "lock"
	case modlog.ActionPicsOff, modlog.ActionPicsOn, modlog.ActionPicClear, modlog.ActionPicRemove, modlog.ActionUserAvatar, modlog.ActionUserAvatarOff:
		icon = "pic"
	case modlog.ActionBadgeGive, modlog.ActionBadgeTake, modlog.ActionUserCoins, modlog.ActionVipGive, modlog.ActionVipTake,
		modlog.ActionThreadFeature, modlog.ActionThreadUnfeature:
		icon = "star"
	}
	switch forum.LogKindOf(a) {
	case forum.LogUser:
		color = "green"
		if icon == "" {
			icon = "user"
		}
	case forum.LogBoard:
		color, icon = "purple", "layer"
	default:
		color = "blue"
		if icon == "" {
			icon = "post"
		}
	}
	return color, icon
}

// logIcons 是图标的线条。
var logIcons = map[string]string{
	"gear":  "M4 7h9M17 7h3M4 17h3M11 17h9M13 4.8v4.4M11 14.8v4.4",
	"bell":  "M6.5 16.5V11a5.5 5.5 0 0 1 11 0v5.5L19 18H5zM10.3 20.5h3.4",
	"same":  "M9 17.500a5.500 5.500 0 1 0 0-11 5.500 5.500 0 0 0 0 11zM15 17.500a5.500 5.500 0 1 0 0-11 5.500 5.500 0 0 0 0 11z",
	"mute":  "M5 5l14 14M9 9v3a3 3 0 0 0 4.6 2.5M15 11V7a3 3 0 0 0-5.6-1.5M6.5 11.5a5.5 5.5 0 0 0 8.6 4.6M12 17v3",
	"ban":   "M12 20a8 8 0 1 0 0-16 8 8 0 0 0 0 16zM6.5 6.5l11 11",
	"bin":   "M4.5 7h15M9.5 7V4.8h5V7M6.5 7l.9 12.2h9.2L17.5 7M10.4 10.6v5M13.6 10.6v5",
	"check": "M12 3.8l7 2.7v5.2c0 4.3-2.9 7.2-7 8.6-4.1-1.4-7-4.3-7-8.6V6.5zM9 12l2.2 2.2 4-4.2",
	"add":   "M10 11.5a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7zM3.5 19.5c.6-3.3 3.1-4.8 6.5-4.8 1.3 0 2.5.2 3.5.7M18 14v6M15 17h6",
	"name":  "M4 19.5h16M6 15.5L15.5 6 18 8.5 8.5 18H6z",
	"pin":   "M9 4.5h6l-.8 6 3 3H6.8l3-3zM12 13.5V20",
	"lock":  "M6.5 10.5h11v9h-11zM8.5 10.5V8a3.5 3.5 0 0 1 7 0v2.5M12 14v2.2",
	"pic":   "M4.5 5.5h15v13h-15zM4.5 15.5L9 11.3l4 3.7 2.5-2.2 4 3.5M15.5 9.5v.1",
	"star":  "M12 4l2.4 5 5.4.7-4 3.8 1 5.4L12 16.3l-4.8 2.6 1-5.4-4-3.8 5.4-.7z",
	"user":  "M12 11.5a3.6 3.6 0 1 0 0-7.2 3.6 3.6 0 0 0 0 7.2zM5 19.5c.7-3.4 3.4-5 7-5s6.3 1.6 7 5",
	"layer": "M12 4l8.5 4.3-8.5 4.3L3.5 8.3zM4 12.3l8 4 8-4M4 16l8 4 8-4",
	"post":  "M6 4.5h8l4 4v11H6zM14 4.5v4h4M9 13h6M9 16h4",
}

// logWeek 是日子后面的"12 月 27 日，周日"。昨天以前的，标题已经写了月日，只补一个星期几。
func logWeek(ctx context.Context, t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	t = t.In(loc)
	week := i18n.T(ctx, "log.week_"+strconv.Itoa(int(t.Weekday())))
	if name := dmDayLabel(ctx, t, loc); name != i18n.T(ctx, "dm.today") && name != i18n.T(ctx, "dm.yesterday") {
		return week
	}
	return i18n.T(ctx, "log.date_week", i18n.T(ctx, "dm.day", int(t.Month()), t.Day()), week)
}

// FindLogWords 看搜的词对上了哪几种操作、后台的哪几页、哪几项设置：日志里存的是代号，直接搜存的字搜不到"禁言""人机验证"。
func FindLogWords(ctx context.Context, q string) (actions, pages, codes []string) {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return nil, nil, nil
	}
	hit := func(text string) bool { return strings.Contains(strings.ToLower(text), q) }
	for _, a := range forum.LogActions() {
		if hit(i18n.T(ctx, "log."+string(a))) {
			actions = append(actions, string(a))
		}
	}
	for _, g := range adminGroups(ctx, Page{}) {
		for _, it := range g.Items {
			if hit(it.Label) {
				pages = append(pages, it.Key)
			}
		}
	}
	for _, k := range forum.Plugins {
		if hit(i18n.T(ctx, "plugin."+k)) {
			pages = append(pages, k)
		}
	}
	for _, k := range i18n.Keys("setlog.") {
		if hit(i18n.T(ctx, k)) && len(codes) < 12 {
			codes = append(codes, strings.TrimPrefix(k, "setlog."))
		}
	}
	return actions, pages, codes
}

func logKey(l *ent.ModLog) string { return "log." + string(l.Action) }

// logDetail 是日志"说明"一栏：大多数操作直接显示原因，处罚类的把时长、次数翻译成文字。
func logDetail(ctx context.Context, l *ent.ModLog) string {
	switch l.Action {
	case modlog.ActionUserMute, modlog.ActionUserBan:
		dur, reason, _ := strings.Cut(l.Detail, " · ")
		if !slices.Contains(forum.BanDurations, dur) {
			return l.Detail
		}
		if reason == "" {
			return i18n.T(ctx, "ban.dur."+dur)
		}
		return i18n.T(ctx, "ban.dur."+dur) + " · " + reason
	case modlog.ActionUserUnban:
		if l.Detail == "mute" || l.Detail == "ban" {
			return i18n.T(ctx, "ban.kind."+l.Detail)
		}
	case modlog.ActionUserPurge:
		if n, err := strconv.Atoi(l.Detail); err == nil {
			return i18n.T(ctx, "log.purged", n)
		}
	case modlog.ActionVipGive, modlog.ActionVipTake:
		// 外接应用给的、退的，后面跟着是哪个应用。
		days, app, byApp := strings.Cut(l.Detail, " · ")
		if n, err := strconv.Atoi(days); err == nil {
			if byApp {
				return i18n.T(ctx, "vip.adds", n) + " · " + app
			}
			return i18n.T(ctx, "vip.adds", n)
		}
	case modlog.ActionThreadSlow, modlog.ActionThreadTimer:
		return paceLogText(ctx, l)
	case modlog.ActionBoardDelete:
		if n, to, ok := strings.Cut(l.Detail, " → "); ok {
			return i18n.T(ctx, "log.board_moved", n, to)
		}
	case modlog.ActionReportDismiss:
		if n, err := strconv.Atoi(l.Detail); err == nil {
			return i18n.T(ctx, "log.dismissed", n)
		}
	case modlog.ActionPicClear, modlog.ActionPicRemove:
		kinds := strings.Fields(l.Detail)
		for i, k := range kinds {
			kinds[i] = i18n.T(ctx, "picreview.k."+k)
		}
		return joinNames(ctx, kinds)
	case modlog.ActionNoticeSend:
		// 发给谁记的是代号，指定几个人时后面接着名字。
		to, names, _ := strings.Cut(l.Detail, " ")
		if to == "some" {
			return joinNames(ctx, strings.Fields(names))
		}
		if slices.Contains(forum.NoteAudiences, to) {
			return i18n.T(ctx, "note.to."+to)
		}
	}
	return l.Detail
}

// logTarget 是一条日志指向的东西：主题（和楼层）或用户。gone 是账号已经没了的人，见 forum.LogsGone。
func logTarget(l *ent.ModLog, gone map[int]bool) (text, href string) {
	switch {
	case l.ThreadID != nil && l.Subject == "": // 彻底删除了，不留标题
		return "#" + strconv.Itoa(*l.ThreadID), ""
	case l.ThreadID != nil:
		floor := 1
		if l.Floor != nil {
			floor = *l.Floor
		}
		return l.Subject, floorURL(*l.ThreadID, floor)
	case l.Action == modlog.ActionReviewReject, l.Action == modlog.ActionUserDelete, l.TargetUserID != nil && gone[*l.TargetUserID]:
		return l.Subject, "" // 驳回的新主题没发出来过；账号没了就没有主页，名字还可能被别人注册走
	case l.Subject != "":
		return l.Subject, userURL(l.Subject)
	}
	return "", ""
}

// logFloor 是日志里的楼层号（1 楼不单独写）。
func logFloor(l *ent.ModLog) int {
	if l.Floor == nil || *l.Floor <= 1 {
		return 0
	}
	return *l.Floor
}

// logLongText 表示说明是被改掉的原文，比较长，折叠起来显示。
// logLongKey 是折起来的说明的标题：编辑是被改掉的原文，驳回是理由和原文。
func logLongKey(l *ent.ModLog) string {
	if l.Action == modlog.ActionReviewReject {
		return "log.held_text"
	}
	return "log.old_text"
}

func logLongText(l *ent.ModLog) bool {
	return (l.Action == modlog.ActionPostEdit || l.Action == modlog.ActionReviewReject) && l.Detail != ""
}

// notOf 是同样的条件，不只看这个人。
func (d ModLogData) notOf() string {
	d.Filter.Of = 0
	return d.url(d.Filter.Kind, 0)
}
