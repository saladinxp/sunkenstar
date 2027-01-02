package forum_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent/changelog"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func TestResetPassword(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "admin")
		alice := register(t, s, "Alice")
		now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }

		// 不存在的账号、空的输入：什么都不发，也不报错。
		for _, login := range []string{"", "  ", "nobody", "nobody@example.com"} {
			if u, tok, err := s.RequestReset(ctx, login); u != nil || tok != "" || err != nil {
				t.Fatalf("%q：%v %q %v", login, u, tok, err)
			}
		}

		// 用户名不分大小写，也可以填邮箱。
		u, tok1, err := s.RequestReset(ctx, "ALICE")
		if err != nil || u == nil || u.ID != alice.ID || tok1 == "" {
			t.Fatalf("按用户名：%v %q %v", u, tok1, err)
		}
		_, tok2, err := s.RequestReset(ctx, " alice@EXAMPLE.com ")
		if err != nil || tok2 == "" || tok2 == tok1 {
			t.Fatalf("按邮箱：%q %v", tok2, err)
		}
		if got, err := s.ResetUser(ctx, tok1); err != nil || got.ID != alice.ID {
			t.Fatalf("ResetUser：%v %v", got, err)
		}
		for _, bad := range []string{"", "nope", strings.Repeat("x", 200)} {
			if _, err := s.ResetUser(ctx, bad); !errors.Is(err, forum.ErrResetInvalid) {
				t.Fatalf("无效令牌 %q：%v", bad, err)
			}
		}

		// 先登录两台设备。
		sess1, _, _ := s.CreateSession(ctx, alice.ID, "203.0.113.1", "a")
		sess2, _, _ := s.CreateSession(ctx, alice.ID, "203.0.113.2", "b")
		adminSess, _, _ := s.CreateSession(ctx, admin.ID, "203.0.113.3", "c")

		// 新密码太短。
		_, err = s.ResetPassword(ctx, tok1, "short")
		formErr(t, err, "password", "err.password_short")
		_, err = s.ResetPassword(ctx, "nope", "new-password-1")
		wantErr(t, err, forum.ErrResetInvalid)

		got, err := s.ResetPassword(ctx, tok1, "new-password-1")
		if err != nil || got.ID != alice.ID {
			t.Fatalf("设置新密码：%v %v", got, err)
		}
		if _, err := s.Authenticate(ctx, "alice", "new-password-1"); err != nil {
			t.Fatalf("新密码应该能登录：%v", err)
		}
		if _, err := s.Authenticate(ctx, "alice", "password123"); err == nil {
			t.Fatal("旧密码不应该还能登录")
		}
		// 所有设备都退出了，别人的登录不受影响。
		for _, tok := range []string{sess1, sess2} {
			if u, _ := s.UserBySession(ctx, tok); u != nil {
				t.Fatal("改了密码以后旧的登录应该失效")
			}
		}
		if u, _ := s.UserBySession(ctx, adminSess); u == nil {
			t.Fatal("别人的登录不应该受影响")
		}
		// 用过的链接、同一个账号的其他链接都作废。
		for _, tok := range []string{tok1, tok2} {
			if _, err := s.ResetPassword(ctx, tok, "new-password-2"); !errors.Is(err, forum.ErrResetInvalid) {
				t.Fatalf("链接应该作废：%v", err)
			}
		}

		// 一小时后过期。
		_, tok, _ := s.RequestReset(ctx, "alice")
		now = now.Add(forum.ResetTTL + time.Second)
		_, err = s.ResetUser(ctx, tok)
		wantErr(t, err, forum.ErrResetInvalid)
		if n, err := s.CleanupTokens(ctx); err != nil || n != 1 {
			t.Fatalf("清理过期令牌：%d %v", n, err)
		}

		// 一小时最多发 ResetPerHour 封，过一小时恢复；管理员生成的不限。
		for i := range forum.ResetPerHour {
			if _, _, err := s.RequestReset(ctx, "alice"); err != nil {
				t.Fatalf("第 %d 封：%v", i+1, err)
			}
		}
		_, _, err = s.RequestReset(ctx, "alice")
		wantErr(t, err, forum.ErrMailLimit)
		for range 2 {
			if u, tok, err := s.AdminResetToken(ctx, admin, alice.ID); err != nil || tok == "" || u.ID != alice.ID {
				t.Fatalf("管理员生成：%q %v", tok, err)
			}
		}
		if u, tok, err := s.ResetToken(ctx, "alice@example.com"); err != nil || tok == "" || u.ID != alice.ID {
			t.Fatalf("命令行生成：%q %v", tok, err)
		}
		_, _, err = s.ResetToken(ctx, "nobody")
		wantErr(t, err, forum.ErrNotFound)
		bot := s.DB().User.UpdateOne(register(t, s, "robot")).SetBot(true).SaveX(ctx)
		_, _, err = s.AdminResetToken(ctx, admin, bot.ID) // 机器人账号不能登录，也就没有密码可以重置
		wantErr(t, err, forum.ErrNotFound)
		_, _, err = s.AdminResetToken(ctx, alice, admin.ID)
		wantErr(t, err, forum.ErrForbidden)
		_, _, err = s.AdminResetToken(ctx, admin, 99999)
		wantErr(t, err, forum.ErrNotFound)
		// 管理员生成的记进管理日志，不写令牌本身。
		l := logs(t, s)
		if len(l) != 2 || l[0].Action != modlog.ActionUserResetLink || l[0].Subject != "Alice" || l[0].Detail != "" {
			t.Fatalf("管理日志：%+v", l)
		}
		now = now.Add(time.Hour + time.Second)
		if _, _, err := s.RequestReset(ctx, "alice"); err != nil {
			t.Fatalf("过了一小时应该能再发：%v", err)
		}

		// 改过邮箱以后，发到旧邮箱的链接作废。
		_, tok, _ = s.RequestReset(ctx, "admin")
		if err := s.DB().User.UpdateOneID(admin.ID).SetEmail("new-admin@example.com").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		_, err = s.ResetUser(ctx, tok)
		wantErr(t, err, forum.ErrResetInvalid)

		// 被封禁的不发。
		if _, _, err := s.Restrict(ctx, admin, alice.ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "1d"}); err != nil {
			t.Fatal(err)
		}
		if u, tok, err := s.RequestReset(ctx, "alice"); u != nil || tok != "" || err != nil {
			t.Fatalf("被封禁的账号不应该发：%v %q %v", u, tok, err)
		}

		// 令牌不写进变更日志（同步到别的站时不会把令牌带过去）。
		n, err := s.DB().ChangeLog.Query().Where(changelog.Entity("UserToken")).Count(ctx)
		if err != nil || n != 0 {
			t.Fatalf("变更日志里有 %d 条令牌记录 %v", n, err)
		}
		if n, _ := s.DB().ChangeLog.Query().Where(changelog.Entity("User")).Count(ctx); n == 0 {
			t.Fatal("用户的变更应该照常记（确认实体名的写法没错）")
		}
	})
}

func TestResetPasswordConcurrent(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		register(t, s, "admin")
		register(t, s, "bob")
		_, tok, err := s.RequestReset(ctx, "bob")
		if err != nil {
			t.Fatal(err)
		}
		// 同一个链接同时提交两次，只能成功一次。
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = s.ResetPassword(ctx, tok, "concurrent-pw-"+string(rune('a'+i)))
			}()
		}
		wg.Wait()
		ok := 0
		for _, err := range errs {
			switch {
			case err == nil:
				ok++
			case errors.Is(err, forum.ErrResetInvalid):
			default:
				t.Fatalf("意外的错误：%v", err)
			}
		}
		if ok != 1 {
			t.Fatalf("应该正好成功一次，实际 %d 次：%v", ok, errs)
		}
	})
}
