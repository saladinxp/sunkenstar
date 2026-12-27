package forum_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/forum"
)

// 删版块：有东西的先挪走，标签按名字对上，版主、星图名单、老网址都跟着理；空的直接删。
func TestDeleteBoard(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		boss, mod, both, dog := register(t, s, "boss"), register(t, s, "mod"), register(t, s, "both"), register(t, s, "dog")
		mk := func(slug string, in forum.BoardInput) *ent.Board {
			t.Helper()
			in.Slug, in.Name, in.Color = slug, "版块"+slug, "blue"
			b, err := s.CreateBoardIn(ctx, in)
			must(t, err)
			return b
		}
		tags := func(names ...string) *forum.TagsInput {
			in := &forum.TagsInput{}
			for _, n := range names {
				in.List = append(in.List, forum.BoardTag{Name: n})
			}
			return in
		}
		melon := mk("melon", forum.BoardInput{Tags: tags("八卦", "求证")})
		chat := mk("chat", forum.BoardInput{Tags: tags("别的", "八卦")})
		game := mk("game", forum.BoardInput{})
		for _, u := range []*ent.User{mod, both} {
			_, err := s.SetBoardMod(ctx, boss, melon.ID, u, true)
			must(t, err)
		}
		_, err := s.SetBoardMod(ctx, boss, chat.ID, both, true)
		must(t, err)
		must(t, s.SetPics(ctx, boss, forum.PicSettings{On: true, Skip: []int{melon.ID, game.ID}}))

		var ids []int
		mt := forum.TagsOf(melon).List
		for i, tag := range []int{mt[0].ID, mt[1].ID, 0} {
			th, err := s.CreateThreadIn(ctx, dog, forum.ThreadInput{BoardID: melon.ID, Title: fmt.Sprintf("第 %d 个瓜", i+1), Body: "![](https://x.example/" + fmt.Sprint(i) + ".jpg)", Tag: tag})
			must(t, err)
			ids = append(ids, th.ID)
		}
		_, err = s.CreateThread(ctx, dog, chat.ID, "本来就在这的", "正文")
		must(t, err)
		_, err = s.DeleteThread(ctx, dog, ids[2], "")
		must(t, err)
		now = now.Add(time.Hour)

		_, err = s.DeleteBoard(ctx, dog, melon.ID, chat.ID)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.DeleteBoard(ctx, boss, melon.ID, 0)
		formErr(t, err, "to", "err.board_not_empty")
		_, err = s.DeleteBoard(ctx, boss, melon.ID, melon.ID)
		formErr(t, err, "to", "err.board_missing")
		_, err = s.DeleteBoard(ctx, boss, melon.ID, 9999)
		formErr(t, err, "to", "err.board_missing")

		melon, err = s.Board(ctx, melon.ID)
		must(t, err)
		plan, err := s.PlanBoardMove(ctx, melon, chat)
		must(t, err)
		if plan.Stock != (forum.BoardStock{Threads: 2, Deleted: 1}) || len(plan.Mods) != 1 || plan.Mods[0].ID != mod.ID || plan.Wider || plan.Narrower || !plan.Pics {
			t.Errorf("会怎么样：%+v", plan)
		}
		bs, err := s.Boards(ctx)
		must(t, err)
		empty, err := s.EmptyBoards(ctx, bs)
		must(t, err)
		if len(empty) != 1 || !empty[game.ID] {
			t.Errorf("能直接删的：%v", empty)
		}

		before, err := s.DB().Thread.Query().Where(thread.IDIn(ids...)).Order(thread.ByID()).All(ctx)
		must(t, err)
		n, err := s.DeleteBoard(ctx, boss, melon.ID, chat.ID)
		must(t, err)
		if n != 2 {
			t.Errorf("挪了 %d 个", n)
		}
		if _, err := s.Board(ctx, melon.ID); err != forum.ErrNotFound {
			t.Fatal("版块还在", err)
		}
		chat, err = s.Board(ctx, chat.ID)
		must(t, err)
		if chat.ThreadCount != 3 {
			t.Errorf("那边有 %d 个主题", chat.ThreadCount)
		}
		want := []int{forum.TagsOf(chat).List[1].ID, 0, 0}
		for i, id := range ids {
			th, err := s.DB().Thread.Get(ctx, id)
			must(t, err)
			if th.BoardID != chat.ID || th.Tag != want[i] || !th.UpdatedAt.Equal(before[i].UpdatedAt) {
				t.Errorf("第 %d 个：%+v", i+1, th)
			}
		}
		pics, err := s.DB().Pic.Query().All(ctx)
		must(t, err)
		for _, p := range pics {
			if p.BoardID != chat.ID {
				t.Errorf("图还在 %d", p.BoardID)
			}
		}
		mod, err = s.DB().User.Get(ctx, mod.ID)
		must(t, err)
		both, err = s.DB().User.Get(ctx, both.ID)
		must(t, err)
		if mod.ModBoards != "" || !slices.Equal(forum.ModBoardIDs(both), []int{chat.ID}) {
			t.Errorf("版主：%q %q", mod.ModBoards, both.ModBoards)
		}
		if p, _ := s.PicSettings(ctx); !slices.Equal(p.Skip, []int{game.ID}) {
			t.Errorf("不进星图的：%v", p.Skip)
		}
		if l := logs(t, s)[0]; l.Action != modlog.ActionBoardDelete || l.Subject != "版块melon" || l.Detail != "2 → 版块chat" {
			t.Errorf("日志：%+v", l)
		}
		// 删掉的那个还能恢复，恢复在新的版块里
		_, err = s.RestoreThread(ctx, boss, ids[2])
		must(t, err)
		if chat, _ = s.Board(ctx, chat.ID); chat.ThreadCount != 4 {
			t.Errorf("恢复以后 %d 个主题", chat.ThreadCount)
		}

		// 老网址：转过去；那边也删了就跟着走；别人看不到的不说；新版块用了这个 slug 就归它
		gone := func(slug string, u *ent.User) string {
			t.Helper()
			b, err := s.GoneBoard(ctx, slug, u)
			must(t, err)
			if b == nil {
				return ""
			}
			return b.Slug
		}
		if got := gone("melon", nil); got != "chat" {
			t.Errorf("/b/melon 转到 %q", got)
		}
		if got := gone("chat", nil); got != "" {
			t.Errorf("没删的也转了：%q", got)
		}
		_, err = s.DeleteBoard(ctx, boss, chat.ID, game.ID)
		must(t, err)
		if got := gone("melon", nil) + gone("chat", nil); got != "gamegame" {
			t.Errorf("再删一次以后转到 %q", got)
		}
		if _, err = s.DeleteBoard(ctx, boss, game.ID, 0); err == nil {
			t.Fatal("最后一个版块也能删")
		}
		formErr(t, err, "to", "err.board_last")
		_, err = s.UpdateBoard(ctx, game.ID, forum.BoardInput{Name: "游戏", Color: "blue", View: board.ViewAccessStaff})
		must(t, err)
		if got := gone("melon", dog); got != "" {
			t.Errorf("别人看不到的版块说出来了：%q", got)
		}
		if got := gone("melon", boss); got != "game" {
			t.Errorf("站长转到 %q", got)
		}
		mk("melon", forum.BoardInput{})
		if got := gone("melon", boss); got != "" {
			t.Errorf("新版块用了这个 slug：%q", got)
		}

		// 从只有版主能看的挪到谁都能看的，要提醒
		game, _ = s.Board(ctx, game.ID)
		open, err := s.BoardBySlug(ctx, "melon")
		must(t, err)
		if p, err := s.PlanBoardMove(ctx, game, open); err != nil || !p.Wider || p.Narrower {
			t.Errorf("挪去更公开的：%+v %v", p, err)
		}
		if p, err := s.PlanBoardMove(ctx, open, game); err != nil || p.Wider || !p.Narrower {
			t.Errorf("挪去更严的：%+v %v", p, err)
		}
		// 空的直接删，没有去处
		_, err = s.DeleteBoard(ctx, boss, open.ID, 0)
		must(t, err)
		if l := logs(t, s)[0]; l.Action != modlog.ActionBoardDelete || l.Detail != "" {
			t.Errorf("空版块的日志：%+v", l)
		}
	})
}

// 主题多的一批一批挪；等着审核的新主题也跟着走，放行以后发在新版块。
func TestDeleteBigBoard(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		boss, dog := register(t, s, "boss"), register(t, s, "dog")
		a, err := s.CreateBoard(ctx, "a", "甲", "", "red", 1)
		must(t, err)
		b, err := s.CreateBoard(ctx, "b", "乙", "", "red", 2)
		must(t, err)
		const n = 1203
		now := s.Now()
		for part := range slices.Chunk(make([]int, n), 401) {
			must(t, s.DB().Thread.MapCreateBulk(part, func(c *ent.ThreadCreate, i int) {
				c.SetTitle(fmt.Sprintf("主题 %d", i)).SetBoardID(a.ID).SetAuthorID(dog.ID).SetCreatedAt(now).SetUpdatedAt(now).SetLastPostAt(now)
				if i%100 == 0 {
					c.SetDeletedAt(now)
				}
			}).Exec(ctx))
		}
		must(t, s.DB().Board.UpdateOneID(a.ID).SetThreadCount(n-15).Exec(ctx))
		_, err = s.SetWordRules(ctx, boss, forum.WordRules{Flag: []string{"可疑"}})
		must(t, err)
		_, err = s.SetReviewSettings(ctx, boss, forum.ReviewSettings{Mode: forum.ReviewOff, Flagged: true})
		must(t, err)
		_, err = s.CreateThread(ctx, dog, a.ID, "可疑的主题", "正文")
		if err == nil {
			t.Fatal("应该等着审核")
		}
		got, err := s.DeleteBoard(ctx, boss, a.ID, b.ID)
		must(t, err)
		b, err = s.Board(ctx, b.ID)
		must(t, err)
		if got != n-15 || b.ThreadCount != n-15 {
			t.Errorf("挪了 %d 个，那边记着 %d 个", got, b.ThreadCount)
		}
		held, err := s.DB().HeldPost.Query().Only(ctx)
		must(t, err)
		ap, err := s.Approve(ctx, boss, held.ID)
		must(t, err)
		th, err := s.DB().Thread.Get(ctx, ap.ThreadID)
		must(t, err)
		if held.BoardID != b.ID || th.BoardID != b.ID {
			t.Errorf("等着审核的在 %d，放行以后在 %d", held.BoardID, th.BoardID)
		}
	})
}
