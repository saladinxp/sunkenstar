package forum_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func TestMessages(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")

		var mu sync.Mutex
		var events []forum.Event
		s.Events = func(e forum.Event) {
			mu.Lock()
			events = append(events, e)
			mu.Unlock()
		}
		take := func() []forum.Event {
			mu.Lock()
			defer mu.Unlock()
			out := events
			events = nil
			return out
		}

		if _, _, err := s.SendMessage(ctx, alice, alice, "自言自语"); !errors.Is(err, forum.ErrDMSelf) {
			t.Fatalf("不能给自己发：%v", err)
		}
		if _, _, err := s.SendMessage(ctx, nil, alice, "你好"); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("游客不能发：%v", err)
		}
		_, _, err := s.SendMessage(ctx, alice, bob, "   ")
		formErr(t, err, "body", "err.body_empty")
		_, _, err = s.SendMessage(ctx, alice, bob, strings.Repeat("长", forum.MaxMessageRunes+1))
		formErr(t, err, "body", "err.dm_long")
		_, _, err = s.SendMessage(ctx, alice, bob, "/roll 0d6")
		formErr(t, err, "body", "err.dice_expr")
		take()

		// 第一条：开出对话，user_a 是 ID 小的那个。
		m1, c, err := s.SendMessage(ctx, bob, alice, "你好 @alice **在吗**\n/roll 2d6")
		if err != nil {
			t.Fatal(err)
		}
		if c.UserA != alice.ID || c.UserB != bob.ID || c.StarterID != bob.ID || c.LastMessageID != m1.ID || c.MessageCount != 1 {
			t.Fatalf("对话 %+v", c)
		}
		if !strings.Contains(m1.BodyHTML, "<strong>在吗</strong>") || !strings.Contains(m1.BodyHTML, `href="/u/alice"`) ||
			!strings.Contains(m1.BodyHTML, `class="dice"`) || strings.Contains(m1.BodyHTML, "dice-pending") {
			t.Fatalf("正文 %s", m1.BodyHTML)
		}
		if ev := take(); len(ev) != 1 || ev[0].Kind != forum.EventDM || ev[0].ActorID != bob.ID || !slices.Equal(ev[0].Users, []int{alice.ID, bob.ID}) {
			t.Fatalf("事件 %+v", ev)
		}
		// 提到了 alice 但不发通知。
		if n, _ := s.UnreadCount(ctx, alice.ID); n != 0 {
			t.Fatalf("私信里的 @ 不发通知：%d", n)
		}
		if forum.ConvUnread(c, bob.ID) || !forum.ConvUnread(c, alice.ID) {
			t.Fatal("发的人读过了，收的人没读")
		}
		unread := func(u *ent.User, want int) {
			t.Helper()
			if n, err := s.DMUnread(ctx, u.ID); err != nil || n != want {
				t.Fatalf("%s 未读 %d（%v），应该是 %d", u.Username, n, err, want)
			}
		}
		unread(alice, 1)
		unread(bob, 0)

		// 回一条：还是同一个对话。
		m2, c2, err := s.SendMessage(ctx, alice, bob, "在的")
		if err != nil {
			t.Fatal(err)
		}
		if c2.ID != c.ID || c2.MessageCount != 2 || c2.LastMessageID != m2.ID || c2.ARead != m2.ID {
			t.Fatalf("对话 %+v", c2)
		}
		unread(alice, 0) // 回了就算读过
		unread(bob, 1)

		// carol 给 alice 发：alice 有两个对话，最近的在前。
		s.Now = func() time.Time { return time.Now().UTC().Add(time.Minute) }
		if _, _, err := s.SendMessage(ctx, carol, alice, "hi"); err != nil {
			t.Fatal(err)
		}
		cs, last, more, err := s.Inbox(ctx, alice.ID, 1)
		if err != nil || more || len(cs) != 2 {
			t.Fatalf("cs=%d more=%v err=%v", len(cs), more, err)
		}
		if forum.ConvPeer(cs[0], alice.ID) != carol.ID || forum.ConvPeer(cs[1], alice.ID) != bob.ID {
			t.Fatal("收件箱顺序不对")
		}
		if cs[1].Edges.PeerA == nil || cs[1].Edges.PeerB == nil || last[cs[1].ID].ID != m2.ID {
			t.Fatal("收件箱要带上双方和最后一条")
		}
		unread(alice, 1)

		// 对话页：从旧到新。往前翻、往后收。
		ms, more, err := s.Messages(ctx, alice.ID, c2, 0)
		if err != nil || more || len(ms) != 2 || ms[0].ID != m1.ID || ms[1].ID != m2.ID {
			t.Fatalf("ms=%v more=%v err=%v", ms, more, err)
		}
		if ms, _, _ := s.Messages(ctx, alice.ID, c2, m2.ID); len(ms) != 1 || ms[0].ID != m1.ID {
			t.Fatalf("往前翻 %v", ms)
		}
		if ms, _ := s.MessagesAfter(ctx, bob.ID, c2, m1.ID); len(ms) != 1 || ms[0].ID != m2.ID {
			t.Fatalf("往后收 %v", ms)
		}

		// bob 读了：只往前走，不超过最后一条。
		take()
		c3, err := s.MarkConversationRead(ctx, bob.ID, c2, m2.ID+100)
		if err != nil || c3.BRead != m2.ID {
			t.Fatalf("c3=%+v err=%v", c3, err)
		}
		if ev := take(); len(ev) != 1 || ev[0].Kind != forum.EventDM || ev[0].Users[0] != bob.ID {
			t.Fatalf("读了要告诉自己的其他标签页：%+v", ev)
		}
		if _, err := s.MarkConversationRead(ctx, bob.ID, c3, m1.ID); err != nil {
			t.Fatal(err)
		}
		if ev := take(); len(ev) != 0 {
			t.Fatalf("没变就不发事件：%+v", ev)
		}
		unread(bob, 0)

		// alice 删除对话：自己这边没了，bob 那边还在。
		if err := s.ClearConversation(ctx, alice.ID, c3); err != nil {
			t.Fatal(err)
		}
		cs, _, _, _ = s.Inbox(ctx, alice.ID, 1)
		if len(cs) != 1 || forum.ConvPeer(cs[0], alice.ID) != carol.ID {
			t.Fatalf("删掉的对话不显示：%d", len(cs))
		}
		if cs, _, _, _ := s.Inbox(ctx, bob.ID, 1); len(cs) != 1 {
			t.Fatal("对方那边还在")
		}
		// bob 再发一条：对话回到 alice 的收件箱，只看得到新的。
		m3, _, err := s.SendMessage(ctx, bob, alice, "还在吗")
		if err != nil {
			t.Fatal(err)
		}
		c4, err := s.ConversationWith(ctx, alice.ID, bob.ID)
		if err != nil || c4 == nil || c4.ID != c.ID {
			t.Fatalf("c4=%v err=%v", c4, err)
		}
		if ms, _, _ := s.Messages(ctx, alice.ID, c4, 0); len(ms) != 1 || ms[0].ID != m3.ID {
			t.Fatalf("清掉以前的看不到：%v", ms)
		}
		if ms, _, _ := s.Messages(ctx, bob.ID, c4, 0); len(ms) != 3 {
			t.Fatalf("bob 那边三条都在：%d", len(ms))
		}
		if ms, _ := s.MessagesAfter(ctx, alice.ID, c4, 0); len(ms) != 1 {
			t.Fatalf("往后收也不给清掉的：%d", len(ms))
		}
		if c, err := s.ConversationWith(ctx, bob.ID, carol.ID); c != nil || err != nil {
			t.Fatalf("没有对话：%v %v", c, err)
		}
	})
}

func TestMessageRules(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")
		mod := register(t, s, "mod")
		mod, err := s.SetRole(ctx, admin, mod.ID, user.RoleModerator)
		if err != nil {
			t.Fatal(err)
		}

		// alice 关掉了接收私信：普通人发不了，版主可以。
		if alice, err = s.SetDMOpen(ctx, alice, false); err != nil || alice.DmOpen {
			t.Fatalf("alice=%v err=%v", alice, err)
		}
		if _, _, err := s.SendMessage(ctx, bob, alice, "你好"); !errors.Is(err, forum.ErrDMClosed) {
			t.Fatalf("关掉了：%v", err)
		}
		if _, _, err := s.SendMessage(ctx, mod, alice, "版主找你"); err != nil {
			t.Fatal(err)
		}
		// alice 自己先开口的对话，对方还能回。
		if _, _, err := s.SendMessage(ctx, alice, carol, "carol 你好"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.SendMessage(ctx, carol, alice, "你好呀"); err != nil {
			t.Fatalf("alice 说过话的对话还能回：%v", err)
		}

		// 被禁言：不能开新对话，也不能给普通人发；已有对话里能回版主。
		if _, _, err := s.Restrict(ctx, admin, bob.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d"}); err != nil {
			t.Fatal(err)
		}
		bob, _ = s.UserByName(ctx, "bob")
		if _, _, err := s.SendMessage(ctx, bob, carol, "hi"); !errors.Is(err, forum.ErrMuted) {
			t.Fatalf("禁言了：%v", err)
		}
		if _, _, err := s.SendMessage(ctx, bob, mod, "我想申诉"); !errors.Is(err, forum.ErrMuted) {
			t.Fatalf("没有对话时不能找版主：%v", err)
		}
		if _, _, err := s.SendMessage(ctx, mod, bob, "你被禁言了，原因是……"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.SendMessage(ctx, bob, mod, "我想申诉"); err != nil {
			t.Fatalf("版主找过来的对话里能回：%v", err)
		}

		// 五分钟最多 MessagesPerWindow 条。
		for i := range forum.MessagesPerWindow - 1 { // 前面 carol 已经发过一条
			if _, _, err := s.SendMessage(ctx, carol, alice, "刷屏"); err != nil {
				t.Fatalf("第 %d 条：%v", i+2, err)
			}
		}
		if _, _, err := s.SendMessage(ctx, carol, alice, "再来"); !errors.Is(err, forum.ErrDMTooFast) {
			t.Fatalf("太快了：%v", err)
		}
		later := time.Now().UTC().Add(forum.MessageWindow + time.Second)
		s.Now = func() time.Time { return later }
		if _, _, err := s.SendMessage(ctx, carol, alice, "过了五分钟"); err != nil {
			t.Fatal(err)
		}

		// 一天最多开 NewConversationsPerDay 个新对话；版主不限。
		dave := register(t, s, "dave")
		for i := range forum.NewConversationsPerDay {
			u := register(t, s, "new"+string(rune('a'+i)))
			if _, _, err := s.SendMessage(ctx, dave, u, "hi"); err != nil {
				t.Fatalf("第 %d 个：%v", i+1, err)
			}
		}
		if _, _, err := s.SendMessage(ctx, dave, carol, "hi"); !errors.Is(err, forum.ErrDMNewLimit) {
			t.Fatalf("新对话太多：%v", err)
		}
		u, _ := s.UserByName(ctx, "newa")
		if _, _, err := s.SendMessage(ctx, dave, u, "已有的对话不算"); err != nil {
			t.Fatal(err)
		}
		for i := range forum.NewConversationsPerDay + 1 {
			u := register(t, s, "mod"+string(rune('a'+i)))
			if _, _, err := s.SendMessage(ctx, mod, u, "版主通知"); err != nil {
				t.Fatalf("版主不限：%v", err)
			}
		}
	})
}
