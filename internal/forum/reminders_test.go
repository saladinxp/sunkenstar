package forum_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/forum"
)

func send(t *testing.T, s *forum.Service, want int) {
	t.Helper()
	if n, err := s.SendReminders(context.Background()); err != nil || n != want {
		t.Fatalf("发了 %d 个提醒，应该是 %d：%v", n, want, err)
	}
}

func TestReminders(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		now := time.Date(2026, 12, 1, 4, 0, 30, 0, time.UTC)
		s.Now, s.Loc = func() time.Time { return now }, time.UTC
		th, err := s.CreateThread(ctx, alice, b.ID, "周六桌游局", "谁来")
		if err != nil {
			t.Fatal(err)
		}
		at := now.Add(3 * time.Hour)
		note := func(v string) *string { return &v }
		mark := func() *ent.Bookmark {
			t.Helper()
			m, err := s.BookmarkOf(ctx, bob.ID, th.ID)
			if err != nil {
				t.Fatal(err)
			}
			return m
		}

		// 没登录的、时间不对的、备注太长的，都不行，也不会顺便收藏。
		wantErr(t, s.SetReminder(ctx, nil, th.ID, at, nil), forum.ErrForbidden)
		for _, bad := range []time.Time{{}, now, now.Add(20 * time.Second), now.Add(-time.Hour), now.AddDate(1, 0, 2)} {
			formErr(t, s.SetReminder(ctx, bob, th.ID, bad, nil), "remind_at", "err.lock_time")
		}
		var fe forum.FormError
		if err := s.SetReminder(ctx, bob, th.ID, at, note(strings.Repeat("字", 101))); !errors.As(err, &fe) || !strings.HasPrefix(fe["remind_note"], "err.remind_note") {
			t.Fatalf("备注太长：%v", err)
		}
		wantErr(t, s.SetReminder(ctx, bob, 9999, at, nil), forum.ErrNotFound)
		if mark() != nil {
			t.Fatal("没定上，不该收藏")
		}

		// 定了顺便收藏；时间收成整分钟，备注收成一行。
		if err := s.SetReminder(ctx, bob, th.ID, at, note(" 问问\n还缺\x00人不 ")); err != nil {
			t.Fatal(err)
		}
		if m := mark(); m == nil || m.RemindAt == nil || !m.RemindAt.Equal(at.Truncate(time.Minute)) || m.RemindNote != "问问 还缺人不" {
			t.Fatalf("%+v", m)
		}
		if got, _ := s.Thread(ctx, th.ID); got.BookmarkCount != 1 {
			t.Fatalf("收藏数 = %d", got.BookmarkCount)
		}
		// 换个时间，没说备注的不动它；再收藏一次也不动提醒。
		at = at.Add(time.Hour)
		if err := s.SetReminder(ctx, bob, th.ID, at, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetBookmark(ctx, bob, th.ID, true); err != nil {
			t.Fatal(err)
		}
		if m := mark(); !m.RemindAt.Equal(at.Truncate(time.Minute)) || m.RemindNote != "问问 还缺人不" {
			t.Fatalf("%+v", m)
		}
		if l, err := s.UserReminders(ctx, bob.ID); err != nil || len(l) != 1 || l[0].Edges.Thread.Title != "周六桌游局" {
			t.Fatalf("%v %v", l, err)
		}
		if l, _ := s.UserReminders(ctx, alice.ID); len(l) != 0 {
			t.Fatal("别人的提醒不该看到")
		}

		// 没到点不发；到了发一次，收藏留着，时间和备注清空。
		send(t, s, 0)
		now = at.Truncate(time.Minute).Add(-time.Second)
		send(t, s, 0)
		now = now.Add(time.Second)
		send(t, s, 1)
		send(t, s, 0)
		if m := mark(); m == nil || m.RemindAt != nil || m.RemindNote != "" {
			t.Fatalf("%+v", m)
		}
		ns, _, err := s.Notifications(ctx, bob.ID, 1)
		if err != nil || len(ns) != 1 || ns[0].Kind != notification.KindRemind || ns[0].Note != "问问 还缺人不" || ns[0].ActorID != bob.ID || ns[0].Edges.Post.Floor != 1 || ns[0].ReadAt != nil {
			t.Fatalf("%+v %v", ns, err)
		}
		first := ns[0].ID
		// 打开过帖子就算看过了。同一个帖子再定一次：是新的一条，推送认得出来。
		if n, err := s.MarkPostsRead(ctx, bob.ID, []int{ns[0].PostID}); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if err := s.SetReminder(ctx, bob, th.ID, now.Add(time.Hour), note("")); err != nil {
			t.Fatal(err)
		}
		now = now.Add(2 * time.Hour) // 停了一个多小时才开起来，补上
		send(t, s, 1)
		if ns, _, _ = s.Notifications(ctx, bob.ID, 1); len(ns) != 1 || ns[0].ID <= first || ns[0].Note != "" || ns[0].ReadAt != nil {
			t.Fatalf("%+v", ns)
		}
		if n, err := s.PushNews(ctx, bob.ID, now.Add(-time.Minute), forum.PushMark{Note: first}); err != nil || n == nil || n.Total != 1 {
			t.Fatalf("推送该有一条：%+v %v", n, err)
		}

		// 取消提醒，收藏还在；取消收藏，提醒跟着没了。
		for _, off := range []func() error{
			func() error { return s.ClearReminder(ctx, bob, th.ID) },
			func() error { _, err := s.SetBookmark(ctx, bob, th.ID, false); return err },
		} {
			if err := s.SetReminder(ctx, bob, th.ID, now.Add(time.Hour), note("算了")); err != nil {
				t.Fatal(err)
			}
			if err := off(); err != nil {
				t.Fatal(err)
			}
			now = now.Add(2 * time.Hour)
			send(t, s, 0)
		}
		if mark() != nil {
			t.Fatal("取消收藏了")
		}

		// 删掉的帖子不能定；定好以后才删的，通知不显示，恢复了才看得到。看不到的版块里的也不显示。
		if err := s.SetReminder(ctx, bob, th.ID, now.Add(time.Hour), nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.MarkAllRead(ctx, bob.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteThread(ctx, admin, th.ID, ""); err != nil {
			t.Fatal(err)
		}
		if l, _ := s.UserReminders(ctx, bob.ID); len(l) != 0 {
			t.Fatal("删掉的帖子不列")
		}
		wantErr(t, s.SetReminder(ctx, admin, th.ID, now.Add(time.Hour), nil), forum.ErrNotFound)
		now = now.Add(2 * time.Hour)
		send(t, s, 1)
		unread := func(want int) {
			t.Helper()
			if n, err := s.UnreadCount(ctx, bob.ID); err != nil || n != want {
				t.Fatalf("未读 %d，应该是 %d：%v", n, want, err)
			}
		}
		unread(0)
		if _, err := s.RestoreThread(ctx, admin, th.ID); err != nil {
			t.Fatal(err)
		}
		unread(1)
		if err := s.SetReminder(ctx, bob, th.ID, now.Add(time.Hour), nil); err != nil {
			t.Fatal(err)
		}
		if err := s.DB().Board.UpdateOneID(b.ID).SetViewAccess(board.ViewAccessStaff).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if l, _ := s.UserReminders(ctx, bob.ID); len(l) != 0 {
			t.Fatal("看不到的帖子不列")
		}
		wantErr(t, s.SetReminder(ctx, bob, th.ID, now.Add(time.Hour), nil), forum.ErrNotFound)
	})
}

// TestReminderPutBack 拆出来的帖子放回去了，提醒跟着过去；那边也定了的，留那边的。
func TestReminderPutBack(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		us := []*ent.User{register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")}
		now := time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		th, err := s.CreateThread(ctx, admin, b.ID, "原来的", "如题")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, admin, th.ID, "聊歪了", 0); err != nil {
			t.Fatal(err)
		}
		nt, _, err := s.MovePosts(ctx, admin, th.ID, forum.MoveInput{Floors: []int{2}, Title: "拆出来的", BoardID: b.ID})
		if err != nil {
			t.Fatal(err)
		}
		ids := [2]int{nt.ID, th.ID}
		set := func(u *ent.User, id, hours int, note string) {
			t.Helper()
			if err := s.SetReminder(ctx, u, id, now.Add(time.Duration(hours)*time.Hour), &note); err != nil {
				t.Fatal(err)
			}
		}
		set(us[0], ids[0], 1, "没收藏那边")
		set(us[1], ids[0], 1, "收藏了那边")
		if _, err := s.SetBookmark(ctx, us[1], ids[1], true); err != nil {
			t.Fatal(err)
		}
		set(us[2], ids[0], 1, "两边都定了")
		set(us[2], ids[1], 5, "留这个")
		if _, _, err := s.PutBack(ctx, admin, ids[0]); err != nil {
			t.Fatal(err)
		}
		for i, want := range []struct {
			hours int
			note  string
		}{{1, "没收藏那边"}, {1, "收藏了那边"}, {5, "留这个"}} {
			m, err := s.BookmarkOf(ctx, us[i].ID, ids[1])
			if err != nil || m == nil || m.RemindAt == nil || !m.RemindAt.Equal(now.Add(time.Duration(want.hours)*time.Hour)) || m.RemindNote != want.note {
				t.Fatalf("%d：%+v %v", i, m, err)
			}
		}
		now = now.Add(6 * time.Hour)
		send(t, s, 3)
	})
}

// TestReminderRace 两边同时发（搬家时新旧两个程序都开着），一个提醒也只发一次。
func TestReminderRace(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		now := time.Now().UTC()
		s.Now = func() time.Time { return now }
		for i := range 5 {
			th, err := s.CreateThread(ctx, admin, b.ID, "帖子"+strings.Repeat("！", i), "如题")
			if err != nil {
				t.Fatal(err)
			}
			if err := s.SetReminder(ctx, admin, th.ID, now.Add(time.Hour), nil); err != nil {
				t.Fatal(err)
			}
		}
		later := now.Add(time.Hour)
		s.Now = func() time.Time { return later }
		var wg sync.WaitGroup
		got := make([]int, 4)
		for i := range got {
			wg.Go(func() {
				n, err := s.SendReminders(ctx)
				if err != nil {
					t.Error(err)
				}
				got[i] = n
			})
		}
		wg.Wait()
		if sum := got[0] + got[1] + got[2] + got[3]; sum != 5 {
			t.Fatalf("一共发了 %d 个，应该是 5", sum)
		}
	})
}

// TestReminderMail 人一直没来，提醒邮件里也说一声。
func TestReminderMail(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newNoteRig(t, s)
		if err := s.SetReminder(ctx, r.cat, r.thread.ID, r.now.Add(time.Hour), nil); err != nil {
			t.Fatal(err)
		}
		r.pass(time.Hour)
		send(t, s, 1)
		r.pass(20 * time.Minute)
		if ids, err := s.DueMailNotes(ctx); err != nil || len(ids) != 1 || ids[0] != r.cat.ID {
			t.Fatalf("该给他发一封：%v %v", ids, err)
		}
		n, err := s.TakeMailNote(ctx, r.cat.ID)
		if err != nil || n == nil || len(n.Items) != 1 || n.Items[0].Kind != notification.KindRemind {
			t.Fatalf("%+v %v", n, err)
		}
	})
}
