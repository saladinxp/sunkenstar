package forum_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/digest"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// digestRig 是一个打开了热帖邮件（14 天）的论坛：cat 登录着，dog 发帖，bird 回帖。
type digestRig struct {
	*noteRig
	bird *ent.User
}

const day = 24 * time.Hour

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newDigestRig(t *testing.T, s *forum.Service) *digestRig {
	t.Helper()
	r := &digestRig{noteRig: newNoteRig(t, s)}
	s.SetZone(time.UTC)
	r.now = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	r.bird = register(t, s, "bird")
	r.visit()
	r.set(14)
	return r
}

func (r *digestRig) set(days int) {
	r.t.Helper()
	if err := r.s.SetDigest(context.Background(), r.boss, days); err != nil {
		r.t.Fatal(err)
	}
}

// hot 让 by 发 n 个帖子，每个有人回。
func (r *digestRig) hot(by *ent.User, prefix string, n int) (ids []int) {
	r.t.Helper()
	for i := range n {
		t := r.post(by, fmt.Sprintf("%s %d", prefix, i+1))
		for range i + 1 {
			if _, err := r.s.Reply(context.Background(), r.bird, t.ID, "回", 0); err != nil {
				r.t.Fatal(err)
			}
		}
		ids = append(ids, t.ID)
	}
	return ids
}

// take 走一遍真正的流程，返回给 cat 的那封。
func (r *digestRig) take() *forum.Digest {
	r.t.Helper()
	ctx := context.Background()
	run, err := r.s.Digests(ctx)
	if err != nil {
		r.t.Fatal(err)
	}
	if run == nil {
		return nil
	}
	var out *forum.Digest
	for _, id := range run.IDs {
		d, err := run.Take(ctx, id)
		if err != nil {
			r.t.Fatal(err)
		}
		if d != nil && id == r.cat.ID {
			out = d
		}
	}
	return out
}

func threadIDs(ts []*ent.Thread) (ids []int) {
	for _, t := range ts {
		ids = append(ids, t.ID)
	}
	return ids
}

func TestDigestTiming(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newDigestRig(t, s)
		ctx := context.Background()
		r.pass(10 * day)
		ids := r.hot(r.dog, "热帖", 6)
		mine := r.post(r.cat, "自己的")
		if _, err := s.Reply(ctx, r.bird, mine.ID, "回", 0); err != nil {
			t.Fatal(err)
		}
		if d := r.take(); d != nil {
			t.Fatal("才走了 10 天")
		}
		r.pass(4*day + time.Hour)
		slices.Reverse(ids) // 回得多的在前
		d := r.take()
		if d == nil || d.User.ID != r.cat.ID || d.Days != 14 || d.Last || !slices.Equal(threadIDs(d.Threads), ids[:5]) || d.Threads[0].Edges.Board == nil {
			t.Fatalf("走了 14 天该发：%+v", d)
		}
		if set, _ := s.MailNotes(ctx); set.Used != 1 {
			t.Fatalf("要算进今天的数量：%+v", set)
		}
		if r.take() != nil {
			t.Fatal("不能马上又发")
		}
		// 一个月以后再来一封，讲的是这一个月的；第三封说清楚是最后一封，之后不再发
		for i, last := range []bool{false, true} {
			r.pass(29 * day)
			r.hot(r.dog, "新的", 3)
			if r.take() != nil {
				t.Fatal("还没到一个月")
			}
			r.pass(day + time.Hour)
			if d = r.take(); d == nil || d.Days != 30 || d.Last != last || len(d.Threads) != 3 {
				t.Fatalf("第 %d 封：%+v", i+2, d)
			}
		}
		r.pass(29 * day)
		r.hot(r.dog, "又有新的", 3)
		r.pass(2 * day)
		if r.take() != nil {
			t.Fatal("连着三封还不来就不发了")
		}
		// 来过一次又从头算
		if _, _, err := s.CreateSession(ctx, r.cat.ID, "", ""); err != nil {
			t.Fatal(err)
		}
		r.pass(13 * day)
		r.hot(r.dog, "回来以后", 3)
		if r.take() != nil {
			t.Fatal("刚来过")
		}
		r.pass(day + time.Hour)
		if d = r.take(); d == nil || d.Last || d.Days != 14 {
			t.Fatalf("又走了 14 天：%+v", d)
		}
	})
}

func TestDigestSkips(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newDigestRig(t, s)
		ctx := context.Background()
		row := func() *ent.Digest { return s.DB().Digest.Query().Where(digest.UserID(r.cat.ID)).OnlyX(ctx) }
		r.pass(14*day + time.Hour)
		// 没人回的、置顶的、他屏蔽了的人发的、要登录才能看的版块里的都不算，剩两个不够
		r.hot(r.dog, "够热", 2)
		r.post(r.dog, "没人回")
		pin := r.hot(r.dog, "公告", 1)[0]
		s.DB().Thread.UpdateOneID(pin).SetPinned(true).ExecX(ctx)
		fox := register(t, s, "fox")
		r.hot(fox, "狐狸发的", 1)
		must(t, s.SetBlock(ctx, r.cat, fox, true))
		inside := r.hot(r.dog, "里面的", 1)[0]
		b := s.DB().Board.Create().SetSlug("inside").SetName("里面").SetViewAccess("members").SetPosition(99).SaveX(ctx)
		s.DB().Thread.UpdateOneID(inside).SetBoardID(b.ID).ExecX(ctx)
		if r.take() != nil || !row().Skipped || row().Times != 0 {
			t.Fatalf("不够三个不发：%+v", row())
		}
		more := r.hot(r.dog, "补一个", 1)
		if r.take() != nil {
			t.Fatal("一天以后再看")
		}
		r.pass(day)
		d := r.take()
		if d == nil || len(d.Threads) != 3 || !slices.Contains(threadIDs(d.Threads), more[0]) {
			t.Fatalf("够了该发：%+v", d)
		}
		// 没发出去：过一天再试，不算那一封
		if err := s.DigestFailed(ctx, d); err != nil {
			t.Fatal(err)
		}
		if r.take() != nil {
			t.Fatal("没发出去，不能马上又试")
		}
		r.pass(day)
		if d = r.take(); d == nil || row().Times != 1 {
			t.Fatalf("过一天该再试：%+v", row())
		}
		// 晚上不发
		if err := s.DigestFailed(ctx, d); err != nil {
			t.Fatal(err)
		}
		r.pass(day + 10*time.Hour)
		if run, err := s.Digests(ctx); err != nil || run != nil {
			t.Fatalf("晚上不发：%v %v", run, err)
		}
	})
}

func TestDigestWho(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newDigestRig(t, s)
		ctx := context.Background()
		r.pass(14*day + time.Hour)
		r.hot(r.dog, "热帖", 4)
		reset := func() {
			s.DB().Digest.Update().ClearTriedAt().SetTimes(0).ExecX(ctx)
		}
		up := func() *ent.UserUpdateOne { return s.DB().User.UpdateOneID(r.cat.ID) }
		for _, c := range []struct {
			name     string
			set, off func()
		}{
			{"退订了提醒、没选过这个", func() { up().SetNoticeMail(false).ExecX(ctx) }, func() { up().SetNoticeMail(true).ExecX(ctx) }},
			{"关了这个", func() { must(t, s.SetDigestMail(ctx, r.cat.ID, false)) }, func() { must(t, s.SetDigestMail(ctx, r.cat.ID, true)) }},
			{"邮箱没验证", func() { up().SetEmailVerified(false).ExecX(ctx) }, func() { up().SetEmailVerified(true).ExecX(ctx) }},
			{"封禁了", func() { up().SetBanKind(user.BanKindBan).ExecX(ctx) }, func() { up().ClearBanKind().ExecX(ctx) }},
			{"没有真邮箱", func() { up().SetEmail("cat@import.invalid").ExecX(ctx) }, func() { up().SetEmail("cat@example.com").ExecX(ctx) }},
		} {
			c.set()
			if d := r.take(); d != nil {
				t.Fatalf("%s：不该发", c.name)
			}
			c.off()
			if d := r.take(); d == nil {
				t.Fatalf("%s 去掉以后该发", c.name)
			}
			reset()
		}
		// 单独打开了这个、关着提醒的，照发
		up().SetNoticeMail(false).ExecX(ctx)
		if r.take() == nil {
			t.Fatal("自己选了要的该发")
		}
		reset()
		// 最多用掉一天的一半（数量前面用掉了，换一天）
		r.pass(day)
		must(t, s.SetMailNotes(ctx, r.boss, true, 1))
		if r.take() == nil {
			t.Fatal("一天一封时，一半算一封")
		}
		reset()
		run, err := s.Digests(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := run.Take(ctx, r.cat.ID); !errors.Is(err, forum.ErrMailNoteLimit) {
			t.Fatalf("今天的用完了：%v", err)
		}
		// 注销以后不留着
		must(t, s.DeleteAccount(ctx, r.cat, "cat", "password123"))
		if n := s.DB().Digest.Query().Where(digest.UserID(r.cat.ID)).CountX(ctx); n != 0 {
			t.Fatal("注销以后还记着他上次什么时候来")
		}
	})
}

// 没打开时不记谁什么时候来过；打开时从还登录着的人抄，没来过的人没有；关掉就删。
func TestDigestSwitch(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newDigestRig(t, s)
		ctx := context.Background()
		count := func() int { return s.DB().Digest.Query().CountX(ctx) }
		if row := s.DB().Digest.Query().OnlyX(ctx); row.UserID != r.cat.ID || !row.SeenAt.Equal(r.now) {
			t.Fatalf("只有登录着的 cat：%+v", row)
		}
		if err := s.SetDigest(ctx, r.cat, 0); !errors.Is(err, forum.ErrForbidden) {
			t.Fatal("用户改不了")
		}
		r.set(30)
		if d, _ := s.DigestDays(ctx); d != 30 || count() != 1 {
			t.Fatalf("改天数不动记着的：%d", d)
		}
		r.set(5)
		if d, _ := s.DigestDays(ctx); d != forum.DigestDaysDefault {
			t.Fatalf("没有 5 天这一项：%d", d)
		}
		tok, _, err := s.CreateSession(ctx, r.dog.ID, "", "")
		must(t, err)
		if count() != 2 {
			t.Fatal("登录了要记")
		}
		r.pass(2 * time.Hour)
		x, err := s.SessionOf(ctx, tok)
		must(t, err)
		_, err = s.TouchSession(ctx, x, "", "")
		must(t, err)
		if row := s.DB().Digest.Query().Where(digest.UserID(r.dog.ID)).OnlyX(ctx); !row.SeenAt.Equal(r.now) {
			t.Fatal("翻页时要更新")
		}
		r.set(0)
		if count() != 0 {
			t.Fatal("关掉要删")
		}
		if _, _, err = s.CreateSession(ctx, r.boss.ID, "", ""); err != nil || count() != 0 {
			t.Fatal("没打开时不记")
		}
	})
}

func TestDigestUnsub(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newDigestRig(t, s)
		ctx := context.Background()
		note, err := s.UnsubToken(ctx, r.cat, forum.UnsubNote)
		must(t, err)
		tok, err := s.UnsubToken(ctx, r.cat, forum.UnsubDigest)
		must(t, err)
		if u, kind, err := s.UserByUnsub(ctx, tok); err != nil || u.ID != r.cat.ID || kind != forum.UnsubDigest {
			t.Fatalf("%v %s", err, kind)
		}
		// 一种信的链接不能拿去退另一种
		for _, bad := range []string{tok[1:], "d" + note} {
			if _, _, err := s.UserByUnsub(ctx, bad); !errors.Is(err, forum.ErrNotFound) {
				t.Fatalf("%s 不该能用", bad)
			}
		}
	})
}

// 一个页面同时发好几个请求、几台设备同时打开：都来记"刚来过"，只该有一行，也都不出错。
func TestDigestVisitTogether(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		r := newDigestRig(t, s)
		ctx := context.Background()
		var list []*ent.Session
		for i := range 8 {
			x, err := s.DB().Session.Create().SetTokenHash(fmt.Sprintf("dog-%d", i)).SetUserID(r.dog.ID).
				SetExpiresAt(r.now.Add(1000 * time.Hour)).SetLastSeenAt(r.now).Save(ctx)
			must(t, err)
			list = append(list, x)
		}
		r.now = r.now.Add(2 * time.Hour)
		errs := make(chan error, len(list))
		for _, x := range list {
			go func() {
				_, err := s.TouchSession(ctx, x, "1.2.3.4", "x")
				errs <- err
			}()
		}
		for range list {
			must(t, <-errs)
		}
		if row := s.DB().Digest.Query().Where(digest.UserID(r.dog.ID)).OnlyX(ctx); !row.SeenAt.Equal(r.now) {
			t.Errorf("记的是 %v，应该是 %v", row.SeenAt, r.now)
		}
	})
}
