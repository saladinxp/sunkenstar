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

func TestReads(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		op, b := setup(t, s)
		me, err := s.Register(ctx, "看帖的", "me@example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		make := func(title string, replies int) *ent.Thread {
			t.Helper()
			th, err := s.CreateThread(ctx, op, b.ID, title, "内容")
			if err != nil {
				t.Fatal(err)
			}
			for i := range replies {
				if _, err := s.Reply(ctx, op, th.ID, fmt.Sprint("回复", i), 0); err != nil {
					t.Fatal(err)
				}
			}
			if th, err = s.ThreadFor(ctx, th.ID, nil); err != nil {
				t.Fatal(err)
			}
			return th
		}
		save := func() {
			t.Helper()
			if err := s.SaveReads(ctx); err != nil {
				t.Fatal(err)
			}
		}
		state := func(u *ent.User, ts ...*ent.Thread) *forum.ReadState {
			t.Helper()
			st, err := s.ReadsOf(ctx, u, ts...)
			if err != nil {
				t.Fatal(err)
			}
			return st
		}
		want := func(st *forum.ReadState, th *ent.Thread, at, unread, next int, done, unseen bool) {
			t.Helper()
			if st.At(th) != at || st.Unread(th) != unread || st.Next(th) != next || st.Done(th) != done || st.Unseen(th) != unseen {
				t.Errorf("%s：读到 %d、未读 %d、下一层 %d、看完 %v、没看过 %v；应为 %d、%d、%d、%v、%v", th.Title,
					st.At(th), st.Unread(th), st.Next(th), st.Done(th), st.Unseen(th), at, unread, next, done, unseen)
			}
		}

		old := make("升级以前的", 2)
		// 刚升级上来、还没开始记：以前的帖子不知道看没看过，都不标
		want(state(me, old), old, 0, 0, 1, false, false)
		save()
		want(state(me, old), old, 0, 0, 1, false, false)

		now = now.Add(time.Hour)
		a, c := make("新的", 5), make("另一个", 0)
		want(state(me, a, c), a, 0, 0, 1, false, true)
		want(state(op, a), a, 0, 0, 1, false, false) // 自己发的不标
		want(state(nil, a), a, 0, 0, 1, false, false)

		// 还没存就算数；往回翻不会变少；比最新一层还大的不算；没登录的、乱写的不管
		s.MarkRead(me.ID, a, 3)
		s.MarkRead(me.ID, a, 2)
		s.MarkRead(me.ID, c, 99)
		s.MarkRead(0, a, 3)
		s.MarkRead(me.ID, a, 0)
		s.MarkRead(me.ID, a, -5)
		for range 2 { // 存以前、存以后一样
			st := state(me, a, c)
			want(st, a, 3, 3, 4, false, false)
			want(st, c, 1, 0, 1, true, false)
			save()
		}
		if n := s.DB().ThreadRead.Query().CountX(ctx); n != 2 {
			t.Fatalf("存了 %d 行，应为 2", n)
		}
		// 存着的比这次的大，不会变小
		s.MarkRead(me.ID, a, 1)
		want(state(me, a), a, 3, 3, 4, false, false)
		save()
		want(state(me, a), a, 3, 3, 4, false, false)
		s.MarkRead(me.ID, a, 6)
		save()
		want(state(me, a), a, 6, 0, 1, true, false)
		if _, err := s.Reply(ctx, op, a.ID, "又回了一条", 0); err != nil {
			t.Fatal(err)
		}
		if a, err = s.ThreadFor(ctx, a.ID, nil); err != nil {
			t.Fatal(err)
		}
		want(state(me, a), a, 6, 1, 7, false, false)
		want(state(op, a), a, 0, 0, 1, false, false) // 各记各的

		// 自己回的那层：前面的都看过了就一起算，中间有别人的没看就不动
		f := make("我来回的", 1)
		mine := func(want int) {
			t.Helper()
			if _, err := s.Reply(ctx, me, f.ID, "我回一句", 0); err != nil {
				t.Fatal(err)
			}
			if f, err = s.ThreadFor(ctx, f.ID, nil); err != nil {
				t.Fatal(err)
			}
			if got := state(me, f).At(f); got != want {
				t.Errorf("回了第 %d 层以后算看到 %d 层，应为 %d", f.ReplyCount+1, got, want)
			}
		}
		mine(0) // 没打开过（用接口回的）
		s.MarkRead(me.ID, f, 2)
		mine(2) // 3 楼没看
		s.MarkRead(me.ID, f, 4)
		mine(5)
		mine(6)
		s.DB().Thread.DeleteOneID(f.ID).ExecX(ctx)

		// 发出来一个星期还没看过的不再标；后来才注册的人，注册以前的不标
		now = now.Add(24 * time.Hour)
		late, err := s.Register(ctx, "后来的", "late@example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		d := make("第三个", 0)
		want(state(late, a, d), a, 0, 0, 1, false, false)
		now = now.Add(time.Minute)
		e := make("第四个", 0)
		want(state(late, e), e, 0, 0, 1, false, true)
		now = now.Add(8 * 24 * time.Hour)
		want(state(late, e), e, 0, 0, 1, false, false)

		// 刚看完就注销了的人、删掉了的主题：别的照样存，注销的人什么都不留
		s.MarkRead(late.ID, e, 1)
		save()
		s.MarkRead(late.ID, d, 1)
		s.MarkRead(me.ID, e, 1)
		s.MarkRead(me.ID, d, 1)
		if err := s.DeleteAccount(ctx, late, late.Username, "password123"); err != nil {
			t.Fatal(err)
		}
		if err := s.DB().Thread.DeleteOneID(d.ID).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		save()
		if n := s.DB().ThreadRead.Query().CountX(ctx); n != 3 {
			t.Fatalf("还有 %d 行，应为 3（me 看过的 a、c、e）", n)
		}
		want(state(me, e), e, 1, 0, 1, true, false)

		// 不进变更日志；很久没再打开的删掉
		if n, err := s.DB().ChangeLog.Query().Where(changelog.Entity(ent.TypeThreadRead)).Count(ctx); err != nil || n != 0 {
			t.Fatalf("变更日志里有 %d 条：%v", n, err)
		}
		now = now.Add(forum.ReadKeep - time.Hour)
		if n, err := s.CleanupReads(ctx); err != nil || n != 2 {
			t.Fatalf("清理了 %d 行，应为 2（a 和 c）：%v", n, err)
		}
		want(state(me, a), a, 0, 0, 1, false, false)
	})
}

// 一边看一边存一边查：什么时候查都不会比已经看到的少。
func TestReadsTogether(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, b := setup(t, s)
		th, err := s.CreateThread(ctx, u, b.ID, "主题", "内容")
		if err != nil {
			t.Fatal(err)
		}
		th.ReplyCount = 200
		var wg sync.WaitGroup
		stop := make(chan struct{})
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					if err := s.SaveReads(ctx); err != nil {
						t.Error(err)
						return
					}
				}
			}
		})
		for f := 1; f <= 200; f++ {
			s.MarkRead(u.ID, th, f)
			st, err := s.ReadsOf(ctx, u, th)
			if err != nil {
				t.Fatal(err)
			}
			if st.At(th) != f {
				t.Fatalf("看到了 %d 层，查出来是 %d", f, st.At(th))
			}
		}
		close(stop)
		wg.Wait()
	})
}

// 接着看：没看过的在前，同一个版块的在前；看完了的、自己发的、屏蔽的人发的、看不到的不推荐。
func TestMore(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		op, b := setup(t, s)
		bs, err := s.Boards(ctx)
		if err != nil || len(bs) < 2 {
			t.Fatal("要两个版块", err)
		}
		me, err := s.Register(ctx, "看帖的", "me@example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		bad, err := s.Register(ctx, "讨厌的人", "bad@example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetBlock(ctx, me, bad, true); err != nil {
			t.Fatal(err)
		}
		score := 100.0
		make := func(title string, u *ent.User, board int) *ent.Thread {
			t.Helper()
			th, err := s.CreateThread(ctx, u, board, title, "内容")
			if err != nil {
				t.Fatal(err)
			}
			score-- // 先建的热一些
			return s.DB().Thread.UpdateOne(th).SetHotScore(score).SaveX(ctx)
		}
		now := make("正在看的", op, b.ID)
		far := make("别的版块的", op, bs[1].ID)
		make("我发的", me, b.ID)
		make("讨厌的人发的", bad, b.ID)
		done, half := make("看完了的", op, b.ID), make("有新回复的", op, b.ID)
		near := make("同版块没看过的", op, b.ID)
		pin := make("置顶的", op, b.ID)
		gone := make("删掉的", op, b.ID)
		if _, err := s.SetPinned(ctx, op, pin.ID, true); err != nil {
			t.Fatal(err)
		}
		s.DB().Thread.UpdateOne(gone).SetDeletedAt(s.Now()).ExecX(ctx)
		s.MarkRead(me.ID, done, 1)
		s.MarkRead(me.ID, half, 1)
		if _, err := s.Reply(ctx, op, half.ID, "新回复", 0); err != nil {
			t.Fatal(err)
		}
		s.DB().Thread.UpdateOneID(half.ID).SetHotScore(96).ExecX(ctx) // 回帖会重算热度
		pick := func(u *ent.User) (out []string) {
			t.Helper()
			here, err := s.MoreFrom(ctx, b.ID)
			if err != nil {
				t.Fatal(err)
			}
			all, err := s.MoreFrom(ctx, 0)
			if err != nil {
				t.Fatal(err)
			}
			ts, _, err := s.More(ctx, u, now, here, all)
			if err != nil {
				t.Fatal(err)
			}
			for _, x := range ts {
				if x.Edges.Board == nil {
					t.Fatal("没带版块")
				}
				out = append(out, x.Title)
			}
			return out
		}
		if got, want := fmt.Sprint(pick(me)), fmt.Sprint([]string{near.Title, far.Title, half.Title}); got != want {
			t.Errorf("推荐了 %s，应为 %s", got, want)
		}
		// 游客没有看过的，按热度排，同版块在前，最多 MoreMax 个
		if got := pick(nil); len(got) != forum.MoreMax || got[0] != "我发的" {
			t.Errorf("给游客推荐了 %q", got)
		}
		// 别的版块变成只有版主能看的：不再推荐
		s.DB().Board.UpdateOneID(bs[1].ID).SetViewAccess("staff").ExecX(ctx)
		if got, want := fmt.Sprint(pick(me)), fmt.Sprint([]string{near.Title, half.Title}); got != want {
			t.Errorf("推荐了 %s，应为 %s", got, want)
		}
	})
}
