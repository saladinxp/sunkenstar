package forum_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/hook"
)

func TestHookJobs(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Now()
		s.Now = func() time.Time { return now }
		const most = 5
		add := func(n int, last map[string]int) (dropped int) {
			t.Helper()
			var to []forum.HookTo
			for id, l := range last {
				to = append(to, forum.HookTo{ID: id, Last: l, Max: most})
			}
			d, err := s.QueueHook(ctx, to, hook.Message{ID: fmt.Sprint("d", n), Event: forum.HookPost, JSON: []byte(`{"n":"<字>"}`), Text: fmt.Sprint("第", n, "条\n第二行")})
			if err != nil {
				t.Fatal(err)
			}
			return d["a"]
		}
		waiting := func(a, b int) {
			t.Helper()
			w, err := s.HookWaiting(ctx)
			if err != nil || w["a"] != a || w["b"] != b {
				t.Fatalf("还排着 %v %v，应为 a %d、b %d", w, err, a, b)
			}
		}
		waiting(0, 0)
		both := map[string]int{"a": 0, "b": 0}
		for i := 1; i <= 3; i++ {
			add(i, both)
		}
		waiting(3, 3)
		js, err := s.HookJobs(ctx, "a", 0, 2)
		if err != nil || len(js) != 2 || js[0].Delivery != "d1" || js[1].Delivery != "d2" || js[0].Payload != `{"n":"<字>"}` || js[0].Message != "第1条\n第二行" || js[0].Event != forum.HookPost {
			t.Fatalf("取出来的不对：%v %v", js, err)
		}
		last := js[1].ID
		if js, err = s.HookJobs(ctx, "a", last, 9); err != nil || len(js) != 1 || js[0].Delivery != "d3" {
			t.Fatalf("接着取的不对：%v %v", js, err)
		}
		if err := s.DropHookJobs(ctx, "a", 0, last); err != nil {
			t.Fatal(err)
		}
		waiting(1, 3) // 别的地址的不动

		// 排满了丢最早的；正在发的不算排着的，不丢
		sending := map[string]int{"a": js[0].ID}
		for i := range most {
			if n := add(100+i, sending); n != 0 {
				t.Fatalf("第 %d 条：还没满就丢了 %d 条", i, n)
			}
		}
		waiting(most+1, 3)
		if n := add(999, sending); n != 1 {
			t.Fatalf("满了应该丢 1 条，丢了 %d", n)
		}
		waiting(most+1, 3)
		if js, err = s.HookJobs(ctx, "a", 0, 2); err != nil || js[0].Delivery != "d3" || js[1].Delivery != "d101" {
			t.Fatalf("丢错了：%v %v", js, err)
		}

		// 放太久的不要了，新的留着
		now = now.Add(forum.HookJobKeep - time.Minute)
		add(1000, map[string]int{"b": 0})
		if n, err := s.ExpireHookJobs(ctx, "b"); err != nil || n != 0 {
			t.Fatalf("还没到时候：%d %v", n, err)
		}
		now = now.Add(2 * time.Minute)
		if n, err := s.ExpireHookJobs(ctx, "b"); err != nil || n != 3 {
			t.Fatalf("应该丢 3 条：%d %v", n, err)
		}
		waiting(most+1, 1)
		if err := s.DropHookJobs(ctx, "a", 0, 0); err != nil {
			t.Fatal(err)
		}
		waiting(0, 1)

		// 只删中间的
		for i := 1; i <= 3; i++ {
			add(i, map[string]int{"a": 0})
		}
		if js, err = s.HookJobs(ctx, "a", 0, 9); err != nil || len(js) != 3 {
			t.Fatal(js, err)
		}
		if err := s.DropHookJobs(ctx, "a", js[0].ID, js[1].ID); err != nil {
			t.Fatal(err)
		}
		if js, err = s.HookJobs(ctx, "a", 0, 9); err != nil || len(js) != 2 || js[0].Delivery != "d1" || js[1].Delivery != "d3" {
			t.Fatalf("应该只剩两头的：%v %v", js, err)
		}
	})
}
