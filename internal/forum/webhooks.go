package forum

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/hook"
	"sunkenstar/internal/i18n"
)

// Webhook：有新帖、有人举报时，往站长填的地址发一条，群机器人或者自己写的程序收。
// 存在设置里（JSON），跟着备份和搬家走。什么时候发、发什么见 web/webhooks.go，各家的格式见 hook 包。

const (
	webhooksKey = "webhooks"

	MaxWebhooks    = 10
	MaxWebhookName = 30
	maxWebhookURL  = 1000
)

// 能选的几件事。名字也是 JSON 里的 event，别人的程序认它，定了就不改。
const (
	HookThread = "thread.created"  // 有新主题
	HookPost   = "post.created"    // 有新回帖（楼中楼不算，见 HookComment）
	HookUser   = "user.registered" // 有人注册
	HookReport = "report.created"  // 有人举报，或者敏感词、AI 自动举报
	HookHeld   = "held.created"    // 有帖子等审核

	HookEdit      = "post.updated"    // 改了帖子
	HookDelete    = "post.deleted"    // 删了（或者先藏起来了）一层楼、整个主题
	HookComment   = "comment.created" // 有新的楼中楼
	HookUncomment = "comment.deleted" // 删了一条楼中楼
	HookReact     = "post.reacted"    // 点了表情
	HookTip       = "post.tipped"     // 打赏了星砂
	HookFeatured  = "thread.featured" // 加了精华
	HookAccept    = "post.accepted"   // 求助帖采纳了回答
	HookCheckin   = "user.checkin"    // 签到
	HookLevel     = "user.level"      // 升级
	HookOrder     = "shop.ordered"    // 有人在商城换了东西（见 shop.go）

	HookPing = "ping" // 后台点"试一下"
)

// WebhookEvents 是能选的几件事，后台按这个顺序列。
var WebhookEvents = []string{
	HookThread, HookPost, HookUser, HookReport, HookHeld,
	HookEdit, HookDelete, HookComment, HookUncomment, HookReact, HookTip, HookFeatured, HookAccept, HookCheckin, HookLevel, HookOrder,
}

// tell 是一件只有 Webhook 关心的事。
func (s *Service) tell(tx *ent.Tx, name string, e Event) {
	e.Kind, e.Name = EventHook, name
	s.emit(tx, e)
}

// tellLevel 在经验从 was 涨到 now、升了级时说一声。
func (s *Service) tellLevel(tx *ent.Tx, userID, was, now int) {
	if n := LevelOf(now).N; n > LevelOf(was).N {
		s.tell(tx, HookLevel, Event{Users: []int{userID}, N: n})
	}
}

// Webhook 是一个要通知的地方。
type Webhook struct {
	ID     string   `json:"id" log:"-"`
	Name   string   `json:"name"`
	URL    string   `json:"url" log:"secret"` // 群机器人的网址里带着令牌
	Secret string   `json:"secret" log:"-"`   // 签名用的密钥，新建时生成
	Events []string `json:"events" log:"long"`
	Off    bool     `json:"off,omitempty"`
}

// Kind 是收消息的是哪一家。
func (w Webhook) Kind() hook.Kind { return hook.KindOf(w.URL) }

// Wants 说明要不要通知它这件事。
func (w Webhook) Wants(event string) bool { return !w.Off && slices.Contains(w.Events, event) }

// Webhooks 是全部要通知的地方。有缓存，常读也不要紧。
func (s *Service) Webhooks(ctx context.Context) (ws []Webhook, err error) {
	err = s.loadJSON(ctx, webhooksKey, &ws)
	return ws, err
}

// SaveWebhook 新建（ID 是空的）或者修改一个。密钥只在新建时生成，改的时候留着原来的。只有管理员能做。
func (s *Service) SaveWebhook(ctx context.Context, actor *ent.User, w Webhook) (Webhook, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return w, ErrForbidden
	}
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	ws, err := s.Webhooks(ctx)
	if err != nil {
		return w, err
	}
	w.Name = strings.Join(strings.Fields(w.Name), " ")
	w.URL = strings.TrimSpace(w.URL)
	w.Events = slices.DeleteFunc(slices.Clone(WebhookEvents), func(e string) bool { return !slices.Contains(w.Events, e) })
	fe := FormError{}
	if w.Name == "" || utf8.RuneCountInString(w.Name) > MaxWebhookName {
		fe["name"] = i18n.With("err.hook_name", strconv.Itoa(MaxWebhookName))
	}
	if len(w.URL) > maxWebhookURL || !hook.CheckURL(w.URL) {
		fe["url"] = "err.hook_url"
	}
	if len(w.Events) == 0 {
		fe["events"] = "err.hook_events"
	}
	if w.ID == "" && len(ws) >= MaxWebhooks {
		fe["name"] = i18n.With("err.hook_many", strconv.Itoa(MaxWebhooks))
	}
	if len(fe) > 0 {
		return w, fe
	}
	ws = slices.Clone(ws)
	ch := []SetChange{{Kind: SetDid, Key: "hooks.add", New: w.Name}}
	if w.ID == "" {
		w.ID, w.Secret = randomHex(6), randomHex(24)
		ws = append(ws, w)
	} else {
		i := slices.IndexFunc(ws, func(x Webhook) bool { return x.ID == w.ID })
		if i < 0 {
			return w, ErrNotFound
		}
		w.Secret = ws[i].Secret
		if ch = SetDiff("hooks", ws[i], w); len(ch) > 0 && ch[0].Key != "hooks.name" {
			ch = append([]SetChange{{Kind: SetDid, Key: "hooks.edit", New: w.Name}}, ch...)
		}
		ws[i] = w
	}
	return w, s.saveJSON(ctx, actor, "hooks", ch, webhooksKey, ws, false)
}

// DeleteWebhook 删掉一个。
func (s *Service) DeleteWebhook(ctx context.Context, actor *ent.User, id string) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	ws, err := s.Webhooks(ctx)
	if err != nil {
		return err
	}
	left := slices.DeleteFunc(slices.Clone(ws), func(x Webhook) bool { return x.ID == id })
	if len(left) == len(ws) {
		return ErrNotFound
	}
	name := ws[slices.IndexFunc(ws, func(x Webhook) bool { return x.ID == id })].Name
	return s.saveJSON(ctx, actor, "hooks", []SetChange{{Kind: SetDid, Key: "hooks.delete", Old: name}}, webhooksKey, left, len(left) == 0)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // 不会失败，系统没有随机数时直接崩掉
	return hex.EncodeToString(b)
}
