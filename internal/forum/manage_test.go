package forum_test

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// userNames 是一页用户的名字。
func userNames(rows []forum.UserRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.User.Username)
	}
	return out
}

func TestFindAndManageUsers(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		ann, bob, cat := register(t, s, "Ann"), register(t, s, "bob_100"), register(t, s, "cat")
		th, err := s.CreateThread(ctx, ann, b.ID, "一个主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, ann, th.ID, "自己顶一下", 0); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.CreateSession(ctx, bob.ID, "198.51.100.7", "UA"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.FindUsers(ctx, ann, forum.UserFilter{}); err != forum.ErrForbidden {
			t.Fatal("普通会员看不了", err)
		}
		find := func(f forum.UserFilter, want ...string) []forum.UserRow {
			t.Helper()
			rows, n, err := s.FindUsers(ctx, admin, f)
			if err != nil {
				t.Fatal(err)
			}
			if got := userNames(rows); !slices.Equal(got, want) || n != len(want) {
				t.Fatalf("%+v：%v %d，应该是 %v", f, got, n, want)
			}
			return rows
		}
		rows := find(forum.UserFilter{Kind: "all"}, "cat", "bob_100", "Ann", admin.Username)
		if rows[2].Threads != 1 || rows[2].Replies != 1 || rows[1].IP != "198.51.100.7" || rows[1].LastSeen.IsZero() {
			t.Fatalf("%+v", rows)
		}
		find(forum.UserFilter{Query: "ANN"}, "Ann")
		find(forum.UserFilter{Query: "b_1"}, "bob_100") // 下划线是字面的，不是通配符
		find(forum.UserFilter{Query: "b%1"})
		find(forum.UserFilter{Query: "#" + strconv.Itoa(cat.ID)}, "cat")
		find(forum.UserFilter{Query: "198.51.100.7"}, "bob_100")
		find(forum.UserFilter{Kind: "staff"}, admin.Username)
		find(forum.UserFilter{Kind: "restricted"})
		find(forum.UserFilter{Sort: "old"}, admin.Username, "Ann", "bob_100", "cat")
		find(forum.UserFilter{Sort: "exp", Query: "ann"}, "Ann")

		// 一批里有自己和不存在的：跳过，别的照做。
		done, skipped, err := s.ManageUsers(ctx, admin, []int{ann.ID, bob.ID, bob.ID, admin.ID, 99999}, "ban_purge", "广告")
		if err != nil || done != 2 || skipped != 2 {
			t.Fatal(done, skipped, err)
		}
		find(forum.UserFilter{Kind: "restricted"}, "bob_100", "Ann")
		if got, _ := s.DB().Thread.Get(ctx, th.ID); got.DeletedAt == nil {
			t.Fatal("顺便删掉的没删")
		}
		// 全选时勾到已经封了的：禁言不能把封禁变轻，再封一次也不盖掉原来的理由。
		for _, act := range []string{"mute", "ban"} {
			if done, skipped, err = s.ManageUsers(ctx, admin, []int{ann.ID, cat.ID}, act, "别的理由"); err != nil || done != 1 || skipped != 1 {
				t.Fatal(act, done, skipped, err)
			}
			if u, _ := s.UserByName(ctx, "ann"); u.BanKind == nil || *u.BanKind != user.BanKindBan || u.BanUntil != nil || u.BanReason != "广告" {
				t.Fatal(act, u.BanKind, u.BanUntil, u.BanReason)
			}
		}
		if u, _ := s.UserByName(ctx, "cat"); *u.BanKind != user.BanKindBan {
			t.Fatal("禁言的可以加重成封禁")
		}
		if _, _, err = s.ManageUsers(ctx, admin, []int{cat.ID}, "unban", ""); err != nil {
			t.Fatal(err)
		}
		if done, _, err = s.ManageUsers(ctx, admin, []int{ann.ID, bob.ID}, "unban", ""); err != nil || done != 2 {
			t.Fatal(done, err)
		}
		find(forum.UserFilter{Kind: "restricted"})
		if _, _, err = s.ManageUsers(ctx, admin, []int{ann.ID}, "promote", ""); err == nil {
			t.Fatal("没有这种操作")
		}
		if _, _, err = s.ManageUsers(ctx, ann, []int{bob.ID}, "ban", ""); err != forum.ErrForbidden {
			t.Fatal(err)
		}
		if err := s.DeleteAccount(ctx, cat, "cat", "password123"); err != nil {
			t.Fatal(err)
		}
		find(forum.UserFilter{Kind: "gone"}, "deleted-"+strconv.Itoa(cat.ID))
		find(forum.UserFilter{Kind: "all"}, "bob_100", "Ann", admin.Username)
	})
}

func TestAddUser(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		ann := register(t, s, "ann")
		if err := s.SetRegisterMode(ctx, admin, forum.RegisterClosed); err != nil {
			t.Fatal(err)
		}
		s.VerifyEmail.Store(true)
		if _, err := s.AddUser(ctx, ann, "new", "new@example.com"); err != forum.ErrForbidden {
			t.Fatal(err)
		}
		u, err := s.AddUser(ctx, admin, " New ", " New@Example.com ")
		if err != nil {
			t.Fatal(err)
		}
		if u.Username != "New" || u.Email != "new@example.com" || u.Role != user.RoleMember || u.PasswordHash != "" || s.NeedsVerify(u) {
			t.Fatalf("%+v", u)
		}
		if _, err := s.Authenticate(ctx, "new", ""); err == nil {
			t.Fatal("没设密码不能登录")
		}
		_, token, err := s.AdminResetToken(ctx, admin, u.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.ResetPassword(ctx, token, "brand-new-password"); err != nil {
			t.Fatal("拿链接设密码", err)
		}
		_, err = s.AddUser(ctx, admin, "NEW", "other@example.com")
		formErr(t, err, "username", "err.username_taken")
		_, err = s.AddUser(ctx, admin, "new2", "new@example.com")
		formErr(t, err, "email", "err.email_taken")
		_, err = s.AddUser(ctx, admin, "a b", "x")
		formErr(t, err, "username", "err.username_invalid")

		// 改邮箱
		formErr(t, s.AdminSetEmail(ctx, admin, ann.ID, "new@example.com"), "email", "err.email_taken")
		formErr(t, s.AdminSetEmail(ctx, admin, ann.ID, "nope"), "email", "err.email_invalid")
		if err := s.AdminSetEmail(ctx, ann, u.ID, "mine@example.com"); err != forum.ErrForbidden {
			t.Fatal(err)
		}
		_, old, err := s.AdminResetToken(ctx, admin, ann.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.AdminSetEmail(ctx, admin, ann.ID, "Ann2@example.com"); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.DB().User.Get(ctx, ann.ID); got.Email != "ann2@example.com" || s.NeedsVerify(got) {
			t.Fatalf("%+v", got)
		}
		if _, err := s.ResetPassword(ctx, old, "whatever-password"); err == nil {
			t.Fatal("以前的链接应该作废")
		}
		ls := logs(t, s)
		if ls[0].Action != "user_email" {
			t.Fatal(ls[0].Action)
		}
	})
}

func TestFindAndManagePosts(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		b2, err := s.DB().Board.Create().SetSlug("b2").SetName("二").Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		ann, bob := register(t, s, "ann"), register(t, s, "bob")
		now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		var ts []*ent.Thread
		for _, title := range []string{"卖 100% 正品", "普通帖子", "又一个 100 分"} {
			th, err := s.CreateThread(ctx, ann, b.ID, title, "正文")
			if err != nil {
				t.Fatal(err)
			}
			ts = append(ts, th)
			now = now.Add(24 * time.Hour)
		}
		r1, err := s.Reply(ctx, bob, ts[1].ID, "加 VX 领红包", 0)
		if err != nil {
			t.Fatal(err)
		}
		find := func(f forum.PostFilter, want ...*ent.Thread) {
			t.Helper()
			got, _, err := s.FindThreads(ctx, admin, f)
			if err != nil {
				t.Fatal(err)
			}
			var a, w []int
			for _, x := range got {
				a = append(a, x.ID)
			}
			for _, x := range want {
				w = append(w, x.ID)
			}
			if !slices.Equal(a, w) {
				t.Fatalf("%+v：%v，应该是 %v", f, a, w)
			}
		}
		find(forum.PostFilter{}, ts[2], ts[1], ts[0])
		find(forum.PostFilter{Query: "100%"}, ts[0])
		find(forum.PostFilter{Author: "@Ann", Board: b.ID}, ts[2], ts[1], ts[0])
		find(forum.PostFilter{Author: "bob"})
		find(forum.PostFilter{Author: "没这个人"})
		find(forum.PostFilter{Board: b2.ID})
		find(forum.PostFilter{From: time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)}, ts[1])
		if _, _, err := s.FindThreads(ctx, ann, forum.PostFilter{}); err != forum.ErrForbidden {
			t.Fatal(err)
		}

		// 移动、删除、恢复，版块的主题数跟着对。
		if n, _, err := s.ManageThreads(ctx, admin, []int{ts[0].ID, ts[1].ID}, "move", "", b2.ID); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		if n, sk, err := s.ManageThreads(ctx, admin, []int{ts[0].ID, ts[2].ID, 99999}, "delete", "广告", 0); err != nil || n != 2 || sk != 1 {
			t.Fatal(n, sk, err)
		}
		find(forum.PostFilter{}, ts[1])
		now = now.Add(time.Hour)
		find(forum.PostFilter{Deleted: true, Query: "正品"}, ts[0])
		if x, _ := s.DB().Board.Get(ctx, b2.ID); x.ThreadCount != 1 {
			t.Fatal(x.ThreadCount)
		}
		if _, _, err := s.ManageThreads(ctx, admin, []int{ts[0].ID}, "restore", "", 0); err != nil {
			t.Fatal(err)
		}
		if x, _ := s.DB().Board.Get(ctx, b2.ID); x.ThreadCount != 2 {
			t.Fatal(x.ThreadCount)
		}
		if _, _, err := s.ManageThreads(ctx, admin, []int{ts[0].ID}, "move", "", 99999); err == nil {
			t.Fatal("没有这个版块")
		}
		if _, _, err := s.ManageThreads(ctx, ann, []int{ts[0].ID}, "delete", "", 0); err != forum.ErrForbidden {
			t.Fatal("作者不能从这里删", err)
		}

		// 回复
		ps, _, err := s.FindReplies(ctx, admin, forum.PostFilter{Query: "vx", Author: "bob"})
		if err != nil || len(ps) != 1 || ps[0].ID != r1.ID || ps[0].Edges.Thread.Edges.Board.ID != b2.ID {
			t.Fatal(ps, err)
		}
		if n, _, err := s.ManageReplies(ctx, admin, []int{r1.ID}, "delete", ""); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if ps, _, _ = s.FindReplies(ctx, admin, forum.PostFilter{}); len(ps) != 0 {
			t.Fatal(ps)
		}
		if ps, _, _ = s.FindReplies(ctx, admin, forum.PostFilter{Deleted: true}); len(ps) != 1 {
			t.Fatal(ps)
		}
		if n, _, err := s.ManageReplies(ctx, admin, []int{r1.ID}, "restore", ""); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if ps, _, _ = s.FindReplies(ctx, admin, forum.PostFilter{Deleted: true}); len(ps) != 0 {
			t.Fatal(ps)
		}
	})
}
