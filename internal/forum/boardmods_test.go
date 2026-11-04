package forum_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func reload(t *testing.T, s *forum.Service, u *ent.User) *ent.User {
	t.Helper()
	u, err := s.DB().User.Get(context.Background(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func names(us []*ent.User) []string {
	out := make([]string, len(us))
	for i, u := range us {
		out[i] = u.Username
	}
	return out
}

func TestSetBoardMod(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		boards, _ := s.Boards(ctx)
		b2 := boards[1]
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")

		// 只有管理员能分配。
		_, err := s.SetBoardMod(ctx, bob, b.ID, alice, true)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.SetBoardMod(ctx, nil, b.ID, alice, true)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.SetBoardMod(ctx, admin, b.ID+1000, alice, true)
		wantErr(t, err, forum.ErrNotFound)
		_, err = s.SetBoardMod(ctx, admin, b.ID, nil, true)
		wantErr(t, err, forum.ErrNotFound)
		// 管理员、全站版主本来就管所有版块。
		_, err = s.SetBoardMod(ctx, admin, b.ID, admin, true)
		wantErr(t, err, forum.ErrBoardModStaff)

		u, err := s.SetBoardMod(ctx, admin, b.ID, alice, true)
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf(",%d,", b.ID); u.ModBoards != want {
			t.Fatalf("mod_boards = %q, want %q", u.ModBoards, want)
		}
		// 再加一次什么都不变，也不多记日志。
		if _, err := s.SetBoardMod(ctx, admin, b.ID, alice, true); err != nil {
			t.Fatal(err)
		}
		if u, err = s.SetBoardMod(ctx, admin, b2.ID, alice, true); err != nil {
			t.Fatal(err)
		}
		if ids := forum.ModBoardIDs(u); !slices.Equal(ids, []int{min(b.ID, b2.ID), max(b.ID, b2.ID)}) {
			t.Fatalf("ModBoardIDs = %v", ids)
		}
		if !forum.IsModerator(u) || forum.CanModerate(u) || !forum.CanModerateBoard(u, b.ID) || !forum.CanModerateBoard(u, b2.ID) || forum.CanModerateBoard(u, boards[2].ID) {
			t.Fatal("版块版主的权限判断不对")
		}
		if forum.IsModerator(bob) || forum.CanModerateBoard(bob, b.ID) || forum.CanModerateBoard(nil, b.ID) || forum.IsModerator(nil) {
			t.Fatal("普通成员、游客不是版主")
		}
		if !forum.CanModerateBoard(admin, b.ID) || !forum.IsModerator(admin) {
			t.Fatal("管理员管所有版块")
		}

		mods, err := s.BoardMods(ctx, b.ID)
		if err != nil || !slices.Equal(names(mods), []string{"alice"}) {
			t.Fatalf("BoardMods = %v, %v", names(mods), err)
		}
		of, err := s.ModBoardsOf(ctx, u)
		if err != nil || len(of) != 2 {
			t.Fatalf("ModBoardsOf = %d, %v", len(of), err)
		}

		// 撤掉一个版块。
		if u, err = s.SetBoardMod(ctx, admin, b2.ID, alice, false); err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf(",%d,", b.ID); u.ModBoards != want {
			t.Fatalf("撤掉以后 mod_boards = %q", u.ModBoards)
		}
		// 撤掉一个本来就不是的，什么都不变。
		if _, err := s.SetBoardMod(ctx, admin, b2.ID, bob, false); err != nil {
			t.Fatal(err)
		}
		all, err := s.AllBoardMods(ctx)
		if err != nil || len(all) != 1 || !slices.Equal(names(all[b.ID]), []string{"alice"}) {
			t.Fatalf("AllBoardMods = %v, %v", all, err)
		}

		// 管理日志：加了两次、撤了一次。
		var got []string
		for _, l := range logs(t, s) {
			if l.Action == modlog.ActionBoardModAdd || l.Action == modlog.ActionBoardModRemove {
				got = append(got, string(l.Action)+" "+l.Detail)
				if l.TargetUserID == nil || *l.TargetUserID != alice.ID || l.ActorID != admin.ID {
					t.Fatalf("日志的对象、操作人不对：%+v", l)
				}
			}
		}
		want := []string{"board_mod_remove " + b2.Name, "board_mod_add " + b2.Name, "board_mod_add " + b.Name}
		if !slices.Equal(got, want) {
			t.Fatalf("日志 = %v, want %v", got, want)
		}

		// 升成全站版主就不再记着版块了，降回成员也不会悄悄变回版块版主。
		if _, err := s.SetRole(ctx, admin, alice.ID, user.RoleModerator); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetRole(ctx, admin, alice.ID, user.RoleMember); err != nil {
			t.Fatal(err)
		}
		if u := reload(t, s, alice); u.ModBoards != "" || forum.IsModerator(u) {
			t.Fatalf("升降以后 mod_boards = %q", u.ModBoards)
		}
	})
}

func TestBoardModLimit(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		for i := range forum.MaxBoardMods {
			if _, err := s.SetBoardMod(ctx, admin, b.ID, register(t, s, fmt.Sprintf("m%02d", i)), true); err != nil {
				t.Fatal(err)
			}
		}
		_, err := s.SetBoardMod(ctx, admin, b.ID, register(t, s, "extra"), true)
		wantErr(t, err, forum.ErrBoardModLimit)
		mods, _ := s.BoardMods(ctx, b.ID)
		if len(mods) != forum.MaxBoardMods || mods[0].Username != "m00" {
			t.Fatalf("BoardMods = %v", names(mods))
		}
	})
}

// 版块版主只在自己的版块里能做版主的事。
func TestBoardModPowers(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		boards, _ := s.Boards(ctx)
		b2 := boards[1]
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")
		alice, err := s.SetBoardMod(ctx, admin, b.ID, alice, true)
		if err != nil {
			t.Fatal(err)
		}

		mine, err := s.CreateThread(ctx, carol, b.ID, "本版的主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		other, err := s.CreateThread(ctx, carol, b2.ID, "别的版块的主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		r1, err := s.Reply(ctx, carol, mine.ID, "本版的回帖", 0)
		if err != nil {
			t.Fatal(err)
		}
		r2, err := s.Reply(ctx, carol, other.ID, "别的版块的回帖", 0)
		if err != nil {
			t.Fatal(err)
		}
		if !forum.CanModerateThread(alice, mine) || forum.CanModerateThread(alice, other) || forum.CanModerateThread(alice, nil) {
			t.Fatal("CanModerateThread 不对")
		}
		if !forum.CanEdit(alice, mine, r1) || forum.CanEdit(alice, other, r2) {
			t.Fatal("CanEdit 不对")
		}

		// 置顶、锁定：本版可以，别的版块不行。
		if _, err := s.SetPinned(ctx, alice, mine.ID, true); err != nil {
			t.Fatal(err)
		}
		_, err = s.SetPinned(ctx, alice, other.ID, true)
		wantErr(t, err, forum.ErrForbidden)
		if _, err := s.SetLocked(ctx, alice, mine.ID, true); err != nil {
			t.Fatal(err)
		}
		_, err = s.SetLocked(ctx, alice, other.ID, true)
		wantErr(t, err, forum.ErrForbidden)
		// 锁了的主题里版块版主照样能回，普通成员不行。
		if _, err := s.Reply(ctx, alice, mine.ID, "版主说两句", 0); err != nil {
			t.Fatal(err)
		}
		_, err = s.Reply(ctx, bob, mine.ID, "我也说两句", 0)
		wantErr(t, err, forum.ErrLocked)
		if _, err := s.SetLocked(ctx, alice, mine.ID, false); err != nil {
			t.Fatal(err)
		}

		// 编辑、删除、恢复别人的楼层。
		if _, err := s.EditPost(ctx, alice, r1.ID, "", "版主改过的回帖"); err != nil {
			t.Fatal(err)
		}
		_, err = s.EditPost(ctx, alice, r2.ID, "", "改不了")
		wantErr(t, err, forum.ErrForbidden)
		if _, _, err := s.DeletePost(ctx, alice, r1.ID, "灌水"); err != nil {
			t.Fatal(err)
		}
		_, _, err = s.DeletePost(ctx, alice, r2.ID, "灌水")
		wantErr(t, err, forum.ErrForbidden)
		if _, _, err := s.RestorePost(ctx, alice, r1.ID); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.DeletePost(ctx, admin, r2.ID, "灌水"); err != nil {
			t.Fatal(err)
		}
		_, _, err = s.RestorePost(ctx, alice, r2.ID)
		wantErr(t, err, forum.ErrForbidden)

		// 删除的主题：本版的版块版主看得到，能恢复。
		if _, err := s.DeleteThread(ctx, alice, mine.ID, "重复"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ThreadFor(ctx, mine.ID, alice); err != nil {
			t.Fatalf("版块版主看不到本版删掉的主题：%v", err)
		}
		_, err = s.ThreadFor(ctx, mine.ID, bob)
		wantErr(t, err, forum.ErrNotFound)
		if _, err := s.RestoreThread(ctx, alice, mine.ID); err != nil {
			t.Fatal(err)
		}
		_, err = s.DeleteThread(ctx, alice, other.ID, "重复")
		wantErr(t, err, forum.ErrForbidden)
		// 普通成员连恢复的门都进不去。
		_, err = s.RestoreThread(ctx, bob, mine.ID)
		wantErr(t, err, forum.ErrForbidden)

		// 楼中楼：本版能删别人的，别的版块不行。
		c1, err := s.AddComment(ctx, carol, r1.ID, "本版的楼中楼", 0)
		if err != nil {
			t.Fatal(err)
		}
		f2, err := s.PostAt(ctx, other.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		c2, err := s.AddComment(ctx, carol, f2.ID, "别的版块的楼中楼", 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteComment(ctx, alice, c1.ID); err != nil {
			t.Fatal(err)
		}
		_, err = s.DeleteComment(ctx, alice, c2.ID)
		wantErr(t, err, forum.ErrForbidden)

		// 移走：能把本版的主题移到别的版块，移走以后就管不着了。
		if _, err := s.MoveThread(ctx, alice, mine.ID, b2.ID); err != nil {
			t.Fatal(err)
		}
		_, err = s.MoveThread(ctx, alice, mine.ID, b.ID)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.MoveThread(ctx, alice, other.ID, b.ID)
		wantErr(t, err, forum.ErrForbidden)

		// 禁言、封禁、改身份是全站的事。
		_, _, err = s.Restrict(ctx, alice, carol.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: forum.BanDurations[0]})
		wantErr(t, err, forum.ErrForbidden)
		if forum.CanRestrict(alice, carol) {
			t.Fatal("版块版主不能处罚人")
		}
		_, err = s.SetRole(ctx, alice, carol.ID, user.RoleModerator)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.SetBoardMod(ctx, alice, b.ID, carol, true)
		wantErr(t, err, forum.ErrForbidden)
	})
}

// 版块版主的举报队列里只有自己版块的举报。
func TestBoardModReports(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		boards, _ := s.Boards(ctx)
		b2 := boards[1]
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		carol := register(t, s, "carol")
		alice, err := s.SetBoardMod(ctx, admin, b.ID, alice, true)
		if err != nil {
			t.Fatal(err)
		}
		mine, _ := s.CreateThread(ctx, carol, b.ID, "本版的主题", "正文")
		other, _ := s.CreateThread(ctx, carol, b2.ID, "别的版块的主题", "正文")
		p1, p2 := floor1(t, s, mine), floor1(t, s, other)
		for _, p := range []*ent.Post{p1, p2} {
			if _, err := s.Report(ctx, bob, p.ID, report.ReasonSpam, ""); err != nil {
				t.Fatal(err)
			}
		}

		if n, err := s.OpenReportCount(ctx, admin); err != nil || n != 2 {
			t.Fatalf("管理员的待处理举报 = %d, %v", n, err)
		}
		if n, err := s.OpenReportCount(ctx, alice); err != nil || n != 1 {
			t.Fatalf("版块版主的待处理举报 = %d, %v", n, err)
		}
		if n, err := s.OpenReportCount(ctx, bob); err != nil || n != 0 {
			t.Fatalf("普通成员 = %d, %v", n, err)
		}
		gs, err := s.OpenReports(ctx, alice, 100)
		if err != nil || len(gs) != 1 || gs[0].Post.ID != p1.ID {
			t.Fatalf("版块版主的举报队列 = %v, %v", gs, err)
		}
		_, err = s.OpenReports(ctx, bob, 100)
		wantErr(t, err, forum.ErrForbidden)

		_, err = s.DismissReports(ctx, alice, p2.ID)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.DismissReports(ctx, bob, p1.ID)
		wantErr(t, err, forum.ErrForbidden)
		if n, err := s.DismissReports(ctx, alice, p1.ID); err != nil || n != 1 {
			t.Fatalf("忽略本版的举报 = %d, %v", n, err)
		}
		if n, _ := s.OpenReportCount(ctx, alice); n != 0 {
			t.Fatalf("忽略以后还剩 %d", n)
		}
		if n, _ := s.OpenReportCount(ctx, admin); n != 1 {
			t.Fatalf("管理员那边还剩 %d", n)
		}
	})
}
