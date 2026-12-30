package forum_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/forum"
)

// 指定的人才能看的版块：名单里的人看得到、发得了，别人连名字都看不到；加人、移出、改成别的再改回来、删版块、注销。
func TestBoardGuests(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		boards, _ := s.Boards(ctx)
		other := boards[1]
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		b = setAccess(t, s, b, forum.BoardInput{View: board.ViewAccessGuests})

		_, err := s.AddBoardGuests(ctx, bob, b.ID, "bob")
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.AddBoardGuests(ctx, nil, b.ID, "bob")
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.AddBoardGuests(ctx, admin, b.ID, " ， ")
		formErr(t, err, "guests", "err.guest_empty")
		_, err = s.AddBoardGuests(ctx, admin, b.ID, strings.Repeat("x ", forum.MaxGuestsOnce+1))
		formErr(t, err, "guests", "err.guest_once")
		_, err = s.AddBoardGuests(ctx, admin, 99999, "alice")
		wantErr(t, err, forum.ErrNotFound)
		r, err := s.AddBoardGuests(ctx, admin, b.ID, "@Alice、没这人，tester\nalice")
		must(err)
		if strings.Join(r.Added, " ") != "alice" || strings.Join(r.Missing, " ") != "没这人" || strings.Join(r.Staff, " ") != "tester" {
			t.Fatalf("加的结果 %+v", r)
		}
		r, err = s.AddBoardGuests(ctx, admin, b.ID, "alice") // 再加一次不算错，也不多记一条
		if err != nil || len(r.Added) != 1 {
			t.Errorf("再加一次 %+v %v", r, err)
		}
		if n := s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionBoardGuestAdd)).CountX(ctx); n != 1 {
			t.Errorf("日志记了 %d 条", n)
		}
		_, err = s.AddBoardGuests(ctx, admin, other.ID, "alice")
		must(err)
		alice, bob = reload(t, s, alice), reload(t, s, bob)

		sees := func(who string, want bool) {
			t.Helper()
			u := bob
			if who == "alice" {
				u = alice
			}
			_, err := s.BoardFor(ctx, b.Slug, u)
			if want != (err == nil) || !want && !errors.Is(err, forum.ErrNotFound) {
				t.Errorf("%s 打开版块：%v", who, err)
			}
			bs, err := s.BoardsFor(ctx, u)
			must(err)
			if want != (len(bs) == len(boards)) {
				t.Errorf("%s 看到 %d 个版块", who, len(bs))
			}
		}
		sees("alice", true)
		sees("bob", false)
		if _, err := s.BoardFor(ctx, b.Slug, nil); !errors.Is(err, forum.ErrNotFound) {
			t.Errorf("游客：%v", err)
		}
		th, err := s.CreateThread(ctx, alice, b.ID, "圈子里的", "暗号")
		must(err)
		if _, err := s.CreateThread(ctx, bob, b.ID, "混进来", "x"); err == nil {
			t.Error("外人发得了")
		}
		if _, err := s.ThreadFor(ctx, th.ID, bob); !errors.Is(err, forum.ErrNotFound) {
			t.Errorf("外人打开帖子：%v", err)
		}
		if !forum.PicsGuarded(b) || forum.BoardPublic(b) || forum.PicsGuarded(other) {
			t.Error("图该不该换地址不对")
		}

		// 改成别的再改回来，名单还在。
		setAccess(t, s, b, forum.BoardInput{View: board.ViewAccessStaff})
		if _, err := s.BoardFor(ctx, b.Slug, alice); !errors.Is(err, forum.ErrNotFound) {
			t.Errorf("只有版主能看时：%v", err)
		}
		b = setAccess(t, s, b, forum.BoardInput{View: board.ViewAccessGuests})
		sees("alice", true)

		wantErr(t, s.DropBoardGuest(ctx, alice, b.ID, alice.ID), forum.ErrForbidden)
		must(s.DropBoardGuest(ctx, admin, b.ID, bob.ID)) // 本来就不在
		must(s.DropBoardGuest(ctx, admin, b.ID, alice.ID))
		alice = reload(t, s, alice)
		sees("alice", false)
		if ids := forum.GuestBoardIDs(alice); len(ids) != 1 || ids[0] != other.ID {
			t.Errorf("还剩 %v", ids)
		}

		// 版块删了，名单里也去掉；注销了的不在名单里。
		_, err = s.AddBoardGuests(ctx, admin, b.ID, "alice bob")
		must(err)
		if gs, err := s.BoardGuests(ctx, b.ID); err != nil || len(gs) != 2 || gs[0].Username != "alice" {
			t.Errorf("名单 %v %v", names(gs), err)
		}
		must(s.DeleteAccount(ctx, bob, "bob", "password123"))
		if gs, _ := s.BoardGuests(ctx, b.ID); len(gs) != 1 {
			t.Errorf("注销以后名单 %v", names(gs))
		}
		must(s.DB().Thread.UpdateOneID(th.ID).SetBoardID(other.ID).Exec(ctx))
		_, err = s.DeleteBoard(ctx, admin, b.ID, other.ID)
		must(err)
		if alice = reload(t, s, alice); len(forum.GuestBoardIDs(alice)) != 1 {
			t.Errorf("删了版块还在 %q", alice.SeeBoards)
		}
	})
}

// 交易版块和匿名版块不能同时开。
func TestTradeBoardInput(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		_, b := setup(t, s)
		_, err := s.UpdateBoard(ctx, b.ID, forum.BoardInput{Name: b.Name, Color: b.Color, Trade: true, Anonymous: true})
		formErr(t, err, "trade", "err.trade_anon")
		if b, err = s.UpdateBoard(ctx, b.ID, forum.BoardInput{Name: b.Name, Color: b.Color, Trade: true}); err != nil || !b.Trade {
			t.Errorf("%+v %v", b, err)
		}
	})
}
