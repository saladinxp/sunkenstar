package forum_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// TestLoginLink 测邮件登录的令牌：用户名或邮箱都行、不存在和注销的和被封禁的不发、每小时最多三封、
// 打开链接不算用掉、用一次就作废、15 分钟过期、改了邮箱作废、找回密码的令牌不能拿来登录、用了算验证邮箱。
func TestLoginLink(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "admin")
		s.VerifyEmail.Store(true)
		alice := register(t, s, "Alice")
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")
		now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }

		for _, login := range []string{"", "  ", "nobody", "nobody@example.com"} {
			if u, tok, err := s.RequestLoginLink(ctx, login); u != nil || tok != "" || err != nil {
				t.Fatalf("%q：%v %q %v", login, u, tok, err)
			}
		}

		// 用户名不分大小写，也可以填邮箱；每次都是新的令牌。
		u, tok1, err := s.RequestLoginLink(ctx, "ALICE")
		if err != nil || u == nil || u.ID != alice.ID || tok1 == "" {
			t.Fatalf("按用户名：%v %q %v", u, tok1, err)
		}
		_, tok2, err := s.RequestLoginLink(ctx, " alice@EXAMPLE.com ")
		if err != nil || tok2 == "" || tok2 == tok1 {
			t.Fatalf("按邮箱：%q %v", tok2, err)
		}

		// 打开链接只是看一眼：令牌还在。
		for range 2 {
			if got, err := s.LoginLinkUser(ctx, tok1); err != nil || got.ID != alice.ID {
				t.Fatalf("LoginLinkUser：%v %v", got, err)
			}
		}
		for _, bad := range []string{"", "nope", strings.Repeat("x", 200)} {
			if _, err := s.LoginLinkUser(ctx, bad); !errors.Is(err, forum.ErrLoginLinkInvalid) {
				t.Fatalf("无效令牌 %q：%v", bad, err)
			}
			if _, err := s.UseLoginLink(ctx, bad); !errors.Is(err, forum.ErrLoginLinkInvalid) {
				t.Fatalf("无效令牌 %q：%v", bad, err)
			}
		}

		// 找回密码的令牌不能拿来登录，登录的也不能拿来重置密码。
		_, resetTok, err := s.RequestReset(ctx, "alice")
		if err != nil || resetTok == "" {
			t.Fatal(err)
		}
		if _, err := s.UseLoginLink(ctx, resetTok); !errors.Is(err, forum.ErrLoginLinkInvalid) {
			t.Fatalf("找回密码的令牌拿来登录：%v", err)
		}
		if _, err := s.ResetUser(ctx, tok1); !errors.Is(err, forum.ErrResetInvalid) {
			t.Fatalf("登录令牌拿来重置密码：%v", err)
		}

		// 用掉：返回账号，邮箱算验证过了；这个账号别的登录链接一起作废，找回密码的链接不受影响。
		if !s.NeedsVerify(alice) {
			t.Fatal("alice 应该还没验证邮箱")
		}
		got, err := s.UseLoginLink(ctx, tok1)
		if err != nil || got.ID != alice.ID || s.NeedsVerify(got) {
			t.Fatalf("UseLoginLink：%v %v", got, err)
		}
		for _, tok := range []string{tok1, tok2} {
			if _, err := s.UseLoginLink(ctx, tok); !errors.Is(err, forum.ErrLoginLinkInvalid) {
				t.Fatalf("用过以后：%v", err)
			}
		}
		if _, err := s.ResetUser(ctx, resetTok); err != nil {
			t.Fatalf("找回密码的链接不该跟着作废：%v", err)
		}
		// 已经验证过的人用了也不出错，也不改别的。
		_, tok, _ := s.RequestLoginLink(ctx, "admin")
		if got, err := s.UseLoginLink(ctx, tok); err != nil || got.ID != admin.ID || got.EmailVerified != nil {
			t.Fatalf("管理员：%v %v", got, err)
		}

		// 每小时三封，和找回密码分开算；一小时以后又能发。
		for i := range 3 {
			if _, tok, err := s.RequestLoginLink(ctx, "bob"); err != nil || tok == "" {
				t.Fatalf("第 %d 封：%v", i+1, err)
			}
		}
		if u, tok, err := s.RequestLoginLink(ctx, "bob"); !errors.Is(err, forum.ErrMailLimit) || u == nil || u.ID != bob.ID || tok != "" {
			t.Fatalf("第四封：%v %q %v", u, tok, err)
		}
		if _, tok, err := s.RequestReset(ctx, "bob"); err != nil || tok == "" {
			t.Fatalf("找回密码另算：%v", err)
		}
		now = now.Add(61 * time.Minute)
		if _, _, err := s.RequestLoginLink(ctx, "bob"); err != nil {
			t.Fatalf("一小时以后：%v", err)
		}

		// 15 分钟过期。
		_, tok, _ = s.RequestLoginLink(ctx, "carol")
		now = now.Add(forum.LoginLinkTTL + time.Second)
		if _, err := s.LoginLinkUser(ctx, tok); !errors.Is(err, forum.ErrLoginLinkInvalid) {
			t.Fatalf("过期了：%v", err)
		}

		// 改了邮箱：发到旧邮箱的链接作废。
		_, tok, _ = s.RequestLoginLink(ctx, "carol")
		if _, err := s.ChangeEmail(ctx, carol, "carol2@example.com", "password123"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.UseLoginLink(ctx, tok); !errors.Is(err, forum.ErrLoginLinkInvalid) {
			t.Fatalf("改了邮箱以后：%v", err)
		}

		// 被封禁：不发；封禁之前发的链接用不了（令牌留着），解封以后又能用。
		_, tok, _ = s.RequestLoginLink(ctx, "bob")
		if _, _, err := s.Restrict(ctx, admin, bob.ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "1d", Reason: "测试"}); err != nil {
			t.Fatal(err)
		}
		if u, tok, err := s.RequestLoginLink(ctx, "bob"); u != nil || tok != "" || err != nil {
			t.Fatalf("被封禁的人：%v %q %v", u, tok, err)
		}
		var banned *forum.BannedError
		if _, err := s.UseLoginLink(ctx, tok); !errors.As(err, &banned) || banned.Reason != "测试" {
			t.Fatalf("被封禁时用链接：%v", err)
		}
		if _, err := s.Unrestrict(ctx, admin, bob.ID); err != nil {
			t.Fatal(err)
		}
		if got, err := s.UseLoginLink(ctx, tok); err != nil || got.ID != bob.ID {
			t.Fatalf("解封以后：%v %v", got, err)
		}

		// 注销了：不发，注销之前发的也作废。
		_, tok, _ = s.RequestLoginLink(ctx, "carol")
		carol, _ = s.UserByName(ctx, "carol")
		if err := s.DeleteAccount(ctx, carol, "carol", "password123"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.LoginLinkUser(ctx, tok); !errors.Is(err, forum.ErrLoginLinkInvalid) {
			t.Fatalf("注销以后：%v", err)
		}
		if u, tok, err := s.RequestLoginLink(ctx, "deleted-"+strconv.Itoa(carol.ID)); u != nil || tok != "" || err != nil {
			t.Fatalf("注销的账号：%v %q %v", u, tok, err)
		}
	})
}

// TestLoginLinkConcurrent 测同一个链接同时点两次：只有一次能登录。
func TestLoginLinkConcurrent(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		register(t, s, "admin")
		register(t, s, "alice")
		_, tok, err := s.RequestLoginLink(ctx, "alice")
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		ok, invalid := 0, 0
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := s.UseLoginLink(ctx, tok)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					ok++
				case errors.Is(err, forum.ErrLoginLinkInvalid):
					invalid++
				default:
					t.Errorf("意外的错误：%v", err)
				}
			}()
		}
		wg.Wait()
		if ok != 1 || invalid != 1 {
			t.Fatalf("成功 %d 次、无效 %d 次", ok, invalid)
		}
	})
}
