package forum_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/forum"
)

// TestNotifications 测通知的产生规则、未读数、标记已读、删帖隐藏和清理。
func TestNotifications(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		op := register(t, s, "阿猫") // 第一个注册的是管理员
		dog := register(t, s, "小狗子")
		mochi := register(t, s, "Mochi")
		passer := register(t, s, "路人")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)

		unread := func(u *ent.User, want int) {
			t.Helper()
			n, err := s.UnreadCount(ctx, u.ID)
			if err != nil {
				t.Fatal(err)
			}
			if n != want {
				t.Fatalf("%s 的未读数 = %d，应该是 %d", u.Username, n, want)
			}
		}
		kinds := func(u *ent.User) string {
			t.Helper()
			ns, _, err := s.Notifications(ctx, u.ID, 1)
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, n := range ns {
				if n.Edges.Actor == nil || n.Edges.Post == nil || n.Edges.Post.Edges.Thread == nil {
					t.Fatal("通知应该带着触发的人、楼层和主题")
				}
				out = append(out, fmt.Sprintf("%s:%d:%s", n.Kind, n.Edges.Post.Floor, n.Edges.Actor.Username))
			}
			return strings.Join(out, " ")
		}

		// 1 楼 @ 了小狗子和自己：只有小狗子收到，自己不算。
		th, err := s.CreateThread(ctx, op, boards[0].ID, "通知测试", "@小狗子 来看看，@阿猫 是我自己")
		if err != nil {
			t.Fatal(err)
		}
		posts, _ := s.Posts(ctx, th, 1)
		if !strings.Contains(posts[0].BodyHTML, `<a class="mention" href="/u/%E5%B0%8F%E7%8B%97%E5%AD%90">@小狗子</a>`) {
			t.Fatalf("1 楼的 @ 应该变成链接：%s", posts[0].BodyHTML)
		}
		unread(op, 0)
		unread(dog, 1)

		// 2 楼：小狗子回帖并 @mochi（小写）。楼主收到"回复了主题"，Mochi 收到"@ 了你"。
		f2, err := s.Reply(ctx, dog, th.ID, "沙发 @mochi", 0)
		if err != nil {
			t.Fatal(err)
		}
		// 3 楼：Mochi 回复 2 楼并 @ 楼主。小狗子收到"回复了你"；楼主同时满足"回复主题"和"@"，只留"@"。
		f3, err := s.Reply(ctx, mochi, th.ID, "同意楼上，@阿猫 你说呢", 2)
		if err != nil {
			t.Fatal(err)
		}
		// 4 楼：路人回复 1 楼还 @ 楼主，楼主只收到一条"回复了你"。
		f4, err := s.Reply(ctx, passer, th.ID, "@阿猫 支持", 1)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := kinds(op), "reply:4:路人 mention:3:Mochi thread_reply:2:小狗子"; got != want {
			t.Fatalf("楼主的通知 = %q，应该是 %q", got, want)
		}
		if got, want := kinds(dog), "reply:3:Mochi mention:1:阿猫"; got != want {
			t.Fatalf("小狗子的通知 = %q，应该是 %q", got, want)
		}
		unread(op, 3)
		unread(dog, 2)
		unread(mochi, 1)
		unread(passer, 0)

		// 作者编辑时新加的 @ 补发，已经通知过的不重复。
		if _, err := s.EditPost(ctx, dog, f2.ID, "", "沙发 @mochi @路人"); err != nil {
			t.Fatal(err)
		}
		unread(mochi, 1)
		unread(passer, 1)
		// 版主改别人的帖子不发通知。
		if _, err := s.EditPost(ctx, op, f3.ID, "", "同意楼上，@阿猫 你说呢 @路人"); err != nil {
			t.Fatal(err)
		}
		unread(passer, 1)

		// 打开帖子看到的楼层算读过。
		if n, err := s.MarkPostsRead(ctx, op.ID, []int{f2.ID, f4.ID}); err != nil || n != 2 {
			t.Fatalf("MarkPostsRead = %d, %v", n, err)
		}
		unread(op, 1)

		// 楼层删掉后通知不显示、不算未读；恢复后又回来。
		if _, _, err := s.DeletePost(ctx, op, f3.ID, ""); err != nil {
			t.Fatal(err)
		}
		unread(op, 0)
		unread(dog, 1)
		if got := kinds(dog); got != "mention:1:阿猫" {
			t.Fatalf("删楼后小狗子的通知 = %q", got)
		}
		if _, _, err := s.RestorePost(ctx, op, f3.ID); err != nil {
			t.Fatal(err)
		}
		unread(op, 1)
		unread(dog, 2)

		if n, err := s.MarkAllRead(ctx, op.ID); err != nil || n != 1 {
			t.Fatalf("MarkAllRead = %d, %v", n, err)
		}
		unread(op, 0)
		if got := kinds(op); got == "" {
			t.Fatal("标为已读后通知还在列表里")
		}

		// 整个主题删掉，相关通知都不显示。
		if _, err := s.DeleteThread(ctx, op, th.ID, ""); err != nil {
			t.Fatal(err)
		}
		unread(dog, 0)
		unread(mochi, 0)

		// 一层楼最多通知 MaxMentions 个人。
		var at []string
		for i := range forum.MaxMentions + 2 {
			u := register(t, s, fmt.Sprintf("user%02d", i))
			at = append(at, "@"+u.Username)
		}
		th2, err := s.CreateThread(ctx, op, boards[0].ID, "点名", strings.Join(at, " "))
		if err != nil {
			t.Fatal(err)
		}
		p2, _ := s.Posts(ctx, th2, 1)
		n, err := s.DB().Notification.Query().Where(notification.PostID(p2[0].ID)).Count(ctx)
		if err != nil || n != forum.MaxMentions {
			t.Fatalf("点名 %d 个人，通知了 %d 个（%v），最多应该是 %d", len(at), n, err, forum.MaxMentions)
		}
		if c := strings.Count(p2[0].BodyHTML, `class="mention"`); c != len(at) {
			t.Fatalf("超过上限的 @ 也应该显示成链接，链接数 = %d", c)
		}

		// 读过超过 90 天的通知会被清理，没读的留着。
		now := s.Now
		s.Now = func() time.Time { return now().Add(forum.NotificationKeep + time.Hour) }
		defer func() { s.Now = now }()
		total, _ := s.DB().Notification.Query().Count(ctx)
		read, _ := s.DB().Notification.Query().Where(notification.ReadAtNotNil()).Count(ctx)
		if n, err := s.CleanupNotifications(ctx); err != nil || n != read || read == 0 {
			t.Fatalf("清理了 %d 条（%v），已读的有 %d 条", n, err, read)
		}
		if left, _ := s.DB().Notification.Query().Count(ctx); left != total-read {
			t.Fatalf("清理后剩 %d 条，应该是 %d", left, total-read)
		}
	})
}
