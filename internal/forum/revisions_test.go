package forum_test

import (
	"context"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// later 把服务的时钟拨到 d 以后（过了改错字的宽限时间）。
func later(s *forum.Service, d time.Duration) {
	s.Now = func() time.Time { return time.Now().Add(d) }
}

func history(t *testing.T, s *forum.Service, u *ent.User, postID int) *forum.History {
	t.Helper()
	h, err := s.PostHistory(context.Background(), u, postID)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func bodies(h *forum.History) []string {
	var out []string
	for _, v := range h.Versions {
		out = append(out, v.Body)
	}
	return out
}

func TestEditGrace(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		th, err := s.CreateThread(ctx, alice, b.ID, "刚发的主题", "有个错字的内容")
		if err != nil {
			t.Fatal(err)
		}
		op := floor1(t, s, th)

		// 刚发完自己改错字：不存旧版本，也不标"已编辑"。
		p, err := s.EditPost(ctx, alice, op.ID, "刚发的主题", "改好错字的内容")
		if err != nil {
			t.Fatal(err)
		}
		if p.EditedAt != nil || p.Body != "改好错字的内容" {
			t.Fatalf("grace edit: edited_at=%v body=%q", p.EditedAt, p.Body)
		}
		if h := history(t, s, alice, op.ID); len(h.Versions) != 1 || h.Lost {
			t.Fatalf("grace edit kept a revision: %v", bodies(h))
		}

		// 版主改别人的帖子不算改错字，马上留下旧版本。
		if p, err = s.EditPost(ctx, admin, op.ID, "刚发的主题", "版主改的内容"); err != nil {
			t.Fatal(err)
		}
		if p.EditedAt == nil {
			t.Fatal("mod edit should mark edited")
		}
		// 标过"已编辑"以后，作者自己在宽限时间里改也要留下旧版本。
		if _, err = s.EditPost(ctx, alice, op.ID, "刚发的主题", "作者又改回来"); err != nil {
			t.Fatal(err)
		}
		h := history(t, s, alice, op.ID)
		if got := bodies(h); len(got) != 3 || got[0] != "改好错字的内容" || got[1] != "版主改的内容" || got[2] != "作者又改回来" {
			t.Fatalf("versions = %q", got)
		}
		if h.Versions[1].EditorID != admin.ID || h.Versions[2].EditorID != alice.ID || h.Versions[0].EditorID != alice.ID {
			t.Fatalf("editors = %d %d %d", h.Versions[0].EditorID, h.Versions[1].EditorID, h.Versions[2].EditorID)
		}
	})
}

func TestPostHistory(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		th, err := s.CreateThread(ctx, alice, b.ID, "标题一", "内容一")
		if err != nil {
			t.Fatal(err)
		}
		op := floor1(t, s, th)
		r, err := s.Reply(ctx, alice, th.ID, "回复一", 0)
		if err != nil {
			t.Fatal(err)
		}
		later(s, forum.EditGrace+time.Minute)

		if _, err := s.EditPost(ctx, alice, op.ID, "标题二", "内容二"); err != nil {
			t.Fatal(err)
		}
		later(s, forum.EditGrace+2*time.Minute)
		if _, err := s.EditPost(ctx, alice, op.ID, "标题二", "内容三"); err != nil {
			t.Fatal(err)
		}
		// 什么都没改的编辑不留版本。
		if _, err := s.EditPost(ctx, alice, op.ID, "标题二", "内容三"); err != nil {
			t.Fatal(err)
		}

		h := history(t, s, alice, op.ID)
		if len(h.Versions) != 3 || h.Lost {
			t.Fatalf("versions = %q lost=%v", bodies(h), h.Lost)
		}
		v1, v2, v3 := h.Versions[0], h.Versions[1], h.Versions[2]
		if v1.No != 1 || v1.Title != "标题一" || v1.Body != "内容一" || !v1.At.Equal(op.CreatedAt) || v1.RevID == 0 {
			t.Fatalf("v1 = %+v", v1)
		}
		if v2.Title != "标题二" || v2.Body != "内容二" || !v2.At.After(v1.At) || v2.RevID == 0 {
			t.Fatalf("v2 = %+v", v2)
		}
		if v3.No != 3 || v3.Title != "标题二" || v3.Body != "内容三" || v3.RevID != 0 || !v3.At.After(v2.At) || h.Current() != v3 {
			t.Fatalf("v3 = %+v", v3)
		}

		// 回复楼层的版本没有标题。
		if _, err := s.EditPost(ctx, alice, r.ID, "", "回复二"); err != nil {
			t.Fatal(err)
		}
		if h := history(t, s, alice, r.ID); len(h.Versions) != 2 || h.Versions[0].Title != "" || h.Versions[1].Title != "" {
			t.Fatalf("reply versions = %+v", h.Versions)
		}

		// 只有作者和版主看得到。
		_, err = s.PostHistory(ctx, bob, op.ID)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.PostHistory(ctx, nil, op.ID)
		wantErr(t, err, forum.ErrForbidden)
		if h := history(t, s, admin, op.ID); len(h.Versions) != 3 {
			t.Fatal("admin should see history")
		}
		_, err = s.PostHistory(ctx, alice, 9999)
		wantErr(t, err, forum.ErrNotFound)

		// 删掉的楼层：作者也看不到了，版主还能看。
		if _, _, err := s.DeletePost(ctx, alice, r.ID, ""); err != nil {
			t.Fatal(err)
		}
		_, err = s.PostHistory(ctx, alice, r.ID)
		wantErr(t, err, forum.ErrNotFound)
		if h := history(t, s, admin, r.ID); len(h.Versions) != 2 {
			t.Fatal("admin should see deleted post history")
		}

		// 标着"已编辑"却没有旧版本（有编辑历史之前改的、导入的）。
		r2, err := s.Reply(ctx, bob, th.ID, "老帖子", 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.DB().Post.UpdateOneID(r2.ID).SetEditedAt(time.Now()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if h := history(t, s, bob, r2.ID); !h.Lost || len(h.Versions) != 1 {
			t.Fatalf("lost = %v, versions = %d", h.Lost, len(h.Versions))
		}
	})
}

func TestRestoreRevision(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice := register(t, s, "alice")
		bob := register(t, s, "bob")
		th, err := s.CreateThread(ctx, alice, b.ID, "原来的标题", "原来的内容")
		if err != nil {
			t.Fatal(err)
		}
		op := floor1(t, s, th)
		other, err := s.Reply(ctx, bob, th.ID, "bob 的回复", 0)
		if err != nil {
			t.Fatal(err)
		}
		later(s, forum.EditGrace+time.Minute)
		if _, err := s.EditPost(ctx, alice, op.ID, "改坏的标题", "改坏的内容"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.EditPost(ctx, bob, other.ID, "", "bob 改过"); err != nil {
			t.Fatal(err)
		}
		v1 := history(t, s, alice, op.ID).Versions[0]
		otherRev := history(t, s, bob, other.ID).Versions[0]

		// 别人不能恢复；拿别的楼层的版本来恢复当作不存在。
		_, err = s.RestoreRevision(ctx, bob, op.ID, v1.RevID)
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.RestoreRevision(ctx, alice, op.ID, otherRev.RevID)
		wantErr(t, err, forum.ErrNotFound)
		_, err = s.RestoreRevision(ctx, alice, op.ID, 9999)
		wantErr(t, err, forum.ErrNotFound)

		// 恢复：标题和内容都回到那一版，改坏的样子也存成旧版本，还能再改回来。
		p, err := s.RestoreRevision(ctx, alice, op.ID, v1.RevID)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Thread(ctx, th.ID); p.Body != "原来的内容" || got.Title != "原来的标题" {
			t.Fatalf("restored: %q / %q", p.Body, got.Title)
		}
		h := history(t, s, alice, op.ID)
		if got := bodies(h); len(got) != 3 || got[1] != "改坏的内容" || h.Versions[1].Title != "改坏的标题" {
			t.Fatalf("after restore: %q", got)
		}

		// 锁了以后作者不能恢复，版主可以。
		if _, err := s.SetLocked(ctx, admin, th.ID, true); err != nil {
			t.Fatal(err)
		}
		_, err = s.RestoreRevision(ctx, alice, op.ID, h.Versions[1].RevID)
		wantErr(t, err, forum.ErrLocked)
		if _, err := s.RestoreRevision(ctx, admin, op.ID, h.Versions[1].RevID); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Thread(ctx, th.ID); got.Title != "改坏的标题" {
			t.Fatalf("mod restore title = %q", got.Title)
		}
	})
}
