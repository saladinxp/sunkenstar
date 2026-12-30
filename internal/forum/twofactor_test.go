package forum_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/twofactor"
	"sunkenstar/internal/forum"
)

func codeAt(t *testing.T, secret string, now time.Time) string {
	t.Helper()
	c, err := auth.TOTPCode(secret, auth.TOTPStep(now))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// enable2FA 替 u 打开两步验证，返回密钥和恢复码。
func enable2FA(t *testing.T, s *forum.Service, u *ent.User) (string, []string) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	codes, err := s.EnableTwoFactor(context.Background(), u, secret, codeAt(t, secret, s.Now()))
	if err != nil {
		t.Fatalf("打开两步验证：%v", err)
	}
	return secret, codes
}

func TestTwoFactor(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "admin")
		alice := register(t, s, "alice")
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }

		// 没打开时：查不到，也没有可核对、可关的。
		if tf, err := s.TwoFactor(ctx, alice.ID); tf != nil || err != nil {
			t.Fatalf("还没打开：%v %v", tf, err)
		}
		_, _, err := s.CheckTwoFactor(ctx, alice.ID, "123456")
		formErr(t, err, "form", "err.2fa_off")
		formErr(t, s.DisableTwoFactor(ctx, alice, "123456"), "form", "err.2fa_off")

		// 打开：要填对手机上的数字，没填对不存。
		secret, err := auth.NewTOTPSecret()
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.EnableTwoFactor(ctx, alice, secret, "12345")
		formErr(t, err, "code", "err.2fa_format")
		_, err = s.EnableTwoFactor(ctx, alice, secret, codeAt(t, secret, now.Add(10*time.Minute)))
		formErr(t, err, "code", "err.2fa_wrong")
		if tf, _ := s.TwoFactor(ctx, alice.ID); tf != nil {
			t.Fatal("没填对不该打开")
		}
		code := codeAt(t, secret, now)
		codes, err := s.EnableTwoFactor(ctx, alice, secret, code[:3]+" "+code[3:]) // 手机上常常显示成两段
		if err != nil || len(codes) != forum.RecoveryCodes {
			t.Fatalf("打开：%v %v", codes, err)
		}
		tf, err := s.TwoFactor(ctx, alice.ID)
		if err != nil || tf == nil || tf.Recovery != forum.RecoveryCodes || !tf.Since.Equal(now) {
			t.Fatalf("打开以后：%+v %v", tf, err)
		}
		// 不能再打开一次把密钥换掉。
		other, _ := auth.NewTOTPSecret()
		_, err = s.EnableTwoFactor(ctx, alice, other, codeAt(t, other, now))
		formErr(t, err, "form", "err.2fa_on")
		// 恢复码只存哈希。
		row, err := s.DB().TwoFactor.Query().Where(twofactor.UserID(alice.ID)).Only(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range codes {
			if strings.Contains(row.Recovery, c) || strings.Contains(row.Recovery, strings.ReplaceAll(c, "-", "")) {
				t.Fatal("恢复码不能存原文")
			}
		}

		// 打开时用过的那个验证码不能再拿来登录；下一个可以，用一次就作废，更早的也不行。
		_, _, err = s.CheckTwoFactor(ctx, alice.ID, code)
		formErr(t, err, "code", "err.2fa_used")
		now = now.Add(30 * time.Second)
		if rec, left, err := s.CheckTwoFactor(ctx, alice.ID, codeAt(t, secret, now)); err != nil || rec || left != forum.RecoveryCodes {
			t.Fatalf("验证码：%v %d %v", rec, left, err)
		}
		_, _, err = s.CheckTwoFactor(ctx, alice.ID, codeAt(t, secret, now))
		formErr(t, err, "code", "err.2fa_used")
		_, _, err = s.CheckTwoFactor(ctx, alice.ID, codeAt(t, secret, now.Add(-30*time.Second)))
		formErr(t, err, "code", "err.2fa_used")
		_, _, err = s.CheckTwoFactor(ctx, alice.ID, "")
		formErr(t, err, "code", "err.2fa_format")
		_, _, err = s.CheckTwoFactor(ctx, alice.ID, "不是验证码")
		formErr(t, err, "code", "err.2fa_wrong")
		// 别人的验证码、别人的恢复码不行。
		bob := register(t, s, "bob")
		bobSecret, bobCodes := enable2FA(t, s, bob)
		now = now.Add(30 * time.Second)
		if c := codeAt(t, bobSecret, now); c != codeAt(t, secret, now) {
			_, _, err = s.CheckTwoFactor(ctx, alice.ID, c)
			formErr(t, err, "code", "err.2fa_wrong")
		}
		_, _, err = s.CheckTwoFactor(ctx, alice.ID, bobCodes[0])
		formErr(t, err, "code", "err.2fa_wrong")

		// 恢复码：大小写、空格、横线都不管，用一次少一个。
		sloppy := " " + strings.ToUpper(strings.ReplaceAll(codes[3], "-", " ")) + " "
		if rec, left, err := s.CheckTwoFactor(ctx, alice.ID, sloppy); err != nil || !rec || left != forum.RecoveryCodes-1 {
			t.Fatalf("恢复码：%v %d %v", rec, left, err)
		}
		_, _, err = s.CheckTwoFactor(ctx, alice.ID, codes[3])
		formErr(t, err, "code", "err.2fa_wrong")

		// 换一组：验证码不对不换；换了以后原来的都作废。
		_, err = s.RenewRecovery(ctx, alice, codes[3])
		formErr(t, err, "code", "err.2fa_wrong")
		fresh, err := s.RenewRecovery(ctx, alice, codeAt(t, secret, now))
		if err != nil || len(fresh) != forum.RecoveryCodes {
			t.Fatalf("换一组：%v %v", fresh, err)
		}
		_, _, err = s.CheckTwoFactor(ctx, alice.ID, codes[0])
		formErr(t, err, "code", "err.2fa_wrong")
		// 用恢复码换一组：新的一组是满的。
		if fresh, err = s.RenewRecovery(ctx, alice, fresh[0]); err != nil {
			t.Fatal(err)
		}
		if tf, _ := s.TwoFactor(ctx, alice.ID); tf.Recovery != forum.RecoveryCodes {
			t.Fatalf("换完以后剩 %d 个", tf.Recovery)
		}

		// 全部用完以后还能用验证码。
		for i, c := range fresh {
			if _, left, err := s.CheckTwoFactor(ctx, alice.ID, c); err != nil || left != len(fresh)-1-i {
				t.Fatalf("第 %d 个恢复码：%d %v", i+1, left, err)
			}
		}
		now = now.Add(time.Minute)
		if _, left, err := s.CheckTwoFactor(ctx, alice.ID, codeAt(t, secret, now)); err != nil || left != 0 {
			t.Fatalf("恢复码用完以后：%d %v", left, err)
		}

		// 自己关：要验证码。
		formErr(t, s.DisableTwoFactor(ctx, alice, codeAt(t, secret, now)), "code", "err.2fa_used")
		now = now.Add(time.Minute)
		if err := s.DisableTwoFactor(ctx, alice, codeAt(t, secret, now)); err != nil {
			t.Fatal(err)
		}
		if tf, _ := s.TwoFactor(ctx, alice.ID); tf != nil {
			t.Fatal("应该关掉了")
		}

		// 管理员替别人关：只有管理员能，不能关自己的，记进管理日志；没打开的不记。
		enable2FA(t, s, admin)
		for _, c := range []struct {
			actor *ent.User
			id    int
			want  error
		}{
			{nil, bob.ID, forum.ErrForbidden},
			{alice, bob.ID, forum.ErrForbidden},
			{admin, admin.ID, forum.ErrForbidden},
			{admin, 99999, forum.ErrNotFound},
			{admin, alice.ID, forum.ErrNoTwoFactor},
		} {
			_, err := s.AdminDisableTwoFactor(ctx, c.actor, c.id)
			wantErr(t, err, c.want)
		}
		if u, err := s.AdminDisableTwoFactor(ctx, admin, bob.ID); err != nil || u.ID != bob.ID {
			t.Fatalf("管理员关：%v", err)
		}
		if l := logs(t, s); len(l) != 1 || l[0].Action != modlog.ActionUser2faOff || l[0].Subject != "bob" {
			t.Fatalf("管理日志：%+v", l)
		}

		// 命令行：用户名、邮箱都行。
		if _, err := s.ResetTwoFactor(ctx, "nobody"); !errors.Is(err, forum.ErrNotFound) {
			t.Fatal(err)
		}
		if u, err := s.ResetTwoFactor(ctx, "admin@example.com"); err != nil || u.ID != admin.ID {
			t.Fatalf("命令行关：%v", err)
		}
		if _, err := s.ResetTwoFactor(ctx, "admin"); !errors.Is(err, forum.ErrNoTwoFactor) {
			t.Fatal(err)
		}

		// 注销账号：密钥跟着删掉。
		enable2FA(t, s, bob)
		if err := s.DeleteAccount(ctx, bob, "bob", "password123"); err != nil {
			t.Fatal(err)
		}
		if n, err := s.DB().TwoFactor.Query().Count(ctx); err != nil || n != 0 {
			t.Fatalf("还剩 %d 条：%v", n, err)
		}
	})
}

// 同一个验证码、同一个恢复码，好几个请求一起来用，只有一个能成。
func TestTwoFactorRace(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		alice := register(t, s, "alice")
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		secret, codes := enable2FA(t, s, alice)
		now = now.Add(time.Minute)
		race := func(what, code string) {
			t.Helper()
			var ok atomic.Int32
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					_, _, err := s.CheckTwoFactor(ctx, alice.ID, code)
					var fe forum.FormError
					if err == nil {
						ok.Add(1)
					} else if !errors.As(err, &fe) {
						t.Errorf("%s：%v", what, err)
					}
				})
			}
			wg.Wait()
			if ok.Load() != 1 {
				t.Errorf("%s：成了 %d 次", what, ok.Load())
			}
		}
		race("验证码", codeAt(t, secret, now))
		race("恢复码", codes[0])
		if tf, _ := s.TwoFactor(ctx, alice.ID); tf.Recovery != forum.RecoveryCodes-1 {
			t.Fatalf("还剩 %d 个", tf.Recovery)
		}

		// 几个不同的恢复码一起用：成了几个就少几个，不会多扣，也不会把用过的写回去。
		var ok atomic.Int32
		var wg sync.WaitGroup
		for _, c := range codes[1:7] {
			wg.Go(func() {
				if _, _, err := s.CheckTwoFactor(ctx, alice.ID, c); err == nil {
					ok.Add(1)
				}
			})
		}
		wg.Wait()
		if tf, _ := s.TwoFactor(ctx, alice.ID); ok.Load() == 0 || tf.Recovery != forum.RecoveryCodes-1-int(ok.Load()) {
			t.Fatalf("成了 %d 个，还剩 %d 个", ok.Load(), tf.Recovery)
		}
	})
}

func TestTwoFactorURI(t *testing.T) {
	raw := forum.TwoFactorURI("我的 论坛: A&B", "小狗子", "ABCDEFGH")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "otpauth" || u.Host != "totp" {
		t.Fatalf("%s：%v", raw, err)
	}
	if strings.ContainsAny(raw, "+ ") {
		t.Fatalf("空格要写成 %%20：%s", raw)
	}
	q := u.Query()
	if u.Path != "/我的 论坛  A&B:小狗子" || q.Get("issuer") != "我的 论坛  A&B" || q.Get("secret") != "ABCDEFGH" || q.Get("digits") != "6" || q.Get("period") != "30" {
		t.Fatalf("%s → %q %v", raw, u.Path, q)
	}
}

func TestDevices(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		login := func(u *ent.User, ip, ua string) string {
			t.Helper()
			tok, _, err := s.CreateSession(ctx, u.ID, ip, ua)
			if err != nil {
				t.Fatal(err)
			}
			return tok
		}
		of := func(tok string) *ent.Session {
			t.Helper()
			x, err := s.SessionOf(ctx, tok)
			if err != nil {
				t.Fatal(err)
			}
			return x
		}
		phone := login(alice, "203.0.113.1", "phone")
		now = now.Add(time.Hour)
		laptop := login(alice, "203.0.113.2", "laptop")
		bobTok := login(bob, "203.0.113.3", "bob")

		names := func() string {
			t.Helper()
			list, more, err := s.Devices(ctx, alice.ID)
			if err != nil || more != 0 {
				t.Fatalf("%d %v", more, err)
			}
			var out []string
			for _, x := range list {
				out = append(out, x.UserAgent)
			}
			return strings.Join(out, ",")
		}
		if got := names(); got != "laptop,phone" {
			t.Fatalf("设备：%s", got)
		}

		// 上次活动：隔了十分钟才写，写的时候更新 IP 和浏览器；用得最近的排前面。
		now = now.Add(9 * time.Minute)
		if _, err := s.TouchSession(ctx, of(laptop), "203.0.113.9", "laptop-new"); err != nil {
			t.Fatal(err)
		}
		if x := of(laptop); x.IP != "203.0.113.2" || !forum.LastSeen(x).Equal(now.Add(-9*time.Minute)) {
			t.Fatalf("不到十分钟不该写：%+v", x)
		}
		if _, err := s.TouchSession(ctx, of(phone), "2001:db8::1", "phone-new"); err != nil {
			t.Fatal(err)
		}
		if x := of(phone); x.IP != "2001:db8::1" || x.UserAgent != "phone-new" || !forum.LastSeen(x).Equal(now) {
			t.Fatalf("上次活动没更新：%+v", x)
		}
		if got := names(); got != "phone-new,laptop" {
			t.Fatalf("排序：%s", got)
		}
		// 有这个功能以前登录的没有这一项：用登录时间，下次打开页面就补上。
		if err := s.DB().Session.UpdateOne(of(laptop)).ClearLastSeenAt().Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if x := of(laptop); !forum.LastSeen(x).Equal(x.CreatedAt) {
			t.Fatal("没有上次活动时用登录时间")
		}
		if _, err := s.TouchSession(ctx, of(laptop), "203.0.113.2", "laptop"); err != nil {
			t.Fatal(err)
		}
		if x := of(laptop); x.LastSeenAt == nil || !x.LastSeenAt.Equal(now) {
			t.Fatal("应该补上了")
		}

		// 退出：不能退别人的；退了马上失效，别的不受影响。
		wantErr(t, s.DeleteDevice(ctx, bob.ID, of(phone).ID), forum.ErrNotFound)
		if err := s.DeleteDevice(ctx, alice.ID, of(phone).ID); err != nil {
			t.Fatal(err)
		}
		if of(phone) != nil || of(laptop) == nil {
			t.Fatal("应该只有手机退出了")
		}

		// 太多了只列前面的，退出其他的时候没列出来的也退；别人的不动。
		for range forum.MaxDevices + 2 {
			login(alice, "203.0.113.4", "many")
		}
		list, more, err := s.Devices(ctx, alice.ID)
		if err != nil || len(list) != forum.MaxDevices || more != 3 {
			t.Fatalf("%d 个，另外 %d 个：%v", len(list), more, err)
		}
		if n, err := s.DeleteOtherDevices(ctx, alice.ID, of(laptop).ID); err != nil || n != forum.MaxDevices+2 {
			t.Fatalf("退了 %d 个：%v", n, err)
		}
		if got := names(); got != "laptop" || of(bobTok) == nil {
			t.Fatalf("退完以后：%s", got)
		}

		// 过期的不列。
		now = now.Add(forum.SessionTTL + time.Minute)
		if got := names(); got != "" {
			t.Fatalf("过期了还列着：%s", got)
		}
	})
}
