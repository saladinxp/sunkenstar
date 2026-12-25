package forum_test

import (
	"context"
	"fmt"
	"testing"

	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/forum"
)

func TestRandomThread(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		boards, err := s.Boards(ctx)
		if err != nil {
			t.Fatal(err)
		}
		staff := boards[1]
		// 抽很多次，看都抽到过哪些。
		draw := func(viewer int, hide []int) map[int]int {
			t.Helper()
			got := map[int]int{}
			for range 200 {
				id, err := s.RandomThread(ctx, viewer, hide)
				if err != nil {
					t.Fatal(err)
				}
				got[id]++
			}
			return got
		}
		same := func(name string, got map[int]int, want ...int) {
			t.Helper()
			for _, id := range want {
				if got[id] == 0 {
					t.Errorf("%s：200 次都没抽到 %d：%v", name, id, got)
				}
			}
			if len(got) != len(want) {
				t.Errorf("%s：抽到了 %v，应该只有 %v", name, got, want)
			}
		}
		same("还没有主题", draw(0, nil), 0)

		add := func(who string, boardID int) int {
			t.Helper()
			u := alice
			if who == "bob" {
				u = bob
			}
			th, err := s.CreateThread(ctx, u, boardID, who+" 的主题", "正文")
			if err != nil {
				t.Fatal(err)
			}
			return th.ID
		}
		a1, b1, gone, inner := add("alice", b.ID), add("bob", b.ID), add("alice", b.ID), add("alice", staff.ID)
		if err := s.DB().Thread.UpdateOneID(gone).SetDeletedAt(s.Now()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.DB().Board.UpdateOneID(staff.ID).SetViewAccess(board.ViewAccessStaff).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		same("游客", draw(0, nil), a1, b1)
		same("普通用户", draw(alice.ID, nil), a1, b1)
		same("站长", draw(admin.ID, nil), a1, b1, inner)
		same("屏蔽了 bob", draw(alice.ID, []int{bob.ID}), a1)
		// 匿名发的照常抽，不然屏蔽的人能看出来是谁发的。
		anon, err := s.DB().Thread.Create().SetTitle("匿名的").SetBoardID(b.ID).SetAuthorID(bob.ID).SetAnonymous(true).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		same("屏蔽了匿名发帖的 bob", draw(alice.ID, []int{bob.ID}), a1, anon.ID)

		// 主题比一次取的候选多时，新的旧的都抽得到。
		var ids []int
		for i := range 80 {
			th, err := s.DB().Thread.Create().SetTitle(fmt.Sprint("第", i)).SetBoardID(b.ID).SetAuthorID(alice.ID).Save(ctx)
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, th.ID)
		}
		early, late := 0, 0
		for id, n := range draw(0, nil) {
			if id == inner || id == gone || id == 0 {
				t.Errorf("抽到了不该看到的 %d", id)
			}
			if id < ids[20] {
				early += n
			} else if id > ids[60] {
				late += n
			}
		}
		if early == 0 || late == 0 {
			t.Errorf("前面的抽到 %d 次，后面的 %d 次", early, late)
		}
	})
}
