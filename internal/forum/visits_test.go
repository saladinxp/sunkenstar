package forum_test

import (
	"context"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/daystat"
	"sunkenstar/internal/forum"
)

func dayRow(t *testing.T, s *forum.Service, day string) *ent.DayStat {
	t.Helper()
	r, err := s.DB().DayStat.Query().Where(daystat.Day(day)).Only(context.Background())
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestVisits(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		forum.FixVisitSalt(t)
		ctx := context.Background()
		now := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
		s.Now, s.Loc = func() time.Time { return now }, time.UTC
		save := func() {
			t.Helper()
			if err := s.SaveVisits(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.LoadVisits(ctx); err != nil {
			t.Fatal(err)
		}
		save()
		if dayRow(t, s, "2026-12-20") != nil {
			t.Fatal("没人来就不用写")
		}

		// 三个访客、两个用户，各开了几次；用户换了网络还是一个人。
		for i := range 3 {
			for range 4 {
				s.Visit(0, fmt.Sprintf("198.51.100.%d Firefox", i))
			}
		}
		s.Visit(1, "a")
		s.Visit(1, "b")
		s.Visit(2, "a")
		want := forum.DayCount{Day: "2026-12-20", Views: 15, Visitors: 5, Members: 2}
		if got := s.VisitsToday(); got != want {
			t.Fatalf("今天：%+v", got)
		}
		save()
		r := dayRow(t, s, "2026-12-20")
		if r == nil || r.Views != 15 || r.Visitors != 5 || r.Members != 2 || len(r.State) == 0 {
			t.Fatalf("存下来的：%+v", r)
		}

		// 重启：接着数，来过的不算新的人。
		if err := s.LoadVisits(ctx); err != nil {
			t.Fatal(err)
		}
		s.Visit(0, "198.51.100.1 Firefox")
		s.Visit(2, "c")
		s.Visit(0, "198.51.100.9 Firefox")
		want = forum.DayCount{Day: "2026-12-20", Views: 18, Visitors: 6, Members: 2}
		if got := s.VisitsToday(); got != want {
			t.Fatalf("重启以后：%+v", got)
		}
		save()
		s.Visit(0, "198.51.100.9 Firefox") // 零点前最后一次，还没来得及存

		// 过了零点：昨天的存好、草稿删掉，今天从头数。
		now = now.Add(12 * time.Hour)
		if got := s.VisitsToday(); got != (forum.DayCount{Day: "2026-12-21"}) {
			t.Fatalf("新的一天：%+v", got)
		}
		save()
		if r := dayRow(t, s, "2026-12-20"); r.Views != 19 || r.Visitors != 6 || r.State != nil {
			t.Fatalf("昨天收尾：%d %d %d", r.Views, r.Visitors, len(r.State))
		}
		s.Visit(0, "198.51.100.1 Firefox")
		save()
		if r := dayRow(t, s, "2026-12-21"); r == nil || r.Views != 1 || r.Visitors != 1 {
			t.Fatalf("今天：%+v", r)
		}

		// 换了时区，又回到昨天：加在昨天已有的上面，不能盖掉。
		s.SetZone(time.FixedZone("", -10*3600))
		s.Visit(0, "198.51.100.77 Firefox")
		save()
		if r := dayRow(t, s, "2026-12-20"); r.Views != 20 || r.Visitors != 7 {
			t.Fatalf("回到昨天：%+v", r)
		}
		s.SetZone(time.UTC)

		// 关着的时候过了零点：下次启动把旧草稿删掉，数字留着。
		now = now.Add(72 * time.Hour)
		if err := s.LoadVisits(ctx); err != nil {
			t.Fatal(err)
		}
		if n := s.DB().DayStat.Query().Where(daystat.StateNotNil()).CountX(ctx); n != 0 {
			t.Fatalf("还有 %d 天的草稿没删", n)
		}
		if r := dayRow(t, s, "2026-12-20"); r.Views != 20 {
			t.Fatalf("数字要留着：%+v", r)
		}
	})
}

// 人多的时候估得准不准，同时来会不会乱。
func TestVisitsMany(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		if s.Dialect() != "sqlite" {
			t.Skip("和数据库没关系")
		}
		for _, n := range []int{50, 500, 5000, 40000} {
			if err := s.LoadVisits(context.Background()); err != nil {
				t.Fatal(err)
			}
			var wg sync.WaitGroup
			for g := range 4 {
				wg.Go(func() {
					for i := g; i < n; i += 4 {
						s.Visit(0, fmt.Sprint("visitor ", i))
						s.Visit(0, fmt.Sprint("visitor ", i))
					}
				})
			}
			wg.Wait()
			got := s.VisitsToday()
			if got.Views != 2*n || math.Abs(float64(got.Visitors-n)) > float64(n)*0.07+2 {
				t.Errorf("%d 个人：%+v", n, got)
			}
		}
	})
}

func TestStatistics(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		tokyo := time.FixedZone("JST", 9*3600)
		now := time.Date(2026, 12, 23, 12, 0, 0, 0, tokyo)
		s.Now, s.Loc = func() time.Time { return now }, tokyo
		admin, b := setup(t, s)
		other, err := s.CreateBoard(ctx, "water", "水区", "", "", 9)
		if err != nil {
			t.Fatal(err)
		}
		db := s.DB()
		n := 0
		user := func(when time.Time, bot bool) {
			n++
			name := fmt.Sprintf("u%d", n)
			db.User.Create().SetUsername(name).SetUsernameKey(name).SetEmail(name + "@example.com").SetPasswordHash("x").SetBot(bot).SetCreatedAt(when.UTC()).ExecX(ctx)
		}
		user(at(2024, 6, 1, 0, tokyo), false) // 很久以前的，把管理员也挪到那时候
		if _, err := db.ExecContext(ctx, `UPDATE users SET created_at = (SELECT created_at FROM users WHERE username = 'u1') WHERE username = 'tester'`); err != nil {
			t.Fatal(err)
		}
		// 主题带第 1 楼，再加几层回帖和楼中楼。
		threadAt := func(board int, when time.Time, replies, comments int) *ent.Thread {
			th := db.Thread.Create().SetTitle("t").SetBoardID(board).SetAuthorID(admin.ID).SetCreatedAt(when.UTC()).SaveX(ctx)
			var p *ent.Post
			for f := range replies + 1 {
				p = db.Post.Create().SetThreadID(th.ID).SetAuthorID(admin.ID).SetFloor(f + 1).SetBody("b").SetBodyHTML("b").SetCreatedAt(when.UTC()).SaveX(ctx)
			}
			for range comments {
				db.Comment.Create().SetPostID(p.ID).SetAuthorID(admin.ID).SetBody("c").SetBodyHTML("c").SetCreatedAt(when.UTC()).ExecX(ctx)
			}
			return th
		}
		user(at(2026, 12, 23, 0, tokyo), false)  // 今天零点整，算今天
		user(at(2026, 12, 22, 23, tokyo), false) // 昨天
		user(at(2026, 12, 22, 23, tokyo), true)  // 机器人不算
		user(at(2026, 12, 15, 9, tokyo), false)  // 上一个 7 天，钟点在 12 点以前
		user(at(2026, 12, 16, 13, tokyo), false) // 上一段截到 16 号中午，这个不算
		user(at(2026, 3, 1, 0, tokyo), false)    // 今年 3 月
		threadAt(b.ID, at(2026, 12, 23, 8, tokyo), 2, 1)
		threadAt(other.ID, at(2026, 12, 20, 8, tokyo), 4, 0)
		gone := threadAt(b.ID, at(2026, 12, 20, 8, tokyo), 0, 0)
		db.Thread.UpdateOne(gone).SetDeletedAt(now.UTC()).ExecX(ctx)

		r, err := s.Statistics(ctx, forum.Span7Days)
		if err != nil {
			t.Fatal(err)
		}
		last := r.Buckets[len(r.Buckets)-1]
		if len(r.Buckets) != 7 || !r.Buckets[0].From.Equal(at(2026, 12, 17, 0, tokyo)) || !last.Open || r.Buckets[5].Open {
			t.Fatalf("柱子：%+v", r.Buckets)
		}
		if last.Users != 1 || r.Buckets[5].Users != 1 || last.Threads != 1 || last.Replies != 3 || r.Buckets[3].Threads != 1 || r.Buckets[3].Replies != 4 {
			t.Errorf("每天的数：%+v", r.Buckets)
		}
		if r.Sum.Users != 2 || r.Sum.Threads != 2 || r.Sum.Replies != 7 || r.Prev.Users != 1 || r.Prev.Threads != 0 {
			t.Errorf("加起来：%+v 上一段：%+v", r.Sum, r.Prev)
		}
		if len(r.Boards) != 2 || r.Boards[0].Board.ID != other.ID || r.Boards[0].Total() != 5 || r.Boards[1].Threads != 1 || r.Boards[1].Replies != 3 {
			t.Errorf("各版块：%+v", r.Boards)
		}
		if r.Seen || r.Since != "" || r.VisitPrev {
			t.Errorf("还没记过访问：%+v", r)
		}
		if b := r.Buckets[len(r.Buckets)-1]; !b.Open || b.Users != 1 || b.Threads != 1 || b.Replies != 3 { // 后台概况上"今天"的数字
			t.Errorf("今天：%+v", b)
		}

		// 访问：打开次数加起来，人数是平均每天（没人来的算 0，今天没过完不算）；上一段记全了才比。
		visit := func(day string, views, visitors, members int) {
			db.DayStat.Create().SetDay(day).SetViews(views).SetVisitors(visitors).SetMembers(members).ExecX(ctx)
		}
		visit("2026-12-20", 100, 10, 4)
		visit("2026-12-22", 50, 20, 5)
		visit("2026-12-23", 9, 3, 1)
		if r, err = s.Statistics(ctx, forum.Span7Days); err != nil {
			t.Fatal(err)
		}
		if r.Sum.Views != 159 || r.Sum.Visitors != 10 || r.Sum.Members != 3 || r.Buckets[2].Seen || !r.Buckets[4].Seen || r.Buckets[4].Visit.Views != 0 || r.Buckets[6].Visit.Visitors != 3 || r.Buckets[3].Visit.Visitors != 10 || r.VisitPrev || r.Since != "2026-12-20" {
			t.Errorf("访问：%+v %+v", r.Sum, r)
		}
		visit("2026-12-10", 30, 6, 2)
		visit("2026-12-16", 999, 99, 9) // 对应今天的那一天，不算
		if r, err = s.Statistics(ctx, forum.Span7Days); err != nil {
			t.Fatal(err)
		}
		if !r.VisitPrev || r.VisitNow.Views != 150 || r.VisitNow.Visitors != 5 || r.VisitOld.Views != 30 || r.VisitOld.Visitors != 1 {
			t.Errorf("和上一段比：%+v %+v %v", r.VisitNow, r.VisitOld, r.VisitPrev)
		}

		for span, want := range map[string]struct {
			n     int
			first time.Time
			users int
		}{
			forum.Span30Days:   {30, at(2026, 11, 24, 0, tokyo), 4},
			forum.Span13Weeks:  {13, at(2026, 9, 24, 0, tokyo), 4},
			forum.Span12Months: {12, at(2026, 1, 1, 0, tokyo), 5},
		} {
			r, err := s.Statistics(ctx, span)
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Buckets) != want.n || !r.Buckets[0].From.Equal(want.first) || r.Sum.Users != want.users {
				t.Errorf("%s：%d 根，从 %v，注册 %d", span, len(r.Buckets), r.Buckets[0].From, r.Sum.Users)
			}
			for i, x := range r.Buckets[1:] {
				if !x.From.Equal(r.Buckets[i].To) {
					t.Errorf("%s：第 %d 根没接上", span, i+1)
				}
			}
			if end := r.Buckets[len(r.Buckets)-1]; !end.From.Before(now) || !end.To.After(now) {
				t.Errorf("%s：最后一根 %v 到 %v", span, end.From, end.To)
			}
		}
		if _, err := s.Statistics(ctx, "99y"); err != forum.ErrSpan {
			t.Errorf("没有这种范围：%v", err)
		}
	})
}

func at(y, m, d, h int, loc *time.Location) time.Time {
	return time.Date(y, time.Month(m), d, h, 0, 0, 0, loc)
}

// 夏令时那天只有 23 或者 25 个小时，柱子照样按日历上的一天切。
func TestStatisticsDST(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ny, err := time.LoadLocation("America/New_York")
		if err != nil {
			t.Skip(err)
		}
		now := time.Date(2026, 11, 3, 1, 0, 0, 0, ny)
		s.Now, s.Loc = func() time.Time { return now }, ny
		r, err := s.Statistics(context.Background(), forum.Span7Days)
		if err != nil {
			t.Fatal(err)
		}
		for i, b := range r.Buckets {
			if h, _, _ := b.From.Clock(); h != 0 || b.From.Day() != at(2026, 10, 28+i, 0, ny).Day() {
				t.Errorf("第 %d 根从 %v 开始", i, b.From)
			}
		}
		if d := r.Buckets[4]; d.To.Sub(d.From) != 25*time.Hour {
			t.Errorf("11 月 1 日是 25 小时：%v", d.To.Sub(d.From))
		}
	})
}

// 智利的夏令时从零点跳到一点，那天没有零点：每根柱子还是各管一天，访问也对得上日期。
func TestStatisticsNoMidnight(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		cl, err := time.LoadLocation("America/Santiago")
		if err != nil {
			t.Skip(err)
		}
		for i := range 9 {
			s.DB().DayStat.Create().SetDay(fmt.Sprintf("2026-09-%02d", i+1)).SetViews(i + 1).SetVisitors(1).ExecX(ctx)
		}
		for _, day := range []int{5, 6, 8} { // 前一天、当天、过了以后
			now := time.Date(2026, 9, day, 15, 0, 0, 0, cl)
			s.Now, s.Loc = func() time.Time { return now }, cl
			r, err := s.Statistics(ctx, forum.Span7Days)
			if err != nil {
				t.Fatal(err)
			}
			for i, b := range r.Buckets {
				want := at(2026, 9, day-6+i, 12, cl)
				if b.From.Format(time.DateOnly) != want.Format(time.DateOnly) || (want.Month() == 9 && b.Visit.Views != want.Day()) || (i > 0 && !b.From.Equal(r.Buckets[i-1].To)) {
					t.Errorf("%d 号看，第 %d 根从 %v 到 %v，打开 %d 次", day, i, b.From, b.To, b.Visit.Views)
				}
			}
		}
	})
}
