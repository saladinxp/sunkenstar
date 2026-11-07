package forum_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/forum"
)

func TestDraws(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		reg := func(name string) *ent.User {
			u, err := s.Register(ctx, name, name+"@example.com", "password123", "")
			if err != nil {
				t.Fatal(err)
			}
			return u
		}
		alice, bob, carol, dave, erin := reg("alice"), reg("bob"), reg("carol"), reg("dave"), reg("erin")

		th, err := s.CreateThread(ctx, alice, b.ID, "回复本帖抽三位送书", "周五晚上抽")
		if err != nil {
			t.Fatal(err)
		}
		// 2 楼 bob，3 楼 carol，4 楼 bob，5 楼 alice（楼主），6 楼 dave，7 楼 erin（删掉）
		posts := map[int]*ent.Post{}
		for i, u := range []*ent.User{bob, carol, bob, alice, dave, erin} {
			p, err := s.Reply(ctx, u, th.ID, "我要", 0)
			if err != nil {
				t.Fatal(err)
			}
			posts[i+2] = p
		}
		if _, _, err := s.DeletePost(ctx, admin, posts[7].ID, ""); err != nil {
			t.Fatal(err)
		}
		// carol 先评论 bob 的 2 楼，bob 收到一条评论通知；抽中 2 楼以后这条换成抽楼的通知。
		if _, err := s.AddComment(ctx, carol, posts[2].ID, "恭喜", 0); err != nil {
			t.Fatal(err)
		}

		// 只有楼主和版主能抽。
		all := forum.DrawInput{Count: 3, OnePerUser: true, SkipAuthor: true}
		if _, err := s.Draw(ctx, carol, th.ID, all); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("别人不能抽：%v", err)
		}
		if _, err := s.Draw(ctx, nil, th.ID, all); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("没登录不能抽：%v", err)
		}
		if _, err := s.Draw(ctx, alice, 9999, all); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("没有的主题：%v", err)
		}
		// 条件不对。
		_, err = s.Draw(ctx, alice, th.ID, forum.DrawInput{Count: 0})
		formErr(t, err, "count", "err.draw_count")
		_, err = s.Draw(ctx, alice, th.ID, forum.DrawInput{Count: forum.MaxDrawCount + 1})
		formErr(t, err, "count", "err.draw_count")
		_, err = s.Draw(ctx, alice, th.ID, forum.DrawInput{Count: 1, MaxFloor: 1})
		formErr(t, err, "max_floor", "err.draw_floor")

		// 每人一次、不算楼主：bob（2 楼）、carol（3 楼）、dave（6 楼）三个人，删掉的 7 楼不算。
		s.Rand = func(n int) int { return n - 1 } // 每次挑剩下的最后一个
		d, err := s.Draw(ctx, alice, th.ID, forum.DrawInput{Count: 2, OnePerUser: true, SkipAuthor: true})
		if err != nil {
			t.Fatal(err)
		}
		if d.Candidates != 3 || d.MaxFloor != 7 || d.Count != 2 || !d.OnePerUser || !d.SkipAuthor {
			t.Fatalf("记录不对：%+v", d)
		}
		ds, err := s.Draws(ctx, th.ID)
		if err != nil || len(ds) != 1 {
			t.Fatal(ds, err)
		}
		floors := func(d *ent.Draw) []int {
			var out []int
			for _, w := range d.Edges.Winners {
				out = append(out, w.Floor)
			}
			return out
		}
		// [2 3 6]：第一次挑最后一个，6 和 2 换位置成了 [6 3 2]；第二次从 [3 2] 里挑最后一个，抽中 2。显示时按楼层排。
		if got := floors(ds[0]); !slices.Equal(got, []int{2, 6}) || ds[0].Edges.User.ID != alice.ID || ds[0].Edges.Winners[0].Edges.User.ID != bob.ID {
			t.Fatalf("抽中的不对：%v", got)
		}

		// 版主也能抽；抽的数比符合条件的多时全部抽中；截止楼层比最新的大时按最新的算。
		s.Rand = nil
		d, err = s.Draw(ctx, admin, th.ID, forum.DrawInput{Count: 10, MaxFloor: 100, OnePerUser: true, SkipAuthor: true})
		if err != nil {
			t.Fatal(err)
		}
		ds, _ = s.Draws(ctx, th.ID)
		if got := floors(ds[1]); d.MaxFloor != 7 || !slices.Equal(got, []int{2, 3, 6}) {
			t.Fatalf("应该全部抽中：%v，截止 %d", got, d.MaxFloor)
		}
		// 不去重、算楼主、只到 5 楼：2、3、4、5 四层。
		d, err = s.Draw(ctx, alice, th.ID, forum.DrawInput{Count: 4, MaxFloor: 5})
		if err != nil {
			t.Fatal(err)
		}
		ds, _ = s.Draws(ctx, th.ID)
		if got := floors(ds[2]); d.Candidates != 4 || !slices.Equal(got, []int{2, 3, 4, 5}) {
			t.Fatalf("不去重时：%v，候选 %d", got, d.Candidates)
		}

		// 被抽中的楼层。
		won, err := s.DrawnPosts(ctx, th.ID)
		if err != nil {
			t.Fatal(err)
		}
		for f, want := range map[int]bool{2: true, 3: true, 4: true, 5: true, 6: true, 7: false} {
			if won[posts[f].ID] != want {
				t.Errorf("%d 楼抽中 = %v，应该 %v", f, won[posts[f].ID], want)
			}
		}

		// 通知：bob 的 2 楼原来的评论通知换成了抽楼的；楼主抽中自己的楼层不通知自己。
		kinds := func(u *ent.User) map[int]notification.Kind {
			ns, _, err := s.Notifications(ctx, u.ID, 1)
			if err != nil {
				t.Fatal(err)
			}
			m := map[int]notification.Kind{}
			for _, n := range ns {
				m[n.PostID] = n.Kind
			}
			return m
		}
		if k := kinds(bob); k[posts[2].ID] != notification.KindDraw || k[posts[4].ID] != notification.KindDraw {
			t.Fatalf("bob 的通知：%v", k)
		}
		if k := kinds(dave); k[posts[6].ID] != notification.KindDraw {
			t.Fatalf("dave 的通知：%v", k)
		}
		if k := kinds(alice); k[posts[5].ID] == notification.KindDraw {
			t.Fatal("楼主抽中自己不该收到通知")
		}

		// 没有回复的主题、上限、删掉的主题。
		empty, _ := s.CreateThread(ctx, alice, b.ID, "没人回", "抽谁呢")
		_, err = s.Draw(ctx, alice, empty.ID, all)
		formErr(t, err, "draw", "err.draw_none")
		for len(ds) < forum.MaxDraws {
			if _, err := s.Draw(ctx, alice, th.ID, all); err != nil {
				t.Fatal(err)
			}
			ds, _ = s.Draws(ctx, th.ID)
		}
		_, err = s.Draw(ctx, alice, th.ID, all)
		formErr(t, err, "draw", "err.draw_limit")
		if _, err := s.DeleteThread(ctx, admin, empty.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Draw(ctx, admin, empty.ID, all); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("删掉的主题不能抽：%v", err)
		}
		if forum.CanDraw(bob, th) || !forum.CanDraw(alice, th) || !forum.CanDraw(admin, th) || forum.CanDraw(nil, th) {
			t.Fatal("CanDraw 不对")
		}
	})
}
