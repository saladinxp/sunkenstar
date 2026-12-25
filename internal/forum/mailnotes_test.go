package forum_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// noteRig 是一个打开了提醒邮件的论坛：boss 是管理员，cat 收信，dog 找他。时钟由测试拨。
type noteRig struct {
	t              *testing.T
	s              *forum.Service
	now            time.Time
	boss, cat, dog *ent.User
	thread         *ent.Thread
}

func newNoteRig(t *testing.T, s *forum.Service) *noteRig {
	t.Helper()
	r := &noteRig{t: t, s: s, now: time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC)}
	s.Now = func() time.Time { return r.now }
	if err := s.EnsureDefaultBoards(context.Background(), "zh-CN"); err != nil {
		t.Fatal(err)
	}
	r.boss, r.cat, r.dog = register(t, s, "boss"), register(t, s, "cat"), register(t, s, "dog")
	if err := s.SetMailNotes(context.Background(), r.boss, true, 200); err != nil {
		t.Fatal(err)
	}
	r.now = r.now.Add(time.Minute)
	r.thread = r.post(r.cat, "猫的帖子")
	return r
}

func (r *noteRig) post(by *ent.User, title string) *ent.Thread {
	r.t.Helper()
	boards, err := r.s.Boards(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	th, err := r.s.CreateThread(context.Background(), by, boards[0].ID, title, "内容")
	if err != nil {
		r.t.Fatal(err)
	}
	return th
}

func (r *noteRig) pass(d time.Duration) { r.now = r.now.Add(d) }

func (r *noteRig) reply(body string) {
	r.t.Helper()
	if _, err := r.s.Reply(context.Background(), r.dog, r.thread.ID, body, 0); err != nil {
		r.t.Fatal(err)
	}
}

// visit 是 cat 打开了一下网站（登录设备的"上次使用"更新了），没有看通知。
func (r *noteRig) visit() {
	r.t.Helper()
	ctx := context.Background()
	if _, err := r.s.DB().Session.Create().SetTokenHash("t" + r.now.String()).SetUserID(r.cat.ID).
		SetExpiresAt(r.now.Add(1000 * time.Hour)).SetLastSeenAt(r.now).Save(ctx); err != nil {
		r.t.Fatal(err)
	}
}

// take 走一遍真正的流程：先找人，再取要写的事。没有信要发时返回 nil。
func (r *noteRig) take() *forum.MailNote {
	r.t.Helper()
	ctx := context.Background()
	ids, err := r.s.DueMailNotes(ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	var out *forum.MailNote
	for _, id := range ids {
		n, err := r.s.TakeMailNote(ctx, id)
		if err != nil {
			r.t.Fatal(err)
		}
		if n != nil && id == r.cat.ID {
			out = n
		}
	}
	return out
}

func (r *noteRig) sent(n *forum.MailNote) {
	r.t.Helper()
	if err := r.s.MailNoteSent(context.Background(), n); err != nil {
		r.t.Fatal(err)
	}
}

func TestMailNoteTiming(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newNoteRig(t, s)
		r.reply("第一条")
		if n := r.take(); n != nil {
			t.Fatal("刚回复就不该发")
		}
		r.pass(16 * time.Minute)
		n := r.take()
		if n == nil || len(n.Items) != 1 || n.User.ID != r.cat.ID {
			t.Fatalf("过了一刻钟还没看，应该发：%+v", n)
		}
		r.sent(n)

		// 他一直没回来：三天内只有这一封，里面说过的也不再说。
		r.pass(4 * time.Hour)
		r.reply("第二条")
		r.pass(20 * time.Hour)
		if r.take() != nil {
			t.Fatal("没回来过的人，三天里只发一封")
		}
		r.pass(50 * time.Hour)
		n = r.take()
		if n == nil || len(n.Items) != 1 {
			t.Fatalf("隔了三天该发第二封，只写第一封没说过的：%+v", n)
		}
		r.sent(n)

		// 他回来过，隔三个小时就能再发；他来的时候已经有的事不再说。
		r.pass(time.Hour)
		r.reply("第三条")
		r.pass(30 * time.Minute)
		r.visit()
		r.pass(time.Minute)
		r.reply("第四条")
		r.pass(time.Hour)
		if r.take() != nil {
			t.Fatal("离上一封不到三个小时")
		}
		r.pass(time.Hour)
		n = r.take()
		if n == nil || len(n.Items) != 1 {
			t.Fatalf("回来过以后，隔三个小时该发，只写他走了以后的：%+v", n)
		}
		r.sent(n)
	})
}

func TestMailNoteOnline(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newNoteRig(t, s)
		r.reply("在吗")
		r.pass(16 * time.Minute)
		r.visit()
		r.pass(5 * time.Minute)
		if r.take() != nil {
			t.Fatal("人在线，不用发邮件")
		}
		r.pass(time.Hour)
		if r.take() != nil {
			t.Fatal("他来的时候铃铛上就看得到了，走了以后不用再发")
		}
		r.reply("还在吗")
		r.pass(16 * time.Minute)
		if n := r.take(); n == nil || len(n.Items) != 1 {
			t.Fatalf("走了以后有新的，应该发：%+v", n)
		}
	})
}

// 读过的、删掉的、不该收的人，都不发。
func TestMailNoteSkips(t *testing.T) {
	ctx := context.Background()
	for name, f := range map[string]func(r *noteRig) error{
		"看过了":   func(r *noteRig) error { _, err := r.s.MarkAllRead(ctx, r.cat.ID); return err },
		"自己关了":  func(r *noteRig) error { return r.s.SetNoticeMail(ctx, r.cat.ID, false) },
		"邮箱没验证": func(r *noteRig) error { return r.s.DB().User.UpdateOne(r.cat).SetEmailVerified(false).Exec(ctx) },
		"导入时编的邮箱": func(r *noteRig) error {
			return r.s.DB().User.UpdateOne(r.cat).SetEmail("cat@imported.invalid").Exec(ctx)
		},
		"封号":    func(r *noteRig) error { return r.s.DB().User.UpdateOne(r.cat).SetBanKind(user.BanKindBan).Exec(ctx) },
		"站长关了":  func(r *noteRig) error { return r.s.SetMailNotes(ctx, r.boss, false, 200) },
		"太久以前的": func(r *noteRig) error { r.pass(80 * time.Hour); return nil },
		"帖子删了": func(r *noteRig) error {
			ps, err := r.s.Posts(ctx, r.thread, 1)
			if err != nil {
				return err
			}
			_, _, err = r.s.DeletePost(ctx, r.boss, ps[len(ps)-1].ID, "")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			forEachDB(t, func(t *testing.T, s *forum.Service) {
				r := newNoteRig(t, s)
				r.reply("你好")
				r.pass(16 * time.Minute)
				if err := f(r); err != nil {
					t.Fatal(err)
				}
				if n := r.take(); n != nil {
					t.Fatalf("不该发：%+v", n)
				}
			})
		})
	}
}

// 打开以前的事不翻出来发。
func TestMailNoteSince(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newNoteRig(t, s)
		ctx := context.Background()
		if err := r.s.SetMailNotes(ctx, r.boss, false, 200); err != nil {
			t.Fatal(err)
		}
		r.reply("打开以前的")
		r.pass(time.Minute)
		if err := r.s.SetMailNotes(ctx, r.boss, true, 200); err != nil {
			t.Fatal(err)
		}
		r.pass(time.Hour)
		if r.take() != nil {
			t.Fatal("打开以前的事不该发")
		}
		// 只改数量不算重新打开
		r.reply("打开以后的")
		r.pass(time.Minute)
		if err := r.s.SetMailNotes(ctx, r.boss, true, 50); err != nil {
			t.Fatal(err)
		}
		r.pass(16 * time.Minute)
		if n := r.take(); n == nil || len(n.Items) != 1 {
			t.Fatalf("改数量以后还该发：%+v", n)
		}
	})
}

func TestMailNoteChat(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newNoteRig(t, s)
		ctx := context.Background()
		for range 2 {
			if _, _, err := r.s.SendMessage(ctx, r.dog, r.cat, "悄悄话"); err != nil {
				t.Fatal(err)
			}
		}
		r.pass(16 * time.Minute)
		n := r.take()
		if n == nil || len(n.Items) != 0 || len(n.Chats) != 1 || n.Chats[0].Username != "dog" {
			t.Fatalf("有没读的私信应该发，同一个人的算一件：%+v", n)
		}
		r.sent(n)
		r.visit()
		r.pass(4 * time.Hour)
		if r.take() != nil {
			t.Fatal("说过的私信不再说")
		}
	})
}

func TestMailNoteLimit(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newNoteRig(t, s)
		ctx := context.Background()
		if err := r.s.SetMailNotes(ctx, r.boss, true, 1); err != nil {
			t.Fatal(err)
		}
		other := r.post(r.boss, "站长的帖子")
		r.reply("给猫")
		if _, err := r.s.Reply(ctx, r.dog, other.ID, "给站长", 0); err != nil {
			t.Fatal(err)
		}
		r.pass(16 * time.Minute)
		if n, err := r.s.TakeMailNote(ctx, r.cat.ID); err != nil || n == nil {
			t.Fatalf("第一封该发：%v %v", n, err)
		}
		if n, err := r.s.TakeMailNote(ctx, r.boss.ID); !errors.Is(err, forum.ErrMailNoteLimit) || n != nil {
			t.Fatalf("今天的发完了：%v %v", n, err)
		}
		if set, err := r.s.MailNotes(ctx); err != nil || set.Used != 1 || set.Limit != 1 {
			t.Fatalf("%+v %v", set, err)
		}
		r.pass(24 * time.Hour)
		if n, err := r.s.TakeMailNote(ctx, r.boss.ID); err != nil || n == nil {
			t.Fatalf("第二天重新算：%v %v", n, err)
		}
		var fe forum.FormError
		if err := r.s.SetMailNotes(ctx, r.boss, true, 0); !errors.As(err, &fe) {
			t.Fatal(err)
		}
		wantErr(t, r.s.SetMailNotes(ctx, r.cat, true, 10), forum.ErrForbidden)
	})
}

func TestMailNoteFailed(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newNoteRig(t, s)
		r.reply("你好")
		r.pass(16 * time.Minute)
		n := r.take()
		if err := r.s.MailNoteFailed(context.Background(), n); err != nil {
			t.Fatal(err)
		}
		r.pass(time.Hour)
		if r.take() != nil {
			t.Fatal("没发出去的，不能马上又试")
		}
		r.pass(12 * time.Hour)
		if n := r.take(); n == nil || len(n.Items) != 1 {
			t.Fatalf("过半天再试，还是那件事：%+v", n)
		}
	})
}

func TestUnsubToken(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newNoteRig(t, s)
		ctx := context.Background()
		tok, err := r.s.UnsubToken(ctx, r.cat, forum.UnsubNote)
		if err != nil {
			t.Fatal(err)
		}
		if u, kind, err := r.s.UserByUnsub(ctx, tok); err != nil || u.ID != r.cat.ID || kind != forum.UnsubNote {
			t.Fatalf("%v %v", u, err)
		}
		if again, _ := r.s.UnsubToken(ctx, r.cat, forum.UnsubNote); again != tok {
			t.Fatal("同一个人的链接应该一直一样")
		}
		_, mac, _ := strings.Cut(tok, ".")
		dog, _ := r.s.UnsubToken(ctx, r.dog, forum.UnsubNote)
		for _, bad := range []string{"", ".", mac, "1." + mac, "0" + tok, tok + "x", "99999." + mac, strings.SplitN(dog, ".", 2)[0] + "." + mac} {
			if bad == tok {
				continue
			}
			if _, _, err := r.s.UserByUnsub(ctx, bad); !errors.Is(err, forum.ErrNotFound) {
				t.Errorf("%q 应该不能用：%v", bad, err)
			}
		}
		if err := r.s.DB().User.UpdateOne(r.cat).SetEmail("new@example.com").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if _, _, err := r.s.UserByUnsub(ctx, tok); !errors.Is(err, forum.ErrNotFound) {
			t.Fatal("换了邮箱以后，旧邮箱里的链接不能再用")
		}
	})
}
