package forum_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/changelog"
	"sunkenstar/internal/forum"
)

func TestThreadViews(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		u, b := setup(t, s)
		var ids []int
		for i := range 3 {
			th, err := s.CreateThread(ctx, u, b.ID, fmt.Sprint("主题", i), "内容")
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, th.ID)
		}
		views := func(id int) int {
			t.Helper()
			th, err := s.ThreadFor(ctx, id, nil)
			if err != nil {
				t.Fatal(err)
			}
			return forum.ViewsOf(th)
		}
		save := func() {
			t.Helper()
			if err := s.SaveViews(ctx); err != nil {
				t.Fatal(err)
			}
		}

		// 三个游客、一个用户，各刷新了几次；用户换了网络还是一个人。
		for i := range 3 {
			for range 4 {
				s.See(ids[0], 0, fmt.Sprint("198.51.100.", i))
			}
		}
		s.See(ids[0], u.ID, "a")
		s.See(ids[0], u.ID, "b")
		s.See(ids[1], u.ID, "a")
		if got := views(ids[0]); got != 0 {
			t.Fatalf("还没存就有 %d 次", got)
		}
		save()
		save() // 没有新的，不会再加一遍
		if a, b, c := views(ids[0]), views(ids[1]), views(ids[2]); a != 4 || b != 1 || c != 0 {
			t.Fatalf("看过 %d、%d、%d 次，应为 4、1、0", a, b, c)
		}

		// 半小时里再来不算，过了半小时再来算。
		now = now.Add(29 * time.Minute)
		s.See(ids[0], u.ID, "a")
		save()
		if got := views(ids[0]); got != 4 {
			t.Fatalf("半小时里又算了：%d", got)
		}
		now = now.Add(time.Minute)
		s.See(ids[0], u.ID, "a")
		s.See(ids[0], 0, "198.51.100.0")
		// 刚看完就从数据库里删掉了的主题：别的照样存
		s.See(ids[2], 0, "x")
		s.See(999999, 0, "x")
		if err := s.DB().Thread.DeleteOneID(ids[2]).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		save()
		if got := views(ids[0]); got != 6 {
			t.Fatalf("过了半小时：%d 次，应为 6", got)
		}
		// 列表里也带着
		ts, _, err := s.ListThreads(ctx, forum.ListOptions{Sort: forum.SortNew, Page: 1})
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range ts {
			if want := map[int]int{ids[0]: 6, ids[1]: 1}[x.ID]; forum.ViewsOf(x) != want {
				t.Errorf("列表里主题 %d 是 %d 次，应为 %d", x.ID, forum.ViewsOf(x), want)
			}
		}
		// 不进变更日志，删主题时跟着删
		if n, err := s.DB().ChangeLog.Query().Where(changelog.Entity(ent.TypeThreadView)).Count(ctx); err != nil || n != 0 {
			t.Fatalf("变更日志里有 %d 条：%v", n, err)
		}
		if err := s.DB().Thread.DeleteOneID(ids[0]).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if n, err := s.DB().ThreadView.Query().Count(ctx); err != nil || n != 1 {
			t.Fatalf("还剩 %d 行，应为 1：%v", n, err)
		}
	})
}

// 比回复还少的是升级以前没数过，不显示。
func TestViewsOf(t *testing.T) {
	th := &ent.Thread{ReplyCount: 5}
	if forum.ViewsOf(nil) != 0 || forum.ViewsOf(th) != 0 {
		t.Fatal("没有数字时应为 0")
	}
	for n, want := range map[int]int{3: 0, 5: 0, 6: 6} {
		th.Edges.View = &ent.ThreadView{Views: n}
		if got := forum.ViewsOf(th); got != want {
			t.Errorf("回复 5 次、看过 %d 次：%d，应为 %d", n, got, want)
		}
	}
}

// 很多人同时来看，同时在存：一次都不能少。
func TestThreadViewsTogether(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, b := setup(t, s)
		th, err := s.CreateThread(ctx, u, b.ID, "主题", "内容")
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				for j := range 25 {
					s.See(th.ID, 0, fmt.Sprint(i, ".", j))
					if j%8 == 0 {
						if err := s.SaveViews(ctx); err != nil {
							t.Error(err)
						}
					}
				}
			})
		}
		wg.Wait()
		if err := s.SaveViews(ctx); err != nil {
			t.Fatal(err)
		}
		if th, err = s.ThreadFor(ctx, th.ID, nil); err != nil || forum.ViewsOf(th) != 200 {
			t.Fatalf("看过 %d 次，应为 200：%v", forum.ViewsOf(th), err)
		}
	})
}
