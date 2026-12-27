package forum_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// 欢迎私信：只发给打开以后注册的人，一个人一次；没回以前不占发的人的收件箱，也不算这个账号发过东西。
func TestWelcome(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := t.Context()
		now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		boss, old, mod := register(t, s, "boss"), register(t, s, "old"), register(t, s, "mod_a")
		must(t, s.DB().User.UpdateOneID(mod.ID).SetRole(user.RoleModerator).Exec(ctx))
		in := forum.WelcomeInput{From: "@boss", When: forum.WelcomeJoin, Body: "你好 {名字}，欢迎来{站名}。{name} {site}\n\n去[闲聊](/b/chat)"}

		// 填错的、没有权限的
		wantErr(t, s.SetWelcome(ctx, old, in, true), forum.ErrForbidden)
		wantErr(t, s.StopWelcome(ctx, mod), forum.ErrForbidden)
		wantErr(t, s.TryWelcome(ctx, mod, in, "沉星"), forum.ErrForbidden)
		for field, bad := range map[string]forum.WelcomeInput{
			"from": {From: "old", When: forum.WelcomeJoin, Body: "x"},
			"body": {From: "boss", When: forum.WelcomeJoin, Body: "  "},
		} {
			var fe forum.FormError
			if err := s.SetWelcome(ctx, boss, bad, true); !errors.As(err, &fe) || fe[field] == "" {
				t.Errorf("%s 填错：%v", field, err)
			}
		}
		var fe forum.FormError
		if err := s.SetWelcome(ctx, boss, forum.WelcomeInput{From: "nobody", When: forum.WelcomeJoin, Body: strings.Repeat("字", forum.MaxMessageRunes+1)}, true); !errors.As(err, &fe) || fe["from"] != "err.welcome_from" || fe["body"] != "err.dm_long" {
			t.Errorf("两样都错：%v", err)
		}

		greet := func(id int, want bool) {
			t.Helper()
			if ok := val[bool](t)(s.Greet(ctx, id, "沉*星")); ok != want {
				t.Errorf("发了没有：%v，应该是 %v", ok, want)
			}
		}
		greet(old.ID, false) // 没打开
		must(t, s.SetWelcome(ctx, boss, in, false))
		greet(old.ID, false)
		must(t, s.SetWelcome(ctx, boss, in, true))
		greet(old.ID, false)  // 打开以前注册的
		greet(boss.ID, false) // 自己
		greet(99999, false)

		now = now.Add(time.Hour)
		newbie := register(t, s, "a_b_")
		greet(newbie.ID, true)
		greet(newbie.ID, false) // 只发一次
		c := val[*ent.Conversation](t)(s.ConversationWith(ctx, newbie.ID, boss.ID))
		ms, _, err := s.Messages(ctx, newbie.ID, c, 0)
		must(t, err)
		if len(ms) != 1 || ms[0].SenderID != boss.ID || !strings.Contains(ms[0].BodyHTML, "你好 a_b_，欢迎来沉*星。a_b_ 沉*星") || !strings.Contains(ms[0].BodyHTML, `href="/b/chat"`) {
			t.Fatalf("发出去的：%+v", ms)
		}
		if n := val[int](t)(s.DMUnread(ctx, newbie.ID)); n != 1 {
			t.Errorf("他的信封上是 %d", n)
		}
		inbox := func(me int) int {
			t.Helper()
			cs, _, _, err := s.Inbox(ctx, me, 1)
			must(t, err)
			return len(cs)
		}
		if inbox(newbie.ID) != 1 || inbox(boss.ID) != 0 {
			t.Errorf("没回以前：他 %d，站长 %d", inbox(newbie.ID), inbox(boss.ID))
		}
		stats := func(sent, replied int) {
			t.Helper()
			a, b, err := s.WelcomeStats(ctx)
			must(t, err)
			if a != sent || b != replied {
				t.Errorf("发过 %d 回了 %d，应该是 %d 和 %d", a, b, sent, replied)
			}
		}
		stats(1, 0)

		// 站长自己又说了一句：收件箱里有了，但不算对方回了
		two := register(t, s, "two")
		greet(two.ID, true)
		_, _, err = s.SendMessage(ctx, boss, two, "还在吗")
		must(t, err)
		if inbox(boss.ID) != 1 {
			t.Error("自己接着说了，应该列出来")
		}
		stats(2, 0)
		_, _, err = s.SendMessage(ctx, newbie, boss, "在的")
		must(t, err)
		if inbox(boss.ID) != 2 {
			t.Error("他回了，应该列出来")
		}
		if n := val[int](t)(s.DMUnread(ctx, boss.ID)); n != 1 {
			t.Errorf("站长的信封上是 %d", n)
		}
		stats(2, 1)

		// 没回过的账号还能删，回过的不能
		three := register(t, s, "three")
		greet(three.ID, true)
		got, err := s.RemoveUsers(ctx, boss, []int{newbie.ID, two.ID, three.ID})
		must(t, err)
		if len(got.Names) != 1 || got.Names[0] != "three" || got.Skipped != 2 {
			t.Errorf("删账号：%+v", got)
		}
		stats(2, 1)
		if n := s.DB().Message.Query().CountX(ctx); n != 4 {
			t.Errorf("还剩 %d 条私信", n)
		}

		// 换成版主的名义；他不是版主了就不发，也不算发过
		in.From = "mod_a"
		must(t, s.SetWelcome(ctx, boss, in, true))
		must(t, s.DB().User.UpdateOneID(mod.ID).SetRole(user.RoleMember).Exec(ctx))
		four := register(t, s, "four")
		greet(four.ID, false)
		if u, err := s.WelcomeSender(ctx, val[forum.Welcome](t)(s.WelcomeSettings(ctx))); u != nil || err != nil {
			t.Errorf("不是版主了：%v %v", u, err)
		}
		must(t, s.DB().User.UpdateOneID(mod.ID).SetRole(user.RoleModerator).Exec(ctx))
		greet(four.ID, true)
		if inbox(mod.ID) != 0 || inbox(boss.ID) != 2 {
			t.Error("是谁发的，就不在谁的收件箱里列")
		}
		// 用他的名义发过的人，自己不算没发过东西
		must(t, s.DB().User.UpdateOneID(mod.ID).SetRole(user.RoleMember).Exec(ctx))
		if got, err = s.RemoveUsers(ctx, boss, []int{mod.ID}); err != nil || got.Skipped != 1 {
			t.Errorf("删发过欢迎私信的人：%+v %v", got, err)
		}

		// 关掉再打开：中间注册的不补发
		must(t, s.StopWelcome(ctx, boss))
		now = now.Add(time.Hour)
		five := register(t, s, "five")
		greet(five.ID, false)
		now = now.Add(time.Hour)
		in.From = "boss"
		must(t, s.SetWelcome(ctx, boss, in, true))
		greet(five.ID, false)
	})
}

// 选了验证了邮箱再发的，没验证的先不发；先验证才注册好的（第三方账号）马上就发。
func TestWelcomeVerified(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := t.Context()
		boss := register(t, s, "boss")
		s.VerifyEmail.Store(true)
		must(t, s.SetWelcome(ctx, boss, forum.WelcomeInput{From: "boss", When: forum.WelcomeVerified, Body: "你好"}, true))
		u := register(t, s, "newbie")
		if val[bool](t)(s.Greet(ctx, u.ID, "沉星")) {
			t.Error("还没验证就发了")
		}
		val[*ent.User](t)(s.AdminVerify(ctx, boss, u.ID))
		if !val[bool](t)(s.Greet(ctx, u.ID, "沉星")) {
			t.Error("验证了还没发")
		}
	})
}

// 先发给我看看：在自己的私信里，再发一次还是那个对话，删了再发又有。不算发过。
func TestTryWelcome(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := t.Context()
		boss := register(t, s, "boss")
		in := forum.WelcomeInput{From: "boss", When: forum.WelcomeJoin, Body: "你好 {名字}"}
		must(t, s.TryWelcome(ctx, boss, in, "沉星"))
		must(t, s.TryWelcome(ctx, boss, in, "沉星"))
		see := func(rows, unread, msgs int) {
			t.Helper()
			cs, last, _, err := s.Inbox(ctx, boss.ID, 1)
			must(t, err)
			if n := val[int](t)(s.DMUnread(ctx, boss.ID)); len(cs) != rows || n != unread {
				t.Fatalf("收件箱 %d 行，%d 没看，应该是 %d 和 %d", len(cs), n, rows, unread)
			}
			if rows == 0 {
				return
			}
			if last[cs[0].ID] == nil {
				t.Error("没有最后一条")
			}
			ms, _, err := s.Messages(ctx, boss.ID, cs[0], 0)
			must(t, err)
			if len(ms) != msgs || !strings.Contains(ms[0].BodyHTML, "你好 boss") {
				t.Errorf("看得到 %d 条：%+v", len(ms), ms)
			}
		}
		see(1, 1, 2)
		c := val[*ent.Conversation](t)(s.ConversationWith(ctx, boss.ID, boss.ID))
		val[*ent.Conversation](t)(s.MarkConversationRead(ctx, boss.ID, c, c.LastMessageID))
		see(1, 0, 2)
		must(t, s.ClearConversation(ctx, boss.ID, c))
		see(0, 0, 0)
		must(t, s.TryWelcome(ctx, boss, in, "沉星"))
		see(1, 1, 1)
		if sent, _, err := s.WelcomeStats(ctx); sent != 0 || err != nil {
			t.Errorf("算成发过 %d：%v", sent, err)
		}
		if set := val[forum.Welcome](t)(s.WelcomeSettings(ctx)); set.Body != "" {
			t.Error("只是看看，不该存下来")
		}
	})
}

// 只有一条欢迎私信时不为它发提醒邮件，后来有人真的给他写了才发。
func TestWelcomeNoMail(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := t.Context()
		r := newNoteRig(t, s)
		r.pass(-time.Hour) // cat 是打开以后注册的
		must(t, s.SetWelcome(ctx, r.boss, forum.WelcomeInput{From: r.boss.Username, When: forum.WelcomeJoin, Body: "你好"}, true))
		r.pass(time.Hour)
		if !val[bool](t)(s.Greet(ctx, r.cat.ID, "沉星")) {
			t.Fatal("没发")
		}
		r.pass(20 * time.Minute)
		if n := r.take(); n != nil {
			t.Fatalf("为欢迎私信发了邮件：%+v", n)
		}
		_, _, err := s.SendMessage(ctx, r.boss, r.cat, "在吗")
		must(t, err)
		r.pass(20 * time.Minute)
		if n := r.take(); n == nil || len(n.Chats) != 1 {
			t.Fatalf("真的写了一句，该发：%+v", n)
		}
	})
}
