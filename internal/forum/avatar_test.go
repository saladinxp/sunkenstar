package forum_test

import (
	"context"
	"errors"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func TestSetAvatar(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx, c := context.Background(), s.DB()
		admin, mod := register(t, s, "admin"), register(t, s, "mod")
		mod = c.User.UpdateOne(mod).SetRole(user.RoleModerator).SaveX(ctx)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		bot := c.User.UpdateOne(register(t, s, "bot")).SetBot(true).SaveX(ctx)
		pic := "/uploads/2026/12/0123456789abcdef0123456789abcdef.jpg"
		is := func(u *ent.User, want string) {
			t.Helper()
			if got := c.User.GetX(ctx, u.ID).Avatar; got != want {
				t.Fatalf("%s 的头像是 %q，应该是 %q", u.Username, got, want)
			}
		}

		// 自己换自己的；别人不行，管理员也不行；机器人只有管理员能换。
		if err := s.SetAvatar(ctx, alice, alice.ID, pic); err != nil {
			t.Fatal(err)
		}
		is(alice, pic)
		for _, x := range []struct{ actor, target *ent.User }{{bob, alice}, {admin, alice}, {mod, alice}, {mod, bot}, {alice, bot}, {bot, bot}} {
			if err := s.SetAvatar(ctx, x.actor, x.target.ID, "/x.jpg"); !errors.Is(err, forum.ErrForbidden) {
				t.Fatalf("%s 换 %s 的头像：%v", x.actor.Username, x.target.Username, err)
			}
		}
		if err := s.SetAvatar(ctx, admin, bot.ID, pic); err != nil {
			t.Fatal(err)
		}
		is(bot, pic)

		// 去掉：自己能，管得了他的版主能，别人不能；版主动不了管理员的。
		if err := s.SetAvatar(ctx, admin, admin.ID, pic); err != nil {
			t.Fatal(err)
		}
		if err := s.SetAvatar(ctx, mod, admin.ID, ""); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("版主去掉管理员的头像：%v", err)
		}
		if err := s.SetAvatar(ctx, bob, alice.ID, ""); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("别人去掉头像：%v", err)
		}
		for range 2 { // 再去一次什么也不做，不多记一条
			if err := s.SetAvatar(ctx, mod, alice.ID, ""); err != nil {
				t.Fatal(err)
			}
		}
		is(alice, "")
		is(admin, pic)

		// 动别人的记日志，动自己的不记。
		logs := c.ModLog.Query().Order(ent.Asc(modlog.FieldID)).AllX(ctx)
		if len(logs) != 2 || logs[0].Action != modlog.ActionUserAvatar || logs[0].Subject != "bot" ||
			logs[1].Action != modlog.ActionUserAvatarOff || logs[1].Subject != "alice" || logs[1].ActorID != mod.ID {
			t.Fatalf("管理日志不对：%v", logs)
		}

		// 注销以后头像也没了。
		if err := s.SetAvatar(ctx, bob, bob.ID, pic); err != nil {
			t.Fatal(err)
		}
		if err := s.DeleteAccount(ctx, bob, "bob", "password123"); err != nil {
			t.Fatal(err)
		}
		is(bob, "")
		if err := s.SetAvatar(ctx, bob, bob.ID, pic); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("注销了还能换：%v", err)
		}
	})
}
