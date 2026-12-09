package forum_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/block"
	"sunkenstar/internal/ent/bookmark"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/follow"
	"sunkenstar/internal/ent/identity"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/passkey"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/userbadge"
	"sunkenstar/internal/forum"
)

func TestDeleteAccount(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s) // 第一个注册的人是管理员
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")
		db := s.DB()

		th, err := s.CreateThread(ctx, alice, b.ID, "alice 的主题", "大家好 @bob")
		if err != nil {
			t.Fatal(err)
		}
		bp, err := s.Reply(ctx, bob, th.ID, "bob 的回复", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddComment(ctx, alice, bp.ID, "alice 的楼中楼", 0); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.SendMessage(ctx, alice, bob, "悄悄话"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ToggleReaction(ctx, alice, bp.ID, "👍"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetBookmark(ctx, alice, th.ID, true); err != nil {
			t.Fatal(err)
		}
		if err := s.SetFollow(ctx, alice, bob, true); err != nil {
			t.Fatal(err)
		}
		if err := s.SetFollow(ctx, bob, alice, true); err != nil {
			t.Fatal(err)
		}
		if err := s.SetBlock(ctx, carol, alice, true); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Checkin(ctx, alice); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddPasskey(ctx, alice, "cred-alice", "手机", []byte("{}")); err != nil {
			t.Fatal(err)
		}
		if err := s.LinkIdentity(ctx, alice, forum.Identity{Provider: "github", Subject: "77", Login: "alice-gh"}); err != nil {
			t.Fatal(err)
		}
		token, _, err := s.CreateSession(ctx, alice.ID, "203.0.113.1", "UA")
		if err != nil {
			t.Fatal(err)
		}
		alice, err = db.User.Get(ctx, alice.ID)
		if err != nil {
			t.Fatal(err)
		}

		// 名字不对、密码不对：表单错误，什么都没动。
		formErr(t, s.DeleteAccount(ctx, alice, "bob", "password123"), "confirm", "err.delete_confirm")
		formErr(t, s.DeleteAccount(ctx, alice, "alice", "wrong-password"), "password", "err.password_wrong")
		// 唯一的管理员不能注销。
		formErr(t, s.DeleteAccount(ctx, admin, "tester", "password123"), "form", "err.delete_last_admin")

		// 名字不分大小写，前后空格去掉。
		if err := s.DeleteAccount(ctx, alice, "  ALICE ", "password123"); err != nil {
			t.Fatal(err)
		}
		gone, err := db.User.Get(ctx, alice.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !forum.IsDeleted(gone) || gone.Username != forum.DeletedPrefix+strconv.Itoa(alice.ID) || gone.UsernameKey != gone.Username ||
			gone.Email != gone.Username+"@deleted.invalid" || gone.PasswordHash != "" || gone.Bio != "" ||
			gone.Exp != 0 || gone.Coins != 0 || gone.CheckinTotal != 0 || gone.DmOpen || gone.EmailVerified != nil {
			t.Fatalf("not anonymised: %+v", gone)
		}
		// 能登录的东西都没了。
		count := func(name string, n int, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Fatalf("%s left: %d", name, n)
			}
		}
		n, err := db.Session.Query().Where(session.UserID(alice.ID)).Count(ctx)
		count("sessions", n, err)
		n, err = db.Passkey.Query().Where(passkey.UserID(alice.ID)).Count(ctx)
		count("passkeys", n, err)
		n, err = db.Identity.Query().Where(identity.UserID(alice.ID)).Count(ctx)
		count("identities", n, err)
		n, err = db.Bookmark.Query().Where(bookmark.UserID(alice.ID)).Count(ctx)
		count("bookmarks", n, err)
		n, err = db.Follow.Query().Where(follow.Or(follow.FollowerID(alice.ID), follow.FolloweeID(alice.ID))).Count(ctx)
		count("follows", n, err)
		n, err = db.Block.Query().Where(block.Or(block.UserID(alice.ID), block.BlockedID(alice.ID))).Count(ctx)
		count("blocks", n, err)
		n, err = db.Notification.Query().Where(notification.Or(notification.UserID(alice.ID), notification.ActorID(alice.ID))).Count(ctx)
		count("notifications", n, err)
		if u, err := s.UserBySession(ctx, token); err != nil || u != nil {
			t.Fatalf("old session still works: %v %v", u, err)
		}
		if _, err := s.Authenticate(ctx, "alice", "password123"); err == nil {
			t.Fatal("can still log in by old name")
		}
		if _, err := s.Authenticate(ctx, gone.Username, ""); err == nil {
			t.Fatal("can log in as the deleted name with an empty password")
		}

		// 帖子、楼中楼、私信、表态留着。
		if n, err := db.Post.Query().Where(post.AuthorID(alice.ID)).Count(ctx); err != nil || n != 1 {
			t.Fatalf("posts = %d, %v", n, err)
		}
		inbox, _, _, err := s.Inbox(ctx, bob.ID, 1)
		if err != nil || len(inbox) != 1 {
			t.Fatalf("bob's inbox = %d, %v", len(inbox), err)
		}
		// 给他发私信不行，按名字找他是"已注销"，原来的名字和 deleted- 开头的名字都能/不能注册。
		if _, _, err := s.SendMessage(ctx, bob, gone, "还在吗"); !errors.Is(err, forum.ErrDMGone) {
			t.Fatalf("message to deleted user: %v", err)
		}
		if _, err := s.UserByName(ctx, gone.Username); !errors.Is(err, forum.ErrUserGone) || !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("UserByName(deleted) = %v", err)
		}
		if u, err := s.UserByNameAny(ctx, gone.Username); err != nil || u.ID != alice.ID {
			t.Fatalf("UserByNameAny = %v, %v", u, err)
		}
		if _, err := s.Register(ctx, "alice", "alice@example.com", "password123", ""); err != nil {
			t.Fatalf("name and email should be free again: %v", err)
		}
		_, err = s.Register(ctx, "Deleted-99", "d99@example.com", "password123", "")
		formErr(t, err, "username", "err.username_invalid")
		// 不能注销两次；统计人数不算他。
		wantErr(t, s.DeleteAccount(ctx, gone, gone.Username, ""), forum.ErrForbidden)
		st, err := s.Stats(ctx)
		if err != nil || st.Users != 4 { // tester、bob、carol、新 alice
			t.Fatalf("stats users = %d, %v", st.Users, err)
		}
		// @ 一个注销了的名字不是提及。
		if _, err := s.Reply(ctx, bob, th.ID, "@"+gone.Username+" 你还好吗", 0); err != nil {
			t.Fatal(err)
		}
		if n, err := db.Notification.Query().Where(notification.UserID(alice.ID)).Count(ctx); err != nil || n != 0 {
			t.Fatalf("deleted user got %d notifications, %v", n, err)
		}

		// 有别的管理员时，管理员也能注销。
		if _, err := db.User.UpdateOneID(bob.ID).SetRole(user.RoleAdmin).Save(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.DeleteAccount(ctx, admin, "tester", "password123"); err != nil {
			t.Fatal(err)
		}
		if a, _ := db.User.Get(ctx, admin.ID); a.Role != user.RoleMember {
			t.Fatalf("deleted admin keeps role %s", a.Role)
		}
	})
}

func TestPolicies(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		alice := register(t, s, "alice")
		if v, err := s.Policy(ctx, forum.PolicyPrivacy); err != nil || v != "" {
			t.Fatalf("default policy = %q, %v", v, err)
		}
		wantErr(t, s.SetPolicy(ctx, alice, forum.PolicyPrivacy, "x"), forum.ErrForbidden)
		wantErr(t, s.SetPolicy(ctx, admin, "cookies", "x"), forum.ErrNotFound)
		formErr(t, s.SetPolicy(ctx, admin, forum.PolicyTerms, strings.Repeat("长", forum.MaxPolicyRunes+1)), "body", "err.policy_long")

		// 比原来设置表的 4000 字节上限长得多的文本也存得下。
		long := "## 第一条\r\n\r\n" + strings.Repeat("这是一段很长的条款。", 1500) + "\n"
		if err := s.SetPolicy(ctx, admin, forum.PolicyTerms, long); err != nil {
			t.Fatal(err)
		}
		got, err := s.Policy(ctx, forum.PolicyTerms)
		if err != nil || got != strings.TrimSpace(strings.ReplaceAll(long, "\r\n", "\n")) {
			t.Fatalf("policy = %d bytes, %v", len(got), err)
		}
		if v, _ := s.Policy(ctx, forum.PolicyPrivacy); v != "" {
			t.Fatalf("privacy changed too: %q", v)
		}
		// 清空就回到默认文本。
		if err := s.SetPolicy(ctx, admin, forum.PolicyTerms, "  \n "); err != nil {
			t.Fatal(err)
		}
		if v, _ := s.Policy(ctx, forum.PolicyTerms); v != "" {
			t.Fatalf("policy not cleared: %q", v)
		}
	})
}

// TestDeletedGetNothing 注销以后不再给他发星砂、勋章、通知：主题加精、被沉星捞起、押的竞猜开奖或作废。
func TestDeletedGetNothing(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		s.Now, s.Loc = func() time.Time { return clock }, time.UTC
		admin, b := setup(t, s)
		alice, bob, carol := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")
		give(t, s, admin, 100, alice, bob, carol)

		th, err := s.CreateThread(ctx, alice, b.ID, "alice 的好帖子", "正文")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, bob, th.ID, "好", 0); err != nil {
			t.Fatal(err)
		}
		for _, u := range []*ent.User{admin, bob, carol} {
			if _, err := s.SetBookmark(ctx, u, th.ID, true); err != nil {
				t.Fatal(err)
			}
		}
		settle := newWager(t, s, bob, b.ID, time.Hour, "甲", "乙")
		void := newWager(t, s, bob, b.ID, time.Hour, "甲", "乙")
		for _, w := range []*ent.Thread{settle, void} {
			v, err := s.Wager(ctx, w, nil)
			if err != nil {
				t.Fatal(err)
			}
			for i, u := range []*ent.User{alice, carol} {
				if _, err := s.Bet(ctx, u, w.ID, v.Options[i].ID, 10); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := s.DeleteAccount(ctx, alice, "alice", "password123"); err != nil {
			t.Fatal(err)
		}
		state := func() (coins, notifs, badges, logs int) {
			t.Helper()
			u, err := s.DB().User.Get(ctx, alice.ID)
			if err != nil {
				t.Fatal(err)
			}
			notifs, _ = s.DB().Notification.Query().Where(notification.UserID(alice.ID)).Count(ctx)
			badges, _ = s.DB().UserBadge.Query().Where(userbadge.UserID(alice.ID)).Count(ctx)
			logs, _ = s.DB().CoinLog.Query().Where(coinlog.UserID(alice.ID)).Count(ctx)
			return u.Coins, notifs, badges, logs
		}
		type st struct{ c, n, b, l int }
		get := func() st { c, n, b, l := state(); return st{c, n, b, l} }
		before := get()

		if _, err := s.SetFeatured(ctx, admin, th.ID, true); err != nil {
			t.Fatal(err)
		}
		if got := get(); got != before {
			t.Fatalf("加精：%+v → %+v", before, got)
		}
		// alice 押中了，但人不在了；carol 作废那局照常退钱。
		clock = clock.Add(2 * time.Hour)
		v, _ := s.Wager(ctx, settle, nil)
		if err := s.SettleWager(ctx, bob, settle.ID, v.Options[0].ID); err != nil {
			t.Fatal(err)
		}
		carolBefore := balance(t, s, carol)
		if err := s.VoidWager(ctx, bob, void.ID); err != nil {
			t.Fatal(err)
		}
		if got := balance(t, s, carol); got != carolBefore+10 {
			t.Fatalf("作废应该退给 carol 10：%d → %d", carolBefore, got)
		}
		if got := get(); got != before {
			t.Fatalf("开奖、作废：%+v → %+v", before, got)
		}
		clock = clock.AddDate(0, 0, forum.SalvageSunkDays+1)
		if got, err := s.TodaySalvage(ctx); err != nil || got == nil || got.Thread.ID != th.ID {
			t.Fatalf("注销了的人留下的好帖子照样能捞：%+v %v", got, err)
		}
		if got := get(); got != before {
			t.Fatalf("沉星：%+v → %+v", before, got)
		}
	})
}
