package views

import (
	"context"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// WelcomeData 是后台的"欢迎私信"。
type WelcomeData struct {
	In            forum.WelcomeInput
	Errors        map[string]string // 哪一项填得不对
	Notice        string
	Tried         string // 刚给自己发了一条：自己的名字，链到那个对话
	On            bool
	Verify        bool // 站点要求验证邮箱
	Stuck         bool // 开着，可是用来发的那个人发不了了
	Sent, Replied int
	See           WelcomeSee
}

// WelcomeSee 是右边"新来的人会看到这样"。
type WelcomeSee struct {
	From *ent.User // 名字填得不对时是 nil
	HTML string
	Err  string // 写得不对时的 i18n 键
	At   time.Time
	Loc  *time.Location
}

func (d WelcomeData) nums() []bigNum {
	return []bigNum{{Key: "welcome.sent_n", N: d.Sent}, {Key: "welcome.replied_n", N: d.Replied}}
}

// WelcomeDraft 是先写好的那段话，chat 是闲聊的版块、pics 是发图的版块，没有的不提。
func WelcomeDraft(ctx context.Context, name string, chat, pics *ent.Board) string {
	link := func(b *ent.Board) string { return "[" + b.Name + "](/b/" + b.Slug + ")" }
	out := i18n.T(ctx, "welcome.draft_hi", name) + "\n\n"
	switch {
	case chat != nil && pics != nil:
		out += i18n.T(ctx, "welcome.draft_both", link(chat), link(pics)) + "\n\n"
	case chat != nil:
		out += i18n.T(ctx, "welcome.draft_chat", link(chat)) + "\n\n"
	case pics != nil:
		out += i18n.T(ctx, "welcome.draft_pics", link(pics)) + "\n\n"
	}
	return out + i18n.T(ctx, "welcome.draft_end")
}
