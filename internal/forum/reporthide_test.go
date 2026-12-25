package forum_test

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ai"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// rhEnv 是测"多人举报"用的一站：AI 没接，n 个注册了很久的会员 u1、u2……，够 3 个人举报就藏。
type rhEnv struct {
	*aiEnv
	author *ent.User
	us     []*ent.User
}

func newRHEnv(t *testing.T, s *forum.Service, n int) *rhEnv {
	t.Helper()
	e := &rhEnv{aiEnv: newAIEnv(t, s)}
	s.AIOn.Store(false)
	e.author = register(t, s, "author")
	for i := range n {
		e.us = append(e.us, register(t, s, "u"+strconv.Itoa(i+1)))
	}
	e.old(append([]*ent.User{e.author}, e.us...)...)
	e.set(3, 3)
	return e
}

// old 让这些人都是很久以前注册的。注册时间改不了，用 SQL。
func (e *rhEnv) old(us ...*ent.User) {
	e.t.Helper()
	for _, u := range us {
		e.regAt(u, e.clock.AddDate(0, 0, -100))
	}
}

func (e *rhEnv) regAt(u *ent.User, at time.Time) {
	e.t.Helper()
	q := "UPDATE users SET created_at = $1 WHERE id = $2"
	if _, err := e.s.DB().ExecContext(e.ctx, q, at, u.ID); err != nil {
		e.t.Fatal(err)
	}
}

func (e *rhEnv) set(people, days int) {
	e.t.Helper()
	e.must(e.s.SetReportHide(e.ctx, e.admin, forum.ReportHide{People: people, Days: days}))
}

func (e *rhEnv) report(postID int, us ...*ent.User) {
	e.t.Helper()
	for _, u := range us {
		if _, err := e.s.Report(e.ctx, reload(e.t, e.s, u), postID, report.ReasonSpam, ""); err != nil {
			e.t.Fatalf("%s 举报：%v", u.Username, err)
		}
	}
}

func (e *rhEnv) hidden(postID int, want bool, what string) {
	e.t.Helper()
	p, err := e.s.DB().Post.Query().Where(post.ID(postID)).WithThread().Only(e.ctx)
	e.must(err)
	on, err := e.s.IsHidden(e.ctx, postID)
	if err != nil || forum.Hidden(p.Edges.Thread, p) != want || on != want {
		e.t.Fatalf("%s：藏起来 = %v / %v，想要 %v（%v）", what, forum.Hidden(p.Edges.Thread, p), on, want, err)
	}
}

// TestReportHideSettings 测设置：默认不藏、只有管理员能改、填得不对、存进去读出来一样、改回默认不占一行。
func TestReportHideSettings(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newAIEnv(t, s)
		alice := register(t, s, "alice")
		if h, err := s.ReportHide(e.ctx); err != nil || h != forum.ReportHideDefault || h.People != 0 {
			t.Fatalf("默认 %+v %v", h, err)
		}
		wantErr(t, s.SetReportHide(e.ctx, alice, forum.ReportHide{People: 3}), forum.ErrForbidden)
		wantErr(t, s.SetReportHide(e.ctx, nil, forum.ReportHide{People: 3}), forum.ErrForbidden)
		for _, n := range []int{-1, 1, 101} {
			formErr(t, s.SetReportHide(e.ctx, e.admin, forum.ReportHide{People: n}), "people", "err.rephide_people")
		}
		for _, n := range []int{-1, 366} {
			formErr(t, s.SetReportHide(e.ctx, e.admin, forum.ReportHide{People: 3, Days: n}), "days", "err.review_days")
		}
		want := forum.ReportHide{People: 5, Days: 0}
		e.must(s.SetReportHide(e.ctx, e.admin, want))
		if h, err := s.ReportHide(e.ctx); err != nil || h != want {
			t.Fatalf("存下的 %+v %v", h, err)
		}
		n, _ := s.DB().Setting.Query().Count(e.ctx)
		e.must(s.SetReportHide(e.ctx, e.admin, forum.ReportHideDefault))
		if m, _ := s.DB().Setting.Query().Count(e.ctx); m != n-1 {
			t.Fatalf("改回默认应该少一行：%d → %d", n, m)
		}
	})
}

// TestReportHide 测人数够了就藏：关着不藏、同一个人不重复算；藏了以后主题数和经验、版主看到的、作者看到的；
// 放回去以后再有人举报也不藏，作者改了又重新算；确认删除。
func TestReportHide(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newRHEnv(t, s, 8)
		count := func() int { b, _ := s.DB().Board.Get(e.ctx, e.b.ID); return b.ThreadCount }
		exp := func() int { return reload(t, s, e.author).Exp }
		check := func(waiting, hidden, removed int) {
			t.Helper()
			w, h, r, err := s.HiddenCounts(e.ctx, e.author)
			if err != nil || w != waiting || h != hidden || r != removed {
				t.Fatalf("作者那边 等着 %d 刚藏 %d 刚删 %d，想要 %d %d %d（%v）", w, h, r, waiting, hidden, removed, err)
			}
		}

		// 关着：再多人举报也只进队列。
		e.set(0, 3)
		th0 := e.thread(e.author, "没打开的时候")
		e.report(firstPostID(t, s, th0), e.us[:5]...)
		e.hidden(firstPostID(t, s, th0), false, "关着")
		e.set(3, 3)

		th := e.thread(e.author, "低价出号")
		first := firstPostID(t, s, th)
		had, cnt := exp(), count()
		e.report(first, e.us[0], e.us[1], e.us[1], e.us[0])
		e.hidden(first, false, "两个人，各点了两次")
		e.report(first, e.us[2])
		e.hidden(first, true, "三个人")
		got, _ := s.DB().Thread.Get(e.ctx, th.ID)
		if got.DeletedBy != nil || count() != cnt-1 || exp() >= had {
			t.Fatalf("藏起来以后 %+v，主题数 %d，经验 %d → %d", got, count(), had, exp())
		}
		_, err := s.ThreadFor(e.ctx, th.ID, e.us[3])
		wantErr(t, err, forum.ErrNotFound)
		_, err = s.Report(e.ctx, e.us[3], first, report.ReasonSpam, "")
		wantErr(t, err, forum.ErrNotFound)
		gs := e.reports(e.admin)
		if len(gs) != 2 || !gs[0].Hidden() || len(gs[0].Reports) != 3 {
			t.Fatalf("举报队列 %+v", gs)
		}
		if h, err := s.HiddenIn(e.ctx, got); err != nil || h[1] != (forum.HiddenCheck{PostID: first, Reports: 3}) {
			t.Fatalf("版主看到的 %+v %v", h, err)
		}
		check(1, 1, 0)
		mine, err := s.HiddenBy(e.ctx, e.author)
		if err != nil || len(mine) != 1 || mine[0].HiddenBy != aicheck.HiddenByReports || mine[0].Edges.Post.Edges.Thread.Title != "低价出号" {
			t.Fatalf("我的待审核 %+v %v", mine, err)
		}
		e.must(s.MarkHiddenSeen(e.ctx, e.author))
		check(1, 0, 0)

		// 放回去（在帖子页点恢复）：举报都算处理了，告诉作者；以后再有人举报也不藏。
		_, err = s.RestoreThread(e.ctx, e.admin, th.ID)
		e.must(err)
		e.hidden(first, false, "放回去")
		if count() != cnt || exp() != had || e.status(first) != aicheck.StatusRestored || len(e.reports(e.admin)) != 1 {
			t.Fatalf("放回去以后 主题数 %d，经验 %d，%s，队列 %d", count(), exp(), e.status(first), len(e.reports(e.admin)))
		}
		if n, _ := s.DB().Notification.Query().Where(notification.UserID(e.author.ID), notification.KindEQ(notification.KindApproved), notification.PostID(first)).Count(e.ctx); n != 1 {
			t.Fatalf("应该告诉作者，通知 %d 条", n)
		}
		check(0, 0, 0)
		e.clock = e.clock.Add(time.Hour)
		e.report(first, e.us[:6]...)
		e.hidden(first, false, "版主看过没问题的")
		if n, err := s.DismissReports(e.ctx, e.admin, first); err != nil || n != 6 {
			t.Fatalf("忽略 %d %v", n, err)
		}

		// 作者后来改了内容：重新算。
		e.clock = e.clock.Add(time.Hour)
		_, err = s.EditPost(e.ctx, reload(t, s, e.author), first, "低价出号", "改成了别的东西，加我")
		e.must(err)
		e.report(first, e.us[0], e.us[1])
		e.hidden(first, false, "改了以后才两个人")
		e.report(first, e.us[2])
		e.hidden(first, true, "改了以后又有三个人")
		check(1, 1, 0)

		// 确认删除。
		if _, err := s.DeleteThread(e.ctx, e.admin, th.ID, "广告"); err != nil || e.status(first) != aicheck.StatusRemoved {
			t.Fatalf("确认删除 %v %s", err, e.status(first))
		}
		if e.logs(modlog.ActionThreadDelete) != 1 || len(e.reports(e.admin)) != 1 {
			t.Fatal("日志里有一条删除，举报处理完")
		}
		check(0, 0, 1)

		// 回帖：主题还在。版主在队列里忽略就是放回去。
		th2 := e.thread(e.us[7], "闲聊")
		p := e.reply(e.author, th2, "代开发票")
		e.must(s.DB().User.UpdateOneID(e.us[7].ID).SetCoins(5).Exec(e.ctx))
		_, err = s.Tip(e.ctx, e.us[7], p.ID, 1) // 作者已经有一条这层楼的通知，放回去照样要成
		e.must(err)
		e.report(p.ID, e.us[:3]...)
		e.hidden(p.ID, true, "回帖")
		if _, err := s.ThreadFor(e.ctx, th2.ID, e.us[0]); err != nil {
			t.Fatalf("主题还在：%v", err)
		}
		if n, err := s.DismissReports(e.ctx, e.admin, p.ID); err != nil || n != 3 {
			t.Fatalf("放回去 %d %v", n, err)
		}
		e.hidden(p.ID, false, "忽略就是放回去")

		// 统计里没有 AI 的事；太久的记录清掉，还藏着的留着。
		if a, err := s.AIStats(e.ctx); err != nil || a != (forum.AIStats{}) {
			t.Fatalf("AI 统计 %+v %v", a, err)
		}
		p2 := e.reply(e.author, th2, "再来一条")
		e.report(p2.ID, e.us[:3]...)
		e.clock = e.clock.Add(forum.CheckKeep + time.Hour)
		if n, err := s.CleanupChecks(e.ctx); err != nil || n != 2 {
			t.Fatalf("清掉 %d %v", n, err)
		}
		e.hidden(p2.ID, true, "还等着版主看的")
		// 记录清掉了，忽略过的举报还在，照样认得出版主看过。
		e.report(p.ID, e.us[:4]...)
		e.hidden(p.ID, false, "很久以前看过的")
	})
}

// TestReportHideWho 测举报的人怎么算：新注册的、被禁言的、注销的不算；系统自动的举报不算。
func TestReportHideWho(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newRHEnv(t, s, 8)
		th := e.thread(e.us[7], "闲聊")
		e.regAt(e.us[0], e.clock.Add(-2*24*time.Hour))
		p := e.reply(e.author, th, "一条回帖")
		e.report(p.ID, e.us[0], e.us[1], e.us[2])
		e.hidden(p.ID, false, "有一个是刚注册的")
		e.report(p.ID, e.us[3])
		e.hidden(p.ID, true, "够三个了")

		// 举报以后被禁言的不算。
		p = e.reply(e.author, th, "第二条")
		e.report(p.ID, e.us[1], e.us[2])
		_, _, err := s.Restrict(e.ctx, e.admin, e.us[1].ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "7d", Reason: "乱举报"})
		e.must(err)
		e.report(p.ID, e.us[3])
		e.hidden(p.ID, false, "有一个被禁言了")

		// 命中标记词的自动举报不是人。
		if _, err := s.DB().Report.Create().SetPostID(p.ID).SetReason(report.ReasonWords).SetNote("词").Save(e.ctx); err != nil {
			t.Fatal(err)
		}
		e.must(s.DB().User.UpdateOneID(e.us[2].ID).SetDeletedAt(e.clock).Exec(e.ctx))
		e.report(p.ID, e.us[4])
		e.hidden(p.ID, false, "又有一个注销了")
		e.report(p.ID, e.us[5])
		e.hidden(p.ID, true, "三个能算的")

		// 填 0 天就都算。
		e.set(2, 0)
		p = e.reply(e.author, th, "第三条")
		e.regAt(e.us[4], e.clock)
		e.regAt(e.us[5], e.clock)
		e.report(p.ID, e.us[4], e.us[5])
		e.hidden(p.ID, true, "0 天都算")
	})
}

// TestReportHideKept 测不藏的：版主和管理员发的、置顶的、精华的、挂着悬赏的、采纳了的答案；
// 有别人回过的主题，举报的人要比回帖的人多，举报了又回帖的不算回帖的。
func TestReportHideKept(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newRHEnv(t, s, 8)
		three := e.us[:3]
		first := func(th *ent.Thread) int { return firstPostID(t, s, th) }

		p := first(e.thread(e.admin, "站长发的"))
		e.report(p, three...)
		e.hidden(p, false, "管理员发的")
		_, err := s.SetBoardMod(e.ctx, e.admin, e.b.ID, e.us[6], true)
		e.must(err)
		p = first(e.thread(reload(t, s, e.us[6]), "版主发的"))
		e.report(p, three...)
		e.hidden(p, false, "这个版块的版主发的")

		th := e.thread(e.author, "置顶的")
		_, err = s.SetPinned(e.ctx, e.admin, th.ID, true)
		e.must(err)
		e.report(first(th), three...)
		e.hidden(first(th), false, "置顶的")
		th = e.thread(e.author, "精华的")
		e.must(s.DB().Thread.UpdateOneID(th.ID).SetFeaturedAt(e.clock).SetFeaturedBy(e.admin.ID).Exec(e.ctx))
		e.report(first(th), three...)
		e.hidden(first(th), false, "精华的")

		e.must(s.DB().User.UpdateOneID(e.author.ID).SetCoins(100).Exec(e.ctx))
		th, err = s.CreateThreadIn(e.ctx, reload(t, s, e.author), forum.ThreadInput{BoardID: e.b.ID, Title: "求助", Body: "正文", Help: &forum.HelpInput{Bounty: 20}})
		e.must(err)
		e.report(first(th), three...)
		e.hidden(first(th), false, "挂着悬赏的")
		ans := e.reply(e.us[7], th, "答案")
		_, _, err = s.AcceptAnswer(e.ctx, reload(t, s, e.author), ans.ID)
		e.must(err)
		e.report(ans.ID, three...)
		e.hidden(ans.ID, false, "采纳了的答案")

		// 有三个别人回过，其中一个自己也举报了。楼主自己回的不算。
		th = e.thread(e.author, "有人回过的")
		for _, u := range []*ent.User{e.author, e.us[0], e.us[5], e.us[5], e.us[7], e.us[4]} {
			e.reply(u, th, "回一句")
		}
		e.report(first(th), three...)
		e.hidden(first(th), false, "三个人举报，三个别人回过")
		e.report(first(th), e.us[3])
		e.hidden(first(th), true, "四个人举报，三个别人回过")
		if gs := e.reports(e.admin); len(gs) != 7 {
			t.Fatalf("没藏的都在队列里，得到 %d", len(gs))
		}
	})
}

// TestReportHideWithAI 测和 AI 审查一起用：AI 还没看就藏了的，它的回答作废；AI 看过没事的、标出来过的，藏了以后统计还对；
// 作者那边一条帖子只列一次。封禁清理时一起删掉。
func TestReportHideWithAI(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newRHEnv(t, s, 5)
		s.AIOn.Store(true)
		th := e.thread(e.us[4], "闲聊")
		e.answer(ai.OK)

		p1 := e.reply(e.author, th, "AI 觉得没事的")
		_, st := e.answer(ai.OK)
		if st != aicheck.StatusOk {
			t.Fatal(st)
		}
		e.report(p1.ID, e.us[:3]...)
		e.hidden(p1.ID, true, "AI 觉得没事")

		p2 := e.reply(e.author, th, "正在问 AI 的")
		it := e.next()
		e.report(p2.ID, e.us[:3]...)
		if st, err := s.FinishCheck(e.ctx, it, ai.Verdict{Kind: ai.Spam, Reason: "广告", In: 500, Out: 30}); err != nil || st != aicheck.StatusSkipped {
			t.Fatalf("回答应该作废：%s %v", st, err)
		}
		e.hidden(p2.ID, true, "正在问的时候藏了")
		if e.queued() != 0 {
			t.Fatal("藏了的不用再问")
		}

		set := forum.AIDefaults
		set.Act = forum.AIFlag
		e.must(s.SetAISettings(e.ctx, e.admin, set))
		p3 := e.reply(e.author, th, "AI 只提醒的")
		e.answer(ai.Spam)
		e.report(p3.ID, e.us[:3]...)
		e.hidden(p3.ID, true, "AI 标出来过")

		a, err := s.AIStats(e.ctx)
		if err != nil || a != (forum.AIStats{Checked: 4, Caught: 1, Open: 1, In: 2000, Out: 120}) {
			t.Fatalf("统计 %+v %v", a, err)
		}
		if mine, err := s.HiddenBy(e.ctx, e.author); err != nil || len(mine) != 3 {
			t.Fatalf("作者那边 %d %v", len(mine), err)
		}
		_, _, err = s.Restrict(e.ctx, e.admin, e.author.ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "forever", Reason: "广告", Purge: true})
		e.must(err)
		for _, p := range []*ent.Post{p1, p2, p3} {
			if e.status(p.ID) != aicheck.StatusRemoved {
				t.Fatalf("清理以后 %s", e.status(p.ID))
			}
		}
		if len(e.reports(e.admin)) != 0 {
			t.Fatal("清理以后举报都处理完了")
		}
	})
}

// TestReportHideRace 测好几个人同时举报：正好藏一次，不会死锁。
func TestReportHideRace(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newRHEnv(t, s, 8)
		th := e.thread(e.author, "一起举报")
		first := firstPostID(t, s, th)
		b, _ := s.DB().Board.Get(e.ctx, e.b.ID)
		var wg sync.WaitGroup
		errs := make([]error, len(e.us))
		for i, u := range e.us {
			u = reload(t, s, u)
			wg.Go(func() {
				_, errs[i] = s.Report(context.Background(), u, first, report.ReasonSpam, "")
			})
		}
		wg.Wait()
		ok := 0
		for _, err := range errs {
			if err == nil {
				ok++
			} else {
				wantErr(t, err, forum.ErrNotFound)
			}
		}
		if ok != 3 {
			t.Fatalf("藏起来以后就不能再举报了，应该正好 3 条，得到 %d", ok)
		}
		e.hidden(first, true, "同时举报")
		if after, _ := s.DB().Board.Get(e.ctx, e.b.ID); after.ThreadCount != b.ThreadCount-1 {
			t.Fatalf("主题数 %d → %d", b.ThreadCount, after.ThreadCount)
		}
	})
}
