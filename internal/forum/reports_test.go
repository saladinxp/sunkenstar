package forum_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func TestReports(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")
		th, err := s.CreateThread(ctx, alice, b.ID, "一个主题", "楼主")
		if err != nil {
			t.Fatal(err)
		}
		r1, err := s.Reply(ctx, bob, th.ID, "买买买", 0)
		if err != nil {
			t.Fatal(err)
		}
		r2, err := s.Reply(ctx, bob, th.ID, "又来了", 0)
		if err != nil {
			t.Fatal(err)
		}

		// 举报一次；同一个人再举报同一层楼，不新建。
		rep, err := s.Report(ctx, alice, r1.ID, report.ReasonSpam, "  广告   链接 ")
		if err != nil {
			t.Fatal(err)
		}
		if rep.Note != "广告 链接" || rep.Status != report.StatusOpen {
			t.Fatalf("report = %+v", rep)
		}
		again, err := s.Report(ctx, alice, r1.ID, report.ReasonAbuse, "")
		if err != nil || again.ID != rep.ID {
			t.Fatalf("duplicate report: %v, %v", again, err)
		}

		// 不能举报自己的；理由不对、"其他"没写说明都不行。
		_, err = s.Report(ctx, bob, r1.ID, report.ReasonSpam, "")
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.Report(ctx, carol, r1.ID, report.Reason("nope"), "")
		formErr(t, err, "reason", "err.report_reason")
		_, err = s.Report(ctx, carol, r1.ID, report.ReasonOther, "   ")
		formErr(t, err, "note", "err.report_note")

		if _, err := s.Report(ctx, carol, r1.ID, report.ReasonAbuse, "骂人"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Report(ctx, carol, r2.ID, report.ReasonSpam, ""); err != nil {
			t.Fatal(err)
		}

		// 队列按楼层分组，最近被举报的在前。
		if n, err := s.OpenReportCount(ctx, admin); err != nil || n != 2 {
			t.Fatalf("open count = %d, %v", n, err)
		}
		groups, err := s.OpenReports(ctx, admin, 50)
		if err != nil {
			t.Fatal(err)
		}
		if len(groups) != 2 || groups[0].Post.ID != r2.ID || groups[1].Post.ID != r1.ID {
			t.Fatalf("groups = %+v", groups)
		}
		g := groups[1]
		if len(g.Reports) != 2 || g.Post.Edges.Author.Username != "bob" || g.Post.Edges.Thread.Title != "一个主题" ||
			g.Reports[0].Edges.Reporter.Username != "carol" {
			t.Fatalf("group = %+v", g)
		}
		if rc := g.Reasons(); len(rc) != 2 || rc[0].Reason != report.ReasonSpam || rc[1] != (forum.ReasonCount{Reason: report.ReasonAbuse, Count: 1}) {
			t.Fatalf("reasons = %+v", rc)
		}
		mine, err := s.ReportedBy(ctx, alice.ID, []int{r1.ID, r2.ID})
		if err != nil || !mine[r1.ID] || mine[r2.ID] {
			t.Fatalf("reported by alice = %v, %v", mine, err)
		}

		// 忽略：只有版主能做，写管理日志。
		_, err = s.DismissReports(ctx, alice, r2.ID)
		wantErr(t, err, forum.ErrForbidden)
		if n, err := s.DismissReports(ctx, admin, r2.ID); err != nil || n != 1 {
			t.Fatalf("dismiss = %d, %v", n, err)
		}
		if l := logs(t, s)[0]; l.Action != modlog.ActionReportDismiss || l.Detail != "1" || *l.Floor != r2.Floor || *l.TargetUserID != bob.ID {
			t.Fatalf("log = %+v", l)
		}

		// 删除楼层：它的举报一起标成已处理。已删除的楼层不能再举报。
		if _, _, err := s.DeletePost(ctx, admin, r1.ID, "广告"); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.OpenReportCount(ctx, admin); n != 0 {
			t.Fatalf("open count after delete = %d", n)
		}
		done, err := s.DB().Report.Query().Where(report.PostID(r1.ID)).All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range done {
			if r.Status != report.StatusResolved || r.HandledBy == nil || *r.HandledBy != admin.ID || r.HandledAt == nil {
				t.Fatalf("report after delete = %+v", r)
			}
		}
		_, err = s.Report(ctx, carol, r1.ID, report.ReasonSpam, "")
		wantErr(t, err, forum.ErrNotFound)

		// 删除整个主题：主题里所有楼层的举报都处理掉。
		th2, err := s.CreateThread(ctx, bob, b.ID, "广告主题", "广告正文")
		if err != nil {
			t.Fatal(err)
		}
		r3, err := s.Reply(ctx, bob, th2.ID, "顶", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Report(ctx, alice, firstPostID(t, s, th2), report.ReasonSpam, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Report(ctx, alice, r3.ID, report.ReasonSpam, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteThread(ctx, admin, th2.ID, ""); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.OpenReportCount(ctx, admin); n != 0 {
			t.Fatalf("open count after thread delete = %d", n)
		}
	})
}

func TestRestrict(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		base := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		clock := base
		s.Now = func() time.Time { return clock }

		admin, b := setup(t, s)
		mod := register(t, s, "mod")
		mod2 := register(t, s, "mod2")
		for _, u := range []*ent.User{mod, mod2} {
			if _, err := s.SetRole(ctx, admin, u.ID, user.RoleModerator); err != nil {
				t.Fatal(err)
			}
		}
		mod, _ = s.UserByName(ctx, "mod")
		mod2, _ = s.UserByName(ctx, "mod2")
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")

		// 谁能处罚谁。
		for _, c := range []struct {
			actor, target *ent.User
			ok            bool
		}{
			{mod, alice, true}, {mod, mod2, false}, {mod, admin, false}, {mod, mod, false},
			{admin, mod, true}, {admin, alice, true}, {alice, bob, false}, {nil, bob, false},
		} {
			if got := forum.CanRestrict(c.actor, c.target); got != c.ok {
				t.Errorf("CanRestrict(%v, %v) = %v", c.actor, c.target, got)
			}
		}
		_, _, err := s.Restrict(ctx, mod, admin.ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "forever"})
		wantErr(t, err, forum.ErrForbidden)
		_, _, err = s.Restrict(ctx, mod, mod2.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d"})
		wantErr(t, err, forum.ErrForbidden)
		_, _, err = s.Restrict(ctx, mod, alice.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "2h"})
		formErr(t, err, "duration", "err.forbidden")

		th, err := s.CreateThread(ctx, alice, b.ID, "alice 的主题", "内容")
		if err != nil {
			t.Fatal(err)
		}
		mine, err := s.Reply(ctx, alice, th.ID, "自己的回复", 0)
		if err != nil {
			t.Fatal(err)
		}

		// 禁言一天：不能发帖、回帖、编辑、回应、举报；能登录，能删自己的帖子。
		alice, n, err := s.Restrict(ctx, mod, alice.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d", Reason: " 刷屏 ", Purge: false})
		if err != nil || n != 0 {
			t.Fatalf("mute: %d, %v", n, err)
		}
		if r := s.Restriction(alice); r == nil || r.Ban() || !r.Until.Equal(base.Add(24*time.Hour)) || r.Reason != "刷屏" || *r.By != mod.ID {
			t.Fatalf("restriction = %+v", r)
		}
		if l := logs(t, s)[0]; l.Action != modlog.ActionUserMute || l.Detail != "1d · 刷屏" || l.Subject != "alice" {
			t.Fatalf("log = %+v", l)
		}
		_, err = s.CreateThread(ctx, alice, b.ID, "又一个主题", "内容")
		wantErr(t, err, forum.ErrMuted)
		_, err = s.Reply(ctx, alice, th.ID, "回复", 0)
		wantErr(t, err, forum.ErrMuted)
		_, err = s.EditPost(ctx, alice, mine.ID, "", "改一下")
		wantErr(t, err, forum.ErrMuted)
		_, err = s.ToggleReaction(ctx, alice, mine.ID, "👍")
		wantErr(t, err, forum.ErrMuted)
		_, err = s.Report(ctx, alice, mine.ID, report.ReasonSpam, "")
		wantErr(t, err, forum.ErrMuted)
		if _, err := s.Authenticate(ctx, "alice", "password123"); err != nil {
			t.Fatalf("muted user should log in: %v", err)
		}
		if _, _, err := s.DeletePost(ctx, alice, mine.ID, ""); err != nil {
			t.Fatalf("muted user should delete own post: %v", err)
		}

		// 到期自动解除。
		clock = base.Add(25 * time.Hour)
		if s.Restriction(alice) != nil {
			t.Fatal("mute should expire")
		}
		if _, err := s.Reply(ctx, alice, th.ID, "我回来了", 0); err != nil {
			t.Fatal(err)
		}

		// 封禁 + 删除最近 24 小时的帖子：旧帖子留着，新主题整个删掉，新回复删掉。
		old, err := s.Reply(ctx, bob, th.ID, "很早以前的回复", 0)
		if err != nil {
			t.Fatal(err)
		}
		clock = base.Add(60 * time.Hour)
		spam, err := s.CreateThread(ctx, bob, b.ID, "广告", "广告正文")
		if err != nil {
			t.Fatal(err)
		}
		fresh, err := s.Reply(ctx, bob, th.ID, "新的广告", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Report(ctx, alice, fresh.ID, report.ReasonSpam, ""); err != nil {
			t.Fatal(err)
		}
		token, _, err := s.CreateSession(ctx, bob.ID, "", "")
		if err != nil {
			t.Fatal(err)
		}
		before, _ := s.DB().Board.Get(ctx, b.ID)
		bob, n, err = s.Restrict(ctx, mod, bob.ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "forever", Reason: "广告机", Purge: true})
		if err != nil || n != 2 {
			t.Fatalf("ban: %d, %v", n, err)
		}
		if r := s.Restriction(bob); !r.Ban() || r.Until != nil {
			t.Fatalf("restriction = %+v", r)
		}
		if got, _ := s.Thread(ctx, spam.ID); got.DeletedAt == nil {
			t.Fatal("spam thread should be deleted")
		}
		if after, _ := s.DB().Board.Get(ctx, b.ID); after.ThreadCount != before.ThreadCount-1 {
			t.Fatalf("thread count %d → %d", before.ThreadCount, after.ThreadCount)
		}
		if p, _, _ := s.PostWithThread(ctx, fresh.ID); p.DeletedAt == nil || *p.DeletedBy != mod.ID {
			t.Fatalf("fresh post = %+v", p)
		}
		if p, _, _ := s.PostWithThread(ctx, old.ID); p.DeletedAt != nil {
			t.Fatal("old post should stay")
		}
		if c, _ := s.OpenReportCount(ctx, admin); c != 0 {
			t.Fatalf("reports on purged post should be resolved, open = %d", c)
		}
		l := logs(t, s)
		if l[0].Action != modlog.ActionUserPurge || l[0].Detail != "2" || l[1].Action != modlog.ActionUserBan || l[1].Detail != "forever · 广告机" {
			t.Fatalf("logs = %+v, %+v", l[0], l[1])
		}

		// 被封禁：会话失效，登录时告诉对方原因。
		if u, err := s.UserBySession(ctx, token); err != nil || u != nil {
			t.Fatalf("banned session = %v, %v", u, err)
		}
		_, err = s.Authenticate(ctx, "bob", "password123")
		var be *forum.BannedError
		if !errors.As(err, &be) || be.Until != nil || be.Reason != "广告机" {
			t.Fatalf("banned login = %v", err)
		}
		// 密码不对时不透露封禁。
		_, err = s.Authenticate(ctx, "bob", "wrong-password")
		formErr(t, err, "login", "err.login_failed")

		// 封禁名单里只有还在生效的。
		list, err := s.Restricted(ctx)
		if err != nil || len(list) != 1 || list[0].ID != bob.ID {
			t.Fatalf("restricted = %v, %v", list, err)
		}

		// 解除：写日志，能登录了。已经没有处罚时什么也不做。
		if _, err := s.Unrestrict(ctx, mod, bob.ID); err != nil {
			t.Fatal(err)
		}
		if l := logs(t, s)[0]; l.Action != modlog.ActionUserUnban || l.Detail != "ban" {
			t.Fatalf("log = %+v", l)
		}
		if _, err := s.Authenticate(ctx, "bob", "password123"); err != nil {
			t.Fatal(err)
		}
		count := len(logs(t, s))
		if _, err := s.Unrestrict(ctx, mod, bob.ID); err != nil || len(logs(t, s)) != count {
			t.Fatalf("second unrestrict: %v", err)
		}
		_, err = s.Unrestrict(ctx, mod, admin.ID)
		wantErr(t, err, forum.ErrForbidden)
	})
}

// TestReportPage：举报堆得再多也能翻到最早的；处理完一页以后页数变少，给最后一页。
func TestReportPage(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob, carol := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")
		if gs, page, total, err := s.ReportPage(ctx, admin, 3, 2); err != nil || len(gs) != 0 || page != 1 || total != 0 {
			t.Fatalf("空的队列 = %v 第 %d 页 共 %d，%v", gs, page, total, err)
		}
		th, err := s.CreateThread(ctx, alice, b.ID, "一个主题", "楼主")
		if err != nil {
			t.Fatal(err)
		}
		var ids []int
		for range 5 {
			p, err := s.Reply(ctx, bob, th.ID, "买买买", 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Report(ctx, alice, p.ID, report.ReasonSpam, ""); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, p.ID)
		}
		// 最早那层又被别人举报了一次：排到最前面，两条举报都在，不会在后面再出现。
		if _, err := s.Report(ctx, carol, ids[0], report.ReasonAbuse, ""); err != nil {
			t.Fatal(err)
		}
		check := func(page, wantPage, wantTotal int, want ...int) []forum.ReportGroup {
			t.Helper()
			gs, got, total, err := s.ReportPage(ctx, admin, page, 2)
			if err != nil || got != wantPage || total != wantTotal || len(gs) != len(want) {
				t.Fatalf("第 %d 页：%d 层，第 %d 页，共 %d，%v", page, len(gs), got, total, err)
			}
			for i, g := range gs {
				if g.Post.ID != want[i] || g.Post.Edges.Author == nil || g.Post.Edges.Thread.Edges.Board == nil {
					t.Fatalf("第 %d 页第 %d 个是 %d，应该是 %d", page, i, g.Post.ID, want[i])
				}
			}
			return gs
		}
		if gs := check(1, 1, 5, ids[0], ids[4]); len(gs[0].Reports) != 2 || gs[0].Reports[0].Edges.Reporter.Username != "carol" || len(gs[1].Reports) != 1 {
			t.Fatalf("举报 = %+v", gs)
		}
		check(2, 2, 5, ids[3], ids[2])
		check(3, 3, 5, ids[1])
		check(0, 1, 5, ids[0], ids[4])
		check(99, 3, 5, ids[1])

		// 忽略一条、删掉一条，都不再列出来；原来的第 3 页没有了，给第 2 页。
		if _, err := s.DismissReports(ctx, admin, ids[1]); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.DeletePost(ctx, admin, ids[4], "广告"); err != nil {
			t.Fatal(err)
		}
		check(1, 1, 3, ids[0], ids[3])
		check(3, 2, 3, ids[2])
		if _, _, _, err := s.ReportPage(ctx, alice, 1, 2); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通会员看队列：%v", err)
		}
	})
}
