package forum_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// TestComments 测楼中楼：发评论、预览和分页、通知（合并成最新一条）、权限、删除和处罚时的清理。
func TestComments(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "阿猫")
		dog := register(t, s, "小狗子")
		mochi := register(t, s, "Mochi")
		passer := register(t, s, "路人")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		th, err := s.CreateThread(ctx, admin, boards[0].ID, "楼中楼测试", "一楼")
		if err != nil {
			t.Fatal(err)
		}
		f2, err := s.Reply(ctx, dog, th.ID, "二楼", 0)
		if err != nil {
			t.Fatal(err)
		}
		posts, _ := s.Posts(ctx, th, 1)
		f1 := posts[0]

		note := func(u *ent.User) *ent.Notification {
			t.Helper()
			ns, _, err := s.Notifications(ctx, u.ID, 1)
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range ns {
				if n.PostID == f2.ID {
					return n
				}
			}
			return nil
		}
		unread := func(u *ent.User) int {
			t.Helper()
			n, err := s.UnreadCount(ctx, u.ID)
			if err != nil {
				t.Fatal(err)
			}
			return n
		}

		// 换行压成一行；空的、太长的不行。行内格式和 @ 照常渲染。
		c1, err := s.AddComment(ctx, mochi, f2.ID, "说得**对**\n@路人 你看", 0)
		if err != nil {
			t.Fatal(err)
		}
		if c1.Body != "说得**对** @路人 你看" || !strings.Contains(c1.BodyHTML, "<strong>对</strong>") || !strings.Contains(c1.BodyHTML, `class="mention"`) || strings.HasPrefix(c1.BodyHTML, "<p>") {
			t.Fatalf("评论内容不对：%q %q", c1.Body, c1.BodyHTML)
		}
		var fe forum.FormError
		if _, err := s.AddComment(ctx, mochi, f2.ID, " \n ", 0); !errors.As(err, &fe) || fe["body"] != "err.body_empty" {
			t.Fatalf("空评论应该报错：%v", err)
		}
		if _, err := s.AddComment(ctx, mochi, f2.ID, strings.Repeat("长", forum.CommentMaxRunes+1), 0); !errors.As(err, &fe) || fe["body"] != "err.comment_long" {
			t.Fatalf("太长的评论应该报错：%v", err)
		}

		// 楼层作者收到"评论了你的楼层"，被 @ 的收到"在评论里提到了你"。
		if n := note(dog); n == nil || n.Kind != notification.KindComment || n.CommentID == nil || *n.CommentID != c1.ID || n.Edges.Comment == nil {
			t.Fatalf("小狗子应该收到评论通知：%+v", n)
		}
		if n := note(passer); n == nil || n.Kind != notification.KindCommentMention {
			t.Fatalf("路人应该收到提到通知：%+v", n)
		}

		// 小狗子读过以后，路人回复 Mochi 的评论：Mochi 收到"回复了你的评论"，小狗子那条通知更新成路人的、重新算未读。
		if _, err := s.MarkAllRead(ctx, dog.ID); err != nil {
			t.Fatal(err)
		}
		c2, err := s.AddComment(ctx, passer, f2.ID, "好的", c1.ID)
		if err != nil {
			t.Fatal(err)
		}
		if c2.ReplyToUserID == nil || *c2.ReplyToUserID != mochi.ID || c2.Edges.ReplyToUser == nil {
			t.Fatalf("应该记下回复的是 Mochi：%+v", c2)
		}
		if n := note(mochi); n == nil || n.Kind != notification.KindCommentReply {
			t.Fatalf("Mochi 应该收到回复通知：%+v", n)
		}
		if n := note(dog); n == nil || n.ReadAt != nil || n.ActorID != passer.ID || *n.CommentID != c2.ID {
			t.Fatalf("小狗子的通知应该换成最新的一条、变成未读：%+v", n)
		}
		if unread(dog) != 1 {
			t.Fatalf("同一层楼只留一条通知，未读数 = %d", unread(dog))
		}
		// 回复自己的评论不算回复谁。
		c3, err := s.AddComment(ctx, passer, f2.ID, "补充一句", c2.ID)
		if err != nil || c3.ReplyToUserID != nil {
			t.Fatalf("回复自己不该记下回复对象：%v %+v", err, c3)
		}
		// 回复别的楼层的评论也不算。
		if c, err := s.AddComment(ctx, passer, f1.ID, "一楼的评论", c1.ID); err != nil || c.ReplyToUserID != nil {
			t.Fatalf("回复别的楼层的评论不该记下回复对象：%v", err)
		}

		// 预览：每层最早的 3 条和总数；展开以后每页 20 条。
		for i := 0; i < 20; i++ {
			if _, err := s.AddComment(ctx, admin, f2.ID, "刷楼", 0); err != nil {
				t.Fatal(err)
			}
		}
		pre, counts, err := s.CommentPreviews(ctx, []int{f1.ID, f2.ID})
		if err != nil {
			t.Fatal(err)
		}
		if counts[f2.ID] != 23 || counts[f1.ID] != 1 || len(pre[f2.ID]) != 3 || pre[f2.ID][0].ID != c1.ID || len(pre[f1.ID]) != 1 {
			t.Fatalf("预览不对：counts=%v f2=%d f1=%d", counts, len(pre[f2.ID]), len(pre[f1.ID]))
		}
		if pre[f2.ID][0].Edges.Author == nil || pre[f2.ID][1].Edges.ReplyToUser == nil {
			t.Fatal("预览应该带着作者和被回复的人")
		}
		cs, total, page, err := s.Comments(ctx, f2.ID, 2)
		if err != nil || total != 23 || page != 2 || len(cs) != 3 {
			t.Fatalf("第 2 页：%v total=%d page=%d len=%d", err, total, page, len(cs))
		}
		if _, _, page, _ := s.Comments(ctx, f2.ID, 9); page != 2 {
			t.Fatalf("超出范围应该取最后一页，取了第 %d 页", page)
		}
		if p, _ := s.CommentPage(ctx, cs[0]); p != 2 {
			t.Fatalf("第 21 条在第 2 页，算成了第 %d 页", p)
		}

		// 删除：别人不能删；作者删自己的不写日志；版主删别人的写日志；删掉以后不显示、通知也不显示。
		if _, err := s.DeleteComment(ctx, dog, c1.ID); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("别人不能删：%v", err)
		}
		if _, err := s.DeleteComment(ctx, passer, c3.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteComment(ctx, admin, c1.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteComment(ctx, admin, c1.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("删过的再删应该找不到：%v", err)
		}
		logs, _, _ := s.ModLogs(ctx, 1, 10)
		if len(logs) != 1 || logs[0].Action != modlog.ActionCommentDelete || logs[0].Subject != "楼中楼测试" || *logs[0].Floor != 2 || !strings.Contains(logs[0].Detail, "@Mochi: 说得**对**") {
			t.Fatalf("版主删评论应该写一条日志：%+v", logs)
		}
		if _, counts, _ := s.CommentPreviews(ctx, []int{f2.ID}); counts[f2.ID] != 21 {
			t.Fatalf("删掉的不算数：%v", counts)
		}
		if n := note(passer); n != nil {
			t.Fatalf("评论删掉以后通知不该显示：%+v", n)
		}
		if _, err := s.Comment(ctx, c1.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("删掉的评论应该找不到：%v", err)
		}
		if c, err := s.Comment(ctx, c2.ID); err != nil || c.Edges.Post.Edges.Thread.ID != th.ID {
			t.Fatalf("Comment 应该带着楼层和主题：%v", err)
		}

		// 锁定以后只有版主能评论；删除的楼层不能评论。
		if _, err := s.SetLocked(ctx, admin, th.ID, true); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddComment(ctx, dog, f2.ID, "锁了", 0); !errors.Is(err, forum.ErrLocked) {
			t.Fatalf("锁定后不能评论：%v", err)
		}
		if _, err := s.AddComment(ctx, admin, f2.ID, "版主可以", 0); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetLocked(ctx, admin, th.ID, false); err != nil {
			t.Fatal(err)
		}
		f3, _ := s.Reply(ctx, mochi, th.ID, "三楼", 0)
		if _, _, err := s.DeletePost(ctx, mochi, f3.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddComment(ctx, dog, f3.ID, "删了", 0); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("删除的楼层不能评论：%v", err)
		}

		// 禁言的人不能评论；禁言时顺便清理会删掉最近 24 小时的评论。
		if _, n, err := s.Restrict(ctx, admin, passer.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "1d", Purge: true}); err != nil || n != 2 {
			t.Fatalf("应该清理掉路人的 2 条评论：%v %d", err, n)
		}
		passer, _ = s.UserByName(ctx, "路人")
		if _, err := s.AddComment(ctx, passer, f2.ID, "被禁言了", 0); !errors.Is(err, forum.ErrMuted) {
			t.Fatalf("禁言后不能评论：%v", err)
		}
		if _, counts, _ := s.CommentPreviews(ctx, []int{f1.ID, f2.ID}); counts[f2.ID] != 21 || counts[f1.ID] != 0 {
			t.Fatalf("清理以后的数量不对：%v", counts)
		}
	})
}
