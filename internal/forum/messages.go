package forum

import (
	"context"
	"errors"
	"slices"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/block"
	"sunkenstar/internal/ent/conversation"
	"sunkenstar/internal/ent/message"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/markdown"
)

// 私信：两个人之间一对一的对话。
//
// 规则：
//   - 不能给自己发；能发帖的人才能发（禁言、没验证邮箱的不行）。被禁言的人只能在已有的对话里回版主和管理员（申诉用）；
//   - 对方关掉了"接收私信"时，只有版主和管理员能给他发；他自己在对话里说过话的，对方也还能回；
//   - 有一方屏蔽了另一方时都不能发（屏蔽的人要先取消屏蔽；被屏蔽的人只看到"现在没法给对方发私信"）；
//   - 每人五分钟最多发 MessagesPerWindow 条，一天最多开 NewConversationsPerDay 个新对话（版主和管理员不限）；
//   - 发出去的私信不能改，也不能单条撤回。"删除对话"只是清掉自己这边，对方那边还在；有新消息时对话重新出现，只显示清掉以后的；
//   - 一个对话里有对方新发的、自己还没看过的消息，就算一个未读对话（页头信封上的数字是未读对话数）。
//
// 私信写变更日志（是要紧的数据，同步转移时要跟过去）。正文里的 @ 照样变成链接，但不发通知；/roll 也能掷，发的时候就掷好写进正文。

const (
	MaxMessageRunes        = 2000
	MessagesPerPage        = 40 // 对话页一次显示多少条（往前翻再加载这么多）
	ConversationsPerPage   = 30
	MessagesPerWindow      = 20
	MessageWindow          = 5 * time.Minute
	NewConversationsPerDay = 10
)

var (
	ErrDMSelf     = errors.New("forum: cannot message yourself")
	ErrDMClosed   = errors.New("forum: recipient does not accept messages")
	ErrDMGone     = errors.New("forum: recipient has deleted their account")
	ErrDMTooFast  = errors.New("forum: sending messages too fast")
	ErrDMNewLimit = errors.New("forum: too many new conversations today")
)

// DMPair 返回两个用户 ID 在对话表里的顺序：小的是 user_a。
func DMPair(x, y int) (a, b int) {
	if x < y {
		return x, y
	}
	return y, x
}

// ConvPeer 是对话里 me 的对方的 ID。
func ConvPeer(c *ent.Conversation, me int) int {
	if c.UserA == me {
		return c.UserB
	}
	return c.UserA
}

// convSide 返回 me 这一边读到哪条、清到哪条。
func convSide(c *ent.Conversation, me int) (read, cleared int) {
	if c.UserA == me {
		return c.ARead, c.ACleared
	}
	return c.BRead, c.BCleared
}

// ConvUnread 表示对话里有 me 还没看过的消息。
func ConvUnread(c *ent.Conversation, me int) bool {
	read, cleared := convSide(c, me)
	return c.LastMessageID > max(read, cleared)
}

// ConvCleared 是 me 这边清到哪条（ID 不大于它的消息 me 看不到）。
func ConvCleared(c *ent.Conversation, me int) int {
	_, cleared := convSide(c, me)
	return cleared
}

// mine 是"me 参与、而且自己这边还看得到"的对话。
func mine(me int) predicate.Conversation {
	return predicate.Conversation(func(s *entsql.Selector) {
		s.Where(entsql.Or(
			entsql.And(entsql.EQ(s.C(conversation.FieldUserA), me), entsql.ColumnsGT(s.C(conversation.FieldLastMessageID), s.C(conversation.FieldACleared))),
			entsql.And(entsql.EQ(s.C(conversation.FieldUserB), me), entsql.ColumnsGT(s.C(conversation.FieldLastMessageID), s.C(conversation.FieldBCleared))),
		))
		// 用他的名义自动发的欢迎私信，对方还没回的不列，不然新来一个人就多一行。
		s.Where(entsql.Or(
			entsql.IsNull(s.C(conversation.FieldWelcomeBy)), entsql.NEQ(s.C(conversation.FieldWelcomeBy), me), entsql.GT(s.C(conversation.FieldMessageCount), 1),
		))
	})
}

// unreadBy 是 me 有没看过的消息的对话（和 mine 一起用）。
func unreadBy(me int) predicate.Conversation {
	return predicate.Conversation(func(s *entsql.Selector) {
		s.Where(entsql.Or(
			entsql.And(entsql.EQ(s.C(conversation.FieldUserA), me), entsql.ColumnsGT(s.C(conversation.FieldLastMessageID), s.C(conversation.FieldARead))),
			entsql.And(entsql.EQ(s.C(conversation.FieldUserB), me), entsql.ColumnsGT(s.C(conversation.FieldLastMessageID), s.C(conversation.FieldBRead))),
		))
	})
}

// ConversationWith 返回 me 和 other 之间的对话，没有时返回 nil, nil。
func (s *Service) ConversationWith(ctx context.Context, me, other int) (*ent.Conversation, error) {
	a, b := DMPair(me, other)
	c, err := s.db.Conversation.Query().Where(conversation.UserA(a), conversation.UserB(b)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return c, err
}

// DMRel 是发私信的人和收的人之间的关系，CanMessage 用。
type DMRel struct {
	Spoke     bool // 收的人在这个对话里说过话（关掉"接收私信"的人，自己说过话的对话里对方还能回）
	Blocking  bool // 发的人屏蔽了收的人
	BlockedBy bool // 收的人屏蔽了发的人
}

// CanMessage 检查 from 能不能在对话 c（还没有对话时为 nil）里给 to 发私信。能发返回 nil。
func (s *Service) CanMessage(from, to *ent.User, c *ent.Conversation, rel DMRel) error {
	switch {
	case from == nil:
		return ErrForbidden
	case from.ID == to.ID:
		return ErrDMSelf
	case IsDeleted(to):
		return ErrDMGone
	case rel.Blocking:
		return ErrBlocked
	case rel.BlockedBy && !CanModerate(from):
		// 版主和管理员不能被屏蔽；当上版主之前被屏蔽的，照样能发。
		return ErrBlockedBy
	}
	if err := s.CheckWrite(from); err != nil {
		// 被禁言的人还能在已有的对话里回版主和管理员。没验证邮箱的去验证一下就行，不开口子。
		if !errors.Is(err, ErrMuted) || c == nil || !CanModerate(to) {
			return err
		}
	}
	if !to.DmOpen && !CanModerate(from) && !rel.Spoke {
		return ErrDMClosed
	}
	return nil
}

// DMRelation 查 from 和 to 之间的关系，c 是两个人的对话（没有时为 nil）。
func (s *Service) DMRelation(ctx context.Context, c *ent.Conversation, from, to int) (DMRel, error) {
	return dmRelation(ctx, s.db, c, from, to)
}

func dmRelation(ctx context.Context, db *ent.Client, c *ent.Conversation, from, to int) (DMRel, error) {
	var rel DMRel
	bs, err := db.Block.Query().Where(block.Or(
		block.And(block.UserID(from), block.BlockedID(to)),
		block.And(block.UserID(to), block.BlockedID(from)),
	)).All(ctx)
	if err != nil {
		return rel, err
	}
	for _, b := range bs {
		if b.UserID == from {
			rel.Blocking = true
		} else {
			rel.BlockedBy = true
		}
	}
	switch {
	case c == nil:
	case c.StarterID == to:
		rel.Spoke = true
	default:
		rel.Spoke, err = db.Message.Query().Where(message.ConversationID(c.ID), message.SenderID(to)).Exist(ctx)
	}
	return rel, err
}

// SendMessage 让 from 给 to 发一条私信，没有对话时先开一个。返回发出的消息和对话。
func (s *Service) SendMessage(ctx context.Context, from, to *ent.User, body string) (*ent.Message, *ent.Conversation, error) {
	if from == nil || to == nil {
		return nil, nil, ErrForbidden
	}
	body = normalizeBody(body)
	fe := FormError{}
	switch n := utf8.RuneCountInString(body); {
	case n == 0:
		fe["body"] = "err.body_empty"
	case n > MaxMessageRunes:
		fe["body"] = "err.dm_long"
	}
	ds := checkDice(fe, "body", body)
	s.screen(ctx, from).text(fe, "body", &body) // 私信只有禁止和替换
	if len(fe) > 0 {
		return nil, nil, fe
	}
	if !CanModerate(to) { // 有事找版主的不用等
		if err := s.paceErr(ctx, from, writeDM); err != nil {
			return nil, nil, err
		}
	}
	var m *ent.Message
	var c *ent.Conversation
	send := func() error {
		return s.tx(ctx, func(tx *ent.Tx) error {
			var err error
			m, c, err = s.sendMessage(ctx, tx, from, to, body, ds)
			return err
		})
	}
	err := send()
	if ent.IsConstraintError(err) {
		// 两个人同时给对方发第一条：后一个撞上唯一索引，这时对话已经有了，再来一次。
		err = send()
	}
	if err != nil {
		return nil, nil, err
	}
	return m, c, nil
}

func (s *Service) sendMessage(ctx context.Context, tx *ent.Tx, from, to *ent.User, body string, ds []markdown.Dice) (*ent.Message, *ent.Conversation, error) {
	now := s.Now()
	a, b := DMPair(from.ID, to.ID)
	// 锁住两个人（数发信的人发了多少、开了几个新对话；对方正好在屏蔽他时，要等屏蔽完再看能不能发），再锁住对话：两边同时发时，
	// 消息的 ID 和"最后一条是哪条"要按同一个先后来。
	if err := s.lockUser(ctx, tx, from.ID, to.ID); err != nil {
		return nil, nil, err
	}
	if gone, err := deletedUsers(ctx, tx, from.ID, to.ID); err != nil { // 刚好在这会儿注销了
		return nil, nil, err
	} else if gone[from.ID] {
		return nil, nil, ErrLogin
	} else if gone[to.ID] {
		return nil, nil, ErrDMGone
	}
	if id, err := tx.Conversation.Query().Where(conversation.UserA(a), conversation.UserB(b)).OnlyID(ctx); err == nil {
		if err := s.lockConversation(ctx, tx, id); err != nil {
			return nil, nil, err
		}
	} else if !ent.IsNotFound(err) {
		return nil, nil, err
	}
	c, err := tx.Conversation.Query().Where(conversation.UserA(a), conversation.UserB(b)).Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, nil, err
	}
	if ent.IsNotFound(err) {
		c = nil
	}
	rel, err := dmRelation(ctx, tx.Client(), c, from.ID, to.ID)
	if err != nil {
		return nil, nil, err
	}
	if err := s.CanMessage(from, to, c, rel); err != nil {
		return nil, nil, err
	}
	if !CanModerate(from) {
		n, err := tx.Message.Query().Where(message.SenderID(from.ID), message.CreatedAtGT(now.Add(-MessageWindow))).Count(ctx)
		if err != nil {
			return nil, nil, err
		}
		if n >= MessagesPerWindow {
			return nil, nil, ErrDMTooFast
		}
		if c == nil {
			n, err := tx.Conversation.Query().Where(conversation.StarterID(from.ID), conversation.CreatedAtGT(now.Add(-24*time.Hour))).Count(ctx)
			if err != nil {
				return nil, nil, err
			}
			if n >= NewConversationsPerDay {
				return nil, nil, ErrDMNewLimit
			}
		}
	}
	if c == nil {
		if c, err = tx.Conversation.Create().
			SetUserA(a).SetUserB(b).SetStarterID(from.ID).
			SetCreatedAt(now).SetUpdatedAt(now).SetLastMessageAt(now).
			Save(ctx); err != nil {
			return nil, nil, err
		}
	}
	r, err := render(ctx, tx.Client(), body, s.rollDice(ds))
	if err != nil {
		return nil, nil, err
	}
	m, err := tx.Message.Create().
		SetConversationID(c.ID).SetSenderID(from.ID).
		SetBody(body).SetBodyHTML(r.html).SetCreatedAt(now).
		Save(ctx)
	if err != nil {
		return nil, nil, err
	}
	upd := tx.Conversation.UpdateOneID(c.ID).
		SetLastMessageID(m.ID).SetLastMessageAt(now).AddMessageCount(1).SetUpdatedAt(now)
	if c.UserA == from.ID {
		upd.SetARead(m.ID)
	} else {
		upd.SetBRead(m.ID)
	}
	if c, err = upd.Save(ctx); err != nil {
		return nil, nil, err
	}
	// 发的人自己也推一下：他在别的标签页、别的设备上开着这个对话时，刚发的这条也出现。
	s.emit(tx, Event{Kind: EventDM, ActorID: from.ID, Users: []int{to.ID, from.ID}})
	return m, c, nil
}

// Inbox 是 me 的对话列表，按最后一条消息倒序。对话带着双方用户；last 是每个对话的最后一条消息（对话 ID → 消息）。
func (s *Service) Inbox(ctx context.Context, me, page int) ([]*ent.Conversation, map[int]*ent.Message, bool, error) {
	page = max(page, 1)
	cs, err := s.db.Conversation.Query().
		Where(mine(me)).
		WithPeerA().WithPeerB().
		Order(conversation.ByLastMessageAt(entsql.OrderDesc()), conversation.ByID(entsql.OrderDesc())).
		Offset((page - 1) * ConversationsPerPage).
		Limit(ConversationsPerPage + 1).
		All(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	more := len(cs) > ConversationsPerPage
	if more {
		cs = cs[:ConversationsPerPage]
	}
	ids := make([]int, len(cs))
	for i, c := range cs {
		ids[i] = c.LastMessageID
	}
	last := map[int]*ent.Message{}
	if len(ids) > 0 {
		ms, err := s.db.Message.Query().Where(message.IDIn(ids...)).All(ctx)
		if err != nil {
			return nil, nil, false, err
		}
		for _, m := range ms {
			last[m.ConversationID] = m
		}
	}
	return cs, last, more, nil
}

// DMUnread 是 me 有几个未读对话（页头信封上的数字）。
func (s *Service) DMUnread(ctx context.Context, me int) (int, error) {
	if me == 0 {
		return 0, nil
	}
	return s.db.Conversation.Query().Where(mine(me), unreadBy(me)).Count(ctx)
}

// Messages 返回对话里 me 看得到的消息，从旧到新。before 大于 0 时只要 ID 比它小的（往前翻）。
// more 表示前面还有。
func (s *Service) Messages(ctx context.Context, me int, c *ent.Conversation, before int) ([]*ent.Message, bool, error) {
	q := s.db.Message.Query().Where(message.ConversationID(c.ID), message.IDGT(ConvCleared(c, me)))
	if before > 0 {
		q = q.Where(message.IDLT(before))
	}
	ms, err := q.Order(message.ByID(entsql.OrderDesc())).Limit(MessagesPerPage + 1).All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(ms) > MessagesPerPage
	if more {
		ms = ms[:MessagesPerPage]
	}
	slices.Reverse(ms)
	return ms, more, nil
}

// MessagesAfter 返回对话里 ID 比 after 大、me 看得到的消息，从旧到新（实时收新消息用），最多 MessagesPerPage 条。
func (s *Service) MessagesAfter(ctx context.Context, me int, c *ent.Conversation, after int) ([]*ent.Message, error) {
	return s.db.Message.Query().
		Where(message.ConversationID(c.ID), message.IDGT(max(after, ConvCleared(c, me)))).
		Order(message.ByID()).
		Limit(MessagesPerPage).
		All(ctx)
}

// MarkConversationRead 把对话标成 me 读到了 upto（不大于最后一条；只往前走）。返回更新后的对话。
func (s *Service) MarkConversationRead(ctx context.Context, me int, c *ent.Conversation, upto int) (*ent.Conversation, error) {
	upto = min(upto, c.LastMessageID)
	if read, _ := convSide(c, me); upto <= read {
		return c, nil
	}
	err := s.tx(ctx, func(tx *ent.Tx) error {
		// 条件更新：两个标签页同时标记时不会往回退。
		var n int
		var err error
		if c.UserA == me {
			n, err = tx.Conversation.Update().Where(conversation.ID(c.ID), conversation.AReadLT(upto)).SetARead(upto).Save(ctx)
		} else {
			n, err = tx.Conversation.Update().Where(conversation.ID(c.ID), conversation.BReadLT(upto)).SetBRead(upto).Save(ctx)
		}
		if err != nil || n == 0 {
			return err
		}
		c, err = tx.Conversation.Get(ctx, c.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.emitDM(me)
	return c, nil
}

// ClearConversation 是"删除对话"：清掉 me 这边现有的消息（对方那边不受影响），也算读过了。
func (s *Service) ClearConversation(ctx context.Context, me int, c *ent.Conversation) error {
	err := s.tx(ctx, func(tx *ent.Tx) error {
		upd := tx.Conversation.UpdateOneID(c.ID)
		if c.UserA == me {
			upd.SetACleared(c.LastMessageID).SetARead(max(c.ARead, c.LastMessageID))
		} else {
			upd.SetBCleared(c.LastMessageID).SetBRead(max(c.BRead, c.LastMessageID))
		}
		return upd.Exec(ctx)
	})
	if err == nil {
		s.emitDM(me)
	}
	return err
}

// emitDM 告诉 me 的其他标签页信封上的数字变了（在别处读了、删了对话）。不在事务里，直接发。
func (s *Service) emitDM(me int) {
	if s.Events != nil {
		s.Events(Event{Kind: EventDM, Users: []int{me}})
	}
}

// SetDMOpen 设置 u 接不接收私信。
func (s *Service) SetDMOpen(ctx context.Context, u *ent.User, open bool) (*ent.User, error) {
	var out *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		var err error
		out, err = tx.User.UpdateOneID(u.ID).SetDmOpen(open).SetUpdatedAt(s.Now()).Save(ctx)
		return err
	})
	return out, err
}
