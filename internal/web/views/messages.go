package views

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// InboxData 是私信列表页。
type InboxData struct {
	Me      *ent.User
	Items   []*ent.Conversation // 带着双方用户
	Last    map[int]*ent.Message
	Page    int
	HasMore bool
	To      string // "写给"框里填的名字（找不到人时保留）
	Error   string // i18n 键
}

// DMData 是和一个人的对话页。
type DMData struct {
	Me       *ent.User
	Peer     *ent.User
	CanSame  bool              // 能去查他和别人是不是同一个人
	Conv     *ent.Conversation // 还没有对话时为 nil
	Messages []*ent.Message    // 从旧到新
	More     bool              // 前面还有更早的
	Before   int               // 正在往前翻（?before=），为 0 时看的是最新的
	Send     error             // 能不能发（nil 表示能发）
	Body     string            // 没开 JS 时发送失败，保留写的内容
	Error    string            // 发送失败的原因（已经翻译好）
	Loc      *time.Location    // 站点时区：没开 JS 时按它分日子
}

// DMItems 是对话里的一段消息（发送、实时收到、往前翻时返回的片段）。
type DMItems struct {
	Me       *ent.User
	Peer     *ent.User
	Messages []*ent.Message
	Loc      *time.Location
	// Older 不为空时片段开头带上"更早的消息"按钮（往前翻时还有更早的）。
	Older string
}

func dmURL(name string) string { return "/messages/" + url.PathEscape(name) }

// DMURL 是和 name 的对话页地址。
func DMURL(name string) string { return dmURL(name) }

func dmOlderURL(name string, before int) string {
	return dmURL(name) + "?before=" + strconv.Itoa(before)
}

func dmOlderFrag(name string, before int) string {
	return dmURL(name) + "/older?before=" + strconv.Itoa(before)
}

func (d DMData) items() DMItems {
	return DMItems{Me: d.Me, Peer: d.Peer, Messages: d.Messages, Loc: d.Loc}
}

// olderURL 是"更早的消息"的地址；前面没有了时为空。
func (d DMData) olderURL() string {
	if !d.More || len(d.Messages) == 0 {
		return ""
	}
	return dmOlderURL(d.Peer.Username, d.Messages[0].ID)
}

func (d DMData) olderFrag() string {
	if !d.More || len(d.Messages) == 0 {
		return ""
	}
	return dmOlderFrag(d.Peer.Username, d.Messages[0].ID)
}

// lastID 是页面上最新一条消息的 ID（实时收新消息从它往后取）。
func (d DMData) lastID() int {
	if n := len(d.Messages); n > 0 {
		return d.Messages[n-1].ID
	}
	return 0
}

// sendNote 是不能发时输入框位置显示的话。
func (d DMData) sendNote(ctx context.Context) string {
	switch {
	case errors.Is(d.Send, forum.ErrDMSelf):
		return i18n.T(ctx, "dm.self")
	case errors.Is(d.Send, forum.ErrDMGone):
		return i18n.T(ctx, "dm.gone")
	case errors.Is(d.Send, forum.ErrDMClosed):
		return i18n.T(ctx, "dm.closed", d.Peer.Username)
	case errors.Is(d.Send, forum.ErrBlocked):
		return i18n.T(ctx, "dm.blocked", d.Peer.Username)
	case errors.Is(d.Send, forum.ErrBlockedBy):
		return i18n.T(ctx, "dm.unavailable", d.Peer.Username)
	case errors.Is(d.Send, forum.ErrMuted):
		return i18n.T(ctx, "dm.muted")
	case errors.Is(d.Send, forum.ErrUnverified):
		return i18n.T(ctx, "err.unverified")
	}
	return i18n.T(ctx, "err.forbidden")
}

// DMErrKey 是发私信失败时给用户看的文案键；不是用户能改正的错误时返回空。
func DMErrKey(err error) string {
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		return fe["body"]
	case errors.Is(err, forum.ErrDMSelf):
		return "dm.self"
	case errors.Is(err, forum.ErrDMGone):
		return "dm.gone"
	case errors.Is(err, forum.ErrDMClosed):
		return "dm.closed_short"
	case errors.Is(err, forum.ErrBlocked):
		return "dm.blocked_short"
	case errors.Is(err, forum.ErrBlockedBy):
		return "dm.unavailable_short"
	case errors.Is(err, forum.ErrMuted):
		return "dm.muted"
	case errors.Is(err, forum.ErrUnverified):
		return "err.unverified"
	case errors.Is(err, forum.ErrDMTooFast):
		return "err.dm_fast"
	case errors.Is(err, forum.ErrDMNewLimit):
		return "err.dm_new_limit"
	}
	return ""
}

// convPeer 是收件箱里一个对话的对方。
func convPeer(c *ent.Conversation, me int) *ent.User {
	if c.UserA == me {
		return c.Edges.PeerB
	}
	return c.Edges.PeerA
}

// dmDay 是消息在站点时区里的日期（没开 JS 时按它分日子；开了 JS 换成访客自己的时区）。
func dmDay(t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	return t.In(loc).Format(time.DateOnly)
}

func dmClock(t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	return t.In(loc).Format("15:04")
}

// dmDayLabel 是日子分隔线上的字（通知页按天分段也用它）：今天、昨天，今年的只写月日，往年的带上年份。
func dmDayLabel(ctx context.Context, t time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	t = t.In(loc)
	now := time.Now().In(loc)
	switch t.Format(time.DateOnly) {
	case now.Format(time.DateOnly):
		return i18n.T(ctx, "dm.today")
	case now.AddDate(0, 0, -1).Format(time.DateOnly):
		return i18n.T(ctx, "dm.yesterday")
	}
	if t.Year() == now.Year() {
		return i18n.T(ctx, "dm.day", int(t.Month()), t.Day())
	}
	return i18n.T(ctx, "dm.day_year", t.Year(), int(t.Month()), t.Day())
}

// dmStep 是渲染一条消息时要知道的：要不要先画日子分隔线，是不是接着上一条（同一个人、五分钟内）。
type dmStep struct {
	M    *ent.Message
	Mine bool
	Day  bool // 前面画一条日子分隔线
	Cont bool // 接着上一条说的：不再显示头像，贴紧一点
}

// dmGroupGap 是"接着上一条说"的最长间隔。
const dmGroupGap = 5 * time.Minute

func (d DMItems) steps() []dmStep {
	out := make([]dmStep, len(d.Messages))
	for i, m := range d.Messages {
		st := dmStep{M: m, Mine: m.SenderID == d.Me.ID && d.Peer.ID != d.Me.ID, Day: true}
		if i > 0 {
			prev := d.Messages[i-1]
			st.Day = dmDay(prev.CreatedAt, d.Loc) != dmDay(m.CreatedAt, d.Loc)
			st.Cont = !st.Day && prev.SenderID == m.SenderID && m.CreatedAt.Sub(prev.CreatedAt) < dmGroupGap
		}
		out[i] = st
	}
	return out
}

// sender 是一条消息的作者。
func (d DMItems) sender(m *ent.Message) *ent.User {
	if m.SenderID == d.Me.ID {
		return d.Me
	}
	return d.Peer
}

// inboxExcerpt 是收件箱里最后一条消息的摘要，自己发的前面加上"你："。
func inboxExcerpt(ctx context.Context, m *ent.Message, me int) string {
	if m == nil {
		return ""
	}
	text := Excerpt(m.BodyHTML, 80)
	if text == "" {
		text = i18n.T(ctx, "dm.no_text")
	}
	if m.SenderID == me {
		return i18n.T(ctx, "dm.you") + text
	}
	return text
}

func dmBadgeTitle(ctx context.Context, n int) string {
	if n > 0 {
		return i18n.T(ctx, "dm.badge_n", n)
	}
	return i18n.T(ctx, "dm.heading")
}

func inboxPrev(d InboxData) string {
	if d.Page <= 1 {
		return ""
	}
	return pagedInbox(d.Page - 1)
}

func inboxNext(d InboxData) string {
	if !d.HasMore {
		return ""
	}
	return pagedInbox(d.Page + 1)
}

func pagedInbox(page int) string {
	if page <= 1 {
		return "/messages"
	}
	return "/messages?page=" + strconv.Itoa(page)
}
