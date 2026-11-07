package forum_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

func TestAliasCreature(t *testing.T) {
	// 同一个主题里前 32 个人一定不重样，第 33 个人从头再来、算第二轮。
	for _, id := range []int{1, 2, 7, 100, 12345} {
		seen := map[int]bool{}
		for no := range forum.AnonCreatures {
			c, round := forum.AliasCreature(id, no)
			if round != 0 || c < 0 || c >= forum.AnonCreatures || seen[c] {
				t.Fatalf("主题 %d 的 %d 号：生物 %d 第 %d 轮（重复=%v）", id, no, c, round, seen[c])
			}
			seen[c] = true
		}
		c0, _ := forum.AliasCreature(id, 0)
		c32, r32 := forum.AliasCreature(id, forum.AnonCreatures)
		if c32 != c0 || r32 != 1 {
			t.Fatalf("主题 %d 的 32 号应该是第二轮的 0 号：%d %d", id, c32, r32)
		}
	}
	// 不同主题的楼主不总是同一种。
	kinds := map[int]bool{}
	for id := 1; id <= 40; id++ {
		c, _ := forum.AliasCreature(id, 0)
		kinds[c] = true
	}
	if len(kinds) < 8 {
		t.Fatalf("40 个主题的楼主只有 %d 种生物", len(kinds))
	}
}

func TestAnonymousBoards(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, plain := setup(t, s)
		reg := func(name string) *ent.User {
			u, err := s.Register(ctx, name, name+"@example.com", "password123", "")
			if err != nil {
				t.Fatal(err)
			}
			return u
		}
		alice, bob, carol := reg("alice"), reg("bob"), reg("carol")

		// 用户名不能冒充代号。
		for _, name := range []string{"匿名海獭", "Anonymous", "anonymousotter", "ANONYMOUS-1"} {
			if _, err := s.Register(ctx, name, "x"+fmt.Sprint(len(name))+"@example.com", "password123", ""); err == nil {
				t.Fatalf("%q 不该能注册", name)
			} else {
				formErr(t, err, "username", "err.username_invalid")
			}
		}

		// 建一个匿名版块；名字空着不行。
		if _, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: " ", Anonymous: true}); err == nil {
			t.Fatal("名字空着不该能建")
		} else {
			formErr(t, err, "name", "err.name_empty")
		}
		hole, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Color: "plum", Anonymous: true})
		if err != nil || !hole.Anonymous || hole.Color != "plum" {
			t.Fatalf("hole=%+v err=%v", hole, err)
		}

		// alice 在树洞发帖：主题是匿名的，她是 0 号。
		th, err := s.CreateThread(ctx, alice, hole.ID, "说一件没人知道的事", "我其实不会游泳")
		if err != nil || !th.Anonymous {
			t.Fatalf("th=%+v err=%v", th, err)
		}
		aliases := func() map[int]int {
			t.Helper()
			m, err := s.ThreadAliases(ctx, th.ID)
			if err != nil {
				t.Fatal(err)
			}
			return m
		}
		if m := aliases(); len(m) != 1 || m[alice.ID] != 0 {
			t.Fatalf("发帖以后：%v", m)
		}

		// bob 回帖拿 1 号，carol 先在 bob 的楼里评论拿 2 号；bob 再回、楼主回，编号都不变。
		p2, err := s.Reply(ctx, bob, th.ID, "我也是", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddComment(ctx, carol, p2.ID, "+1", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, bob, th.ID, "再说一句", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, alice, th.ID, "楼主来了", 0); err != nil {
			t.Fatal(err)
		}
		if m := aliases(); len(m) != 3 || m[alice.ID] != 0 || m[bob.ID] != 1 || m[carol.ID] != 2 {
			t.Fatalf("代号：%v", m)
		}
		// 抢到匿名主题的 2 楼不算沙发，第一个主题是匿名的也不发"开荒"。
		check := func(u *ent.User, key string, wantThread int) {
			t.Helper()
			bs, err := s.UserBadges(ctx, u.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range bs {
				if b.Key == key {
					if wantThread < 0 || b.ThreadID != wantThread {
						t.Fatalf("%s 的 %s 挂在主题 %d 上，想要 %d", u.Username, key, b.ThreadID, wantThread)
					}
					return
				}
			}
			if wantThread >= 0 {
				t.Fatalf("%s 应该有 %s", u.Username, key)
			}
		}
		check(bob, forum.BadgeSofa, -1)
		check(alice, forum.BadgeFirstThread, -1)
		// 和楼层挂钩的勋章正好落在匿名楼层上（比如"人缘好"在匿名楼层上凑满），勋章墙上不给链接。
		if err := s.DB().UserBadge.Create().SetUserID(bob.ID).SetBadge(forum.BadgePopular).SetPostID(p2.ID).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		check(bob, forum.BadgePopular, 0)

		// 普通版块的主题不是匿名的，没有代号。
		pt, err := s.CreateThread(ctx, alice, plain.ID, "普通的帖子", "大家好")
		if err != nil || pt.Anonymous {
			t.Fatalf("pt=%+v err=%v", pt, err)
		}
		if _, err := s.Reply(ctx, bob, pt.ID, "你好", 0); err != nil {
			t.Fatal(err)
		}
		if m, err := s.ThreadAliases(ctx, pt.ID); err != nil || len(m) != 0 {
			t.Fatalf("普通主题不该有代号：%v %v", m, err)
		}

		// 并发：好几个人同时第一次回帖、同一个人同时回好几条，编号不重复，一人一个。
		var users []*ent.User
		for i := range 6 {
			users = append(users, reg(fmt.Sprintf("crowd%d", i)))
		}
		var wg sync.WaitGroup
		errs := make(chan error, 3*len(users))
		for _, u := range users {
			for range 3 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, err := s.Reply(ctx, u, th.ID, "路过", 0)
					errs <- err
				}()
			}
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("并发回帖：%v", err)
			}
		}
		m := aliases()
		if len(m) != 3+len(users) {
			t.Fatalf("应该有 %d 个代号：%v", 3+len(users), m)
		}
		nums := map[int]bool{}
		for _, n := range m {
			if nums[n] {
				t.Fatalf("编号重复：%v", m)
			}
			nums[n] = true
		}

		// 个人主页：别人看不到匿名主题和匿名楼层，也不算进数字；本人自己看得到。
		mine, _, err := s.ListThreads(ctx, forum.ListOptions{AuthorID: alice.ID, HideAnon: true})
		if err != nil || len(mine) != 1 || mine[0].ID != pt.ID {
			t.Fatalf("别人看 alice 的主题：%v %v", mine, err)
		}
		mine, _, err = s.ListThreads(ctx, forum.ListOptions{AuthorID: alice.ID})
		if err != nil || len(mine) != 2 {
			t.Fatalf("alice 自己看：%v %v", mine, err)
		}
		reps, _, err := s.UserReplies(ctx, bob.ID, 1, false)
		if err != nil || len(reps) != 1 || reps[0].ThreadID != pt.ID {
			t.Fatalf("别人看 bob 的回复：%v %v", reps, err)
		}
		if reps, _, err = s.UserReplies(ctx, bob.ID, 1, true); err != nil || len(reps) != 3 {
			t.Fatalf("bob 自己看：%v %v", reps, err)
		}
		st, err := s.UserStatsOf(ctx, bob.ID, false)
		if err != nil || st.Threads != 0 || st.Replies != 1 {
			t.Fatalf("别人看 bob 的数字：%+v %v", st, err)
		}
		if st, err = s.UserStatsOf(ctx, alice.ID, true); err != nil || st.Threads != 2 || st.Replies != 1 {
			t.Fatalf("alice 自己看的数字：%+v %v", st, err)
		}

		// 匿名主题里不发和楼层挂钩的勋章：alice 的"开荒"挂在普通主题上，bob 的"沙发"也是。
		check(alice, forum.BadgeFirstThread, pt.ID)
		check(bob, forum.BadgeSofa, pt.ID)
		for _, u := range users {
			check(u, forum.BadgeSofa, -1)
		}

		// 星砂流水：AnonPostThreads 认出匿名主题里的楼层（删掉的也算），普通楼层不在里面。
		pp, err := s.Posts(ctx, pt, 1)
		if err != nil {
			t.Fatal(err)
		}
		mp, err := s.AnonPostThreads(ctx, []int{p2.ID, pp[0].ID, 999999})
		if err != nil || len(mp) != 1 || mp[p2.ID] != th.ID {
			t.Fatalf("AnonPostThreads：%v %v", mp, err)
		}

		// 版块改回普通：以前的匿名主题还是匿名，以后的新主题不匿名。改的时候路径不变。
		if _, err := s.UpdateBoard(ctx, hole.ID, forum.BoardInput{Slug: "other", Name: "树洞", Color: "nope", Description: "随便说"}); err != nil {
			t.Fatal(err)
		}
		hole, err = s.Board(ctx, hole.ID)
		if err != nil || hole.Anonymous || hole.Slug != "hole" || hole.Color != "ink" || hole.Description != "随便说" {
			t.Fatalf("改完：%+v %v", hole, err)
		}
		if _, err := s.UpdateBoard(ctx, hole.ID, forum.BoardInput{Name: strings.Repeat("长", 31)}); err == nil {
			t.Fatal("名字太长不该能改")
		}
		if th, err = s.Thread(ctx, th.ID); err != nil || !th.Anonymous {
			t.Fatalf("老主题应该还是匿名的：%+v %v", th, err)
		}
		nt, err := s.CreateThread(ctx, bob, hole.ID, "现在不匿名了", "是的")
		if err != nil || nt.Anonymous {
			t.Fatalf("nt=%+v err=%v", nt, err)
		}

		// 匿名主题挪到普通版块，还是匿名的；普通主题挪进匿名版块，也不会变成匿名。
		if _, err := s.UpdateBoard(ctx, hole.ID, forum.BoardInput{Name: "树洞", Anonymous: true}); err != nil {
			t.Fatal(err)
		}
		if moved, err := s.MoveThread(ctx, admin, th.ID, plain.ID); err != nil || !moved.Anonymous {
			t.Fatalf("挪出去：%+v %v", moved, err)
		}
		if moved, err := s.MoveThread(ctx, admin, pt.ID, hole.ID); err != nil || moved.Anonymous {
			t.Fatalf("挪进来：%+v %v", moved, err)
		}
		if _, err := s.Reply(ctx, carol, pt.ID, "挪过来了", 0); err != nil {
			t.Fatal(err)
		}
		if m, _ := s.ThreadAliases(ctx, pt.ID); len(m) != 0 {
			t.Fatalf("挪进匿名版块的普通主题不该有代号：%v", m)
		}
	})
}

func TestQuoteTextAnon(t *testing.T) {
	l := forum.QuoteLabels{Image: "[图片]", Code: "[代码]"}
	got := forum.QuoteTextAnon("匿名*海_獭[1]", 3, "/t/1#f3", "你好\n世界", l)
	want := "> **匿名海獭1** [#3](/t/1#f3)\n>\n> 你好\n> 世界\n\n"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if strings.Contains(got, "@") {
		t.Fatal("匿名引用不该带 @")
	}
}
