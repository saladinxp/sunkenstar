package forum_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/forum"
)

func week(set map[time.Weekday][2]string) forum.WeekInput {
	var in forum.WeekInput
	for d, s := range set {
		in[d] = forum.DayInput{On: true, From: s[0], To: s[1]}
	}
	return in
}

func everyDay(from, to string) forum.WeekInput {
	var in forum.WeekInput
	for i := range in {
		in[i] = forum.DayInput{On: true, From: from, To: to}
	}
	return in
}

// resting 检查 err 是"现在是休息时间"。
func resting(t *testing.T, what string, err error) *forum.BoardDenied {
	t.Helper()
	var d *forum.BoardDenied
	if !errors.As(err, &d) || !d.Resting {
		t.Fatalf("%s：应该说是休息时间，得到 %v", what, err)
	}
	return d
}

// 时段的算法：当天的、跨零点的、整整一天的、首尾相接的，和夏令时换钟那天。
func TestWeekHours(t *testing.T) {
	sh, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	const layout = "2006-01-02 15:04:05"
	// 2026-12-21 是星期一。
	mon, sat := time.Monday, time.Saturday
	for _, c := range []struct {
		name        string
		in          forum.WeekInput
		loc         *time.Location
		at          string
		open        bool
		until, next string
	}{
		{"开始前一秒", everyDay("08:00", "23:00"), sh, "2026-12-21 07:59:59", false, "", "2026-12-21 08:00:00"},
		{"开始", everyDay("08:00", "23:00"), sh, "2026-12-21 08:00:00", true, "2026-12-21 23:00:00", "2026-12-22 08:00:00"},
		{"结束前一秒", everyDay("08:00", "23:00"), sh, "2026-12-21 22:59:59", true, "2026-12-21 23:00:00", "2026-12-22 08:00:00"},
		{"结束", everyDay("08:00", "23:00"), sh, "2026-12-21 23:00:00", false, "", "2026-12-22 08:00:00"},
		{"过了零点还开着", everyDay("18:00", "02:00"), sh, "2026-12-22 01:30:00", true, "2026-12-22 02:00:00", "2026-12-22 18:00:00"},
		{"过了零点到点了", everyDay("18:00", "02:00"), sh, "2026-12-22 02:00:00", false, "", "2026-12-22 18:00:00"},
		{"前一天没开，零点以后不算", week(map[time.Weekday][2]string{mon: {"18:00", "02:00"}}), sh, "2026-12-21 01:00:00", false, "", "2026-12-21 18:00:00"},
		{"前一天开着，这天没开也算到第二天", week(map[time.Weekday][2]string{mon: {"18:00", "02:00"}}), sh, "2026-12-22 01:00:00", true, "2026-12-22 02:00:00", "2026-12-28 18:00:00"},
		{"一星期只开一天，今天的过了", week(map[time.Weekday][2]string{mon: {"08:00", "10:00"}}), sh, "2026-12-21 10:00:00", false, "", "2026-12-28 08:00:00"},
		{"跨年", week(map[time.Weekday][2]string{sat: {"09:00", "12:00"}}), sh, "2026-12-31 23:00:00", false, "", "2027-01-02 09:00:00"},
		{"到零点", everyDay("08:00", "24:00"), sh, "2026-12-21 23:59:59", true, "2026-12-22 00:00:00", "2026-12-22 08:00:00"},
		{"首尾相接的两天连着算", week(map[time.Weekday][2]string{mon: {"08:00", "00:00"}, time.Tuesday: {"00:00", "09:00"}}), sh, "2026-12-21 20:00:00", true, "2026-12-22 09:00:00", "2026-12-22 00:00:00"},
		{"天天全天，一直开着", everyDay("00:00", "00:00"), sh, "2026-12-21 20:00:00", true, "", "2026-12-22 00:00:00"},
		{"天天从八点开满一天，一直开着", everyDay("08:00", "08:00"), sh, "2026-12-21 03:00:00", true, "", "2026-12-21 08:00:00"},
		// 纽约 2026-03-08 凌晨两点拨到三点、11-01 凌晨两点拨回一点：都按墙上的钟。
		{"夏令时开始那天", everyDay("08:00", "23:00"), ny, "2026-03-08 07:30:00", false, "", "2026-03-08 08:00:00"},
		{"夏令时结束那天", everyDay("08:00", "23:00"), ny, "2026-11-01 22:30:00", true, "2026-11-01 23:00:00", "2026-11-02 08:00:00"},
	} {
		w, bad := c.in.Hours()
		if bad != "" {
			t.Fatalf("%s：%s", c.name, bad)
		}
		at, err := time.ParseInLocation(layout, c.at, c.loc)
		if err != nil {
			t.Fatal(err)
		}
		text := func(x time.Time) string {
			if x.IsZero() {
				return ""
			}
			return x.Format(layout)
		}
		if got := w.Open(at); got != c.open {
			t.Errorf("%s：Open = %v", c.name, got)
		}
		if got := text(w.Until(at)); got != c.until {
			t.Errorf("%s：Until = %q，应该是 %q", c.name, got, c.until)
		}
		if got := text(w.Next(at)); got != c.next {
			t.Errorf("%s：Next = %q，应该是 %q", c.name, got, c.next)
		}
	}
	// 随便哪一分钟，三个函数说的都对得上。
	w, _ := week(map[time.Weekday][2]string{mon: {"18:00", "02:00"}, time.Tuesday: {"01:00", "09:30"}, sat: {"12:00", "12:00"}, time.Sunday: {"10:00", "11:00"}}).Hours()
	start := time.Date(2026, 12, 20, 0, 0, 0, 0, sh)
	for i := range 8 * 24 * 60 {
		at := start.Add(time.Duration(i) * time.Minute)
		if w.Open(at) {
			if end := w.Until(at); !end.After(at) || w.Open(end) || !w.Open(end.Add(-time.Minute)) {
				t.Fatalf("%s：Until = %s", at, end)
			}
		} else if next := w.Next(at); !next.After(at) || !w.Open(next) || w.Open(next.Add(-time.Minute)) {
			t.Fatalf("%s：Next = %s", at, next)
		}
	}
}

func TestWeekInput(t *testing.T) {
	for _, c := range []struct {
		name string
		in   forum.WeekInput
		bad  string
	}{
		{"都没勾", forum.WeekInput{}, "err.hours_none"},
		{"勾了没填", forum.WeekInput{1: {On: true}}, "err.hours_time"},
		{"只填了一头", forum.WeekInput{1: {On: true, From: "08:00"}}, "err.hours_time"},
		{"不是时间", everyDay("25:00", "08:00"), "err.hours_time"},
		{"没勾的填错了不要紧", forum.WeekInput{1: {On: true, From: "8:00", To: "22:30:00"}, 2: {From: "xx"}}, ""},
		{"全角冒号", everyDay("８：00", "9：30"), "err.hours_time"},
		{"半角数字全角冒号", everyDay("8：00", " 9：30 "), ""},
	} {
		if _, bad := c.in.Hours(); bad != c.bad {
			t.Errorf("%s：%q，应该是 %q", c.name, bad, c.bad)
		}
	}
	w, _ := everyDay("8：00", "24:00").Hours()
	if got := forum.WeekText(w)[3]; got != (forum.DayInput{On: true, From: "08:00", To: "00:00"}) {
		t.Errorf("写回去是 %+v", got)
	}
}

// 休息时间里什么不能做、什么照常，谁不受限制，版块自己的设置。
func TestPostingHours(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		sh, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			t.Fatal(err)
		}
		s.Loc = sh
		day := time.Date(2026, 12, 22, 20, 0, 0, 0, sh) // 星期二晚上八点
		now := day
		s.Now = func() time.Time { return now.UTC() } // 服务器的钟是 UTC，时段要按站点时区算
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		admin, b := setup(t, s)
		alice, bob, keeper := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "keeper")
		boards, err := s.Boards(ctx)
		must(err)
		other := boards[1]
		keeper, err = s.SetBoardMod(ctx, admin, b.ID, keeper, true)
		must(err)

		// 默认不限制，时段先填好了。
		h, err := s.HoursSettings(ctx)
		must(err)
		if h.On || h.Week != forum.DefaultWeek() {
			t.Fatalf("默认：%+v", h)
		}
		th, err := s.CreateThread(ctx, alice, b.ID, "晚上好", "正文")
		must(err)
		p, err := s.Reply(ctx, bob, th.ID, "回帖", 0)
		must(err)

		// 只有管理员能改；填错了不存。
		_, err = s.SetHoursSettings(ctx, keeper, true, everyDay("08:00", "23:00"))
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.SetHoursSettings(ctx, nil, true, everyDay("08:00", "23:00"))
		wantErr(t, err, forum.ErrForbidden)
		var fe forum.FormError
		if _, err = s.SetHoursSettings(ctx, admin, true, forum.WeekInput{}); !errors.As(err, &fe) || fe["hours"] != "err.hours_none" {
			t.Fatalf("一天都没勾：%v", err)
		}
		_, err = s.SetHoursSettings(ctx, admin, true, everyDay("08:00", "23:00"))
		must(err)

		// 时段里照常；快到点了提前说。
		_, err = s.Reply(ctx, bob, th.ID, "八点", 0)
		must(err)
		site, err := s.HoursSettings(ctx)
		must(err)
		if at, _ := s.RestingAt(bob, b, site); !at.IsZero() {
			t.Errorf("还早就说要休息了：%s", at)
		}
		now = day.Add(2*time.Hour + 48*time.Minute)
		if at, in := s.RestingAt(bob, b, site); in != 12*time.Minute || at.Format("15:04") != "23:00" {
			t.Errorf("还有 12 分钟：%s %s", at, in)
		}
		if at, _ := s.RestingAt(keeper, b, site); !at.IsZero() {
			t.Error("版主不受限制，不用提醒")
		}

		// 到点了：主题、回帖、楼中楼、编辑都不行。
		now = day.Add(3 * time.Hour)
		_, err = s.CreateThread(ctx, alice, b.ID, "睡不着", "正文")
		d := resting(t, "发主题", err)
		if d.Reply || d.OwnHours || d.Opens.Format("01-02 15:04") != "12-23 08:00" || d.Now.Format("15:04") != "23:00" {
			t.Errorf("说明：%+v", d)
		}
		_, err = s.Reply(ctx, bob, th.ID, "睡不着", 0)
		resting(t, "回帖", err)
		_, err = s.AddComment(ctx, alice, p.ID, "睡不着", 0)
		resting(t, "楼中楼", err)
		_, err = s.EditPost(ctx, bob, p.ID, "", "改成别的")
		resting(t, "编辑", err)
		if s.EditDenied(bob, b, site) == nil || s.EditDenied(keeper, b, site) != nil || s.ReplyDenied(nil, b, site) == nil {
			t.Error("EditDenied、ReplyDenied 和提交时说的不一样")
		}
		if n := s.DB().Thread.Query().CountX(ctx); n != 1 {
			t.Errorf("多出来 %d 个主题", n-1)
		}

		// 别的照常：表情、收藏、私信、删自己的帖子、移动主题。
		_, err = s.ToggleReaction(ctx, alice, p.ID, "👍")
		must(err)
		_, _, err = s.SendMessage(ctx, alice, bob, "还没睡？")
		must(err)
		p2, err := s.Reply(ctx, admin, th.ID, "管理员随时能发", 0)
		must(err)
		_, _, err = s.DeletePost(ctx, admin, p2.ID, "")
		must(err)
		_, _, err = s.DeletePost(ctx, bob, p.ID, "")
		must(err)
		if !s.CanMoveTo(keeper, other) {
			t.Error("移动主题不看发言时段")
		}

		// 版块版主只在自己的版块里不受限制。
		_, err = s.CreateThread(ctx, keeper, b.ID, "版主值班", "正文")
		must(err)
		_, err = s.CreateThread(ctx, keeper, other.ID, "别的版块", "正文")
		resting(t, "别的版块", err)
		moved, err := s.MoveThread(ctx, keeper, th.ID, other.ID)
		must(err)
		_, err = s.MoveThread(ctx, admin, moved.ID, b.ID)
		must(err)

		// 版块自己的设置：一直能发言；有自己的时段；跟全站一样。
		b = setAccess(t, s, b, forum.BoardInput{Hours: forum.HoursAlways})
		_, err = s.Reply(ctx, alice, th.ID, "这个版块不休息", 0)
		must(err)
		_, err = s.CreateThread(ctx, alice, other.ID, "别的版块", "正文")
		resting(t, "没单独设的版块", err)
		b = setAccess(t, s, b, forum.BoardInput{Hours: forum.HoursOwn, Week: week(map[time.Weekday][2]string{time.Tuesday: {"22:00", "01:00"}})})
		if mode, w := forum.BoardHours(b); mode != forum.HoursOwn || w[time.Tuesday] != (forum.DayHours{On: true, From: 22 * 60, To: 60}) {
			t.Fatalf("版块的时段：%s %+v", mode, w)
		}
		now = day.Add(4*time.Hour + 59*time.Minute)
		_, err = s.Reply(ctx, alice, th.ID, "零点五十九", 0)
		must(err)
		now = day.Add(5 * time.Hour)
		_, err = s.Reply(ctx, alice, th.ID, "一点", 0)
		if d = resting(t, "版块自己的时段过了", err); !d.OwnHours || d.Opens.Format("01-02 15:04") != "12-29 22:00" {
			t.Errorf("说明：%+v", d)
		}
		now = day.Add(14 * time.Hour) // 第二天上午十点，全站开着
		_, err = s.Reply(ctx, alice, th.ID, "十点", 0)
		resting(t, "全站开着，版块按自己的", err)

		// 全站关掉限制，版块自己的还在；权限不够时先说权限。
		_, err = s.SetHoursSettings(ctx, admin, false, everyDay("09:00", "18:00"))
		must(err)
		_, err = s.Reply(ctx, alice, th.ID, "还是不行", 0)
		resting(t, "版块自己的时段不跟着关", err)
		if h, err = s.HoursSettings(ctx); err != nil || h.On || forum.WeekText(h.Week)[1].From != "09:00" {
			t.Errorf("关掉以后填的时段要留着：%+v %v", h, err)
		}
		b = setAccess(t, s, b, forum.BoardInput{Reply: board.ReplyAccessStaff, Hours: forum.HoursOwn, Week: week(map[time.Weekday][2]string{time.Tuesday: {"22:00", "01:00"}})})
		_, err = s.Reply(ctx, alice, th.ID, "权限", 0)
		if d := denied(t, "只有版主能回", err, true, true); d.Resting {
			t.Error("权限不够时不该说休息时间")
		}

		// 填错的不存。
		in := forum.BoardInput{Name: b.Name, Color: b.Color, Position: b.Position, Hours: forum.HoursOwn}
		if _, err = s.UpdateBoard(ctx, b.ID, in); !errors.As(err, &fe) || fe["hours"] != "err.hours_none" {
			t.Errorf("一天都没勾：%v", err)
		}
		in.Hours = "sometimes"
		if _, err = s.UpdateBoard(ctx, b.ID, in); !errors.As(err, &fe) || fe["hours"] == "" {
			t.Errorf("没有这个选项：%v", err)
		}
		if b, err = s.Board(ctx, b.ID); err != nil || b.ReplyAccess != board.ReplyAccessStaff {
			t.Errorf("填错了还是存了：%v %v", b, err)
		}
		// 存坏了的当作跟全站一样。
		b.Hours = `[{"on":true,"from":-5,"to":9999}]`
		if mode, _ := forum.BoardHours(b); mode != forum.HoursSite {
			t.Errorf("坏的时段：%q", mode)
		}
	})
}

// 先审后发：投的时候要在发言时段里，休息时间里不压；版主半夜也能通过白天投的。
func TestPostingHoursReview(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
		s.Loc = time.UTC
		s.Now = func() time.Time { return now }
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		th, err := s.CreateThread(ctx, admin, b.ID, "主题", "正文")
		must(err)
		_, err = s.SetReviewSettings(ctx, admin, forum.ReviewSettings{Mode: forum.ReviewAll})
		must(err)
		_, err = s.SetHoursSettings(ctx, admin, true, everyDay("08:00", "23:00"))
		must(err)

		var held, held2 *forum.HeldError
		if _, err = s.Reply(ctx, alice, th.ID, "白天投的回帖", 0); !errors.As(err, &held) {
			t.Fatalf("应该压下来：%v", err)
		}
		if _, err = s.CreateThread(ctx, alice, b.ID, "白天投的主题", "正文"); !errors.As(err, &held2) {
			t.Fatalf("应该压下来：%v", err)
		}
		now = now.Add(5 * time.Hour)
		_, err = s.Reply(ctx, alice, th.ID, "半夜投的", 0)
		resting(t, "半夜投的回帖", err)
		_, err = s.CreateThread(ctx, alice, b.ID, "半夜投的", "正文")
		resting(t, "半夜投的主题", err)
		if n := s.DB().HeldPost.Query().CountX(ctx); n != 2 {
			t.Errorf("压着 %d 条，应该是 2 条", n)
		}
		_, err = s.Approve(ctx, admin, held.Item.ID)
		must(err)
		_, err = s.Approve(ctx, admin, held2.Item.ID)
		must(err)
	})
}

// 存坏了的设置当没设置过：看帖、发帖照常，也能重新保存。
func TestHoursBroken(t *testing.T) {
	for _, raw := range []string{`{"on":tr`, `{"on":true,"week":[]}`, `{"on":true,"week":[{"on":true,"from":-5,"to":9999}]}`} {
		forEachDB(t, func(t *testing.T, s *forum.Service) {
			ctx := context.Background()
			admin, b := setup(t, s)
			if err := s.DB().Setting.Create().SetKey("hours").SetValue(raw).SetUpdatedAt(time.Now()).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if err := s.DB().Board.UpdateOneID(b.ID).SetHours(raw).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			if h, err := s.HoursSettings(ctx); err != nil || h.On || h.Week != forum.DefaultWeek() {
				t.Errorf("%s：%+v %v", raw, h, err)
			}
			if _, err := s.CreateThread(ctx, register(t, s, "alice"), b.ID, "照常", "正文"); err != nil {
				t.Errorf("%s：发不了帖：%v", raw, err)
			}
			if h, err := s.SetHoursSettings(ctx, admin, true, everyDay("08:00", "23:00")); err != nil || !h.On {
				t.Errorf("%s：重新保存：%+v %v", raw, h, err)
			}
		})
	}
}
