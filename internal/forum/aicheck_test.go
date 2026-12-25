package forum_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ai"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// aiEnv 是测 AI 审查用的一站：接上了 AI，但是不真的去问，回答由测试给。
type aiEnv struct {
	t     *testing.T
	s     *forum.Service
	ctx   context.Context
	clock time.Time
	admin *ent.User
	b     *ent.Board
}

func newAIEnv(t *testing.T, s *forum.Service) *aiEnv {
	t.Helper()
	e := &aiEnv{t: t, s: s, ctx: context.Background(), clock: time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)}
	s.Now = func() time.Time { return e.clock }
	e.admin, e.b = setup(t, s)
	s.AIOn.Store(true)
	return e
}

func (e *aiEnv) thread(u *ent.User, title string) *ent.Thread {
	e.t.Helper()
	t, err := e.s.CreateThread(e.ctx, u, e.b.ID, title, title+"的正文")
	if err != nil {
		e.t.Fatal(err)
	}
	return t
}

func (e *aiEnv) reply(u *ent.User, t *ent.Thread, body string) *ent.Post {
	e.t.Helper()
	p, err := e.s.Reply(e.ctx, u, t.ID, body, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

// next 取排在最前面的一条，没有时返回 nil。
func (e *aiEnv) next() *forum.CheckItem {
	e.t.Helper()
	it, err := e.s.NextCheck(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return it
}

// answer 取一条，按 kind 回答，返回这一条和处理以后的状态。
func (e *aiEnv) answer(kind string) (*forum.CheckItem, aicheck.Status) {
	e.t.Helper()
	it := e.next()
	if it == nil {
		e.t.Fatal("队里应该有要查的")
	}
	st, err := e.s.FinishCheck(e.ctx, it, ai.Verdict{Kind: kind, Reason: "卖东西的", In: 500, Out: 30})
	if err != nil {
		e.t.Fatal(err)
	}
	return it, st
}

func (e *aiEnv) status(postID int) aicheck.Status {
	e.t.Helper()
	c, err := e.s.DB().AICheck.Query().Where(aicheck.PostID(postID)).Only(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return c.Status
}

func (e *aiEnv) queued() int {
	n, err := e.s.DB().AICheck.Query().Where(aicheck.StatusEQ(aicheck.StatusPending)).Count(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *aiEnv) reports(u *ent.User) []forum.ReportGroup {
	e.t.Helper()
	gs, err := e.s.OpenReports(e.ctx, u, 50)
	if err != nil {
		e.t.Fatal(err)
	}
	if n, err := e.s.OpenReportCount(e.ctx, u); err != nil || n != len(gs) {
		e.t.Fatalf("数字 %d 和列出来的 %d 条对不上：%v", n, len(gs), err)
	}
	return gs
}

func (e *aiEnv) logs(a modlog.Action) int {
	n, err := e.s.DB().ModLog.Query().Where(modlog.ActionEQ(a)).Count(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *aiEnv) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

// TestAISettings 测设置：默认值、只有管理员能改、填得不对、存进去读出来一样、改回默认不占一行。
func TestAISettings(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newAIEnv(t, s)
		alice := register(t, s, "alice")
		if a, err := s.AISettings(e.ctx); err != nil || a != forum.AIDefaults {
			t.Fatalf("默认 %+v %v", a, err)
		}
		if err := s.SetAISettings(e.ctx, alice, forum.AIDefaults); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通成员改设置 %v", err)
		}
		mod := func(f func(*forum.AISettings)) forum.AISettings { a := forum.AIDefaults; f(&a); return a }
		for _, c := range []struct {
			in         forum.AISettings
			field, key string
		}{
			{mod(func(a *forum.AISettings) { a.Posts = -1 }), "posts", "err.ai_posts"},
			{mod(func(a *forum.AISettings) { a.Posts = forum.MaxAIPosts + 1 }), "posts", "err.ai_posts"},
			{mod(func(a *forum.AISettings) { a.Days = forum.MaxAIDays + 1 }), "days", "err.ai_days"},
			{mod(func(a *forum.AISettings) { a.Posts, a.Days = 0, 0 }), "posts", "err.ai_new_empty"},
			{mod(func(a *forum.AISettings) { a.PerDay = 0 }), "per_day", "err.ai_per_day"},
			{mod(func(a *forum.AISettings) { a.Act = "delete" }), "act", "err.ai_act"},
			{mod(func(a *forum.AISettings) { a.Notes = strings.Repeat("字", forum.MaxAINotes+1) }), "notes", "err.ai_notes"},
		} {
			formErr(t, s.SetAISettings(e.ctx, e.admin, c.in), c.field, c.key)
		}
		want := forum.AISettings{Posts: 2, Days: 0, PerDay: 9, Act: forum.AIFlag, Notes: "二手版以外\n不许卖东西"}
		in := want
		in.Notes = "  二手版以外\r\n不许卖东西 \n"
		e.must(s.SetAISettings(e.ctx, e.admin, in))
		if a, _ := s.AISettings(e.ctx); a != want {
			t.Fatalf("存进去 %+v 读出来 %+v", want, a)
		}
		e.must(s.SetAISettings(e.ctx, e.admin, forum.AIDefaults))
		if n, _ := s.DB().Setting.Query().Where(setting.KeyNotIn("links.cards", "pics")).Count(e.ctx); n != 0 { // 链接卡片、星图这两行是新装的站自带的
			t.Fatalf("改回默认以后还有 %d 行设置", n)
		}
	})
}

// TestAIWho 测谁的帖子要查：没接 AI 时不查；新人（篇数、天数）要查，老人不查；管理员、全站版主、本版版主不查；
// 不是人人都看得到的版块不查；楼中楼不查。
func TestAIWho(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newAIEnv(t, s)
		alice, carol, gm := register(t, s, "alice"), register(t, s, "carol"), register(t, s, "gm")
		_, err := s.SetRole(e.ctx, e.admin, gm.ID, user.RoleModerator)
		e.must(err)
		_, err = s.SetBoardMod(e.ctx, e.admin, e.b.ID, carol, true)
		e.must(err)
		gm, carol = reload(t, s, gm), reload(t, s, carol)

		s.AIOn.Store(false)
		th := e.thread(alice, "没接 AI 时发的")
		if e.queued() != 0 {
			t.Fatal("没接 AI，不该排队")
		}
		s.AIOn.Store(true)
		for _, u := range []*ent.User{e.admin, gm, carol} {
			e.thread(u, u.Username+"发的")
			e.reply(u, th, u.Username+"回的")
		}
		if e.queued() != 0 {
			t.Fatal("管理员和版主发的不该查")
		}
		boards, _ := s.Boards(e.ctx)
		_, err = s.CreateThread(e.ctx, carol, boards[1].ID, "版块版主在别的版块", "正文")
		e.must(err)
		if e.queued() != 1 {
			t.Fatal("版块版主在别的版块发的要查")
		}
		p := e.reply(alice, th, "新人的回帖")
		_, err = s.AddComment(e.ctx, alice, p.ID, "楼中楼", 0)
		e.must(err)
		if e.queued() != 2 || e.status(p.ID) != aicheck.StatusPending {
			t.Fatalf("新人的回帖要查，楼中楼不查：%d", e.queued())
		}

		// 送出去的东西：版块、标题、正文；回帖带着主题的标题；没有是谁写的。
		it := e.next()
		if it.Post.Board != boards[1].Name || it.Post.Title != "版块版主在别的版块" || it.Post.Body != "正文" || it.Post.Thread != "" {
			t.Fatalf("新主题 %+v", it.Post)
		}
		e.answer(ai.OK)
		if it = e.next(); it.Post.Thread != "没接 AI 时发的" || it.Post.Title != "" || it.Post.Body != "新人的回帖" {
			t.Fatalf("回帖 %+v", it.Post)
		}
		e.answer(ai.OK)

		// 注册满 3 天、发够 5 篇就不查了：只满一条不行。
		e.clock = e.clock.Add(4 * 24 * time.Hour)
		e.reply(alice, th, "第三篇") // 4 天了，篇数还不够
		if e.queued() != 1 {
			t.Fatal("篇数不够的要查")
		}
		e.answer(ai.OK)
		for range 2 {
			e.reply(alice, th, "凑数")
			e.answer(ai.OK)
		}
		e.reply(alice, th, "第六篇")
		if e.queued() != 0 {
			t.Fatal("满 3 天又发够 5 篇的不用查了")
		}
		bob := register(t, s, "bob")
		e.must(s.SetAISettings(e.ctx, e.admin, forum.AISettings{Posts: 0, Days: 3, PerDay: 10, Act: forum.AIHide}))
		e.reply(bob, th, "刚注册")
		if e.queued() != 1 {
			t.Fatal("注册不满 3 天的要查")
		}
		e.answer(ai.OK)

		// 登录才能看的版块不送；排着队时改成不公开的也不送。
		e.reply(bob, th, "排着队")
		e.must(s.DB().Board.UpdateOneID(e.b.ID).SetViewAccess(board.ViewAccessMembers).Exec(e.ctx))
		e.reply(bob, th, "登录才能看")
		if e.queued() != 1 {
			t.Fatal("登录才能看的版块里发的不该排队")
		}
		if e.next() != nil || e.queued() != 0 {
			t.Fatal("版块改成登录才能看了，排着的也不该送出去")
		}
	})
}

// TestAIHide 测觉得是广告的先藏起来：主题和回帖看起来都像删掉了，版主那边有一条；放回去、确认删除两条路，
// 还有作者看到的东西。
func TestAIHide(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newAIEnv(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		count := func() int { b, _ := s.DB().Board.Get(e.ctx, e.b.ID); return b.ThreadCount }
		exp := func(u *ent.User) int { return reload(t, s, u).Exp }

		th := e.thread(alice, "加微信领红包")
		had, cnt := exp(alice), count()
		it, st := e.answer(ai.Spam)
		if st != aicheck.StatusHidden {
			t.Fatalf("应该藏起来：%s", st)
		}
		got, _ := s.DB().Thread.Get(e.ctx, th.ID)
		if got.DeletedAt == nil || got.DeletedBy != nil || count() != cnt-1 || exp(alice) >= had {
			t.Fatalf("藏起来以后 %+v，主题数 %d，经验 %d → %d", got, count(), had, exp(alice))
		}
		if _, err := s.ThreadFor(e.ctx, th.ID, bob); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("别人不该看得到：%v", err)
		}
		gs := e.reports(e.admin)
		if len(gs) != 1 || !gs[0].Hidden() || gs[0].Reports[0].Reason != report.ReasonAi || gs[0].Reports[0].Note != "卖东西的" || gs[0].Reports[0].ReporterID != nil {
			t.Fatalf("举报队列 %+v", gs)
		}
		if h, err := s.HiddenIn(e.ctx, got); err != nil || h[1].PostID != it.PostID || h[1].Reason != "卖东西的" {
			t.Fatalf("版主看到的理由 %+v %v", h, err)
		}

		// 作者：有一条在等，页头提醒；打开看过以后不再提醒。
		check := func(waiting, hidden, removed int) {
			t.Helper()
			w, h, r, err := s.HiddenCounts(e.ctx, alice)
			if err != nil || w != waiting || h != hidden || r != removed {
				t.Fatalf("作者那边 等着 %d 刚藏 %d 刚删 %d，想要 %d %d %d（%v）", w, h, r, waiting, hidden, removed, err)
			}
		}
		check(1, 1, 0)
		mine, err := s.HiddenBy(e.ctx, alice)
		if err != nil || len(mine) != 1 || mine[0].Edges.Post.Edges.Thread.Title != "加微信领红包" || mine[0].Edges.Post.Edges.Thread.Edges.Board == nil {
			t.Fatalf("我的待审核 %+v %v", mine, err)
		}
		if other, _ := s.HiddenBy(e.ctx, bob); len(other) != 0 {
			t.Fatal("别人看到了我的")
		}
		e.must(s.MarkHiddenSeen(e.ctx, alice))
		check(1, 0, 0)

		// 版主忽略 = 放回去：主题数、经验都回来，告诉作者一声，以后不再查。
		if n, err := s.DismissReports(e.ctx, e.admin, it.PostID); err != nil || n != 1 {
			t.Fatalf("放回去 %d %v", n, err)
		}
		got, _ = s.DB().Thread.Get(e.ctx, th.ID)
		if got.DeletedAt != nil || count() != cnt || exp(alice) != had || e.status(it.PostID) != aicheck.StatusRestored {
			t.Fatalf("放回去以后 %+v，主题数 %d，经验 %d，%s", got, count(), exp(alice), e.status(it.PostID))
		}
		if n, _ := s.DB().Notification.Query().Where(notification.UserID(alice.ID), notification.KindEQ(notification.KindApproved), notification.PostID(it.PostID)).Count(e.ctx); n != 1 {
			t.Fatalf("应该告诉作者，通知 %d 条", n)
		}
		if len(e.reports(e.admin)) != 0 || e.logs(modlog.ActionThreadRestore) != 1 {
			t.Fatal("举报应该处理完了，日志里有一条恢复")
		}
		check(0, 0, 0)
		_, err = s.EditPost(e.ctx, alice, it.PostID, "加微信领红包 改", "改过的正文")
		e.must(err)
		if e.queued() != 0 {
			t.Fatal("版主放回去过的，改了也不再查")
		}

		// 回帖：藏起来以后主题还在，版主点删除就是确认。
		p := e.reply(alice, th, "代开发票")
		_, err = s.Report(e.ctx, bob, p.ID, report.ReasonSpam, "")
		e.must(err)
		if _, st = e.answer(ai.Spam); st != aicheck.StatusHidden {
			t.Fatalf("回帖应该藏起来：%s", st)
		}
		if gs = e.reports(e.admin); len(gs) != 1 || len(gs[0].Reports) != 2 {
			t.Fatalf("别人的举报要留着：%+v", gs)
		}
		if _, _, err := s.DeletePost(e.ctx, alice, p.ID, ""); err != nil || len(e.reports(e.admin)) != 1 {
			t.Fatalf("作者自己点删除不能算版主看过了：%v", err)
		}
		dp, _, err := s.DeletePost(e.ctx, e.admin, p.ID, "广告")
		if err != nil || dp.DeletedBy == nil || *dp.DeletedBy != e.admin.ID || e.status(p.ID) != aicheck.StatusRemoved {
			t.Fatalf("确认删除 %+v %v", dp, err)
		}
		if len(e.reports(e.admin)) != 0 || e.logs(modlog.ActionPostDelete) != 1 {
			t.Fatal("确认以后举报处理完，日志里有一条删除")
		}
		check(0, 0, 1)
		e.must(s.MarkHiddenSeen(e.ctx, alice))
		check(0, 0, 0)
		// 后来又觉得删错了，恢复：也算没问题。
		_, _, err = s.RestorePost(e.ctx, e.admin, p.ID)
		e.must(err)
		if e.status(p.ID) != aicheck.StatusRestored {
			t.Fatalf("恢复以后 %s", e.status(p.ID))
		}

		// 主题：在帖子页点恢复、点删除也一样。
		t2 := e.thread(alice, "刷单兼职")
		it2, _ := e.answer(ai.Spam)
		_, err = s.RestoreThread(e.ctx, e.admin, t2.ID)
		e.must(err)
		if e.status(it2.PostID) != aicheck.StatusRestored || len(e.reports(e.admin)) != 0 {
			t.Fatal("在帖子页恢复也算处理了")
		}
		t3 := e.thread(alice, "低价会员")
		cnt = count()
		it3, _ := e.answer(ai.Spam)
		if count() != cnt-1 {
			t.Fatalf("主题数 %d，想要 %d", count(), cnt-1)
		}
		d3, err := s.DeleteThread(e.ctx, e.admin, t3.ID, "广告")
		if err != nil || d3.DeletedBy == nil || e.status(it3.PostID) != aicheck.StatusRemoved || count() != cnt-1 || len(e.reports(e.admin)) != 0 {
			t.Fatalf("确认删主题 %+v %v，主题数 %d", d3, err, count())
		}

		// 统计。
		a, err := s.AIStats(e.ctx)
		if err != nil || a != (forum.AIStats{Checked: 4, Caught: 4, Removed: 1, Restored: 3, In: 2000, Out: 120}) {
			t.Fatalf("统计 %+v %v", a, err)
		}
		if used, per, err := s.AIUsed(e.ctx); err != nil || used != 4 || per != forum.AIDefaults.PerDay {
			t.Fatalf("今天用了 %d/%d %v", used, per, err)
		}
	})
}

// TestAIFlag 测只提醒、不藏的几种：违反站里的规矩、有别人回过的主题、挂着悬赏的求助、采纳了的答案、后台选了"不藏"。
func TestAIFlag(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newAIEnv(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		visible := func(postID int, what string) {
			t.Helper()
			p, th, err := s.PostFor(e.ctx, postID, bob)
			if err != nil || p.DeletedAt != nil || th.DeletedAt != nil {
				t.Fatalf("%s：不该藏起来（%v）", what, err)
			}
			if st := e.status(postID); st != aicheck.StatusFlagged {
				t.Fatalf("%s：%s", what, st)
			}
		}

		e.thread(alice, "违反规矩的")
		it, _ := e.answer(ai.Rule)
		visible(it.PostID, "违反规矩")

		th := e.thread(alice, "有人回过的")
		e.reply(e.admin, th, "有意思")
		it, _ = e.answer(ai.Spam)
		visible(it.PostID, "有别人回过")

		e.must(s.DB().User.UpdateOneID(alice.ID).SetCoins(100).Exec(e.ctx))
		help, err := s.CreateThreadIn(e.ctx, reload(t, s, alice), forum.ThreadInput{BoardID: e.b.ID, Title: "求助", Body: "正文", Help: &forum.HelpInput{Bounty: 20}})
		e.must(err)
		it, _ = e.answer(ai.Spam)
		visible(it.PostID, "挂着悬赏")
		ans := e.reply(bob, help, "答案")
		_, _, err = s.AcceptAnswer(e.ctx, alice, ans.ID)
		e.must(err)
		e.answer(ai.Spam)
		visible(ans.ID, "采纳了的答案")

		// 忽略：还是好好的，不发通知（一直都看得到），以后不再查；删除：记成版主删了。
		if _, err := s.DismissReports(e.ctx, e.admin, ans.ID); err != nil || e.status(ans.ID) != aicheck.StatusRestored {
			t.Fatalf("忽略 %v %s", err, e.status(ans.ID))
		}
		if n, _ := s.DB().Notification.Query().Where(notification.KindEQ(notification.KindApproved)).Count(e.ctx); n != 0 {
			t.Fatal("没藏过的不用告诉作者")
		}
		first := e.reports(e.admin)
		if len(first) != 3 {
			t.Fatalf("还有 3 条，得到 %d", len(first))
		}

		set := forum.AIDefaults
		set.Act = forum.AIFlag
		e.must(s.SetAISettings(e.ctx, e.admin, set))
		p := e.reply(bob, th, "后台选了不藏")
		e.answer(ai.Spam)
		visible(p.ID, "后台选了不藏")
		if _, err := s.DeleteThread(e.ctx, e.admin, th.ID, ""); err != nil || e.status(p.ID) != aicheck.StatusRemoved {
			t.Fatalf("主题删了，里面标出来的也算处理了：%v %s", err, e.status(p.ID))
		}
	})
}

// TestAIQueue 测排队：编辑以后重新查、旧的回答作废；删了的、放太久的不查；一天的上限；问不成的几种处理。
func TestAIQueue(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newAIEnv(t, s)
		alice := register(t, s, "alice")
		th := e.thread(alice, "平常的帖子")

		// 问的时候作者改了内容：这个回答是旧内容的，不算，重新问。
		it := e.next()
		_, err := s.EditPost(e.ctx, alice, it.PostID, "平常的帖子", "改成了广告")
		e.must(err)
		st, err := s.FinishCheck(e.ctx, it, ai.Verdict{Kind: ai.OK, In: 10, Out: 1})
		if err != nil || st != aicheck.StatusSkipped || e.status(it.PostID) != aicheck.StatusPending {
			t.Fatalf("旧的回答不该算：%v %s %s", err, st, e.status(it.PostID))
		}
		again := e.next()
		if again.Rev != it.Rev+1 || again.Post.Body != "改成了广告" {
			t.Fatalf("应该拿新内容去问：%+v", again)
		}
		if _, st = e.answer(ai.OK); st != aicheck.StatusOk {
			t.Fatal(st)
		}

		// 不是新人了，改以前查过的帖子还是要再查：先发正常的、再改成广告。
		e.clock = e.clock.Add(10 * 24 * time.Hour)
		for range 4 {
			e.reply(alice, th, "凑数")
			e.answer(ai.OK)
		}
		_, err = s.EditPost(e.ctx, alice, it.PostID, "平常的帖子", "又改")
		e.must(err)
		if e.queued() != 1 {
			t.Fatal("以前查过的，改了要再查")
		}
		e.answer(ai.OK)
		old := e.reply(alice, th, "老人发的，没查过")
		_, err = s.EditPost(e.ctx, alice, old.ID, "", "老人改的")
		e.must(err)
		if e.queued() != 0 {
			t.Fatal("老人发的、没查过的，改了也不查")
		}
		// 版主改别人的帖子不用查。
		_, err = s.EditPost(e.ctx, e.admin, it.PostID, "平常的帖子", "版主改的")
		e.must(err)
		if e.queued() != 0 {
			t.Fatal("版主改的不用查")
		}

		bob := register(t, s, "bob")
		gone := e.reply(bob, th, "发完就删")
		_, _, err = s.DeletePost(e.ctx, bob, gone.ID, "")
		e.must(err)
		if e.next() != nil || e.status(gone.ID) != aicheck.StatusSkipped {
			t.Fatal("删了的不用查")
		}
		// 问的时候删掉了：回答作废，不进举报队列。
		p := e.reply(bob, th, "问的时候删")
		it = e.next()
		_, _, err = s.DeletePost(e.ctx, bob, p.ID, "")
		e.must(err)
		if st, err = s.FinishCheck(e.ctx, it, ai.Verdict{Kind: ai.Spam}); err != nil || st != aicheck.StatusSkipped || len(e.reports(e.admin)) != 0 {
			t.Fatalf("问的时候删了的 %s %v", st, err)
		}

		// 没问到（连不上）：挪到最后，内容和次数不变。
		p1, p2 := e.reply(bob, th, "第一条"), e.reply(bob, th, "第二条")
		it = e.next()
		if it.PostID != p1.ID {
			t.Fatal("先发的先查")
		}
		e.clock = e.clock.Add(time.Minute)
		e.must(s.DelayCheck(e.ctx, it))
		if n := e.next(); n.PostID != p2.ID {
			t.Fatal("没问到的挪到最后")
		}
		// 回得不对：再问一次，第二次还不行就算了，帖子不动。
		it = e.next()
		e.clock = e.clock.Add(time.Minute)
		e.must(s.FailCheck(e.ctx, it, true))
		if e.status(p2.ID) != aicheck.StatusPending {
			t.Fatal("还要再问一次")
		}
		e.must(s.FailCheck(e.ctx, it, true))
		if e.status(p2.ID) != aicheck.StatusFailed {
			t.Fatal("问了两次都不对，算了")
		}
		// 对方不肯看的：不再问。
		it = e.next()
		if it.PostID != p1.ID {
			t.Fatalf("剩下的是第一条，得到 %+v", it)
		}
		e.must(s.FailCheck(e.ctx, it, false))
		if e.status(p1.ID) != aicheck.StatusFailed || e.queued() != 0 {
			t.Fatal("不肯看的直接放过")
		}

		// 放了一天多的不查。
		late := e.reply(bob, th, "放太久")
		e.clock = e.clock.Add(forum.CheckMaxAge + time.Minute)
		if e.next() != nil || e.status(late.ID) != aicheck.StatusSkipped {
			t.Fatal("放太久的不查")
		}

		// 一天最多查几条，第二天重新算。
		set := forum.AIDefaults
		set.PerDay = 2
		e.must(s.SetAISettings(e.ctx, e.admin, set))
		carol := register(t, s, "carol")
		for range 3 {
			e.reply(carol, th, "刷屏")
		}
		e.answer(ai.OK)
		e.must(s.FailCheck(e.ctx, e.next(), false)) // 没问成的也算一条
		if e.next() != nil || e.queued() != 0 {
			t.Fatal("一天的条数用完了，剩下的不查")
		}
		e.clock = e.clock.Add(24 * time.Hour)
		e.reply(carol, th, "第二天")
		if e.next() == nil {
			t.Fatal("第二天又能查了")
		}
		e.answer(ai.OK)

		// 旧记录过一阵清掉，藏着的留着。
		e.reply(carol, th, "卖东西")
		hid, _ := e.answer(ai.Spam)
		e.clock = e.clock.Add(forum.CheckKeep + time.Hour)
		if _, err := s.CleanupChecks(e.ctx); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.DB().AICheck.Query().Count(e.ctx); n != 1 || e.status(hid.PostID) != aicheck.StatusHidden {
			t.Fatalf("清理以后剩 %d 条", n)
		}
	})
}

// TestAIPurge 测封禁时清理：AI 藏起来的也一起确认删掉，不管是什么时候发的；同一个主题里别人被藏的楼跟着主题走。
func TestAIPurge(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newAIEnv(t, s)
		spam, bob := register(t, s, "spam"), register(t, s, "bob")
		th := e.thread(bob, "正经帖子")
		e.answer(ai.OK)
		p := e.reply(spam, th, "加群")
		e.answer(ai.Spam)
		ad := e.thread(spam, "广告主题")
		e.answer(ai.Spam)
		bobs := e.reply(bob, th, "被冤枉的")
		e.answer(ai.Spam)
		e.clock = e.clock.Add(3 * 24 * time.Hour)
		if len(e.reports(e.admin)) != 3 {
			t.Fatal("队列里应该有 3 条")
		}
		_, n, err := s.Restrict(e.ctx, e.admin, spam.ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "forever", Purge: true})
		if err != nil || n != 2 {
			t.Fatalf("清理了 %d 条 %v", n, err)
		}
		at, _ := s.DB().Thread.Get(e.ctx, ad.ID)
		if e.status(p.ID) != aicheck.StatusRemoved || at.DeletedBy == nil || *at.DeletedBy != e.admin.ID {
			t.Fatalf("藏起来的应该都确认删掉：%s %+v", e.status(p.ID), at)
		}
		if gs := e.reports(e.admin); len(gs) != 1 || gs[0].Post.ID != bobs.ID {
			t.Fatalf("别人的还等着看：%+v", gs)
		}
		_, err = s.DeleteThread(e.ctx, e.admin, th.ID, "")
		e.must(err)
		bp, _ := s.DB().Post.Get(e.ctx, bobs.ID)
		if e.status(bobs.ID) != aicheck.StatusRemoved || bp.DeletedBy == nil || len(e.reports(e.admin)) != 0 {
			t.Fatalf("主题删了，里面藏着的也不用看了：%s", e.status(bobs.ID))
		}
	})
}
