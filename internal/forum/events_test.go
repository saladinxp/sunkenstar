package forum_test

import (
	"context"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// 回帖、@ 人、楼中楼都会发出实时事件；发不出去的（被锁、内容不合格）不发。
func TestEvents(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		// 固定在中午，免得凌晨跑测试时多发一枚夜猫子。
		noon := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return noon }
		s.Loc = time.UTC
		var mu sync.Mutex
		var got []forum.Event
		badges := map[int]int{} // 勋章事件单独数：谁的铃铛因为新勋章刷新了几次
		s.Events = func(e forum.Event) {
			mu.Lock()
			defer mu.Unlock()
			if e.Kind == forum.EventBadge {
				for _, id := range e.Users {
					badges[id]++
				}
				return
			}
			got = append(got, e)
		}
		take := func() []forum.Event {
			mu.Lock()
			defer mu.Unlock()
			out := got
			got = nil
			return out
		}

		op := register(t, s, "阿猫")
		dog := register(t, s, "小狗子")
		mochi := register(t, s, "Mochi")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		// 每注册一个人发一条“有人注册”，别的没有。
		ev := take()
		if len(ev) != 3 {
			t.Fatalf("三个人注册应该是三条：%+v", ev)
		}
		for i, u := range []*ent.User{op, dog, mochi} {
			if ev[i].Kind != forum.EventUser || !slices.Equal(ev[i].Users, []int{u.ID}) {
				t.Fatalf("第 %d 个人注册的事件不对：%+v", i+1, ev[i])
			}
		}
		boards, _ := s.Boards(ctx)
		th, err := s.CreateThread(ctx, op, boards[0].ID, "实时测试", "1 楼")
		if err != nil {
			t.Fatal(err)
		}
		// 没 @ 人的新主题只有“有新主题”这一条，谁的铃铛都不刷新。
		if ev := take(); len(ev) != 1 || ev[0].Kind != forum.EventThread || ev[0].ThreadID != th.ID || ev[0].ActorID != op.ID {
			t.Fatalf("没 @ 人的新主题应该只有一条“有新主题”：%+v", ev)
		}

		// 小狗子回帖并 @Mochi：主题收到新楼层，楼主和 Mochi 的铃铛要刷新。
		f2, err := s.Reply(ctx, dog, th.ID, "沙发 @Mochi", 0)
		if err != nil {
			t.Fatal(err)
		}
		ev = take()
		if len(ev) != 2 {
			t.Fatalf("应该有一条新回复、一条通知：%+v", ev)
		}
		if r := ev[0]; r.Kind != forum.EventReply || r.ThreadID != th.ID || r.Floor != f2.Floor || r.ActorID != dog.ID {
			t.Fatalf("新回复事件不对：%+v", r)
		}
		n := ev[1]
		slices.Sort(n.Users)
		if n.Kind != forum.EventNotify || !slices.Equal(n.Users, []int{op.ID, mochi.ID}) {
			t.Fatalf("通知事件应该发给楼主和 Mochi：%+v", n)
		}

		// 楼主自己回帖：主题有新楼层，但没有人要收通知。
		if _, err := s.Reply(ctx, op, th.ID, "楼主自己顶一下", 0); err != nil {
			t.Fatal(err)
		}
		if ev := take(); len(ev) != 1 || ev[0].Kind != forum.EventReply || ev[0].Floor != 3 {
			t.Fatalf("自己回自己只有新回复事件：%+v", ev)
		}

		// 楼中楼：给 Webhook 说一声，再刷新被评论的人的铃铛，不算新楼层。
		c, err := s.AddComment(ctx, mochi, f2.ID, "同意", 0)
		if err != nil {
			t.Fatal(err)
		}
		if ev = take(); len(ev) != 2 || ev[0].Kind != forum.EventHook || ev[0].Name != forum.HookComment || ev[0].ID != c.ID {
			t.Fatalf("应该先说有新楼中楼：%+v", ev)
		}
		if ev[1].Kind != forum.EventNotify || !slices.Equal(ev[1].Users, []int{dog.ID}) {
			t.Fatalf("楼中楼应该只通知 2 楼作者：%+v", ev)
		}

		// 回帖失败（内容为空）时什么都不发。
		if _, err := s.Reply(ctx, dog, th.ID, "   ", 0); err == nil {
			t.Fatal("空回帖应该失败")
		}
		if ev := take(); len(ev) != 0 {
			t.Fatalf("失败的回帖不应该发事件：%+v", ev)
		}

		// 勋章：三个人都是元老；楼主开荒；小狗子抢到沙发。
		mu.Lock()
		defer mu.Unlock()
		if want := map[int]int{op.ID: 2, dog.ID: 2, mochi.ID: 1}; !maps.Equal(badges, want) {
			t.Fatalf("勋章事件不对：%v，应该是 %v", badges, want)
		}
	})
}
