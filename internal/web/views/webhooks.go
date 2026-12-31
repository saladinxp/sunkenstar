package views

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/hook"
	"sunkenstar/internal/i18n"
)

// HookState 是一个地址最近的情况。除了还排着几条，都只记在内存里。
type HookState struct {
	At      time.Time // 上次发是什么时候，零值是这次启动以来还没发过
	Err     string    // 上次没送到的原因，空的是送到了
	Sent    int       // 送到了几条
	Waiting int       // 还排着几条
	Next    time.Time // 没送到，等着再试：几点再试，零值是没在等
	Dropped int       // 攒太多丢了几条
	Old     int       // 过了一天还没送到，丢了几条
}

// HooksData 是后台的"群通知"页。
type HooksData struct {
	Items []forum.Webhook
	State map[string]HookState
	NoURL bool   // 没设置对外地址，消息里带不了链接
	URL   string // 对外地址，空的是没设
	Site  string // 站名，每条消息都以它开头

	At     string        // 说的是哪一个，空的是新的那个
	In     forum.Webhook // 没存上时填的
	For    string        // 没加上时选的是哪一家
	Set    string        // 没加上时选的是哪一套（见 HookSet）
	Open   bool          // 说的那一个点开着
	Errors map[string]string
	Msg    string
	Fail   string // 试的那条没送到
}

func (d HooksData) bad(id string) bool { return d.At == id && len(d.Errors) > 0 }

func (d HooksData) open(id string) bool {
	return d.At == id && (d.Open || d.Fail != "" || len(d.Errors) > 0)
}

// set 是"加一个"里选着的那一套。
func (d HooksData) set() string {
	if !d.bad("") {
		return hookSets[0]
	}
	if slices.Contains(hookSets, d.Set) {
		return d.Set
	}
	return "pick"
}

// hookNums 是页头下面的三个数：接着几个、这次启动以来送到几条、几个地址上次没送到。
func hookNums(d HooksData) []bigNum {
	on, sent, bad := 0, 0, 0
	for _, w := range d.Items {
		if w.Off {
			continue
		}
		on++
		sent += d.State[w.ID].Sent
		if d.State[w.ID].Err != "" {
			bad++
		}
	}
	return []bigNum{{Key: "hook.n_on", N: on}, {Key: "hook.n_sent", N: sent}, {Key: "hook.n_bad", N: bad, Bad: true}}
}

// hookKinds 是能接的几家，hookSteps 是每一家的地址从哪来：前一个是标题，后面几句连着说。
var (
	hookKinds = []hook.Kind{hook.Feishu, hook.DingTalk, hook.WeCom, hook.Discord, hook.Slack, hook.JSON}
	hookSteps = map[hook.Kind][]string{
		hook.Feishu: {"bot_t", "bot", "word"}, hook.DingTalk: {"bot_t", "bot", "word"}, hook.WeCom: {"bot_t", "bot"},
		hook.Discord: {"discord_t", "discord"}, hook.Slack: {"slack_t", "slack"}, hook.JSON: {"json_t", "json"},
	}
)

// hookStep 是第一步要做的，每家一段话。要填站名的那几家在站名那里断开，页面上把它写粗；不用填的 name 是空的。
func hookStep(ctx context.Context, k hook.Kind, site string) (before, name, after string) {
	s := ""
	for _, x := range hookSteps[k][1:] {
		s += i18n.T(ctx, "hook.step."+x)
	}
	before, after, ok := strings.Cut(s, "%s")
	if ok {
		name = site
	}
	return before, name, after
}

func hookKindName(ctx context.Context, k hook.Kind) string {
	if k.Chat() {
		return i18n.T(ctx, "hook.kind."+string(k))
	}
	return i18n.T(ctx, "hook.mine")
}

func hookURLName(ctx context.Context, k hook.Kind) string {
	if k.Chat() {
		return i18n.T(ctx, "hook.url_bot")
	}
	return i18n.T(ctx, "hook.url")
}

// HookName 是加的时候没起名字的叫什么，和 ws 里的重了就在后面加个数。
func HookName(ctx context.Context, k hook.Kind, ws []forum.Webhook) string {
	base := hookKindName(ctx, k)
	if k.Chat() {
		base = i18n.T(ctx, "hook.name_chat", base)
	}
	name := base
	for n := 2; slices.ContainsFunc(ws, func(w forum.Webhook) bool { return w.Name == name }); n++ {
		name = base + " " + strconv.Itoa(n)
	}
	return name
}

// hookGroup 是几件该发到同一个地方的事。
type hookGroup struct {
	Key    string
	Hint   bool
	Events []string
}

var hookGroups = []hookGroup{
	{"mods", true, []string{forum.HookReport, forum.HookHeld, forum.HookUser, forum.HookOrder}},
	{"big", false, []string{forum.HookThread, forum.HookFeatured, forum.HookAccept, forum.HookLevel}},
	{"loud", true, []string{forum.HookPost, forum.HookComment, forum.HookReact, forum.HookTip, forum.HookCheckin}},
	{"sync", false, []string{forum.HookEdit, forum.HookDelete, forum.HookUncomment}},
}

// hookSets 是加的时候能直接选的几套，pick 是一样一样选。
var hookSets = []string{"big", "mods", "all", "pick"}

// HookSet 是 name 那一套通知哪几件事；一样一样选的、不认识的返回 false。
func HookSet(name string) ([]string, bool) {
	switch name {
	case "big":
		return []string{forum.HookThread, forum.HookFeatured, forum.HookAccept}, true
	case "mods":
		return []string{forum.HookReport, forum.HookHeld, forum.HookUser}, true
	case "all":
		return forum.WebhookEvents, true
	}
	return nil, false
}

func hookSetName(ctx context.Context, s string) string {
	if s == "all" {
		return i18n.T(ctx, "hook.set.all", len(forum.WebhookEvents))
	}
	return i18n.T(ctx, "hook.set."+s)
}

// hookSetEvents 写在选项上，预览跟着选的变（app.js 的 data-hook-form）。
func hookSetEvents(s string) string {
	es, _ := HookSet(s)
	return strings.Join(es, " ")
}

// hookEgs 是预览里最多几条。
const hookEgs = 3

// hookEg 是一件事发到群里的样子，一行一个，拿编的帖子举例；几行、带什么链接都和真的一样（见 web 包的 hookData）。
func hookEg(ctx context.Context, e string) (lines []string, link string) {
	t := func(k string, args ...any) string { return i18n.T(ctx, "hook.text."+k, args...) }
	title, who, floor := i18n.T(ctx, "hook.eg.title"), i18n.T(ctx, "hook.eg.who"), 3
	body, link := i18n.T(ctx, "hook.eg.body"), FloorURL(12, floor)
	switch e {
	case forum.HookThread:
		return []string{t("thread", title, who, i18n.T(ctx, "hook.eg.board")), body}, FloorURL(12, 1)
	case forum.HookFeatured:
		return []string{t("featured", title)}, FloorURL(12, 1)
	case forum.HookAccept:
		return []string{t("accept", title, who, floor)}, link
	case forum.HookLevel:
		return []string{t("level", who, 5)}, UserURL(who)
	case forum.HookReport:
		return []string{t("report", title, floor), i18n.T(ctx, "report.reason.spam")}, "/admin/reports"
	case forum.HookHeld:
		return []string{t("held_thread")}, "/admin/review"
	case forum.HookUser:
		return []string{t("user", who)}, UserURL(who)
	case forum.HookOrder:
		return []string{t("order", who, 60, i18n.T(ctx, "hook.eg.item"))}, ""
	case forum.HookPost:
		return []string{t("post", who, title, floor), body}, link
	case forum.HookComment:
		return []string{t("comment", who, title, floor), body}, link
	case forum.HookReact:
		return []string{t("react", who, "👍", title, floor)}, link
	case forum.HookTip:
		return []string{t("tip", who, 10, title, floor)}, link
	case forum.HookCheckin:
		return []string{t("checkin", who, 7)}, UserURL(who)
	case forum.HookEdit:
		return []string{t("edit", who, title, floor)}, link
	case forum.HookDelete:
		return []string{t("deleted_post", 12, floor)}, ""
	case forum.HookUncomment:
		return []string{t("deleted_comment", 12, floor)}, ""
	}
	return nil, ""
}

// hookJSON 是程序收到的大概样子，字段见 web 包的 hookBody。
func hookJSON(d HooksData, w forum.Webhook) string {
	e := forum.HookThread
	if len(w.Events) > 0 {
		e = w.Events[0]
	}
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	return "{\n  \"event\": " + q(e) + ",\n  \"id\": \"9f3a…\",\n  \"time\": \"…\",\n  \"site\": {\n    \"name\": " + q(d.Site) + ",\n    \"url\": " + q(d.URL) + "\n  },\n  \"data\": { … }\n}"
}

// hookTags 是卡片上列出来的几样，太多的只列三样。
func hookTags(ctx context.Context, w forum.Webhook) string {
	var out []string
	for _, g := range hookGroups {
		for _, e := range g.Events {
			if hookOn(w, e) {
				out = append(out, i18n.T(ctx, "hook.event."+e))
			}
		}
	}
	if n := len(out) - 3; n > 1 {
		out = append(out[:3], i18n.T(ctx, "hook.more_n", n))
	}
	return strings.Join(out, i18n.T(ctx, "hook.sep"))
}

// hookDot 是卡片上那个点：没送到是红的，停用的、还没发过的是灰的。
func hookDot(w forum.Webhook, st HookState) string {
	switch {
	case w.Off:
		return "ap-dot-idle"
	case st.Err != "":
		return "ap-dot-bad"
	case st.At.IsZero():
		return "ap-dot-idle"
	}
	return ""
}

// HookWhy 把没送到的原因说成人话，认不出来的照原样。err 是 hook.Error 写出来的：
// 对方回了话的以状态码开头，没连上的是 Go 的英文。
func HookWhy(ctx context.Context, err string) string {
	low, k := strings.ToLower(err), ""
	has := func(ss ...string) bool {
		return slices.ContainsFunc(ss, func(s string) bool { return strings.Contains(low, s) })
	}
	code, _ := strconv.Atoi(strings.SplitN(err, " ", 2)[0])
	switch {
	case has("connection refused"):
		k = "refused"
	case has("no such host"):
		k = "dns"
	case has("timeout", "deadline exceeded"):
		k = "slow"
	case has("x509", "tls:", "certificate"):
		k = "tls"
	case has("key words not found", "keywords not in content"):
		k = "word"
	case has("sign match fail", "签名不匹配"):
		k = "sign"
	case code == 429 || has("(45009)", "(130101)", "(11232)"):
		k = "fast"
	case code == 401 || code == 403 || code == 404 || code == 410:
		k = "gone"
	case code >= 500:
		k = "theirs"
	default:
		return err
	}
	return i18n.T(ctx, "hook.why."+k)
}

func (d HooksData) form(w forum.Webhook) forum.Webhook {
	if d.bad(w.ID) {
		return d.In
	}
	if w.ID == "" { // 新的先选最常用的那一套
		w.Events, _ = HookSet(hookSets[0])
	}
	return w
}

func (d HooksData) errAt(ctx context.Context, id, field string) string {
	if d.At != id {
		return ""
	}
	return errText(ctx, d.Errors, field)
}

func hookOn(w forum.Webhook, event string) bool { return slices.Contains(w.Events, event) }

func hookDOM(id string) string {
	if id == "" {
		return "hook-new"
	}
	return "hook-" + id
}

func hookPost(id, act string) string {
	u := "/admin/webhooks"
	if id != "" {
		u += "/" + id
	}
	if act != "" {
		u += "/" + act
	}
	return u
}

// hookLast 是上次发得怎么样的一句话。
func hookLast(ctx context.Context, st HookState) string {
	s := i18n.T(ctx, "hook.none")
	switch {
	case st.Err != "":
		why := HookWhy(ctx, st.Err)
		if why != st.Err { // 原话也留着，查毛病时用得上
			why = i18n.T(ctx, "hook.last_why", why, st.Err)
		}
		s = i18n.T(ctx, "hook.last_bad", bakTime(ctx, st.At), why)
	case !st.At.IsZero():
		s = i18n.T(ctx, "hook.last_ok", bakTime(ctx, st.At), st.Sent)
	}
	switch {
	case st.Waiting > 0 && !st.Next.IsZero():
		s += i18n.T(ctx, "hook.waiting_next", st.Waiting, bakTime(ctx, st.Next))
	case st.Waiting > 0:
		s += i18n.T(ctx, "hook.waiting", st.Waiting)
	}
	if st.Dropped > 0 {
		s += i18n.T(ctx, "hook.dropped", st.Dropped)
	}
	if st.Old > 0 {
		s += i18n.T(ctx, "hook.old", st.Old)
	}
	return s
}
