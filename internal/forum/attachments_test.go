package forum_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// 附件跟着哪层楼、谁能下载。
func TestAttachments(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "admin")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		alice, bob, carol := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")
		boards, err := s.Boards(ctx)
		if err != nil || len(boards) < 2 {
			t.Fatal(len(boards), err)
		}
		open, staff := boards[0], setAccess(t, s, boards[1], forum.BoardInput{View: board.ViewAccessStaff})
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		n := 0
		file := func(u *ent.User) (*ent.Attachment, string) {
			t.Helper()
			n++
			a, err := s.RecordFile(ctx, u, fmt.Sprintf("2026/12/%032x.zip", n), "资料.zip", 1234)
			must(err)
			if len(a.Code) != 26 || a.Code != strings.ToLower(a.Code) {
				t.Fatalf("地址不对：%q", a.Code)
			}
			return a, "[资料.zip](" + forum.FileURL(a) + ")"
		}
		// can 查这几个人能不能下载：yes 里的能，剩下的都不能；没登录的总是先去登录。
		all := map[string]*ent.User{"admin": admin, "alice": alice, "bob": bob, "carol": carol}
		can := func(what string, a *ent.Attachment, yes ...string) {
			t.Helper()
			ok := " " + strings.Join(yes, " ") + " "
			for name, u := range all {
				got, err := s.FileFor(ctx, a.Code, u)
				want := strings.Contains(ok, " "+name+" ")
				if want && (err != nil || got.ID != a.ID) || !want && !errors.Is(err, forum.ErrNotFound) {
					t.Errorf("%s：%s 能下载应该是 %v，得到 %v", what, name, want, err)
				}
			}
			if _, err := s.FileFor(ctx, a.Code, nil); !errors.Is(err, forum.ErrLogin) {
				t.Errorf("%s：没登录应该去登录，得到 %v", what, err)
			}
		}
		if _, err := s.FileFor(ctx, "nope", nil); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("没有的附件：%v", err)
		}

		// 还没发出去：只有自己和版主。
		a, link := file(alice)
		can("没发出去", a, "alice", "admin")
		th, err := s.CreateThread(ctx, alice, open.ID, "分享资料", "看这里 "+link)
		must(err)
		can("发出去了", a, "alice", "admin", "bob", "carol")

		// 别人把地址抄到仅版主可见的版块：还是跟着原来那层楼，不会变得看不到。
		_, err = s.CreateThread(ctx, admin, staff.ID, "抄一份", link)
		must(err)
		can("别人抄了地址", a, "alice", "admin", "bob", "carol")

		// 仅版主可见的版块里的附件：别的人就算知道地址、写进自己的帖子里也下载不了。
		secret, slink := file(admin)
		_, err = s.CreateThread(ctx, admin, staff.ID, "内部资料", slink)
		must(err)
		can("仅版主可见", secret, "admin")
		_, err = s.Reply(ctx, bob, th.ID, "我也贴一个 "+slink, 0)
		must(err)
		can("被贴到公开的版块", secret, "admin")

		// 整个主题挪到仅版主可见的版块，传的人自己还是能下载。
		_, err = s.MoveThread(ctx, admin, th.ID, staff.ID)
		must(err)
		can("挪走了", a, "alice", "admin")
		_, err = s.MoveThread(ctx, admin, th.ID, open.ID)
		must(err)
		can("挪回来", a, "alice", "admin", "bob", "carol")

		// 改帖：删掉的不再跟着，加上的跟着。
		first, err := s.DB().Post.Query().Where(post.ThreadID(th.ID), post.Floor(1)).Only(ctx)
		must(err)
		b, blink := file(alice)
		_, err = s.EditPost(ctx, alice, first.ID, "分享资料", "换成这个 "+blink)
		must(err)
		can("从帖子里删掉了", a, "alice", "admin")
		can("改帖时加上的", b, "alice", "admin", "bob", "carol")
		// 版主改别人的帖子，加上自己传的。
		m, mlink := file(admin)
		_, err = s.EditPost(ctx, admin, first.ID, "分享资料", blink+"\n\n"+mlink)
		must(err)
		can("版主加上的", m, "alice", "admin", "bob", "carol")
		can("版主改过以后原来的还在", b, "alice", "admin", "bob", "carol")

		// 删了楼：下载不了了，版主还能看；恢复以后又能了。
		p, err := s.Reply(ctx, bob, th.ID, "占个位", 0)
		must(err)
		c, clink := file(bob)
		_, err = s.EditPost(ctx, bob, p.ID, "", clink)
		must(err)
		can("回复里的", c, "alice", "admin", "bob", "carol")
		_, _, err = s.DeletePost(ctx, bob, p.ID, "")
		must(err)
		can("楼删了", c, "bob", "admin")
		_, _, err = s.RestorePost(ctx, admin, p.ID)
		must(err)
		can("楼恢复了", c, "alice", "admin", "bob", "carol")
		// 删掉重发一遍：跟着新的那层。
		_, _, err = s.DeletePost(ctx, bob, p.ID, "")
		must(err)
		_, err = s.Reply(ctx, bob, th.ID, "重发 "+clink, 0)
		must(err)
		can("重发了", c, "alice", "admin", "bob", "carol")
		_, err = s.DeleteThread(ctx, admin, th.ID, "")
		must(err)
		can("主题删了", b, "alice", "admin")
		_, err = s.RestoreThread(ctx, admin, th.ID)
		must(err)

		// 彻底删掉那层楼，附件的记录还在，只是不跟着谁。
		must(s.DB().Post.DeleteOneID(p.ID).Exec(ctx))
		if _, err := s.DB().Attachment.Get(ctx, c.ID); err != nil {
			t.Fatal(err)
		}
	})
}

// 24 小时里能传几个，同时传很多个也不会多。
func TestAttachmentQuota(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, alice, mod := register(t, s, "admin"), register(t, s, "alice"), register(t, s, "mod")
		mod, err := s.SetRole(ctx, admin, mod.ID, user.RoleModerator)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return now }
		var wg sync.WaitGroup
		var mu sync.Mutex
		ok, full := 0, 0
		for i := range forum.FilesPerDay + 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := s.RecordFile(ctx, alice, fmt.Sprintf("2026/12/%032x.pdf", i), "a.pdf", 1)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					ok++
				case errors.Is(err, forum.ErrFileQuota):
					full++
				default:
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if ok != forum.FilesPerDay || full != 6 {
			t.Fatalf("存进去 %d 个，拦下 %d 个", ok, full)
		}
		wantErr(t, s.CheckFile(ctx, alice), forum.ErrFileQuota)
		for i := range forum.FilesPerDay + 1 {
			if _, err := s.RecordFile(ctx, mod, fmt.Sprintf("2026/12/%032x.pdf", 100+i), "a.pdf", 1); err != nil {
				t.Fatalf("版主不限：%v", err)
			}
		}
		if err := s.CheckFile(ctx, mod); err != nil {
			t.Fatal(err)
		}
		now = now.Add(24*time.Hour + time.Second)
		if err := s.CheckFile(ctx, alice); err != nil {
			t.Fatalf("过了一天应该能传：%v", err)
		}
		if _, _, err := s.Restrict(ctx, admin, alice.ID, forum.RestrictInput{Kind: "mute", Duration: "1d"}); err != nil {
			t.Fatal(err)
		}
		alice, err = s.DB().User.Get(ctx, alice.ID)
		if err != nil {
			t.Fatal(err)
		}
		wantErr(t, s.CheckFile(ctx, alice), forum.ErrMuted)
	})
}
