package forum_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/forum"
)

// 看别人的勋章进度，不算匿名主题里的：不然匿名主题里多一层楼、这里就多一个，对一下就知道是谁。
func TestBadgeProgressAnonymous(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		cat, dog := register(t, s, "cat"), register(t, s, "dog")
		hole, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: "hole", Name: "树洞", Anonymous: true})
		if err != nil {
			t.Fatal(err)
		}
		open, err := s.CreateThread(ctx, admin, b.ID, "公开的主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		secret, err := s.CreateThread(ctx, cat, hole.ID, "说个秘密", "别告诉别人")
		if err != nil {
			t.Fatal(err)
		}
		for _, th := range []*ent.Thread{open, secret} {
			p, err := s.Reply(ctx, cat, th.ID, "一层", 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.ToggleReaction(ctx, dog, p.ID, "👍"); err != nil {
				t.Fatal(err)
			}
		}
		for range 3 {
			if _, err := s.Reply(ctx, dog, secret.ID, "好的", 0); err != nil {
				t.Fatal(err)
			}
		}
		for name, c := range map[string]struct{ viewer, replies, likes, hot int }{
			"自己": {cat.ID, 2, 2, 4}, "别人": {dog.ID, 1, 1, 0}, "游客": {0, 1, 1, 0},
		} {
			got, err := s.BadgeProgress(ctx, cat.ID, c.viewer)
			if err != nil {
				t.Fatal(err)
			}
			if got[forum.BadgeChatterbox] != c.replies || got[forum.BadgePopular] != c.likes || got[forum.BadgeHotMaker] != c.hot {
				t.Errorf("%s看到的进度：%v，应为 %+v", name, got, c)
			}
		}
	})
}

// 删掉最后一层，主题回到原来的位置；恢复以后再上来。删中间的不动。
func TestDeleteLastReply(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { return clock }
		admin, b := setup(t, s)
		cat, spam := register(t, s, "cat"), register(t, s, "spam")
		th, err := s.CreateThread(ctx, admin, b.ID, "一年前的主题", "正文")
		if err != nil {
			t.Fatal(err)
		}
		var ps []*ent.Post
		for i, u := range []*ent.User{cat, spam, spam} {
			clock = clock.AddDate(0, 1+i, 0)
			p, err := s.Reply(ctx, u, th.ID, "说一句", 0)
			if err != nil {
				t.Fatal(err)
			}
			ps = append(ps, p)
		}
		last := func(step string, at time.Time, by *ent.User) {
			t.Helper()
			got, err := s.DB().Thread.Get(ctx, th.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !got.LastPostAt.Equal(at) || got.LastPosterID == nil || *got.LastPosterID != by.ID {
				t.Errorf("%s：最后回复 %v %v，应为 %v %d", step, got.LastPostAt, got.LastPosterID, at, by.ID)
			}
		}
		clock = clock.AddDate(1, 0, 0)
		del := func(p *ent.Post) {
			t.Helper()
			if _, _, err := s.DeletePost(ctx, admin, p.ID, ""); err != nil {
				t.Fatal(err)
			}
		}
		del(ps[1])
		last("删中间的", ps[2].CreatedAt, spam)
		del(ps[2])
		last("删最后的", ps[0].CreatedAt, cat)
		del(ps[0])
		last("回复都删了", th.CreatedAt, admin)
		if _, _, err := s.RestorePost(ctx, admin, ps[1].ID); err != nil {
			t.Fatal(err)
		}
		last("恢复", ps[1].CreatedAt, spam)
		if _, _, err := s.RestorePost(ctx, admin, ps[0].ID); err != nil {
			t.Fatal(err)
		}
		last("恢复前面的", ps[1].CreatedAt, spam)
	})
}

// 改帖子时只通知新 @ 到的人：原来的那条通知已经清掉了，也不再发一遍。
func TestEditMentionsOnce(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		cat, dog := register(t, s, "cat"), register(t, s, "dog")
		th, err := s.CreateThread(ctx, admin, b.ID, "找人", "@cat 在吗")
		if err != nil {
			t.Fatal(err)
		}
		mentions := func(u *ent.User) int {
			t.Helper()
			n, err := s.DB().Notification.Query().Where(notification.UserID(u.ID), notification.KindEQ(notification.KindMention)).Count(ctx)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		if mentions(cat) != 1 {
			t.Fatal("发帖时该通知 cat")
		}
		s.DB().Notification.Delete().ExecX(ctx) // 读过 90 天就清掉了
		if _, err := s.EditPost(ctx, admin, firstPostID(t, s, th), "找人", "@cat 在吗，@dog 也来"); err != nil {
			t.Fatal(err)
		}
		if mentions(cat) != 0 || mentions(dog) != 1 {
			t.Fatalf("只该通知新 @ 到的 dog：cat %d 条，dog %d 条", mentions(cat), mentions(dog))
		}
	})
}

// 注销了的人不参加抽楼。
func TestDrawSkipsDeleted(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		gone, dog := register(t, s, "gone"), register(t, s, "dog")
		th, err := s.CreateThread(ctx, admin, b.ID, "抽一位", "回帖就算")
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range []*ent.User{gone, gone, gone, dog} {
			if _, err := s.Reply(ctx, u, th.ID, "我来", 0); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.DeleteAccount(ctx, gone, "gone", "password123"); err != nil {
			t.Fatal(err)
		}
		d, err := s.Draw(ctx, admin, th.ID, forum.DrawInput{Count: 10})
		if err != nil {
			t.Fatal(err)
		}
		if d.Candidates != 1 {
			t.Fatalf("只有 dog 能抽中：%+v", d)
		}
	})
}

// 注册规则和发帖限制存在一起、两个风格包存在一起：同时改，谁的都不能丢。
func TestSettingsConcurrent(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		for i := range 4 {
			var wg sync.WaitGroup
			run := func(f func() error) {
				wg.Go(func() {
					if err := f(); err != nil {
						t.Error(err)
					}
				})
			}
			run(func() error { return s.SetPostRules(ctx, admin, forum.PostRulesInput{Gap: 10 + i}) })
			run(func() error { return s.SetRegisterRules(ctx, admin, forum.RegisterRulesInput{RegPerIP: 20 + i}) })
			for _, name := range []string{"甲", "乙"} {
				run(func() error {
					_, _, err := s.InstallPack(ctx, admin, "/* 名字: "+name+strings.Repeat("一", i)+"\n基于: tide */\n.a{}")
					return err
				})
			}
			wg.Wait()
			r, err := s.Rules(ctx)
			if err != nil || r.Gap != 10+i || r.RegPerIP != 20+i {
				t.Fatalf("第 %d 次：规则丢了一半：%+v %v", i, r, err)
			}
			if ps, err := s.Packs(ctx); err != nil || len(ps.Items) != 2*(i+1) {
				t.Fatalf("第 %d 次：风格包该有 %d 个：%+v %v", i, 2*(i+1), ps.Items, err)
			}
		}
	})
}

// 同一张图传过两次有两条记录，包里只放一份。
func TestExportSameImageTwice(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, _ := setup(t, s)
		key := "2026/12/" + strings.Repeat("ab", 16) + ".png"
		for range 2 {
			if _, err := s.RecordUpload(ctx, u, forum.UploadInfo{Key: key, Hash: key[8:40], URL: "/uploads/" + key, Size: 3, Width: 2, Height: 2}); err != nil {
				t.Fatal(err)
			}
		}
		var buf bytes.Buffer
		if err := s.ExportData(ctx, u, &buf, func(string) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("png")), nil }); err != nil {
			t.Fatal(err)
		}
		zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, f := range zr.File {
			if slices.Contains(names, f.Name) {
				t.Errorf("包里有两个 %s", f.Name)
			}
			names = append(names, f.Name)
		}
		if !slices.Contains(names, "uploads/"+key) {
			t.Errorf("图没放进去：%v", names)
		}
	})
}
