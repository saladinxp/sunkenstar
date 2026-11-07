package forum_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func register(t *testing.T, s *forum.Service, name string) *ent.User {
	t.Helper()
	u, err := s.Register(context.Background(), name, name+"@example.com", "password123", "")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func wantErr(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("want %v, got %v", want, err)
	}
}

func logs(t *testing.T, s *forum.Service) []*ent.ModLog {
	t.Helper()
	l, _, err := s.ModLogs(context.Background(), 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestEditPost(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		th, err := s.CreateThread(ctx, alice, b.ID, "原来的标题", "原来的内容")
		if err != nil {
			t.Fatal(err)
		}
		r, err := s.Reply(ctx, bob, th.ID, "bob 的回复", 0)
		if err != nil {
			t.Fatal(err)
		}
		op, _, err := s.PostWithThread(ctx, firstPostID(t, s, th))
		if err != nil {
			t.Fatal(err)
		}
		// 过了改错字的宽限时间再改（宽限时间里的编辑见 TestEditGrace）。
		s.Now = func() time.Time { return time.Now().Add(forum.EditGrace + time.Minute) }

		// 作者改自己的 1 楼：标题和内容一起改，打上编辑时间，不写管理日志。
		p, err := s.EditPost(ctx, alice, op.ID, "  新的   标题 ", "新的**内容**")
		if err != nil {
			t.Fatal(err)
		}
		if p.EditedAt == nil || !strings.Contains(p.BodyHTML, "<strong>内容</strong>") {
			t.Fatalf("edit not saved: %+v", p)
		}
		if got, _ := s.Thread(ctx, th.ID); got.Title != "新的 标题" {
			t.Fatalf("title = %q", got.Title)
		}
		if n := len(logs(t, s)); n != 0 {
			t.Fatalf("self edit should not be logged, got %d logs", n)
		}

		// 别人不能改；内容为空、标题太短都报表单错误。
		_, err = s.EditPost(ctx, bob, op.ID, "x 标题", "改你的")
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.EditPost(ctx, alice, op.ID, "新", "内容")
		formErr(t, err, "title", "err.title_length")
		_, err = s.EditPost(ctx, bob, r.ID, "", "  ")
		formErr(t, err, "body", "err.body_empty")

		// 回复楼层没有标题，传进来的标题被忽略。
		if _, err := s.EditPost(ctx, bob, r.ID, "忽略", "bob 改过的回复"); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Thread(ctx, th.ID); got.Title != "新的 标题" {
			t.Fatalf("reply edit changed title: %q", got.Title)
		}

		// 锁定以后作者不能改，版主可以；版主改别人的内容写管理日志，记下原文。
		if _, err := s.SetLocked(ctx, admin, th.ID, true); err != nil {
			t.Fatal(err)
		}
		_, err = s.EditPost(ctx, bob, r.ID, "", "锁了还想改")
		wantErr(t, err, forum.ErrLocked)
		if _, err := s.EditPost(ctx, admin, r.ID, "", "版主改的"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.EditPost(ctx, admin, op.ID, "版主改的标题", "新的**内容**"); err != nil {
			t.Fatal(err)
		}
		l := logs(t, s)
		if len(l) != 3 || l[0].Action != modlog.ActionThreadEdit || l[0].Detail != "新的 标题" || l[0].Subject != "版主改的标题" ||
			l[1].Action != modlog.ActionPostEdit || l[1].Detail != "bob 改过的回复" || *l[1].Floor != 2 || *l[1].TargetUserID != bob.ID {
			t.Fatalf("unexpected logs: %+v", l)
		}
		if l[0].Edges.Actor == nil || l[0].Edges.Actor.ID != admin.ID {
			t.Fatal("log actor not loaded")
		}

		// 什么都没改时不更新编辑时间。
		before, _, _ := s.PostWithThread(ctx, r.ID)
		after, err := s.EditPost(ctx, admin, r.ID, "", "版主改的")
		if err != nil || !after.EditedAt.Equal(*before.EditedAt) {
			t.Fatalf("no-op edit changed edited_at: %v", err)
		}
	})
}

func firstPostID(t *testing.T, s *forum.Service, th *ent.Thread) int {
	t.Helper()
	posts, err := s.Posts(context.Background(), th, 1)
	if err != nil || len(posts) == 0 {
		t.Fatalf("posts: %v", err)
	}
	return posts[0].ID
}

func TestDeleteAndRestore(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		th, err := s.CreateThread(ctx, alice, b.ID, "要删的主题", "1 楼")
		if err != nil {
			t.Fatal(err)
		}
		r2, _ := s.Reply(ctx, bob, th.ID, "2 楼 bob", 0)
		r3, _ := s.Reply(ctx, alice, th.ID, "3 楼 alice", 0)

		// 回复：别人不能删，作者能删；删除后楼层号不变，新回复接着往后排。
		_, _, err = s.DeletePost(ctx, alice, r2.ID, "")
		wantErr(t, err, forum.ErrForbidden)
		p, _, err := s.DeletePost(ctx, bob, r2.ID, "")
		if err != nil || p.DeletedAt == nil || *p.DeletedBy != bob.ID {
			t.Fatalf("delete own reply: %v %+v", err, p)
		}
		r4, err := s.Reply(ctx, bob, th.ID, "4 楼", 0)
		if err != nil || r4.Floor != 4 {
			t.Fatalf("floor after delete = %d, %v", r4.Floor, err)
		}
		_, err = s.ToggleReaction(ctx, alice, r2.ID, "👍")
		wantErr(t, err, forum.ErrNotFound)
		_, err = s.EditPost(ctx, bob, r2.ID, "", "改已删除的")
		wantErr(t, err, forum.ErrNotFound)

		// 作者删 1 楼等于删主题：还有别人的回复（4 楼）时不行，自己的回复不算。
		op := firstPostID(t, s, th)
		_, _, err = s.DeletePost(ctx, alice, op, "")
		wantErr(t, err, forum.ErrHasReplies)
		if _, _, err := s.DeletePost(ctx, bob, r4.ID, ""); err != nil {
			t.Fatal(err)
		}
		_, gotThread, err := s.DeletePost(ctx, alice, op, "")
		if err != nil || gotThread.DeletedAt == nil {
			t.Fatalf("author delete thread: %v", err)
		}
		if n := len(logs(t, s)); n != 0 {
			t.Fatalf("self deletes should not be logged, got %d", n)
		}

		// 删掉的主题：列表里没有，版块主题数减一，普通用户看不到也不能回复，版主看得到。
		list, _, _ := s.ListThreads(ctx, forum.ListOptions{BoardID: b.ID})
		for _, x := range list {
			if x.ID == th.ID {
				t.Fatal("deleted thread still listed")
			}
		}
		if bb, _ := s.BoardBySlug(ctx, b.Slug); bb.ThreadCount != b.ThreadCount {
			t.Fatalf("board count = %d, want %d", bb.ThreadCount, b.ThreadCount)
		}
		_, err = s.ThreadFor(ctx, th.ID, bob)
		wantErr(t, err, forum.ErrNotFound)
		_, err = s.ThreadFor(ctx, th.ID, nil)
		wantErr(t, err, forum.ErrNotFound)
		if _, err := s.ThreadFor(ctx, th.ID, admin); err != nil {
			t.Fatal(err)
		}
		_, err = s.Reply(ctx, bob, th.ID, "回复已删除的", 0)
		wantErr(t, err, forum.ErrNotFound)
		st, _ := s.Stats(ctx)
		if st.Threads != 0 || st.Posts != 0 {
			t.Fatalf("stats should skip deleted: %+v", st)
		}

		// 普通用户不能恢复；版主恢复主题，版块主题数加回来。
		_, err = s.RestoreThread(ctx, bob, th.ID)
		wantErr(t, err, forum.ErrForbidden)
		if _, err := s.RestoreThread(ctx, admin, th.ID); err != nil {
			t.Fatal(err)
		}
		if bb, _ := s.BoardBySlug(ctx, b.Slug); bb.ThreadCount != b.ThreadCount+1 {
			t.Fatalf("board count after restore = %d", bb.ThreadCount)
		}
		if _, err := s.ThreadFor(ctx, th.ID, bob); err != nil {
			t.Fatal(err)
		}

		// 版主删别人的回复要写原因；恢复也记下来。
		if _, _, err := s.DeletePost(ctx, admin, r3.ID, "  广告  "); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.RestorePost(ctx, admin, r2.ID); err != nil {
			t.Fatal(err)
		}
		_, _, err = s.RestorePost(ctx, bob, r3.ID)
		wantErr(t, err, forum.ErrForbidden)
		l := logs(t, s)
		if len(l) != 3 || l[0].Action != modlog.ActionPostRestore || l[1].Action != modlog.ActionPostDelete ||
			l[1].Detail != "广告" || *l[1].Floor != 3 || l[1].Subject != "要删的主题" || l[2].Action != modlog.ActionThreadRestore {
			t.Fatalf("unexpected logs: %+v", l)
		}
		st, _ = s.Stats(ctx)
		if st.Threads != 1 || st.Posts != 2 { // 1 楼和恢复的 2 楼；3、4 楼已删除
			t.Fatalf("stats = %+v", st)
		}

		// 版主删主题不受回复限制，写日志；锁定的主题作者不能删自己的回复。
		if _, err := s.SetLocked(ctx, admin, th.ID, true); err != nil {
			t.Fatal(err)
		}
		_, _, err = s.DeletePost(ctx, bob, r2.ID, "")
		wantErr(t, err, forum.ErrLocked)
		if _, err := s.DeleteThread(ctx, admin, th.ID, "违规"); err != nil {
			t.Fatal(err)
		}
		if l := logs(t, s); l[0].Action != modlog.ActionThreadDelete || l[0].Detail != "违规" {
			t.Fatalf("thread delete log: %+v", l[0])
		}
	})
}

func TestPinLockMove(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		mod := register(t, s, "mod")
		boards, _ := s.Boards(ctx)
		other := boards[1]
		th, _ := s.CreateThread(ctx, alice, b.ID, "普通主题", "内容")
		pinned, _ := s.CreateThread(ctx, alice, b.ID, "要置顶的主题", "内容")

		// 普通用户什么都不能做。
		_, err := s.SetPinned(ctx, alice, pinned.ID, true)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.MoveThread(ctx, alice, th.ID, other.ID)
		wantErr(t, err, forum.ErrForbidden)

		// 管理员任命版主；不能改自己的身份；版主不能任免别人。
		_, err = s.SetRole(ctx, admin, admin.ID, user.RoleMember)
		wantErr(t, err, forum.ErrForbidden)
		if mod, err = s.SetRole(ctx, admin, mod.ID, user.RoleModerator); err != nil || mod.Role != user.RoleModerator {
			t.Fatalf("set role: %v", err)
		}
		_, err = s.SetRole(ctx, mod, alice.ID, user.RoleModerator)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.SetRole(ctx, admin, alice.ID, "god")
		formErr(t, err, "role", "err.forbidden")

		// 版主置顶：排在最前面，updated_at 不变；重复置顶不再写日志。
		before, _ := s.Thread(ctx, pinned.ID) // 和数据库里存的比：PostgreSQL 只存到微秒
		got, err := s.SetPinned(ctx, mod, pinned.ID, true)
		if err != nil || !got.Pinned || !got.UpdatedAt.Equal(before.UpdatedAt) {
			t.Fatalf("pin: %v %+v", err, got)
		}
		if _, err := s.SetPinned(ctx, mod, pinned.ID, true); err != nil {
			t.Fatal(err)
		}
		list, _, _ := s.ListThreads(ctx, forum.ListOptions{Sort: forum.SortNew})
		if len(list) < 2 || list[0].ID != pinned.ID {
			t.Fatal("pinned thread should come first")
		}

		// 锁定后普通用户不能回复，版主可以。
		if _, err := s.SetLocked(ctx, mod, th.ID, true); err != nil {
			t.Fatal(err)
		}
		_, err = s.Reply(ctx, alice, th.ID, "锁了", 0)
		wantErr(t, err, forum.ErrLocked)
		if _, err := s.Reply(ctx, mod, th.ID, "版主说明：已锁定", 0); err != nil {
			t.Fatal(err)
		}

		// 移动：两个版块的主题数都变；移到不存在的版块报错。
		if _, err := s.MoveThread(ctx, mod, th.ID, other.ID); err != nil {
			t.Fatal(err)
		}
		from, _ := s.BoardBySlug(ctx, b.Slug)
		to, _ := s.BoardBySlug(ctx, other.Slug)
		if from.ThreadCount != b.ThreadCount+1 || to.ThreadCount != other.ThreadCount+1 {
			t.Fatalf("counts after move: %d %d", from.ThreadCount, to.ThreadCount)
		}
		_, err = s.MoveThread(ctx, mod, th.ID, 99999)
		formErr(t, err, "board", "err.board_missing")

		l := logs(t, s)
		want := []modlog.Action{modlog.ActionThreadMove, modlog.ActionThreadLock, modlog.ActionThreadPin, modlog.ActionUserRole}
		if len(l) != len(want) {
			t.Fatalf("got %d logs: %+v", len(l), l)
		}
		for i, a := range want {
			if l[i].Action != a {
				t.Fatalf("log %d = %s, want %s", i, l[i].Action, a)
			}
		}
		if l[0].Detail != b.Name+" → "+other.Name || l[3].Detail != "member → moderator" || l[3].Subject != "mod" {
			t.Fatalf("details: %q %q %q", l[0].Detail, l[3].Detail, l[3].Subject)
		}

		// 分页。
		page1, more, err := s.ModLogs(ctx, 1, 3)
		if err != nil || len(page1) != 3 || !more {
			t.Fatalf("page 1: %d %v %v", len(page1), more, err)
		}
		page2, more, _ := s.ModLogs(ctx, 2, 3)
		if len(page2) != 1 || more || page2[0].ID != l[3].ID {
			t.Fatal("page 2 wrong")
		}
	})
}
