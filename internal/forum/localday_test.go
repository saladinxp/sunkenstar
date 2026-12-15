package forum_test

import (
	"context"
	"testing"
	"time"

	"sunkenstar/internal/forum"
)

// 站点时区不是 UTC 时，"今天"从当地的零点算起。SQLite 按文字比时间，两边的时区写法不一样就会比错：
// 东八区早上八点以前发的帖子曾经不算在今天里，每天最多发几个、按日期找帖、日榜都跟着错。
func TestLocalDay(t *testing.T) {
	for name, hours := range map[string]int{"east": 9, "west": -5} {
		t.Run(name, func(t *testing.T) {
			forEachDB(t, func(t *testing.T, s *forum.Service) {
				ctx := context.Background()
				zone := time.FixedZone(name, hours*3600)
				today := time.Date(2026, 5, 2, 0, 0, 0, 0, zone)
				now := today.Add(-10 * time.Minute) // 前一天 23:50
				s.Now = func() time.Time { return now.UTC() }
				s.SetZone(zone)
				admin, b := setup(t, s)
				ann := register(t, s, "ann")
				old, err := s.CreateThread(ctx, ann, b.ID, "昨天的主题", "正文")
				if err != nil {
					t.Fatal(err)
				}
				if err := s.SetPostRules(ctx, admin, forum.PostRulesInput{Threads: 1}); err != nil {
					t.Fatal(err)
				}
				now = today.Add(10 * time.Minute)
				if _, err := s.CreateThread(ctx, ann, b.ID, "今天的主题", "正文"); err != nil {
					t.Fatal("昨天发的不算今天的", err)
				}
				if _, err := s.Reply(ctx, admin, old.ID, "今天的回帖", 0); err != nil {
					t.Fatal(err)
				}
				for _, h := range []time.Duration{time.Hour, 8 * time.Hour, 23 * time.Hour} {
					now = today.Add(h)
					if _, err := s.CreateThread(ctx, ann, b.ID, "今天的第二个", "正文"); fieldErr(err, "body") == "" {
						t.Fatalf("过了 %s：今天已经发过一个了 %v", h, err)
					}
					got, _, err := s.FindThreads(ctx, admin, forum.PostFilter{From: today, To: today.AddDate(0, 0, 1)})
					if err != nil {
						t.Fatal(err)
					}
					if len(got) != 1 || got[0].Title != "今天的主题" {
						t.Errorf("过了 %s：按日期找到 %d 个", h, len(got))
					}
					r, err := s.Rankings(ctx, forum.PeriodDay)
					if err != nil {
						t.Fatal(err)
					}
					if len(r.Hot) != 1 || r.Hot[0].Thread.ID != old.ID {
						t.Errorf("过了 %s：今天的热帖榜有 %d 个", h, len(r.Hot))
					}
				}
			})
		})
	}
}
