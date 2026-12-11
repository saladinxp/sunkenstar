package forum_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/forum"
)

func TestVerifyEmail(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		// 开验证之前注册的人（老用户）不受影响。第一个注册的是管理员。
		admin := register(t, s, "admin")
		old := register(t, s, "old")
		s.VerifyEmail.Store(true)
		if s.NeedsVerify(old) || old.EmailVerified != nil || s.CheckWrite(old) != nil {
			t.Fatal("开验证之前注册的人不用验证")
		}

		alice := register(t, s, "Alice")
		if !s.NeedsVerify(alice) || alice.EmailVerified == nil || *alice.EmailVerified {
			t.Fatalf("新注册的人要验证：%v", alice.EmailVerified)
		}
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)

		// 没验证：能登录，不能发帖、回帖、回应、举报、传图。
		if _, err := s.Authenticate(ctx, "alice", "password123"); err != nil {
			t.Fatalf("没验证也能登录：%v", err)
		}
		th, err := s.CreateThread(ctx, admin, boards[0].ID, "管理员的帖子", "大家好，这是第一帖。")
		if err != nil {
			t.Fatal(err)
		}
		op, err := s.DB().Post.Query().Where(post.ThreadID(th.ID)).Only(ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.CreateThread(ctx, alice, boards[0].ID, "我的第一帖", "大家好，我是新来的。")
		wantErr(t, err, forum.ErrUnverified)
		_, err = s.Reply(ctx, alice, th.ID, "我来回复一下", 0)
		wantErr(t, err, forum.ErrUnverified)
		_, err = s.ToggleReaction(ctx, alice, op.ID, "👍")
		wantErr(t, err, forum.ErrUnverified)
		_, err = s.Report(ctx, alice, op.ID, "spam", "")
		wantErr(t, err, forum.ErrUnverified)
		wantErr(t, s.CheckUpload(ctx, alice), forum.ErrUnverified)

		// 关掉验证（比如站长去掉了邮件设置）：还没验证的人也不再受限制。
		s.VerifyEmail.Store(false)
		if s.NeedsVerify(alice) || s.CheckWrite(alice) != nil {
			t.Fatal("关掉验证以后不该再限制")
		}
		if tok, err := s.VerifyToken(ctx, alice); tok != "" || err != nil {
			t.Fatalf("不用验证时不生成令牌：%q %v", tok, err)
		}
		s.VerifyEmail.Store(true)

		now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		tok1, err := s.VerifyToken(ctx, alice)
		if err != nil || tok1 == "" {
			t.Fatalf("VerifyToken：%q %v", tok1, err)
		}
		if u, err := s.VerifyUser(ctx, tok1); err != nil || u.ID != alice.ID {
			t.Fatalf("VerifyUser：%v %v", u, err)
		}
		for _, bad := range []string{"", "nope", strings.Repeat("x", 200)} {
			if _, err := s.VerifyUser(ctx, bad); !errors.Is(err, forum.ErrVerifyInvalid) {
				t.Fatalf("无效令牌 %q：%v", bad, err)
			}
		}
		// 找回密码的令牌不能拿来验证邮箱，反过来也一样。
		_, resetTok, err := s.RequestReset(ctx, "alice")
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.ConfirmEmail(ctx, resetTok)
		wantErr(t, err, forum.ErrVerifyInvalid)
		_, err = s.ResetUser(ctx, tok1)
		wantErr(t, err, forum.ErrResetInvalid)

		// 一小时内最多 VerifyPerHour 封。
		for range forum.VerifyPerHour - 1 {
			if _, err := s.VerifyToken(ctx, alice); err != nil {
				t.Fatal(err)
			}
		}
		_, err = s.VerifyToken(ctx, alice)
		wantErr(t, err, forum.ErrMailLimit)

		// 过期了不能用。
		now = now.Add(forum.VerifyTTL + time.Minute)
		_, err = s.ConfirmEmail(ctx, tok1)
		wantErr(t, err, forum.ErrVerifyInvalid)
		tok2, err := s.VerifyToken(ctx, alice)
		if err != nil {
			t.Fatalf("过了一小时可以再发：%v", err)
		}

		// 同一个链接同时点两次，只有一次成功。
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = s.ConfirmEmail(ctx, tok2)
			}()
		}
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("应该正好成功一次：%v", errs)
		}
		alice, _ = s.DB().User.Get(ctx, alice.ID)
		if s.NeedsVerify(alice) || alice.EmailVerified == nil || !*alice.EmailVerified {
			t.Fatal("验证以后不该再要求验证")
		}
		if _, err := s.Reply(ctx, alice, th.ID, "验证好了，来回复一下", 0); err != nil {
			t.Fatalf("验证以后能回复：%v", err)
		}
		if tok, err := s.VerifyToken(ctx, alice); tok != "" || err != nil {
			t.Fatalf("验证过的不再生成令牌：%q %v", tok, err)
		}
	})
}

func TestVerifyFirstUserAndChangeEmail(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		s.VerifyEmail.Store(true)
		admin := register(t, s, "admin")
		if s.NeedsVerify(admin) || admin.EmailVerified != nil {
			t.Fatal("第一个用户（管理员）不用验证")
		}
		bob := register(t, s, "bob")
		register(t, s, "carol")
		tok, err := s.VerifyToken(ctx, bob)
		if err != nil {
			t.Fatal(err)
		}
		_, resetTok, _ := s.RequestReset(ctx, "bob")

		// 改邮箱：格式、和原来一样、被别人占了、密码不对。
		_, err = s.ChangeEmail(ctx, bob, "不是邮箱", "password123")
		formErr(t, err, "email", "err.email_invalid")
		_, err = s.ChangeEmail(ctx, bob, " BOB@example.com ", "password123")
		formErr(t, err, "email", "err.email_same")
		_, err = s.ChangeEmail(ctx, bob, "carol@example.com", "password123")
		formErr(t, err, "email", "err.email_taken")
		_, err = s.ChangeEmail(ctx, bob, "bob2@example.com", "wrong-password")
		formErr(t, err, "password", "err.password_wrong")

		nb, err := s.ChangeEmail(ctx, bob, " Bob2@Example.com ", "password123")
		if err != nil || nb.Email != "bob2@example.com" || !s.NeedsVerify(nb) {
			t.Fatalf("改邮箱：%v %v", nb, err)
		}
		// 发到旧邮箱的验证链接和找回密码链接都作废了。
		_, err = s.ConfirmEmail(ctx, tok)
		wantErr(t, err, forum.ErrVerifyInvalid)
		_, err = s.ResetUser(ctx, resetTok)
		wantErr(t, err, forum.ErrResetInvalid)
		if _, err := s.Authenticate(ctx, "bob2@example.com", "password123"); err != nil {
			t.Fatalf("新邮箱能登录：%v", err)
		}

		// 管理员手动标记：只有管理员能做，记管理日志，验证链接作废。
		tok, _ = s.VerifyToken(ctx, nb)
		carol, _ := s.UserByName(ctx, "carol")
		_, err = s.AdminVerify(ctx, carol, nb.ID)
		wantErr(t, err, forum.ErrForbidden)
		u, err := s.AdminVerify(ctx, admin, nb.ID)
		if err != nil || s.NeedsVerify(u) {
			t.Fatalf("AdminVerify：%v %v", u, err)
		}
		_, err = s.ConfirmEmail(ctx, tok)
		wantErr(t, err, forum.ErrVerifyInvalid)
		l := logs(t, s)
		if len(l) != 1 || l[0].Action != modlog.ActionUserVerify || l[0].Subject != "bob" || *l[0].TargetUserID != nb.ID {
			t.Fatalf("管理日志：%v", l)
		}
		// 已经验证过的再标一次：不重复记日志。
		if _, err := s.AdminVerify(ctx, admin, nb.ID); err != nil || len(logs(t, s)) != 1 {
			t.Fatalf("重复标记：%v", err)
		}
		// 验证过的不能再用这个功能改邮箱。
		_, err = s.ChangeEmail(ctx, u, "bob3@example.com", "password123")
		wantErr(t, err, forum.ErrForbidden)
	})
}
