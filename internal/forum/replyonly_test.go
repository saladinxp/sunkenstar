package forum_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

func openHide(t *testing.T, s *forum.Service, b *ent.Board, on bool) *ent.Board {
	t.Helper()
	nb, err := s.UpdateBoard(context.Background(), b.ID, forum.BoardInput{Name: b.Name, Color: b.Color, Position: b.Position, ReplyToView: on})
	if err != nil {
		t.Fatal(err)
	}
	return nb
}

const hideBody = "网盘合集\n\n:::hide 下载\n提取码 zx81\n:::"

// 谁看得到：回过帖的、作者、版主；删了回帖、等审核、楼中楼、版块关掉时又怎样。
func TestReplyOnlyWho(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		clock := time.Date(2026, 5, 20, 12, 0, 0, 0, time.UTC)
		s.Now = func() time.Time { clock = clock.Add(time.Minute); return clock }
		admin, b := setup(t, s)
		alice, bob, carol, keeper := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol"), register(t, s, "keeper")
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		keeper, err := s.SetBoardMod(ctx, admin, b.ID, keeper, true)
		must(err)
		openHide(t, s, b, true)
		th, err := s.CreateThread(ctx, alice, b.ID, "资源", hideBody)
		must(err)
		see := func(what string, u *ent.User, want, wantWait bool) {
			t.Helper()
			th, err := s.Thread(ctx, th.ID)
			must(err)
			got, wait, err := s.SeesReplyOnly(ctx, u, th)
			if err != nil || got != want || wait != wantWait {
				t.Errorf("%s：看得到 %v、在等审核 %v（%v），应为 %v、%v", what, got, wait, err, want, wantWait)
			}
		}
		see("游客", nil, false, false)
		see("没回过的", bob, false, false)
		see("楼主", alice, true, false)
		see("版块版主", keeper, true, false)
		see("管理员", admin, true, false)

		ps, err := s.Posts(ctx, th, 1)
		must(err)
		op := ps[0]
		_, err = s.AddComment(ctx, bob, op.ID, "求资源", 0)
		must(err)
		see("只发过楼中楼", bob, false, false)

		p2, err := s.Reply(ctx, bob, th.ID, "谢谢", 0)
		must(err)
		see("回过帖", bob, true, false)
		see("别人回帖不算我的", carol, false, false)
		th, err = s.Thread(ctx, th.ID)
		must(err)
		for page, want := range map[int]int{1: 1, 2: 0, 0: 0} {
			if got, err := s.Unlocked(ctx, bob, th, p2, page); err != nil || len(got) != want || want == 1 && got[0].ID != op.ID {
				t.Errorf("第一次回帖，第 %d 页打开了 %v %v", page, got, err)
			}
		}
		p3, err := s.Reply(ctx, bob, th.ID, "又来", 0)
		must(err)
		if got, _ := s.Unlocked(ctx, bob, th, p3, 1); len(got) != 0 {
			t.Errorf("第二次回帖不算刚打开：%v", got)
		}
		if p, err := s.Reply(ctx, keeper, th.ID, "版主路过", 0); err != nil {
			t.Fatal(err)
		} else if got, _ := s.Unlocked(ctx, keeper, th, p, 1); len(got) != 0 {
			t.Errorf("版主本来就看得到：%v", got)
		}

		for _, p := range []*ent.Post{p2, p3} {
			_, _, err = s.DeletePost(ctx, bob, p.ID, "")
			must(err)
		}
		see("回帖都删了", bob, false, false)
		_, _, err = s.RestorePost(ctx, admin, p2.ID)
		must(err)
		see("版主恢复了回帖", bob, true, false)

		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewAll})
		_, err = s.Reply(ctx, carol, th.ID, "求看", 0)
		if !errors.Is(err, forum.ErrHeld) {
			t.Fatalf("应该压下来：%v", err)
		}
		see("回帖在等审核", carol, false, true)

		openHide(t, s, b, false)
		see("版块关掉以后，游客", nil, true, false)
	})
}

// 谁能写：版块开了、是楼主才行；关掉以后旧帖子照样能改错字。
func TestReplyOnlyWrite(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		_, err := s.CreateThread(ctx, alice, b.ID, "资源", hideBody)
		formErr(t, err, "body", "err.hide_off")
		openHide(t, s, b, true)
		th, err := s.CreateThread(ctx, alice, b.ID, "资源", hideBody)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.Reply(ctx, bob, th.ID, "我也藏 \n\n"+hideBody, 0)
		formErr(t, err, "body", "err.hide_op")
		if again, _ := s.Thread(ctx, th.ID); again.ReplyCount != 0 {
			t.Errorf("没发出去却算了一楼：%d", again.ReplyCount)
		}
		own, err := s.Reply(ctx, alice, th.ID, "补一个\n\n"+hideBody, 0)
		if err != nil {
			t.Fatalf("楼主在后面的楼层里：%v", err)
		}
		bp, err := s.Reply(ctx, bob, th.ID, "谢谢", 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.EditPost(ctx, bob, bp.ID, "", hideBody)
		formErr(t, err, "body", "err.hide_op")
		_, err = s.EditPost(ctx, admin, bp.ID, "", hideBody) // 看的是谁的楼层，不是谁在改
		formErr(t, err, "body", "err.hide_op")
		if _, err = s.EditPost(ctx, admin, own.ID, "", "版主改了\n\n"+hideBody); err != nil {
			t.Fatal(err)
		}
		openHide(t, s, b, false)
		if _, err = s.EditPost(ctx, alice, own.ID, "", "改个错字\n\n"+hideBody); err != nil {
			t.Errorf("关掉以后改旧帖子：%v", err)
		}
		if _, err = s.EditPost(ctx, alice, own.ID, "", "不藏了"); err != nil {
			t.Fatal(err)
		}
		_, err = s.EditPost(ctx, alice, own.ID, "", hideBody)
		formErr(t, err, "body", "err.hide_off")

		// 审核时版块还开着，通过时关了：照样发得出来，就是谁都看得到。
		openHide(t, s, b, true)
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewAll})
		_, err = s.CreateThread(ctx, alice, b.ID, "资源二", hideBody)
		var held *forum.HeldError
		if !errors.As(err, &held) {
			t.Fatalf("应该压下来：%v", err)
		}
		_, err = s.Reply(ctx, bob, th.ID, hideBody, 0)
		formErr(t, err, "body", "err.hide_op") // 不压下来让人白等
		openHide(t, s, b, false)
		if _, err = s.Approve(ctx, admin, held.Item.ID); err != nil {
			t.Errorf("通过：%v", err)
		}
	})
}

// 里面的内容谁也搜不到，露在外面的字和标题照样能搜。
func TestReplyOnlySearch(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		_, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		openHide(t, s, b, true)
		if _, err := s.CreateThread(ctx, alice, b.ID, "资源帖", hideBody); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateThread(ctx, alice, b.ID, "两样都有", "凶手是||老周||\n\n"+hideBody); err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateThread(ctx, bob, b.ID, "别的", "提取码 zx 是什么"); err != nil {
			t.Fatal(err)
		}
		find := func() {
			t.Helper()
			for _, tc := range []struct {
				q    string
				only bool
				want []string
			}{
				{"zx81", false, nil}, {"ZX8", false, nil}, {"提取码", false, []string{"别的"}},
				{"网盘", false, []string{"两样都有", "资源帖"}}, {"资源帖", false, []string{"资源帖"}}, {"下载", false, []string{"两样都有", "资源帖"}},
				{"老周", false, []string{"两样都有"}}, {"老周 zx81", false, nil},
				{"网盘 zx81", false, nil}, {"资源帖 网盘", false, []string{"资源帖"}}, {"资源帖 zx81", false, nil},
				{"资源帖", true, []string{"资源帖"}},
			} {
				for _, viewer := range []int{0, alice.ID, bob.ID} {
					ps, terms, more, err := s.Search(ctx, forum.SearchOptions{Query: tc.q, TitleOnly: tc.only, Viewer: viewer})
					if err != nil || more {
						t.Fatalf("搜 %q：%v %v", tc.q, more, err)
					}
					var got []string
					for _, p := range ps {
						got = append(got, p.Edges.Thread.Title)
						for _, seg := range forum.SearchExcerpt(p.BodyHTML, terms) {
							if strings.Contains(seg.Text, "zx81") {
								t.Errorf("搜 %q 的摘要漏了：%q", tc.q, seg.Text)
							}
						}
					}
					if !slices.Equal(got, tc.want) {
						t.Errorf("搜 %q（看的人 %d）：%v，应为 %v", tc.q, viewer, got, tc.want)
					}
				}
			}
		}
		find()
		if ok, err := s.EnsureSearchIndex(ctx, func() {}); err != nil {
			t.Fatal(err)
		} else if ok {
			find()
		}
	})
}
