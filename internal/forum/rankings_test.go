package forum_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/forum"
)

// 时间段从站点时区的零点算起：今天、这周一、这个月 1 号。
func TestPeriodStart(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		s.Loc = time.FixedZone("UTC+8", 8*3600)
		cases := []struct {
			now              time.Time
			day, week, month string
		}{
			// 周三中午（UTC+8）
			{time.Date(2026, 5, 6, 4, 0, 0, 0, time.UTC), "2026-05-06", "2026-05-04", "2026-05-01"},
			// UTC 周日晚上 17 点在 UTC+8 已经是周一凌晨：新的一周
			{time.Date(2026, 5, 10, 17, 0, 0, 0, time.UTC), "2026-05-11", "2026-05-11", "2026-05-01"},
			// 周日
			{time.Date(2026, 5, 10, 3, 0, 0, 0, time.UTC), "2026-05-10", "2026-05-04", "2026-05-01"},
		}
		for _, c := range cases {
			s.Now = func() time.Time { return c.now }
			got := []string{
				s.PeriodStart(forum.PeriodDay).Format(time.DateOnly),
				s.PeriodStart(forum.PeriodWeek).Format(time.DateOnly),
				s.PeriodStart(forum.PeriodMonth).Format(time.DateOnly),
			}
			if got[0] != c.day || got[1] != c.week || got[2] != c.month {
				t.Fatalf("%v：%v", c.now, got)
			}
			if h := s.PeriodStart(forum.PeriodDay); h.Hour() != 0 || h.Minute() != 0 {
				t.Fatalf("要从零点算：%v", h)
			}
		}
	})
}

// 排行榜：热帖按这段时间的新回复数，达人按这段时间涨的经验，最佳楼层按这段时间别人点的回应。
func TestRankings(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		s.Loc = time.UTC
		clock := time.Date(2026, 4, 28, 10, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		at := func(m time.Month, d, h int) { clock = time.Date(2026, m, d, h, 0, 0, 0, time.UTC) }

		a := register(t, s, "阿猫")
		b := register(t, s, "小狗子")
		c := register(t, s, "吃瓜群众")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		bid := boards[0].ID
		reply := func(u *ent.User, th *ent.Thread) *ent.Post {
			t.Helper()
			p, err := s.Reply(ctx, u, th.ID, "回一下", 0)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}

		// 上个月的主题和回复：本月的榜上都没有。
		t1, _ := s.CreateThread(ctx, a, bid, "上个月的帖", "一楼")
		at(4, 29, 9)
		old := reply(b, t1)
		s.ToggleReaction(ctx, c, old.ID, "👍")
		// 这个月 2 号（不在这周）：t2 有 3 条回复。
		at(5, 2, 9)
		t2, _ := s.CreateThread(ctx, b, bid, "月初的帖", "一楼")
		reply(a, t2)
		reply(c, t2)
		q := reply(a, t2)
		s.ToggleReaction(ctx, b, q.ID, "👍")
		s.ToggleReaction(ctx, c, q.ID, "👍")
		s.ToggleReaction(ctx, c, q.ID, "😂")
		// 这周二：t3 有 2 条回复。
		at(5, 5, 9)
		t3, _ := s.CreateThread(ctx, c, bid, "周二的帖", "一楼")
		reply(a, t3)
		reply(b, t3)
		// 今天（周三）：t2 又有 1 条回复，被别人点了 2 个回应（自己点的不算）。
		at(5, 6, 9)
		p := reply(c, t2)
		s.ToggleReaction(ctx, a, p.ID, "🔥")
		s.ToggleReaction(ctx, b, p.ID, "🔥")
		s.ToggleReaction(ctx, c, p.ID, "🔥")
		at(5, 6, 12)

		hot := func(r *forum.Rankings) (out []string) {
			for _, h := range r.Hot {
				out = append(out, h.Thread.Title+"+"+itoaT(h.Replies))
			}
			return
		}
		day, err := s.Rankings(ctx, forum.PeriodDay)
		if err != nil {
			t.Fatal(err)
		}
		week, _ := s.Rankings(ctx, forum.PeriodWeek)
		month, _ := s.Rankings(ctx, forum.PeriodMonth)
		if got := hot(day); len(got) != 1 || got[0] != "月初的帖+1" {
			t.Fatalf("今日热帖：%v", got)
		}
		if got := hot(week); len(got) != 2 || got[0] != "周二的帖+2" || got[1] != "月初的帖+1" {
			t.Fatalf("本周热帖：%v", got)
		}
		if got := hot(month); len(got) != 2 || got[0] != "月初的帖+4" || got[1] != "周二的帖+2" {
			t.Fatalf("本月热帖：%v", got)
		}
		if day.Hot[0].Thread.Edges.Board == nil || day.Hot[0].Thread.Edges.Author == nil {
			t.Fatal("热帖要带着版块和作者")
		}

		// 最佳楼层：今天是 p（2 个），这个月 q（3 个）在 p 前面，上个月的不算。
		if len(day.Best) != 1 || day.Best[0].Post.ID != p.ID || day.Best[0].Reactions != 2 {
			t.Fatalf("今日最佳：%+v", day.Best)
		}
		if len(month.Best) != 2 || month.Best[0].Post.ID != q.ID || month.Best[0].Reactions != 3 || month.Best[1].Post.ID != p.ID {
			t.Fatalf("本月最佳：%+v", month.Best)
		}
		if month.Best[0].Post.Edges.Thread == nil || month.Best[0].Post.Edges.Author == nil {
			t.Fatal("最佳楼层要带着主题和作者")
		}
		best, err := s.TodayBest(ctx)
		if err != nil || best == nil || best.Post.ID != p.ID {
			t.Fatalf("首页的今日最佳：%+v %v", best, err)
		}
		if best.Days != 1 {
			t.Fatalf("今天就有，不用往前找：%d", best.Days)
		}
		// 过了三天没人再点：往前找一周的；再过两周：找一个月的；再久就没有了。
		now := s.Now
		for _, x := range [][2]int{{3, 7}, {15, 30}, {60, 0}} {
			later := now().AddDate(0, 0, x[0])
			s.Now = func() time.Time { return later }
			got, err := s.TodayBest(ctx)
			if err != nil || (got == nil) != (x[1] == 0) || got != nil && got.Days != x[1] {
				t.Fatalf("过了 %d 天的最佳：%+v %v", x[0], got, err)
			}
		}
		s.Now = now

		// 达人：和经验流水对得上，多的在前。
		for _, r := range []*forum.Rankings{day, week, month} {
			if len(r.Experts) == 0 {
				t.Fatalf("%s 达人榜是空的", r.Period)
			}
			for i, e := range r.Experts {
				if e.Exp <= 0 || (i > 0 && e.Exp > r.Experts[i-1].Exp) {
					t.Fatalf("%s 达人榜顺序不对：%+v", r.Period, r.Experts)
				}
			}
		}
		// 今天只有吃瓜群众回了帖。
		if len(day.Experts) != 1 || day.Experts[0].User.ID != c.ID || day.Experts[0].Exp != forum.ExpReply {
			t.Fatalf("今日达人：%+v", day.Experts)
		}

		// 删掉的楼层和主题不上榜。
		if _, _, err := s.DeletePost(ctx, a, p.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteThread(ctx, a, t3.ID, ""); err != nil {
			t.Fatal(err)
		}
		day, _ = s.Rankings(ctx, forum.PeriodDay)
		week, _ = s.Rankings(ctx, forum.PeriodWeek)
		if len(day.Hot) != 0 || len(day.Best) != 0 || len(week.Hot) != 0 {
			t.Fatalf("删掉以后：%v %+v %v", hot(day), day.Best, hot(week))
		}
	})
}

func itoaT(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// 每日话题：只有管理员能改，按日期轮，从话题发的帖记着话题，过了零点就不算了。
func TestDailyTopics(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		s.Loc = time.UTC
		clock := time.Date(2026, 5, 6, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		admin := register(t, s, "站长")
		bob := register(t, s, "bob")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)

		if _, ok, err := s.TodayTopic(ctx); ok || err != nil {
			t.Fatalf("没写话题、也没有自带的，就没有今日话题：%v", err)
		}
		s.BuiltinTopics = func() []string { return []string{"自带的话题"} }
		if tp, ok, err := s.TodayTopic(ctx); !ok || tp.Text != "自带的话题" || err != nil {
			t.Fatalf("没写过话题时用自带的：%+v %v", tp, err)
		}
		if ts, own, err := s.DailyTopics(ctx); len(ts) != 1 || own || err != nil {
			t.Fatalf("自带的不算后台写的：%v %v %v", ts, own, err)
		}
		topics := forum.TopicLines("  你最近在追什么剧？\n\n周末去哪儿了  \n你最近在追什么剧？\n第一份工作是什么")
		if len(topics) != 3 || topics[1] != "周末去哪儿了" {
			t.Fatalf("拆话题：%q", topics)
		}
		if err := s.SetDailyTopics(ctx, bob, topics); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通成员不能改话题：%v", err)
		}
		long := []string{string(make([]rune, forum.MaxTopicRunes+1))}
		formErr(t, s.SetDailyTopics(ctx, admin, long), "topics", "err.topic_long")
		many := make([]string, forum.MaxTopics+1)
		for i := range many {
			many[i] = "话题" + itoaT(i)
		}
		formErr(t, s.SetDailyTopics(ctx, admin, many), "topics", "err.topics_many")
		// 个数和长度都没超，加起来超了设置项的上限（中文一个字 3 字节）。
		big := make([]string, forum.MaxTopics)
		for i := range big {
			big[i] = itoaT(i) + strings.Repeat("长", 50)
		}
		formErr(t, s.SetDailyTopics(ctx, admin, big), "topics", "err.topics_size")
		if err := s.SetDailyTopics(ctx, admin, topics); err != nil {
			t.Fatal(err)
		}

		// 按日期轮：连着三天三个不同的话题，第四天回到第一个。
		var seen []string
		for i := range 4 {
			clock = time.Date(2026, 5, 6+i, 12, 0, 0, 0, time.UTC)
			tp, ok, err := s.TodayTopic(ctx)
			if !ok || err != nil || tp.Day != clock.Format(time.DateOnly) {
				t.Fatalf("第 %d 天：%+v %v", i, tp, err)
			}
			seen = append(seen, tp.Text)
		}
		if seen[0] == seen[1] || seen[1] == seen[2] || seen[0] == seen[2] || seen[3] != seen[0] {
			t.Fatalf("话题应该轮着来：%q", seen)
		}

		clock = time.Date(2026, 5, 6, 12, 0, 0, 0, time.UTC)
		today, _, _ := s.TodayTopic(ctx)
		th, err := s.CreateThreadIn(ctx, bob, forum.ThreadInput{BoardID: boards[0].ID, Title: today.Text, Body: "说说", TopicDay: today.Day})
		if err != nil {
			t.Fatal(err)
		}
		if th.TopicDay != today.Day || th.Topic != today.Text {
			t.Fatalf("话题帖要记着话题：%q %q", th.TopicDay, th.Topic)
		}
		// 带着昨天的日期：不算话题帖。
		th2, _ := s.CreateThreadIn(ctx, bob, forum.ThreadInput{BoardID: boards[0].ID, Title: "晚了", Body: "说说", TopicDay: "2026-05-05"})
		if th2.TopicDay != "" || th2.Topic != "" {
			t.Fatalf("过期的话题不算：%q", th2.TopicDay)
		}
		s.CreateThreadIn(ctx, admin, forum.ThreadInput{BoardID: boards[0].ID, Title: "我也聊", Body: "说说", TopicDay: today.Day})
		ts, n, err := s.TopicThreads(ctx, today.Day, 1)
		if err != nil || n != 2 || len(ts) != 1 || ts[0].Title != "我也聊" || ts[0].Edges.Author == nil {
			t.Fatalf("今天的话题帖：%d %v %v", n, ts, err)
		}
		// 清空就是关掉。
		if err := s.SetDailyTopics(ctx, admin, nil); err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := s.TodayTopic(ctx); ok {
			t.Fatal("清空以后没有今日话题，自带的也不用")
		}
		if ts, own, _ := s.DailyTopics(ctx); len(ts) != 0 || !own {
			t.Fatalf("清空是后台定的：%v %v", ts, own)
		}
	})
}

// 最佳楼层先挑一批再细数，结果要和老老实实全数一遍的一样：自己点的、删了的、不是谁都能看的都不算。
func TestBestSincePick(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		if err := s.DB().Board.UpdateOneID(boards[1].ID).SetViewAccess(board.ViewAccessMembers).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		var us []*ent.User
		for i := range 8 {
			us = append(us, register(t, s, fmt.Sprintf("用户%d", i)))
		}
		rng := rand.New(rand.NewPCG(1, 2))
		at := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
		db := s.DB()
		var posts []int
		seen := map[string]bool{}
		for round := range 60 {
			th := db.Thread.Create().SetBoardID(boards[rng.IntN(2)].ID).SetAuthorID(us[0].ID).SetTitle("t").SetLastPostAt(at).SetCreatedAt(at)
			if rng.IntN(8) == 0 {
				th.SetDeletedAt(at)
			}
			id := th.SaveX(ctx).ID
			for f := range 3 {
				p := db.Post.Create().SetThreadID(id).SetAuthorID(us[rng.IntN(8)].ID).SetFloor(f + 1).SetBody("x").SetBodyHTML("x").SetCreatedAt(at)
				if rng.IntN(8) == 0 {
					p.SetDeletedAt(at)
				}
				posts = append(posts, p.SaveX(ctx).ID)
			}
			for range 6 {
				p, u := posts[rng.IntN(len(posts))], us[rng.IntN(8)].ID
				if k := fmt.Sprint(p, "-", u); !seen[k] {
					seen[k] = true
					db.Reaction.Create().SetPostID(p).SetUserID(u).SetEmoji("👍").SetCreatedAt(at.Add(time.Duration(rng.IntN(20)) * time.Hour)).ExecX(ctx)
				}
			}
			since := at.Add(time.Duration(rng.IntN(12)) * time.Hour)
			best := func(pick int) string {
				t.Helper()
				defer forum.SetBestPick(pick)()
				bs, err := s.BestSince(ctx, since, 5)
				if err != nil {
					t.Fatal(err)
				}
				var b strings.Builder
				for _, x := range bs {
					fmt.Fprintf(&b, "%d×%d ", x.Post.ID, x.Reactions)
				}
				return b.String()
			}
			want := best(1 << 20)
			for _, pick := range []int{1, 5, 6, 8, 12, 20, 40} {
				if got := best(pick); got != want {
					t.Fatalf("第 %d 轮，先挑 %d 个：\n得到 %s\n应为 %s", round, pick, got, want)
				}
			}
		}
	})
}
