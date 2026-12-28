package forum_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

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

// 统一登录的用户 ID 只在那一家里不重复：换了一家，新那家的 1 号不能登进旧那家 1 号的账号。
func TestOIDCIdentity(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "boss")
		const a, b = "https://a.example.com/realms/x", "https://b.example.com"
		at := func(issuer, id string) forum.Identity {
			return forum.Identity{Provider: forum.OIDC, Subject: forum.OIDCSubject(issuer, id), Login: "li"}
		}
		if forum.OIDCSubject(a, "1") != forum.OIDCSubject(a+"/", "1") {
			t.Error("地址末尾有没有斜杠是同一家")
		}
		// 太长的、带怪字符的 ID 也存得下，不同的人不会撞上。
		seen := map[string]bool{}
		for _, id := range []string{strings.Repeat("x", 230), strings.Repeat("x", 231), strings.Repeat("x", 300), "a\x00b", "a\x00c", "a\xffb", "张三", "a:b"} {
			sub := forum.OIDCSubject(a, id)
			if len(sub) > 255 || seen[sub] || !strings.HasPrefix(sub, forum.OIDCSubject(a, "")) {
				t.Errorf("%q：%q", id, sub)
			}
			seen[sub] = true
			if _, err := s.IdentityLogin(ctx, at(a, id)); !errors.Is(err, forum.ErrNoIdentity) {
				t.Errorf("%q：%v", id, err)
			}
		}

		li, err := s.RegisterIdentity(ctx, at(a, "1"), "li", "li@example.com", "")
		if err != nil {
			t.Fatal(err)
		}
		if u, err := s.IdentityLogin(ctx, at(a, "1")); err != nil || u.ID != li.ID {
			t.Fatalf("原来那家：%v", err)
		}
		if _, err := s.IdentityLogin(ctx, at(b, "1")); !errors.Is(err, forum.ErrNoIdentity) {
			t.Fatalf("换了一家，同一个 ID：%v", err)
		}
		// 同一家的另一个账号要先解绑；换了一家的直接换，不然没有密码的人解绑不了，就卡住了。
		formErr(t, s.LinkIdentity(ctx, li, at(a, "2")), "form", "err.oauth_has")
		if err := s.LinkIdentity(ctx, li, at(b, "7")); err != nil {
			t.Fatalf("换成新那家的：%v", err)
		}
		ids, _ := s.Identities(ctx, li.ID)
		if len(ids) != 1 || forum.OIDCMoved(ids[0].Subject, b) || !forum.OIDCMoved(ids[0].Subject, a) {
			t.Fatalf("%+v", ids)
		}
		if _, err := s.IdentityLogin(ctx, at(a, "1")); !errors.Is(err, forum.ErrNoIdentity) {
			t.Fatalf("旧的不能再用：%v", err)
		}
		// 别人已经绑了的抢不走。
		formErr(t, s.LinkIdentity(ctx, admin, at(b, "7")), "form", "err.oauth_taken")

		// 不开放注册：站长开了口子的能进，不用邀请码；没开的照旧不行。
		for i, mode := range []string{forum.RegisterClosed, forum.RegisterInvite} {
			if err := s.SetRegisterMode(ctx, admin, mode); err != nil {
				t.Fatal(err)
			}
			in, name := at(b, "new-"+mode), "new"+mode
			if _, err := s.RegisterIdentity(ctx, in, name, name+"@example.com", ""); err == nil {
				t.Errorf("%s：没开口子也进来了", mode)
			}
			in.Open = true
			if u, err := s.RegisterIdentity(ctx, in, name, name+"@example.com", "NOPE"); err != nil || u.Role != user.RoleMember {
				t.Errorf("%d %s：%v", i, mode, err)
			}
			if _, err := s.Register(ctx, "out"+mode, "out"+mode+"@example.com", "password-1", ""); err == nil {
				t.Errorf("%s：外面的人注册进来了", mode)
			}
		}
	})
}

// 后台"登录方式"页上的数字：各有几个人绑了、最近谁用过，换掉的那家统一登录不算，没设密码的有几个。
func TestSigninStats(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		const home, old = "https://sso.example.com/realms/corp", "https://old.example.com"
		check := func(what, issuer string, wantAll, wantOnly int, want map[string]string) {
			t.Helper()
			by, all, only, err := s.SigninStats(ctx, issuer)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for k, st := range by {
				names := make([]string, len(st.Faces))
				for i, u := range st.Faces {
					names[i] = u.Username
				}
				last := "没用过"
				if st.Last != nil {
					last = now.Sub(*st.Last).String()
				}
				got[k] = fmt.Sprintf("%d %s %s", st.Users, last, strings.Join(names, ","))
			}
			if all != wantAll || only != wantOnly || !maps.Equal(got, want) {
				t.Errorf("%s：一共 %d 人、只靠它们的 %d 人、%v，应该是 %d、%d、%v", what, all, only, got, wantAll, wantOnly, want)
			}
		}
		check("都没绑", home, 0, 0, map[string]string{})

		// 五个人用 GitHub 注册，没有密码；第二、四个后来又登录过。
		for i, name := range []string{"alice", "bobby", "carol", "david", "ellen"} {
			if _, err := s.RegisterIdentity(ctx, forum.Identity{Provider: forum.GitHub, Subject: strconv.Itoa(i), Login: name, Email: name + "@example.com", EmailOK: true}, name, "", ""); err != nil {
				t.Fatal(err)
			}
		}
		for i, sub := range []string{"1", "3"} {
			now = now.Add(time.Duration(i+1) * time.Hour)
			if _, err := s.IdentityLogin(ctx, forum.Identity{Provider: forum.GitHub, Subject: sub}); err != nil {
				t.Fatal(err)
			}
		}
		now = now.Add(time.Minute)
		by, _, _, err := s.SigninStats(ctx, home)
		if err != nil || by[forum.GitHub].Users != 5 || len(by[forum.GitHub].Faces) != 3 || by[forum.GitHub].Faces[0].Username != "david" {
			t.Fatalf("GitHub：%+v %v", by[forum.GitHub], err)
		}

		// 有密码的人绑统一登录：以前那家的不算这家的。
		for i, x := range []struct{ name, issuer string }{{"frank", old}, {"grace", home}} {
			u := register(t, s, x.name)
			if err := s.LinkIdentity(ctx, u, forum.Identity{Provider: forum.OIDC, Subject: forum.OIDCSubject(x.issuer, "s"+strconv.Itoa(i)), Login: x.name}); err != nil {
				t.Fatal(err)
			}
		}
		github := fmt.Sprintf("5 %s %s", now.Sub(*by[forum.GitHub].Last), "david,bobby,"+by[forum.GitHub].Faces[2].Username)
		check("接着这家", home, 7, 5, map[string]string{forum.GitHub: github, forum.OIDC: "1 没用过 grace"})
		check("换回以前那家", old, 7, 5, map[string]string{forum.GitHub: github, forum.OIDC: "1 没用过 frank"})
		check("没接", "", 7, 5, map[string]string{forum.GitHub: github})
	})
}
