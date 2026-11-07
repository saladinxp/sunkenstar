package forum_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/forum"
)

func TestRegisterModes(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		// 没注册过人时，第一个人（站长）不管注册方式都能注册。
		admin, err := s.Register(ctx, "站长", "boss@example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		if m, err := s.RegisterMode(ctx); err != nil || m != forum.RegisterOpen {
			t.Fatalf("default mode = %q, %v", m, err)
		}
		alice := register(t, s, "alice")

		// 只有管理员能改；选项不对报表单错误。
		wantErr(t, s.SetRegisterMode(ctx, alice, forum.RegisterClosed), forum.ErrForbidden)
		formErr(t, s.SetRegisterMode(ctx, admin, "maybe"), "mode", "err.register_mode")

		// 关闭注册：谁都注册不了，带邀请码也不行；第三方账号也一样。
		if err := s.SetRegisterMode(ctx, admin, forum.RegisterClosed); err != nil {
			t.Fatal(err)
		}
		invs, err := s.CreateInvites(ctx, admin, forum.InviteInput{Count: 1, MaxUses: 5})
		if err != nil {
			t.Fatal(err)
		}
		code := invs[0].Code
		_, err = s.Register(ctx, "bob", "bob@example.com", "password123", code)
		formErr(t, err, "form", "err.register_closed")
		_, err = s.RegisterIdentity(ctx, forum.Identity{Provider: "github", Subject: "42", Login: "octo"}, "octo", "octo@example.com", "")
		formErr(t, err, "form", "err.register_closed")

		// 凭邀请码：不填、填错都不行，填对了能注册，记下用的哪个。
		if err := s.SetRegisterMode(ctx, admin, forum.RegisterInvite); err != nil {
			t.Fatal(err)
		}
		_, err = s.Register(ctx, "bob", "bob@example.com", "password123", "")
		formErr(t, err, "invite", "err.invite_required")
		_, err = s.Register(ctx, "bob", "bob@example.com", "password123", "NOPE-NOPE2")
		formErr(t, err, "invite", "err.invite_bad")
		// 小写、带横线和空格也认。
		bob, err := s.Register(ctx, "bob", "bob@example.com", "password123", " "+forum.FormatInvite(code)[:3]+"-"+toLower(forum.FormatInvite(code)[3:])+" ")
		if err != nil {
			t.Fatal(err)
		}
		if bob.InviteID == nil || *bob.InviteID != invs[0].ID {
			t.Fatalf("invite_id = %v", bob.InviteID)
		}
		// 用户名被占用时不扣邀请码。
		_, err = s.Register(ctx, "bob", "bob2@example.com", "password123", code)
		formErr(t, err, "username", "err.username_taken")
		gh := forum.Identity{Provider: "github", Subject: "42", Login: "octo", Email: "octo@example.com", EmailOK: true}
		octo, err := s.RegisterIdentity(ctx, gh, "octo", "", code)
		if err != nil || octo.InviteID == nil {
			t.Fatalf("oauth with invite: %v", err)
		}
		rows, total, err := s.Invites(ctx, admin, 1)
		if err != nil || total != 1 || rows[0].Uses != 2 || len(rows[0].Users) != 2 || rows[0].Users[0].Username != "bob" || rows[0].Edges.Creator.ID != admin.ID {
			t.Fatalf("invites = %+v, total %d, %v", rows, total, err)
		}

		// 开放注册：带着还能用的邀请码来的记下来，邀请码不对也不拦着。
		if err := s.SetRegisterMode(ctx, admin, forum.RegisterOpen); err != nil {
			t.Fatal(err)
		}
		carol, err := s.Register(ctx, "carol", "carol@example.com", "password123", code)
		if err != nil || carol.InviteID == nil {
			t.Fatalf("open mode with invite: %v", err)
		}
		dave, err := s.Register(ctx, "dave", "dave@example.com", "password123", "WRONG-CODE")
		if err != nil || dave.InviteID != nil {
			t.Fatalf("open mode with bad invite: %v", err)
		}
	})
}

func toLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func TestInviteLimits(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		alice := register(t, s, "alice")
		if err := s.SetRegisterMode(ctx, admin, forum.RegisterInvite); err != nil {
			t.Fatal(err)
		}

		// 只有管理员能生成、看、作废；数量、次数、天数、备注超出范围报表单错误。
		_, err := s.CreateInvites(ctx, alice, forum.InviteInput{Count: 1, MaxUses: 1})
		wantErr(t, err, forum.ErrForbidden)
		_, _, err = s.Invites(ctx, alice, 1)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.CreateInvites(ctx, admin, forum.InviteInput{Count: 0, MaxUses: 0, Days: -1, Note: string(make([]rune, forum.MaxInviteNote+1))})
		var fe forum.FormError
		if !asFormErr(err, &fe) || fe["count"] == "" || fe["max_uses"] == "" || fe["days"] == "" || fe["note"] == "" {
			t.Fatalf("want form errors, got %v", err)
		}
		_, err = s.CreateInvites(ctx, admin, forum.InviteInput{Count: forum.MaxInviteBatch + 1, MaxUses: forum.MaxInviteUses + 1, Days: forum.MaxInviteDays + 1})
		if !asFormErr(err, &fe) || fe["count"] == "" || fe["max_uses"] == "" || fe["days"] == "" {
			t.Fatalf("want form errors, got %v", err)
		}

		// 一次生成一批：码不重复，十位，备注整理过空白，有效期按天算。
		now := time.Now()
		batch, err := s.CreateInvites(ctx, admin, forum.InviteInput{Count: 5, MaxUses: 1, Days: 7, Note: "  给  群里的人 "})
		if err != nil || len(batch) != 5 {
			t.Fatalf("batch: %v", err)
		}
		seen := map[string]bool{}
		for _, inv := range batch {
			if len(inv.Code) != 10 || seen[inv.Code] || inv.Note != "给 群里的人" || inv.ExpiresAt == nil ||
				inv.ExpiresAt.Sub(now) < 7*24*time.Hour-time.Minute || inv.ExpiresAt.Sub(now) > 7*24*time.Hour+time.Minute {
				t.Fatalf("bad invite: %+v", inv)
			}
			seen[inv.Code] = true
		}

		// 用完了不能再用。
		if _, err := s.Register(ctx, "u1", "u1@example.com", "password123", batch[0].Code); err != nil {
			t.Fatal(err)
		}
		_, err = s.Register(ctx, "u2", "u2@example.com", "password123", batch[0].Code)
		formErr(t, err, "invite", "err.invite_used")

		// 作废了不能再用，用它注册过的人不受影响；作废两次没事；不存在的报 ErrNotFound。
		if err := s.RevokeInvite(ctx, admin, batch[1].ID); err != nil {
			t.Fatal(err)
		}
		if err := s.RevokeInvite(ctx, admin, batch[1].ID); err != nil {
			t.Fatal(err)
		}
		wantErr(t, s.RevokeInvite(ctx, admin, 9999), forum.ErrNotFound)
		wantErr(t, s.RevokeInvite(ctx, alice, batch[2].ID), forum.ErrForbidden)
		_, err = s.Register(ctx, "u2", "u2@example.com", "password123", batch[1].Code)
		formErr(t, err, "invite", "err.invite_revoked")

		// 过期了不能再用。
		s.Now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
		_, err = s.Register(ctx, "u2", "u2@example.com", "password123", batch[2].Code)
		formErr(t, err, "invite", "err.invite_expired")
		s.Now = time.Now

		// 状态。
		rows, total, err := s.Invites(ctx, admin, 1)
		if err != nil || total != 5 {
			t.Fatal(err)
		}
		st := map[int]string{}
		for _, r := range rows {
			st[r.ID] = forum.InviteStatus(r.Invite, time.Now())
		}
		if st[batch[0].ID] != forum.InviteUsedUp || st[batch[1].ID] != forum.InviteRevoked || st[batch[3].ID] != forum.InviteActive {
			t.Fatalf("status = %v", st)
		}
		if forum.InviteStatus(rows[0].Invite, time.Now().Add(8*24*time.Hour)) != forum.InviteExpired {
			t.Fatal("should be expired later")
		}

		// 最后一次：几个人同时用，只有一个能成功。
		last, err := s.CreateInvites(ctx, admin, forum.InviteInput{Count: 1, MaxUses: 2})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		ok := 0
		for i := range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				name := "racer" + string(rune('a'+i))
				if _, err := s.Register(ctx, name, name+"@example.com", "password123", last[0].Code); err == nil {
					mu.Lock()
					ok++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if ok != 2 {
			t.Fatalf("%d registrations used a 2-use invite", ok)
		}
	})
}

func asFormErr(err error, fe *forum.FormError) bool {
	f, ok := err.(forum.FormError)
	if ok {
		*fe = f
	}
	return ok
}

func TestInviteCodeFormat(t *testing.T) {
	if got := forum.NormalizeInvite(" abcde-fghjk\t"); got != "ABCDEFGHJK" {
		t.Fatalf("normalize = %q", got)
	}
	if got := forum.FormatInvite("ABCDEFGHJK"); got != "ABCDE-FGHJK" {
		t.Fatalf("format = %q", got)
	}
}
