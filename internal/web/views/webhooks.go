package views

import (
	"context"
	"slices"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// HookState 是一个地址最近的情况，只记在内存里。
type HookState struct {
	At      time.Time // 上次发是什么时候，零值是这次启动以来还没发过
	Err     string    // 上次没送到的原因，空的是送到了
	Sent    int       // 送到了几条
	Waiting int       // 还排着几条
	Dropped int       // 攒太多丢了几条
}

// HooksData 是后台的"群通知"页。
type HooksData struct {
	Items []forum.Webhook
	State map[string]HookState
	NoURL bool   // 没设置对外地址，消息里带不了链接
	Site  string // 站名，每条消息都以它开头

	At     string        // 说的是哪一个，空的是新的那个
	In     forum.Webhook // 没存上时填的
	Errors map[string]string
	Msg    string
	Fail   string // 试的那条没送到
}

func (d HooksData) bad(id string) bool { return d.At == id && len(d.Errors) > 0 }

func (d HooksData) form(w forum.Webhook) forum.Webhook {
	if d.bad(w.ID) {
		return d.In
	}
	if w.ID == "" { // 新的先勾上最常用的
		w.Events = []string{forum.HookThread}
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

func hookEvents(ctx context.Context, w forum.Webhook) string {
	s := ""
	for _, e := range w.Events {
		if s != "" {
			s += i18n.T(ctx, "hook.sep")
		}
		s += i18n.T(ctx, "hook.event."+e)
	}
	return s
}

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
		s = i18n.T(ctx, "hook.last_bad", bakTime(st.At), st.Err)
	case !st.At.IsZero():
		s = i18n.T(ctx, "hook.last_ok", bakTime(st.At), st.Sent)
	}
	if st.Waiting > 0 {
		s += i18n.T(ctx, "hook.waiting", st.Waiting)
	}
	if st.Dropped > 0 {
		s += i18n.T(ctx, "hook.dropped", st.Dropped)
	}
	return s
}
