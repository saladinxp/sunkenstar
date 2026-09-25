package forum_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

func TestPasskeyStore(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")

		// 句柄第一次用时生成，之后不变；两个人的不一样。
		h1, err := s.PasskeyHandle(ctx, alice)
		if err != nil || len(h1) != 32 {
			t.Fatalf("句柄应该是 32 字节：%d %v", len(h1), err)
		}
		again, _ := s.UserByName(ctx, "alice")
		h2, _ := s.PasskeyHandle(ctx, again)
		hb, _ := s.PasskeyHandle(ctx, bob)
		if string(h1) != string(h2) || string(h1) == string(hb) {
			t.Fatal("句柄要稳定，每个人不同")
		}

		// 再确认一次密码。
		if err := s.CheckPassword(alice, "password123"); err != nil {
			t.Fatal(err)
		}
		formErr(t, s.CheckPassword(alice, "nope"), "password", "err.password_wrong")

		// 名字：空的叫 Passkey，太长不行。
		pk, err := s.AddPasskey(ctx, alice, "cred-1", "  ", []byte(`{}`))
		if err != nil || pk.Name != "Passkey" {
			t.Fatalf("空名字：%v %+v", err, pk)
		}
		_, err = s.AddPasskey(ctx, alice, "cred-2", strings.Repeat("长", 21), []byte(`{}`))
		formErr(t, err, "name", "err.passkey_name_long")
		// 同一个凭据不能加两次（哪怕是别人）。
		_, err = s.AddPasskey(ctx, bob, "cred-1", "抢", []byte(`{}`))
		formErr(t, err, "form", "err.passkey_exists")

		// 登录时凭据和句柄要对得上。
		got, err := s.PasskeyLogin(ctx, "cred-1", h1)
		if err != nil || got.ID != pk.ID || got.Edges.User.ID != alice.ID {
			t.Fatalf("找 Passkey 的主人：%v", err)
		}
		if _, err := s.PasskeyLogin(ctx, "cred-1", hb); !errors.Is(err, forum.ErrNotFound) {
			t.Fatal("句柄对不上时当作没有")
		}
		if _, err := s.PasskeyLogin(ctx, "nope", h1); !errors.Is(err, forum.ErrNotFound) {
			t.Fatal("没登记的凭据")
		}
		if err := s.TouchPasskey(ctx, pk.ID, []byte(`{"n":1}`)); err != nil {
			t.Fatal(err)
		}
		if list, _ := s.Passkeys(ctx, alice.ID); len(list) != 1 || list[0].LastUsedAt == nil || list[0].Data != `{"n":1}` {
			t.Fatal("登录以后更新凭据和使用时间")
		}

		// 一个人最多 20 个。
		for i := 2; i <= forum.MaxPasskeys; i++ {
			if _, err := s.AddPasskey(ctx, alice, "cred-a"+strconv.Itoa(i), "", []byte(`{}`)); err != nil {
				t.Fatal(err)
			}
		}
		_, err = s.CanAddPasskey(ctx, alice, "多一个")
		formErr(t, err, "form", "err.passkey_limit")

		// 只能删自己的。
		if err := s.DeletePasskey(ctx, bob, pk.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatal("不能删别人的 Passkey")
		}
		if err := s.DeletePasskey(ctx, alice, pk.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.PasskeyLogin(ctx, "cred-1", h1); !errors.Is(err, forum.ErrNotFound) {
			t.Fatal("删掉以后不能再用")
		}
	})
}
