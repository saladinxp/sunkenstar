package forum_test

import (
	"context"
	"strings"
	"testing"

	"sunkenstar/internal/ent/modnote"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// 前科：各种数对不对、恢复了的不算、谁看得到。
func TestPastOf(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newAIEnv(t, s)
		bad, mod, bmod := register(t, s, "bad"), register(t, s, "mod"), register(t, s, "bmod")
		e.must(s.DB().User.UpdateOne(mod).SetRole(user.RoleModerator).Exec(e.ctx))
		mod = reload(t, s, mod)
		_, err := s.SetBoardMod(e.ctx, e.admin, e.b.ID, bmod, true)
		e.must(err)
		bmod = reload(t, s, bmod)

		p, err := s.PastOf(e.ctx, mod, bad)
		if err != nil || p.Mutes+p.Bans+p.Removed+p.Rejected+p.All+len(p.Logs)+len(p.Notes) != 0 {
			t.Fatalf("什么都没有时 %+v %v", p, err)
		}

		th, th2 := e.thread(bad, "第一个"), e.thread(bad, "第二个")
		r1, r2 := e.reply(bad, th2, "一"), e.reply(bad, th2, "二")
		_, err = s.DeleteThread(e.ctx, mod, th.ID, "广告")
		e.must(err)
		_, _, err = s.DeletePost(e.ctx, mod, r1.ID, "骂人")
		e.must(err)
		_, _, err = s.DeletePost(e.ctx, mod, r2.ID, "骂人")
		e.must(err)
		_, _, err = s.RestorePost(e.ctx, mod, r2.ID)
		e.must(err)
		for range 2 {
			_, _, err = s.Restrict(e.ctx, mod, bad.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "7d", Reason: "又在骂人"})
			e.must(err)
		}
		_, _, err = s.Restrict(e.ctx, mod, bad.ID, forum.RestrictInput{Kind: user.BanKindBan, Duration: "1d", Purge: true})
		e.must(err)

		p, err = s.PastOf(e.ctx, mod, bad)
		e.must(err)
		// 删过一个主题、一层楼；恢复了的那层不算，后来封禁时又和它所在的主题一起删了，算两条。
		if p.Mutes != 2 || p.Bans != 1 || p.Removed != 4 {
			t.Errorf("禁言 %d 封禁 %d 被删 %d", p.Mutes, p.Bans, p.Removed)
		}
		if len(p.Logs) != forum.PastShown || p.Logs[0].Edges.Actor == nil {
			t.Errorf("最近的记录 %d 条", len(p.Logs))
		}
		for _, who := range []int{0, 1} { // 点进去看到的条数要一样
			viewer := mod
			if who == 1 {
				viewer = e.admin
			}
			p, err = s.PastOf(e.ctx, viewer, bad)
			e.must(err)
			got, _, err := s.FindLogs(e.ctx, forum.LogFilter{Of: bad.ID, Settings: who == 1}, 100)
			if err != nil || len(got) != p.All {
				t.Errorf("日志页 %d 条，卡上写 %d 条（%v）", len(got), p.All, err)
			}
		}

		// 看不到的：本人、版块版主、普通人；版主看不到版主和管理员的，管理员看不到自己的。
		reload := func() { bad = reload(t, s, bad) }
		reload()
		_, err = s.PastOf(e.ctx, bad, bad)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.PastOf(e.ctx, bmod, bad)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.PastOf(e.ctx, nil, bad)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.PastOf(e.ctx, mod, e.admin)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.PastOf(e.ctx, e.admin, e.admin)
		wantErr(t, err, forum.ErrForbidden)
		if _, err = s.PastOf(e.ctx, e.admin, mod); err != nil {
			t.Errorf("管理员看版主的：%v", err)
		}

		m, err := s.PunishedOf(e.ctx, []int{bad.ID, mod.ID})
		if err != nil || len(m) != 1 || m[bad.ID] != (forum.Punished{Mutes: 2, Bans: 1}) {
			t.Errorf("队列里用的 %v %v", m, err)
		}
		if m, err := s.PunishedOf(e.ctx, nil); err != nil || len(m) != 0 {
			t.Errorf("没有人时 %v %v", m, err)
		}
	})
}

// 内部备注：谁能写、谁能删、多长；注销、删账号时清掉；写的人走了还在。
func TestModNotes(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		bad, mod, mod2 := register(t, s, "bad"), register(t, s, "mod"), register(t, s, "mod2")
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		for _, m := range []int{mod.ID, mod2.ID} {
			must(s.DB().User.UpdateOneID(m).SetRole(user.RoleModerator).Exec(ctx))
		}
		mod, mod2 = reload(t, s, mod), reload(t, s, mod2)

		_, err := s.AddModNote(ctx, bad, mod.ID, "x")
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.AddModNote(ctx, mod, admin.ID, "x")
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.AddModNote(ctx, mod, 99999, "x")
		wantErr(t, err, forum.ErrNotFound)
		_, err = s.AddModNote(ctx, mod, bad.ID, " \n ")
		formErr(t, err, "note", "err.modnote_empty")
		_, err = s.AddModNote(ctx, mod, bad.ID, strings.Repeat("长", forum.MaxModNote+1))
		formErr(t, err, "note", "err.modnote_long")
		n, err := s.AddModNote(ctx, mod, bad.ID, "  聊过了\n再犯就封 ")
		must(err)
		if n.Body != "聊过了 再犯就封" {
			t.Errorf("存成了 %q", n.Body)
		}
		_, err = s.AddModNote(ctx, admin, bad.ID, strings.Repeat("长", forum.MaxModNote))
		must(err)
		p, err := s.PastOf(ctx, mod2, bad)
		must(err)
		if len(p.Notes) != 2 || p.Notes[1].ID != n.ID || p.NoteBy[mod.ID].Username != "mod" {
			t.Fatalf("别的版主看到 %+v", p.Notes)
		}

		_, err = s.DropModNote(ctx, mod2, n.ID)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.DropModNote(ctx, bad, n.ID)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.DropModNote(ctx, admin, 99999)
		wantErr(t, err, forum.ErrNotFound)
		if u, err := s.DropModNote(ctx, admin, n.ID); err != nil || u.ID != bad.ID {
			t.Errorf("管理员删别人写的：%v %v", u, err)
		}

		// 写的人注销了，话还在；说的人注销了，跟着清掉。
		keep, err := s.AddModNote(ctx, mod2, bad.ID, "留着")
		must(err)
		must(s.DeleteAccount(ctx, mod2, "mod2", "password123"))
		if ok, _ := s.DB().ModNote.Query().Where(modnote.ID(keep.ID)).Exist(ctx); !ok {
			t.Error("写的人走了，备注没了")
		}
		must(s.DeleteAccount(ctx, bad, "bad", "password123"))
		if n := s.DB().ModNote.Query().CountX(ctx); n != 0 {
			t.Errorf("注销以后还剩 %d 条", n)
		}
	})
}

// 老是报错的人：够多次、错得多才算；不凑人数，但照样进队列；关掉开关就照旧。
func TestWrongReporters(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newRHEnv(t, s, 4)
		if h, err := s.ReportHide(e.ctx); err != nil || h.SkipWrong {
			t.Fatalf("测试环境里应该是关着的 %+v %v", h, err)
		}
		cry := e.us[0]
		record := func(right, wrong int) {
			t.Helper()
			for i := range right + wrong {
				p := firstPostID(t, s, e.thread(e.author, "随便发的"))
				e.report(p, cry)
				if i < right {
					e.must(s.DB().Report.Update().Where(report.PostID(p)).SetStatus(report.StatusResolved).SetHandledAt(e.clock).Exec(e.ctx))
				} else {
					_, err := s.DismissReports(e.ctx, e.admin, p)
					e.must(err)
				}
			}
		}
		bad := func(want bool, what string) {
			t.Helper()
			m, err := s.WrongReporters(e.ctx, []int{cry.ID, e.us[1].ID})
			if _, ok := m[cry.ID]; err != nil || ok != want || len(m) > 1 {
				t.Errorf("%s：%v，应为 %v（%v）", what, m, want, err)
			}
		}
		record(0, 4)
		bad(false, "才 4 次")
		record(1, 0)
		bad(true, "5 次错 4 次")
		record(1, 0)
		bad(false, "6 次错 4 次")
		record(0, 4) // 10 次错 8 次

		set := func(skip bool) {
			t.Helper()
			e.must(s.SetReportHide(e.ctx, e.admin, forum.ReportHide{People: 3, Days: 3, SkipWrong: skip}))
		}
		set(true)
		p := firstPostID(t, s, e.thread(e.author, "没问题的"))
		e.report(p, cry, e.us[1], e.us[2])
		e.hidden(p, false, "三个人里有一个老是报错")
		e.report(p, e.us[3])
		e.hidden(p, true, "另外还有三个人")
		set(false)
		p = firstPostID(t, s, e.thread(e.author, "再来一个"))
		e.report(p, cry, e.us[1], e.us[2])
		e.hidden(p, true, "关掉以后都算")

		// 半年以前的不算了。
		e.clock = e.clock.AddDate(0, 0, 181)
		bad(false, "过了半年")
	})
}

// 以前存过的设置里没有这一项，升级上来照默认的开着。
func TestReportHideOldSetting(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		setup(t, s)
		if err := s.DB().Setting.Create().SetKey("report_hide").SetValue(`{"people":3,"days":7}`).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if h, err := s.ReportHide(ctx); err != nil || h != (forum.ReportHide{People: 3, Days: 7, SkipWrong: true}) {
			t.Errorf("读出来 %+v %v", h, err)
		}
	})
}
