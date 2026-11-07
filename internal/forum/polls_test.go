package forum_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

func TestPollLines(t *testing.T) {
	got := forum.PollLines("  火锅 \r\n\n烧烤   和  啤酒\n\t\n  ")
	if !slices.Equal(got, []string{"火锅", "烧烤 和 啤酒"}) {
		t.Fatalf("%q", got)
	}
}

func TestPolls(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, _ := s.Register(ctx, "alice", "alice@example.com", "password123", "")
		bob, _ := s.Register(ctx, "bob", "bob@example.com", "password123", "")
		carol, _ := s.Register(ctx, "carol", "carol@example.com", "password123", "")

		// 填得不对：和标题、正文的错误一起报。
		in := func(opts ...string) *forum.PollInput {
			return &forum.PollInput{Options: opts, MaxChoices: 1}
		}
		_, err := s.CreatePollThread(ctx, alice, b.ID, "吃什么", "大家投一下", in("火锅"))
		formErr(t, err, "poll_options", "err.poll_options")
		_, err = s.CreatePollThread(ctx, alice, b.ID, "吃什么", "大家投一下", in("火锅", "火锅 "))
		formErr(t, err, "poll_options", "err.poll_duplicate")
		long := ""
		for range 81 {
			long += "长"
		}
		_, err = s.CreatePollThread(ctx, alice, b.ID, "吃什么", "大家投一下", in("火锅", long))
		formErr(t, err, "poll_options", "err.poll_option_length")
		_, err = s.CreatePollThread(ctx, alice, b.ID, "吃什么", "大家投一下", &forum.PollInput{Options: []string{"a", "b"}, MaxChoices: 3})
		formErr(t, err, "poll_max", "err.poll_max")
		_, err = s.CreatePollThread(ctx, alice, b.ID, "吃什么", "大家投一下", &forum.PollInput{Options: []string{"a", "b"}, MaxChoices: 1, Days: 2})
		formErr(t, err, "poll_days", "err.poll_days")
		_, err = s.CreatePollThread(ctx, alice, b.ID, "x", "大家投一下", in("火锅"))
		formErr(t, err, "title", "err.title_length")

		// 多选，最多两项，三天后结束。
		th, err := s.CreatePollThread(ctx, alice, b.ID, "周五团建吃什么", "大家投一下",
			&forum.PollInput{Question: "  团建  吃什么？ ", Options: []string{"火锅", "烧烤", "日料", ""}, MaxChoices: 2, Days: 3})
		if err != nil {
			t.Fatal(err)
		}
		if !th.IsPoll {
			t.Fatal("应该是投票帖")
		}
		v, err := s.Poll(ctx, th, nil)
		if err != nil || v == nil {
			t.Fatal(v, err)
		}
		if v.Poll.Question != "团建 吃什么？" || len(v.Options) != 3 || v.Options[2].Text != "日料" || v.Poll.MaxChoices != 2 || v.Single() {
			t.Fatalf("%+v %v", v.Poll, v.Options)
		}
		if v.Poll.ClosesAt == nil || v.Poll.ClosesAt.Sub(v.Poll.CreatedAt) != 72*time.Hour {
			t.Fatalf("截止时间 %v", v.Poll.ClosesAt)
		}
		// 没登录：看不到结果（默认投了才能看），不能投。
		if !v.Open || v.Results || v.CanVote || v.CanClose {
			t.Fatalf("没登录 %+v", v)
		}
		hot, fire, sushi := v.Options[0].ID, v.Options[1].ID, v.Options[2].ID

		// 楼主随时能看结果、能结束。
		if v, _ = s.Poll(ctx, th, alice); !v.Results || !v.CanVote || !v.CanClose || v.Voted {
			t.Fatalf("楼主 %+v", v)
		}
		// 投票：选太多、空的、别的投票的选项都不行。
		formErr(t, s.Vote(ctx, bob, th.ID, []int{hot, fire, sushi}), "poll", "err.poll_pick")
		formErr(t, s.Vote(ctx, bob, th.ID, nil), "poll", "err.poll_pick")
		formErr(t, s.Vote(ctx, bob, th.ID, []int{hot, 999999}), "poll", "err.poll_pick")
		if err := s.Vote(ctx, bob, th.ID+1000, []int{hot}); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("没有的主题：%v", err)
		}

		if err := s.Vote(ctx, bob, th.ID, []int{hot, fire, hot}); err != nil {
			t.Fatal(err)
		}
		if err := s.Vote(ctx, carol, th.ID, []int{hot}); err != nil {
			t.Fatal(err)
		}
		check := func(viewer *ent.User, voters int, votes ...int) *forum.PollView {
			t.Helper()
			v, err := s.Poll(ctx, th, viewer)
			if err != nil {
				t.Fatal(err)
			}
			got := []int{}
			for _, o := range v.Options {
				got = append(got, o.Votes)
			}
			if v.Poll.Voters != voters || !slices.Equal(got, votes) {
				t.Fatalf("参与 %d 票数 %v，要 %d %v", v.Poll.Voters, got, voters, votes)
			}
			return v
		}
		v = check(bob, 2, 2, 1, 0)
		if !v.Voted || !v.Results || !v.Mine[hot] || !v.Mine[fire] || v.Mine[sushi] || v.Votes != 3 || v.Top != 2 || v.CanClose {
			t.Fatalf("bob %+v", v)
		}
		// 改投：换掉原来的选择，参与人数不变；和原来一样时什么都不变。
		if err := s.Vote(ctx, bob, th.ID, []int{sushi}); err != nil {
			t.Fatal(err)
		}
		check(bob, 2, 1, 0, 1)
		if err := s.Vote(ctx, bob, th.ID, []int{sushi}); err != nil {
			t.Fatal(err)
		}
		check(bob, 2, 1, 0, 1)

		// 别人不能结束；楼主能。结束以后不能再投，谁都能看结果。
		if err := s.ClosePoll(ctx, bob, th.ID); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("别人结束：%v", err)
		}
		if err := s.ClosePoll(ctx, alice, th.ID); err != nil {
			t.Fatal(err)
		}
		if err := s.Vote(ctx, admin, th.ID, []int{hot}); !errors.Is(err, forum.ErrPollClosed) {
			t.Fatalf("结束以后投：%v", err)
		}
		if v, _ = s.Poll(ctx, th, nil); v.Open || !v.Results {
			t.Fatalf("结束以后 %+v", v)
		}
		if l, _, _ := s.ModLogs(ctx, 1, 10); len(l) != 0 {
			t.Fatal("楼主自己结束不记管理日志")
		}

		// 单选、不投也能看结果；版主结束别人的投票记管理日志。到点自动结束。
		th2, err := s.CreatePollThread(ctx, alice, b.ID, "猫还是狗", "选一个", &forum.PollInput{Options: []string{"猫", "狗"}, MaxChoices: 1, Days: 1, ShowResults: true})
		if err != nil {
			t.Fatal(err)
		}
		v, _ = s.Poll(ctx, th2, bob)
		if !v.Single() || !v.Results || v.Voted {
			t.Fatalf("公开结果 %+v", v)
		}
		cat, dog := v.Options[0].ID, v.Options[1].ID
		formErr(t, s.Vote(ctx, bob, th2.ID, []int{cat, dog}), "poll", "err.poll_pick")
		if err := s.Vote(ctx, bob, th2.ID, []int{dog}); err != nil {
			t.Fatal(err)
		}
		real := s.Now
		s.Now = func() time.Time { return real().Add(25 * time.Hour) }
		if err := s.Vote(ctx, carol, th2.ID, []int{cat}); !errors.Is(err, forum.ErrPollClosed) {
			t.Fatalf("到点以后：%v", err)
		}
		s.Now = real

		th3, _ := s.CreatePollThread(ctx, alice, b.ID, "第三个", "选一个", in("甲", "乙"))
		if err := s.ClosePoll(ctx, admin, th3.ID); err != nil {
			t.Fatal(err)
		}
		if l, _, _ := s.ModLogs(ctx, 1, 10); len(l) != 1 || l[0].Action != "poll_close" || l[0].Subject != "第三个" {
			t.Fatalf("管理日志 %+v", l)
		}

		// 锁了的主题不能投；普通帖子没有投票。
		th4, _ := s.CreatePollThread(ctx, alice, b.ID, "第四个", "选一个", in("甲", "乙"))
		if _, err := s.SetLocked(ctx, admin, th4.ID, true); err != nil {
			t.Fatal(err)
		}
		th4, _ = s.Thread(ctx, th4.ID)
		v, _ = s.Poll(ctx, th4, bob)
		if err := s.Vote(ctx, bob, th4.ID, []int{v.Options[0].ID}); !errors.Is(err, forum.ErrPollClosed) || v.Open {
			t.Fatalf("锁了以后：%v %+v", err, v)
		}
		plain, _ := s.CreateThread(ctx, alice, b.ID, "普通帖子", "没有投票")
		if v, err := s.Poll(ctx, plain, bob); v != nil || err != nil || plain.IsPoll {
			t.Fatalf("普通帖子 %v %v", v, err)
		}
		if err := s.Vote(ctx, bob, plain.ID, []int{cat}); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("普通帖子投票：%v", err)
		}
	})
}
