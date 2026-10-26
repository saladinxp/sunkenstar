package views

import (
	"context"
	"strconv"

	"github.com/a-h/templ"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// EmojiAdminData 是后台"表情包"页。
type EmojiAdminData struct {
	Packs  []forum.EmojiPackView
	Upload bool // 能不能传图
	MaxMB  int
	// Msg 是刚做完的事（"传好了 3 张"），Fail 是没做成的（"没传上：a.bmp（不是图片）"），At 是在哪个表情包（0 表示新建表情包那里）。
	Msg, Fail string
	At        int
	// 新建表情包的表单和错误；Errors 也用来放某个表情包上的错误（键是 pack_name、code）。
	New    forum.EmojiPackInput
	Errors map[string]string
}

// errAt 是表情包 id 上的错误（At 对得上时）。
func (d EmojiAdminData) errAt(ctx context.Context, id int, field string) string {
	if d.At != id {
		return ""
	}
	return errText(ctx, d.Errors, field)
}

// emojiPackName 是表情包的名字：内置的按界面语言显示。
func emojiPackName(ctx context.Context, p *ent.EmojiPack) string {
	if p.Builtin != "" {
		return i18n.T(ctx, "emoji.pack."+p.Builtin)
	}
	return p.Name
}

// emojiName 是表情在面板里的提示：内置的带上名字（"开心 :happy:"），自己传的只有代码。
func emojiName(ctx context.Context, v forum.EmojiPackView, e *ent.Emoji) string {
	if v.Builtin() {
		return i18n.T(ctx, "emoji."+v.Pack.Builtin+"."+e.Code) + " :" + e.Code + ":"
	}
	return ":" + e.Code + ":"
}

// emojiPackIcon 是表情包的小图：第一张表情；空的表情包没有。
func emojiPackIcon(v forum.EmojiPackView) string {
	if len(v.Emojis) == 0 {
		return ""
	}
	return v.Emojis[0].Image
}

func emojiPackID(v forum.EmojiPackView) string { return "pack-" + strconv.Itoa(v.Pack.ID) }

func emojiPackURL(id int, action string) string {
	u := "/admin/emoji/packs/" + strconv.Itoa(id)
	if action != "" {
		u += "/" + action
	}
	return u
}

func emojiURL(id int, action string) string {
	return "/admin/emoji/items/" + strconv.Itoa(id) + "/" + action
}

func emojiKind(ctx context.Context, v forum.EmojiPackView) string {
	if v.Sticker() {
		return i18n.T(ctx, "emoji.kind.sticker")
	}
	return i18n.T(ctx, "emoji.kind.emoji")
}

// emojiSize 是图片的宽高属性（不知道时不写）。
func emojiSize(e *ent.Emoji) templ.Attributes {
	if e.Width > 0 && e.Height > 0 {
		return templ.Attributes{"width": strconv.Itoa(e.Width), "height": strconv.Itoa(e.Height)}
	}
	return templ.Attributes{}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// adminAnchor 是后台目录里一节的链接：在管理页上是页内锚点，在别的后台页面上链回管理页的那一节。
func adminAnchor(here, id string) templ.SafeURL {
	if here == "" {
		return templ.SafeURL("#" + id)
	}
	return templ.SafeURL("/admin#" + id)
}
