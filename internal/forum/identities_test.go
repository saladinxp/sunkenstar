package forum_test

import (
	"context"
	"errors"
	"testing"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func TestIdentities(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "admin")
		alice := register(t, s, "alice")
		s.VerifyEmail.Store(true)
		gh := forum.Identity{Provider: forum.GitHub, Subject: "1001", Login: "octocat", Email: "Octo@Example.com", EmailOK: true}

		// 没绑定的账号
		if _, err := s.IdentityLogin(ctx, gh); !errors.Is(err, forum.ErrNoIdentity) {
			t.Fatalf("没绑定：%v", err)
		}

		// 推荐用户名：去掉不能用的字符，占用了加数字，太短不推荐。
		for in, want := range map[string]string{"octo.cat!": "octocat", "Alice": "Alice2", "a": "", "猫猫 Mochi": "猫猫Mochi", "system": ""} {
			if got, err := s.SuggestUsername(ctx, in); err != nil || got != want {
				t.Errorf("SuggestUsername(%q) = %q %v，想要 %q", in, got, err, want)
			}
		}

		// 用 GitHub 注册：邮箱是对方确认过的，直接算验证过；没有密码。
		u, err := s.RegisterIdentity(ctx, gh, " octocat ", "ignored@example.com", "")
		if err != nil {
			t.Fatal(err)
		}
		if u.Email != "octo@example.com" || u.EmailVerified == nil || !*u.EmailVerified || u.PasswordHash != "" || u.Role != user.RoleMember {
			t.Fatalf("新账号：%q %v %q %s", u.Email, u.EmailVerified, u.PasswordHash, u.Role)
		}
		got, err := s.IdentityLogin(ctx, forum.Identity{Provider: forum.GitHub, Subject: "1001", Login: "octocat-renamed"})
		if err != nil || got.ID != u.ID {
			t.Fatalf("用 GitHub 登录：%v", err)
		}
		ids, _ := s.Identities(ctx, u.ID)
		if len(ids) != 1 || ids[0].Login != "octocat-renamed" || ids[0].LastUsedAt == nil {
			t.Fatalf("登录时更新对方的名字和使用时间：%+v", ids)
		}
		// 同一个 GitHub 账号不能再注册一次（两个标签页）。
		_, err = s.RegisterIdentity(ctx, gh, "octocat2", "", "")
		formErr(t, err, "form", "err.oauth_taken")
		// 没有密码时不能用密码登录（空密码也不行）。
		for _, pw := range []string{"", "password123"} {
			_, err = s.Authenticate(ctx, "octocat", pw)
			formErr(t, err, "login", "err.login_failed")
		}

		// 对方没确认邮箱：用自己填的，要先验证。
		dc := forum.Identity{Provider: forum.Discord, Subject: "42", Login: "Clyde", Email: "clyde@example.com"}
		_, err = s.RegisterIdentity(ctx, dc, "clyde", "not-an-email", "")
		formErr(t, err, "email", "err.email_invalid")
		_, err = s.RegisterIdentity(ctx, dc, "x", "clyde@example.com", "")
		formErr(t, err, "username", "err.username_invalid")
		_, err = s.RegisterIdentity(ctx, dc, "alice", "clyde@example.com", "")
		formErr(t, err, "username", "err.username_taken")
		_, err = s.RegisterIdentity(ctx, dc, "clyde", "alice@example.com", "")
		formErr(t, err, "email", "err.email_taken")
		clyde, err := s.RegisterIdentity(ctx, dc, "clyde", "Clyde@Example.com", "")
		if err != nil || clyde.EmailVerified == nil || *clyde.EmailVerified {
			t.Fatalf("自己填的邮箱要验证：%v %v", err, clyde.EmailVerified)
		}
		// 没设密码的人邮箱填错了：改邮箱不用输密码。
		if clyde, err = s.ChangeEmail(ctx, clyde, "clyde2@example.com", ""); err != nil || clyde.Email != "clyde2@example.com" {
			t.Fatalf("没密码的人改邮箱：%v", err)
		}
		// 对方确认过的邮箱已经注册过：说清楚先登录再绑定。
		taken := forum.Identity{Provider: forum.Google, Subject: "g-1", Email: "alice@example.com", EmailOK: true}
		if ok, _ := s.EmailTaken(ctx, " ALICE@example.com"); !ok {
			t.Error("EmailTaken 不分大小写")
		}
		_, err = s.RegisterIdentity(ctx, taken, "alice-g", "", "")
		formErr(t, err, "form", "err.oauth_email_taken")

		// 绑定：alice 绑 Google；别人的 GitHub 不行；同一网站只能绑一个；重复绑同一个不算错。
		if err := s.LinkIdentity(ctx, alice, taken); err != nil {
			t.Fatal(err)
		}
		if err := s.LinkIdentity(ctx, alice, taken); err != nil {
			t.Fatalf("重复绑定：%v", err)
		}
		formErr(t, s.LinkIdentity(ctx, alice, gh), "form", "err.oauth_taken")
		formErr(t, s.LinkIdentity(ctx, alice, forum.Identity{Provider: forum.Google, Subject: "g-2"}), "form", "err.oauth_has")
		if got, err := s.IdentityLogin(ctx, taken); err != nil || got.ID != alice.ID {
			t.Fatalf("绑定以后能登录：%v", err)
		}

		// 封禁的人用第三方账号也登不进来。
		if _, _, err := s.Restrict(ctx, admin, alice.ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "1d", Reason: "测试"}); err != nil {
			t.Fatal(err)
		}
		var be *forum.BannedError
		if _, err := s.IdentityLogin(ctx, taken); !errors.As(err, &be) || be.Reason != "测试" {
			t.Fatalf("封禁：%v", err)
		}

		// 解绑：alice 有密码，可以解绑；没绑的返回 ErrNotFound。
		if err := s.UnlinkIdentity(ctx, alice, forum.Google); err != nil {
			t.Fatal(err)
		}
		if err := s.UnlinkIdentity(ctx, alice, forum.Google); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("解绑两次：%v", err)
		}

		// octocat 只有 GitHub：不能解绑；加一个 Passkey 以后可以，然后 Passkey 成了最后一种，不能删。
		formErr(t, s.UnlinkIdentity(ctx, u, forum.GitHub), "form", "err.oauth_last")
		pk, err := s.AddPasskey(ctx, u, "cred-octo", "手机", []byte(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.UnlinkIdentity(ctx, u, forum.GitHub); err != nil {
			t.Fatalf("还有 Passkey 时可以解绑：%v", err)
		}
		formErr(t, s.DeletePasskey(ctx, u, pk.ID), "form", "err.passkey_last")

		// 没密码的人设密码不用填当前密码；设好以后能用密码登录，会话全部退出。
		tok, _, err := s.CreateSession(ctx, u.ID, "198.51.100.1", "test")
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.SetPassword(ctx, u, "", "short")
		formErr(t, err, "new_password", "err.password_short")
		u, err = s.SetPassword(ctx, u, "", "new-password-1")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Authenticate(ctx, "octocat", "new-password-1"); err != nil {
			t.Fatalf("设好密码以后能登录：%v", err)
		}
		if got, err := s.UserBySession(ctx, tok); err != nil || got != nil {
			t.Error("改密码以后退出所有会话")
		}
		// 有密码以后要填对当前密码；最后一个 Passkey 也能删了。
		_, err = s.SetPassword(ctx, u, "wrong", "new-password-2")
		formErr(t, err, "password", "err.password_wrong")
		if _, err := s.SetPassword(ctx, u, "new-password-1", "new-password-2"); err != nil {
			t.Fatal(err)
		}
		if err := s.DeletePasskey(ctx, u, pk.ID); err != nil {
			t.Fatalf("有密码时能删最后一个 Passkey：%v", err)
		}
	})
}
