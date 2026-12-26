package views

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/a-h/templ"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 草稿的名字：发帖、回帖、编辑、私信的表单上写着（data-draft），app.js 按"登录的人 + 名字"把写了一半的内容
// 存在这台设备上；除了私信，再存一份到服务器，换台设备能接着写（见 forum 包 drafts.go）。
// 发帖成功时服务器把同样的名字放进 draft_done Cookie，脚本看到就删掉那份草稿。名字只有小写字母、数字和连字符。

// DraftNew 是发新帖的草稿（每人一份，不分版块）。
func DraftNew() string { return forum.DraftNew }

// DraftReply 是在某个主题里回帖的草稿。
func DraftReply(threadID int) string { return forum.DraftKey(forum.DraftReply, threadID) }

// DraftEdit 是编辑某层楼的草稿。
func DraftEdit(postID int) string { return forum.DraftKey(forum.DraftEdit, postID) }

// DraftDM 是给某个人写私信的草稿，只在写它的那台设备上。
func DraftDM(peerID int) string { return "dm-" + strconv.Itoa(peerID) }

// DraftJSON 是服务器上的一份草稿，给页面脚本看的样子。
type DraftJSON struct {
	Rev string             `json:"rev"` // 版本号，空着是没有
	Age int64              `json:"age"` // 多久以前存的（毫秒）。不说几点几分：每台设备的钟可能不一样准
	Now int64              `json:"now"` // 服务器上现在的时间，脚本拿来认出浏览器留着的旧页面
	F   []forum.DraftField `json:"f,omitempty"`
}

// DraftOf 把服务器上的草稿变成给脚本看的样子。
func DraftOf(st *forum.DraftState, now time.Time) DraftJSON {
	d := DraftJSON{Rev: st.Rev, Now: now.UnixMilli(), F: st.Fields}
	if st.Rev != "" {
		d.Age = max(now.Sub(st.At).Milliseconds(), 0)
	}
	return d
}

type draftCtxKey struct{}

type draftCtx struct {
	key, cloud string
	back       bool
}

// WithDraft 在渲染前放进 context：看的人在这个表单（key）里写到一半的那份。st 是 nil 时没查出来，让脚本自己来问。
// back 说明这是提交出错、把刚写的带回来的表单。
func WithDraft(ctx context.Context, key string, st *forum.DraftState, now time.Time, back bool) context.Context {
	d := draftCtx{key: key, back: back}
	if st != nil {
		if b, err := json.Marshal(DraftOf(st, now)); err == nil {
			d.cloud = string(b)
		}
	}
	return context.WithValue(ctx, draftCtxKey{}, d)
}

// draftAttrs 是存到服务器的表单上的草稿属性：名字、服务器上现在的那份、是不是提交出错带回来的。
func draftAttrs(ctx context.Context, key string) templ.Attributes {
	a := templ.Attributes{"data-draft": key, "data-draft-sync": true}
	if d, _ := ctx.Value(draftCtxKey{}).(draftCtx); d.key == key {
		if d.cloud != "" {
			a["data-draft-cloud"] = d.cloud
		}
		a["data-draft-back"] = d.back
	}
	return a
}

// ---- 草稿箱 ----

func (d UserData) draftsTab() bool { return d.Tab == "drafts" }

func draftDropURL(key string) templ.SafeURL { return templ.SafeURL("/drafts/" + key + "/drop") }

// draftWhat 说这是写什么的：新帖、回复，还是编辑几楼。
func draftWhat(ctx context.Context, d forum.DraftItem) string {
	s := i18n.T(ctx, "draft.kind_"+d.Kind)
	if d.Post != nil && d.Post.Floor > 1 {
		s += " " + floorLabel(ctx, d.Post.Floor)
	}
	return s
}

// draftURL 是接着写的地方。
func draftURL(d forum.DraftItem) templ.SafeURL {
	switch {
	case d.Kind == forum.DraftReply && d.Thread != nil:
		return templ.SafeURL(threadPageURL(d.Thread.ID, forum.Pages(d.Thread)) + "#reply")
	case d.Kind == forum.DraftEdit && d.Post != nil:
		return templ.SafeURL(editURL(d.Post.ID))
	}
	return "/new"
}

// draftTitle 是一份草稿的标题：新帖是自己写的那个，回帖、编辑是那个主题的。
func draftTitle(ctx context.Context, d forum.DraftItem) string {
	switch {
	case d.Lost():
		return i18n.T(ctx, "draft.lost")
	case d.Thread != nil:
		return d.Thread.Title
	case d.Title != "":
		return d.Title
	}
	return i18n.T(ctx, "draft.untitled")
}

// draftExcerpt 是一两行摘要，取法和个人主页的回复一样。整份都是引用时从头截。
func draftExcerpt(ctx context.Context, d forum.DraftItem) string {
	if s := forum.Excerpt(d.Body, quoteLabels(ctx)); s != "" {
		return s
	}
	if rs := []rune(d.Body); len(rs) > 120 {
		return string(rs[:120]) + "…"
	}
	return d.Body
}

// draftFull 说明要不要给"看全文"：摘要没说完的才给。写在帖子锁了、删了的地方的，从这里还能抄出来。
func draftFull(ctx context.Context, d forum.DraftItem) bool { return draftExcerpt(ctx, d) != d.Body }
