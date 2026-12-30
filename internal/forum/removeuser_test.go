package forum_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/changelog"
	"sunkenstar/internal/ent/migrate"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// userColumns 是所有引用用户的列，"表.列"。
func userColumns() []string {
	var out []string
	for _, t := range migrate.Tables {
		for _, fk := range t.ForeignKeys {
			if fk.RefTable.Name == user.Table {
				out = append(out, t.Name+"."+fk.Columns[0].Name)
			}
		}
	}
	return out
}

// 没发过东西的账号整个删掉：自己名下的都没了，名字和邮箱空出来，记进日志。
func TestRemoveUser(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		db := s.DB()
		th, err := s.CreateThread(ctx, bob, b.ID, "bob 的主题", "大家好")
		if err != nil {
			t.Fatal(err)
		}

		// 看得见、摸得着但没发过东西：登录、收藏、关注、签到、草稿、通知、传过没用的图和附件、还在等审核的帖子。
		now := time.Now()
		if _, _, err := s.CreateSession(ctx, alice.ID, "203.0.113.1", "UA"); err != nil {
			t.Fatal(err)
		}
		sess := db.Session.Query().Where(session.UserID(alice.ID)).OnlyX(ctx)
		db.PushSub.Create().SetUserID(alice.ID).SetSessionID(sess.ID).SetEndpoint("https://push.example/1").SetKey([]byte("k")).SetAuth([]byte("a")).SaveX(ctx)
		if _, err := s.SetBookmark(ctx, alice, th.ID, true); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(s.SetFollow(ctx, alice, bob, true), s.SetFollow(ctx, bob, alice, true)); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Checkin(ctx, alice); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddPasskey(ctx, alice, "cred", "手机", []byte("{}")); err != nil {
			t.Fatal(err)
		}
		if err := s.LinkIdentity(ctx, alice, forum.Identity{Provider: "github", Subject: "77", Login: "a"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RecordUpload(ctx, alice, forum.UploadInfo{Key: "2026/12/a.png", Hash: "a", URL: "/uploads/2026/12/a.png"}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RecordFile(ctx, alice, "2026/12/f.zip", "f.zip", 3); err != nil {
			t.Fatal(err)
		}
		db.HeldPost.Create().SetKind("thread").SetAuthorID(alice.ID).SetBoardID(b.ID).SetTitle("广告").SetBody("加微信").SetReason("words").SetCreatedAt(now).SaveX(ctx)
		logged := db.ChangeLog.Query().Where(changelog.OpEQ(changelog.OpDelete)).CountX(ctx)

		if why, err := s.Removable(ctx, admin, alice); err != nil || why != forum.RemoveOK {
			t.Fatalf("应当能删：%q %v", why, err)
		}
		got, err := s.RemoveUsers(ctx, admin, []int{alice.ID, bob.ID, 99999, alice.ID})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Names, []string{"alice"}) || got.Skipped != 2 || !slices.Equal(got.Files, []string{"2026/12/f.zip"}) {
			t.Fatalf("删掉 alice，跳过 bob 和不存在的：%+v", got)
		}
		if _, err := db.User.Get(ctx, alice.ID); !ent.IsNotFound(err) {
			t.Fatalf("那一行还在：%v", err)
		}
		for _, c := range userColumns() {
			table, col, _ := strings.Cut(c, ".")
			rows, err := db.QueryContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE "+col+" = "+itoaT(alice.ID))
			if err != nil {
				t.Fatal(err)
			}
			var n int
			for rows.Next() {
				_ = rows.Scan(&n)
			}
			rows.Close()
			if n != 0 {
				t.Errorf("%s 里还有 %d 条", c, n)
			}
		}
		// 搬家靠变更日志：用户、会话、推送、收藏、两个方向的关注、签到……一样一样都记了。
		if n := db.ChangeLog.Query().Where(changelog.OpEQ(changelog.OpDelete)).CountX(ctx) - logged; n < 12 {
			t.Errorf("变更日志只多了 %d 条", n)
		}
		l := logs(t, s)[0]
		if l.Action != modlog.ActionUserDelete || l.Subject != "alice" || *l.TargetUserID != alice.ID || l.ActorID != admin.ID {
			t.Errorf("日志不对：%+v", l)
		}
		if again := register(t, s, "alice"); again.ID == alice.ID {
			t.Error("编号不能再用一次，旧日志会认错人")
		}
		if db.User.GetX(ctx, bob.ID).Username != "bob" {
			t.Error("bob 不该动")
		}
	})
}

// 发过东西的删不了，发过哪一种都一样，删掉了的也算；筛"没发过东西的"和它说的一样。
func TestRemoveUserKeepsPosters(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		db, now := s.DB(), time.Now()
		th, err := s.CreateThread(ctx, admin, b.ID, "主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.Reply(ctx, admin, th.ID, "二楼", 0)
		if err != nil {
			t.Fatal(err)
		}
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		batch := db.TopupBatch.Create().SetAmount(5).SetCount(1).SetCreatedBy(admin.ID).SaveX(ctx)
		do := map[string]struct {
			why forum.RemoveWhy
			do  func(u *ent.User)
		}{
			"删掉的主题": {forum.RemovePosts, func(u *ent.User) {
				x, err := s.CreateThread(ctx, u, b.ID, "一会儿就删", "正文")
				must(err)
				_, err = s.DeleteThread(ctx, u, x.ID, "")
				must(err)
			}},
			"回复":   {forum.RemovePosts, func(u *ent.User) { _, err := s.Reply(ctx, u, th.ID, "回复", 0); must(err) }},
			"评论":   {forum.RemovePosts, func(u *ent.User) { _, err := s.AddComment(ctx, u, p.ID, "评论", 0); must(err) }},
			"发过私信": {forum.RemoveChats, func(u *ent.User) { _, _, err := s.SendMessage(ctx, u, admin, "在吗"); must(err) }},
			"收到私信": {forum.RemoveChats, func(u *ent.User) { _, _, err := s.SendMessage(ctx, admin, u, "你好"); must(err) }},
			"表情":   {forum.RemoveActs, func(u *ent.User) { _, err := s.ToggleReaction(ctx, u, p.ID, "👍"); must(err) }},
			"举报":   {forum.RemoveActs, func(u *ent.User) { _, err := s.Report(ctx, u, p.ID, report.ReasonSpam, ""); must(err) }},
			"充值": {forum.RemovePaid, func(u *ent.User) {
				db.TopupCode.Create().SetBatchID(batch.ID).SetCode("A" + u.Username).SetUsedBy(u.ID).SetUsedAt(now).SaveX(ctx)
			}},
			"换过东西": {forum.RemovePaid, func(u *ent.User) {
				db.ShopOrder.Create().SetUserID(u.ID).SetKey("k").SetKind("manual").SetName("贴纸").SetPrice(0).SaveX(ctx)
			}},
			"做过管理":    {forum.RemoveStaff, func(u *ent.User) { db.ModLog.Create().SetActorID(u.ID).SetAction(modlog.ActionPostDelete).SaveX(ctx) }},
			"生成邀请码":   {forum.RemoveStaff, func(u *ent.User) { db.Invite.Create().SetCode("inv" + u.Username).SetCreatedBy(u.ID).SaveX(ctx) }},
			"机器人":     {forum.RemoveBot, func(u *ent.User) { db.User.UpdateOne(u).SetBot(true).ExecX(ctx) }},
			"管理员":     {forum.RemoveAdmin, func(u *ent.User) { db.User.UpdateOne(u).SetRole(user.RoleAdmin).ExecX(ctx) }},
			"注销了的":    {forum.RemoveGone, func(u *ent.User) { must(s.DeleteAccount(ctx, u, u.Username, "password123")) }},
			"什么都没做":   {forum.RemoveOK, func(*ent.User) {}},
			"没干过活的版主": {forum.RemoveOK, func(u *ent.User) { db.User.UpdateOne(u).SetRole(user.RoleModerator).ExecX(ctx) }},
		}
		want, i := map[int]forum.RemoveWhy{admin.ID: forum.RemoveSelf}, 0
		names := map[int]string{admin.ID: "自己"}
		ids := []int{admin.ID}
		for name, c := range do {
			i++
			u := register(t, s, "user"+itoaT(i))
			c.do(u)
			want[u.ID], names[u.ID] = c.why, name
			ids = append(ids, u.ID)
		}

		rows, err := s.RemoveList(ctx, admin, slices.Clone(ids))
		must(err)
		if len(rows) != len(ids) {
			t.Fatalf("名单里 %d 个，应当 %d 个", len(rows), len(ids))
		}
		for _, r := range rows {
			if r.Why != want[r.User.ID] {
				t.Errorf("%s：%q，应当是 %q", names[r.User.ID], r.Why, want[r.User.ID])
			}
			why, err := s.Removable(ctx, admin, r.User)
			if must(err); why != r.Why {
				t.Errorf("%s：一个一个问是 %q", names[r.User.ID], why)
			}
		}
		for _, kind := range forum.UserKinds {
			us, _, err := s.FindUsers(ctx, admin, forum.UserFilter{Kind: kind, Page: 1})
			must(err)
			for _, r := range us {
				if r.Why != want[r.User.ID] {
					t.Errorf("列表 %s 里 %s：%q", kind, names[r.User.ID], r.Why)
				}
				if kind == "empty" && r.Why != forum.RemoveOK {
					t.Errorf("没发过东西的里面有 %s", names[r.User.ID])
				}
			}
			n, err := s.UserCounts(ctx, admin)
			if must(err); n[kind] != len(us) {
				t.Errorf("%s 数出来 %d 个，列出来 %d 个", kind, n[kind], len(us))
			}
			if kind == "empty" && len(us) != 2 {
				t.Errorf("没发过东西的应当有 2 个，有 %d 个", len(us))
			}
		}

		// 版主、普通成员删不了；管理员降了级，手上的旧身份也不管用。
		mod := db.User.UpdateOne(register(t, s, "mod")).SetRole(user.RoleModerator).SaveX(ctx)
		for _, who := range []*ent.User{nil, mod} {
			_, err := s.RemoveUsers(ctx, who, ids)
			wantErr(t, err, forum.ErrForbidden)
			_, err = s.RemoveList(ctx, who, ids)
			wantErr(t, err, forum.ErrForbidden)
			_, err = s.UserCounts(ctx, who)
			wantErr(t, err, forum.ErrForbidden)
		}
		was := *mod
		was.Role = user.RoleAdmin
		if got, err := s.RemoveUsers(ctx, &was, ids); err != nil || len(got.Names) != 0 {
			t.Errorf("降了级的删掉了 %v %v", got.Names, err)
		}

		before := db.User.Query().CountX(ctx)
		got, err := s.RemoveUsers(ctx, admin, ids)
		if must(err); len(got.Names) != 2 || got.Skipped != len(ids)-2 {
			t.Errorf("应当删 2 个跳过 %d 个：%+v", len(ids)-2, got)
		}
		if n := db.User.Query().CountX(ctx); n != before-2 {
			t.Errorf("用户从 %d 变成 %d", before, n)
		}
	})
}

// 以后加了引用用户的表，要想一想删账号时怎么办：算不算发过东西（removeuser.go 的 traces），
// 还是跟着删（account.go 的 clearAccount、removeuser.go）。想好了加进这里。
func TestRemoveUserKnowsTables(t *testing.T) {
	known := strings.Fields(`
		threads.author_id threads.last_poster_id posts.author_id comments.author_id comments.reply_to_user_id
		conversations.user_a conversations.user_b messages.sender_id shop_orders.user_id app_coins.user_id app_vips.user_id
		reactions.user_id poll_votes.user_id wager_bets.user_id tips.from_id tips.to_id reports.reporter_id
		mod_logs.actor_id draws.user_id draw_winners.user_id invites.created_by apps.user_id apps.poster_id
		sessions.user_id push_subs.user_id user_tokens.user_id api_tokens.user_id api_tokens.poster_id passkeys.user_id two_factors.user_id identities.user_id
		bookmarks.user_id thread_watches.user_id thread_reads.user_id drafts.user_id follows.follower_id follows.followee_id blocks.user_id blocks.blocked_id
		notifications.user_id notifications.actor_id checkins.user_id exp_logs.user_id coin_logs.user_id user_badges.user_id user_frames.user_id
		held_posts.author_id mail_notes.user_id digests.user_id app_notes.user_id app_grants.user_id app_cards.user_id app_hides.user_id
		anon_alias.user_id attachments.user_id uploads.user_id old_names.user_id site_note_tos.user_id
		mod_notes.user_id footprints.user_id same_pairs.user_a same_pairs.user_b same_checks.user_id`)
	for _, c := range userColumns() {
		if !slices.Contains(known, c) {
			t.Errorf("%s 引用了用户：删账号时怎么办？", c)
		}
	}
}
