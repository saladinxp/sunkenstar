package forum

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/conversation"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/i18n"
)

// 欢迎私信：有人注册好了，自动用站长（或者一个版主）的名义发一条私信，他回了就到那个人的私信里。默认关。
//
// 是一条真的私信，对方看到的和平时一样；对话上记着 welcome_by，一个人只发一次。对方没回以前，
// 发的人自己的收件箱里不列它（见 mine），也不算这个账号发过东西（见 removeuser.go 的 talked）。

const welcomeKey = "welcome"

// 什么时候发。
const (
	WelcomeJoin     = "join"     // 注册好就发
	WelcomeVerified = "verified" // 验证了邮箱再发；站点没要求验证邮箱时和上面一样
)

// WelcomeTimes 是后台能选的，从上到下。
var WelcomeTimes = []string{WelcomeJoin, WelcomeVerified}

// Welcome 是欢迎私信的设置。
type Welcome struct {
	On   bool   `json:"on,omitempty"`
	From int    `json:"from,omitempty"` // 用谁的名义发
	When string `json:"when,omitempty"`
	Body string `json:"body,omitempty"`
	// Since 是什么时候打开的，只发给这以后注册的人。
	Since time.Time `json:"since,omitzero"`
}

// WelcomeInput 是后台填的。
type WelcomeInput struct{ From, When, Body string }

// WelcomeSettings 读欢迎私信的设置，没存过时是空的。
func (s *Service) WelcomeSettings(ctx context.Context) (w Welcome, err error) {
	err = s.loadJSON(ctx, welcomeKey, &w)
	return w, err
}

// WelcomeSender 是用谁的名义发。他已经不是版主、管理员了，或者不能发言、注销了时返回 nil，这时不发。
func (s *Service) WelcomeSender(ctx context.Context, w Welcome) (*ent.User, error) {
	if w.From == 0 {
		return nil, nil
	}
	u, err := s.db.User.Get(ctx, w.From)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !s.canWelcome(u) {
		return nil, nil
	}
	return u, nil
}

func (s *Service) canWelcome(u *ent.User) bool {
	return CanModerate(u) && !u.Bot && !IsDeleted(u) && s.CheckWrite(u) == nil
}

// checkWelcome 检查后台填的，返回用谁的名义发。
func (s *Service) checkWelcome(ctx context.Context, actor *ent.User, in *WelcomeInput) (*ent.User, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	in.From, in.Body = strings.TrimPrefix(strings.TrimSpace(in.From), "@"), normalizeBody(in.Body)
	if !slices.Contains(WelcomeTimes, in.When) {
		return nil, ErrForbidden
	}
	fe := FormError{}
	switch n := utf8.RuneCountInString(in.Body); {
	case n == 0:
		fe["body"] = "err.body_empty"
	case n > MaxMessageRunes:
		fe["body"] = "err.dm_long"
	default:
		checkDice(fe, "body", in.Body)
	}
	from, err := s.UserByName(ctx, in.From)
	switch {
	case errors.Is(err, ErrNotFound):
		fe["from"] = "err.welcome_from"
	case err != nil:
		return nil, err
	case !s.canWelcome(from):
		fe["from"] = "err.welcome_staff"
	}
	if len(fe) > 0 {
		return nil, fe
	}
	return from, nil
}

// SetWelcome 保存用谁的名义、什么时候、写什么，on 是开着还是关着。只有管理员能改。
func (s *Service) SetWelcome(ctx context.Context, actor *ent.User, in WelcomeInput, on bool) error {
	from, err := s.checkWelcome(ctx, actor, &in)
	if err != nil {
		return err
	}
	old, err := s.WelcomeSettings(ctx)
	if err != nil {
		return err
	}
	w := Welcome{On: on, From: from.ID, When: in.When, Body: in.Body, Since: old.Since}
	if on && !old.On {
		w.Since = s.Now()
	}
	return s.saveWelcome(ctx, actor, old, w)
}

// StopWelcome 关掉，别的不变。
func (s *Service) StopWelcome(ctx context.Context, actor *ent.User) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	old, err := s.WelcomeSettings(ctx)
	if err != nil || !old.On {
		return err
	}
	w := old
	w.On = false
	return s.saveWelcome(ctx, actor, old, w)
}

func (s *Service) saveWelcome(ctx context.Context, actor *ent.User, old, w Welcome) error {
	var ch []SetChange
	if old.On != w.On {
		ch = append(ch, OnOff("welcome.on", old.On, w.On))
	}
	if old.From != w.From {
		us, err := s.UsersByID(ctx, []int{old.From, w.From})
		if err != nil {
			return err
		}
		name := func(id int) string {
			if u := us[id]; u != nil {
				return u.Username
			}
			return ""
		}
		ch = append(ch, SetChange{Key: "welcome.from", Old: name(old.From), New: name(w.From)})
	}
	if old.When != w.When {
		c := SetChange{Key: "welcome.when", Kind: SetWord, New: "welcome.when." + w.When}
		if old.When != "" {
			c.Old = "welcome.when." + old.When
		}
		ch = append(ch, c)
	}
	if old.Body != w.Body {
		ch = append(ch, SetChange{Key: "welcome.body", Kind: SetLong, Old: filled(old.Body), New: filled(w.Body)})
	}
	return s.saveJSON(ctx, actor, "welcome", ch, welcomeKey, w, false)
}

// mdPlain 让名字在 Markdown 里原样显示。
var mdPlain = strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`, "<", `\<`, ">", `\>`, "~", `\~`, "&", `\&`, "|", `\|`, "@", `\@`, "#", `\#`)

// WelcomeText 把话里的 {名字}、{站名} 换成真的。每种语言的写法都认：站长可能换了语言，写好的话还是原来的。
func WelcomeText(body, name, site string) string {
	var ps []string
	for _, l := range i18n.Supported {
		ctx := i18n.WithLang(context.Background(), l.Code)
		ps = append(ps, i18n.T(ctx, "welcome.put_name"), mdPlain.Replace(name), i18n.T(ctx, "welcome.put_site"), mdPlain.Replace(site))
	}
	return strings.NewReplacer(ps...).Replace(body)
}

// WelcomePreview 是对方看到的样子（HTML）。写得不对时返回 FormError。
func (s *Service) WelcomePreview(ctx context.Context, body, name, site string) (string, error) {
	body = normalizeBody(body)
	fe := FormError{}
	if utf8.RuneCountInString(body) > MaxMessageRunes {
		fe["body"] = "err.dm_long"
	}
	ds := checkDice(fe, "body", body)
	if len(fe) > 0 {
		return "", fe
	}
	r, err := render(ctx, s.db, WelcomeText(body, name, site), s.rollDice(ds))
	return r.html, err
}

// Greet 给新来的人发欢迎私信。注册好、验证了邮箱时都叫一次，该不该发在这里看，返回发了没有。site 是站名。
func (s *Service) Greet(ctx context.Context, userID int, site string) (bool, error) {
	w, err := s.WelcomeSettings(ctx)
	if err != nil || !w.On {
		return false, err
	}
	u, err := s.db.User.Get(ctx, userID)
	if ent.IsNotFound(err) {
		return false, nil
	}
	if err != nil || u.Bot || IsDeleted(u) || !u.CreatedAt.After(w.Since) || w.When == WelcomeVerified && s.NeedsVerify(u) {
		return false, err
	}
	from, err := s.WelcomeSender(ctx, w)
	if err != nil || from == nil || from.ID == u.ID {
		return false, err
	}
	body := WelcomeText(w.Body, u.Username, site)
	ds := checkDice(FormError{}, "body", body)
	sent := false
	send := func() error {
		return s.tx(ctx, func(tx *ent.Tx) error {
			if err := s.lockUser(ctx, tx, from.ID, u.ID); err != nil {
				return err
			}
			had, err := tx.Conversation.Query().Where(conversation.Or(conversation.UserA(u.ID), conversation.UserB(u.ID)),
				conversation.WelcomeByNotNil(), conversation.WelcomeByNEQ(u.ID)).Exist(ctx)
			if err != nil || had {
				return err
			}
			_, c, err := s.sendMessage(ctx, tx, from, u, body, ds)
			if err != nil {
				return err
			}
			sent = true
			return tx.Conversation.UpdateOneID(c.ID).SetWelcomeBy(from.ID).SetUpdatedAt(c.UpdatedAt).Exec(ctx)
		})
	}
	if err = send(); ent.IsConstraintError(err) { // 他正好也在给发的人发第一条，见 SendMessage
		err = send()
	}
	return sent && err == nil, err
}

// someoneWrote 不要只有一条自动发的欢迎私信的对话：不为它发提醒邮件，不然每个新来的人都要占掉今天的一封。
func someoneWrote() predicate.Conversation {
	return conversation.Or(conversation.WelcomeByIsNil(), conversation.MessageCountGT(1))
}

// TryWelcome 照填的发一条到 actor 自己的私信里，看看样子，不保存。
func (s *Service) TryWelcome(ctx context.Context, actor *ent.User, in WelcomeInput, site string) error {
	if _, err := s.checkWelcome(ctx, actor, &in); err != nil {
		return err
	}
	body := WelcomeText(in.Body, actor.Username, site)
	ds := checkDice(FormError{}, "body", body)
	return s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, actor.ID); err != nil {
			return err
		}
		now := s.Now()
		c, err := tx.Conversation.Query().Where(conversation.UserA(actor.ID), conversation.UserB(actor.ID)).Only(ctx)
		if ent.IsNotFound(err) {
			c, err = tx.Conversation.Create().SetUserA(actor.ID).SetUserB(actor.ID).SetStarterID(actor.ID).
				SetCreatedAt(now).SetUpdatedAt(now).SetLastMessageAt(now).Save(ctx)
		}
		if err != nil {
			return err
		}
		r, err := render(ctx, tx.Client(), body, s.rollDice(ds))
		if err != nil {
			return err
		}
		m, err := tx.Message.Create().SetConversationID(c.ID).SetSenderID(actor.ID).SetBody(body).SetBodyHTML(r.html).SetCreatedAt(now).Save(ctx)
		if err != nil {
			return err
		}
		// 两边是同一个人：只留 A 这边，读没读、删没删都按它算，B 这边一直是看过、清掉了的。
		if err := tx.Conversation.UpdateOneID(c.ID).SetLastMessageID(m.ID).SetLastMessageAt(now).AddMessageCount(1).
			SetBRead(m.ID).SetBCleared(m.ID).SetUpdatedAt(now).Exec(ctx); err != nil {
			return err
		}
		s.emit(tx, Event{Kind: EventDM, ActorID: actor.ID, Users: []int{actor.ID}})
		return nil
	})
}

// WelcomeStats 数发过几条、回了的有几个。
func (s *Service) WelcomeStats(ctx context.Context) (sent, replied int, err error) {
	err = s.scanRow(ctx, `SELECT COUNT(*), COUNT(CASE WHEN c.message_count > 1 AND EXISTS (
		SELECT 1 FROM messages m WHERE m.conversation_id = c.id AND m.sender_id <> c.welcome_by) THEN 1 END)
		FROM conversations c WHERE c.welcome_by IS NOT NULL`, &sent, &replied)
	return sent, replied, err
}
