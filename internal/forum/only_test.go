package forum_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

func floorsOf(ps []*ent.Post) []int {
	fs := make([]int, len(ps))
	for i, p := range ps {
		fs[i] = p.Floor
	}
	return fs
}

// TestPostsBy 测只看某人：按他写的楼层分页，删掉的只有版主看得到，注销了的人不给连起来。
func TestPostsBy(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		op, b := setup(t, s)
		reg := func(name string) *ent.User {
			u, err := s.Register(ctx, name, name+"@example.com", "password123", "")
			if err != nil {
				t.Fatal(err)
			}
			return u
		}
		alice, bob := reg("alice"), reg("bob")
		th, err := s.CreateThread(ctx, op, b.ID, "只看楼主", "一楼")
		if err != nil {
			t.Fatal(err)
		}
		// 2 楼起 alice、楼主轮着来，一共 70 层回复；最后 bob 一层。
		for i := range 70 {
			u := alice
			if i%2 == 1 {
				u = op
			}
			if _, err := s.Reply(ctx, u, th.ID, fmt.Sprint("第", i+2, "楼"), 0); err != nil {
				t.Fatal(err)
			}
		}
		last, err := s.Reply(ctx, bob, th.ID, "路过", 0)
		if err != nil {
			t.Fatal(err)
		}
		if th, err = s.ThreadFor(ctx, th.ID, nil); err != nil {
			t.Fatal(err)
		}

		for floor, want := range map[int]*ent.User{1: op, 2: alice, 3: op, 72: bob} {
			if u, err := s.FloorAuthor(ctx, th, floor); err != nil || u.ID != want.ID {
				t.Fatalf("第 %d 层：%v %v", floor, u, err)
			}
		}
		if _, err := s.FloorAuthor(ctx, th, 73); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("没有的楼层：%v", err)
		}

		// alice 写了 35 层：第一页 30 层，第二页 5 层。
		if n, err := s.CountPostsBy(ctx, th, alice.ID, false); err != nil || n != 35 {
			t.Fatalf("alice 的楼层数 %d %v", n, err)
		}
		p1, err := s.PostsBy(ctx, th, alice.ID, 1, false)
		if err != nil || len(p1) != forum.PostsPerPage || p1[0].Floor != 2 || p1[29].Floor != 60 || p1[0].Edges.Author == nil {
			t.Fatalf("第一页 %v %v", floorsOf(p1), err)
		}
		if p2, err := s.PostsBy(ctx, th, alice.ID, 2, false); err != nil || !slices.Equal(floorsOf(p2), []int{62, 64, 66, 68, 70}) {
			t.Fatalf("第二页 %v %v", floorsOf(p2), err)
		}
		if ps, err := s.PostsByAfter(ctx, th, op.ID, 66, false); err != nil || !slices.Equal(floorsOf(ps), []int{67, 69, 71}) {
			t.Fatalf("66 楼以后 %v %v", floorsOf(ps), err)
		}

		// 删一层：别人看少一层，版主看还在。
		if _, _, err := s.DeletePost(ctx, op, p1[0].ID, ""); err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			mod   bool
			n, f0 int
		}{{false, 34, 4}, {true, 35, 2}} {
			n, _ := s.CountPostsBy(ctx, th, alice.ID, c.mod)
			ps, err := s.PostsBy(ctx, th, alice.ID, 1, c.mod)
			if err != nil || n != c.n || ps[0].Floor != c.f0 {
				t.Fatalf("删了一层以后（版主 %v）：%d 层，从 %d 楼开始 %v", c.mod, n, ps[0].Floor, err)
			}
		}

		// bob 注销了：普通主题里不让只看他。
		if err := s.DeleteAccount(ctx, bob, "bob", "password123"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.FloorAuthor(ctx, th, last.Floor); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("注销了的人：%v", err)
		}
	})
}

// TestPreview 测预览：和发出去以后一样地渲染，什么都不存；骰子不掷；发不出去的说明原因。
func TestPreview(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, b := setup(t, s)
		alice, err := s.Register(ctx, "alice", "alice@example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		h, err := s.Preview(ctx, alice, 0, "**注意：**看这里 @tester\r\n\r\n||结局||\n\n/roll 1d6\n\n<script>alert(1)</script>")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"<strong>注意：</strong>看这里", `href="/u/tester"`, `class="spoiler"`, "dice-pending"} {
			if !strings.Contains(h, want) {
				t.Errorf("预览里应该有 %q：%s", want, h)
			}
		}
		if strings.Contains(h, "<script") {
			t.Errorf("HTML 不该放出来：%s", h)
		}
		if n, _ := s.UnreadCount(ctx, u.ID); n != 0 {
			t.Fatalf("预览不该通知被 @ 的人：%d", n)
		}
		for body, key := range map[string]string{" \n ": "err.body_empty", strings.Repeat("长", 20001): "err.body_long", "/roll 99x": "err.dice_expr"} {
			_, err := s.Preview(ctx, alice, 0, body)
			formErr(t, err, "body", key)
		}

		// 改楼层时用掷好的骰子；骰子行改了报错；别人的楼层不行。
		th, err := s.CreateThread(ctx, alice, b.ID, "掷一个", "/roll 1d2\n\n看看")
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.PostAt(ctx, th.ID, 1)
		if err != nil {
			t.Fatal(err)
		}
		if h, err = s.Preview(ctx, alice, p.ID, "/roll 1d2\n\n改了字"); err != nil || strings.Contains(h, "dice-pending") || !strings.Contains(h, "改了字") {
			t.Fatalf("改楼层的预览：%s %v", h, err)
		}
		_, err = s.Preview(ctx, alice, p.ID, "/roll 1d3\n\n改了字")
		formErr(t, err, "body", "err.dice_edit")
		bob, err := s.Register(ctx, "bob", "bob@example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.Preview(ctx, bob, p.ID, "/roll 1d2"); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("别人的楼层：%v", err)
		}
	})
}
