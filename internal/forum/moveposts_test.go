package forum_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/forum"
)

func TestParseFloors(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []int
		ok   bool
	}{
		{"3", []int{3}, true},
		{"3、5-7, 9", []int{3, 5, 6, 7, 9}, true},
		{"#3 #5–6", []int{3, 5, 6}, true},
		{"３，５到６楼", []int{3, 5, 6}, true},
		{"5 - 7", []int{5, 6, 7}, true},
		{"9-", []int{9, 10}, true},
		{"8-99999999", []int{8, 9, 10}, true},
		{"3 3 2", []int{2, 3}, true},
		{"99", nil, true},
		{"", nil, true},
		{"7-5", nil, false},
		{"abc", nil, false},
		{"-3", nil, false},
		{"0", nil, false},
		{"1.5", nil, false},
	} {
		got, ok := forum.ParseFloors(c.in, 10)
		if ok != c.ok || !slices.Equal(got, c.want) {
			t.Errorf("ParseFloors(%q) = %v %v，应该是 %v %v", c.in, got, ok, c.want, c.ok)
		}
	}
	if got := forum.FloorsText([]int{3, 5, 6, 7, 9}); got != "#3 #5-7 #9" {
		t.Errorf("FloorsText = %q", got)
	}
}

// posts 是主题里所有的楼层，按楼层号。
func postsOf(t *testing.T, s *forum.Service, id int) []*ent.Post {
	t.Helper()
	th, err := s.Thread(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var out []*ent.Post
	for page := 1; page <= forum.Pages(th); page++ {
		ps, err := s.Posts(context.Background(), th, page)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ps...)
	}
	if len(out) != th.ReplyCount+1 {
		t.Fatalf("主题 %d 有 %d 层，回复数是 %d", id, len(out), th.ReplyCount)
	}
	for i, p := range out {
		if p.Floor != i+1 {
			t.Fatalf("主题 %d 的楼层号断了：第 %d 个是 %d 楼", id, i+1, p.Floor)
		}
	}
	return out
}

func threadNow(t *testing.T, s *forum.Service, id int) *ent.Thread {
	t.Helper()
	th, err := s.Thread(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return th
}

func TestMovePosts(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		base := time.Now().Add(-time.Hour).Truncate(time.Second)
		s.Now = func() time.Time { return base }
		step := func() { base = base.Add(time.Minute) }
		th, err := s.CreateThread(ctx, alice, b.ID, "今天吃什么", "如题")
		if err != nil {
			t.Fatal(err)
		}
		say := func(u *ent.User, id int, body string, to int) *ent.Post {
			t.Helper()
			step()
			p, err := s.Reply(ctx, u, id, body, to)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		p2 := say(bob, th.ID, "吃面", 0)
		p3 := say(bob, th.ID, "说起来你们用什么键盘", 0)
		p4 := say(alice, th.ID, "用青轴", 3)
		p5 := say(bob, th.ID, "面里加蛋", 2)
		p6 := say(bob, th.ID, "青轴太吵了", 4)
		if _, err := s.ToggleReaction(ctx, alice, p3.ID, "👍"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AddComment(ctx, alice, p3.ID, "我也想知道", 0); err != nil {
			t.Fatal(err)
		}
		step()

		// 只有管得了的版主能挪；1 楼不行；没挑、版块不对、标题太短都说清楚。
		in := forum.MoveInput{Floors: []int{3, 4, 6}, Title: "你们用什么键盘", BoardID: b.ID}
		_, _, err = s.MovePosts(ctx, alice, th.ID, in)
		wantErr(t, err, forum.ErrForbidden)
		_, _, err = s.MovePosts(ctx, admin, th.ID, forum.MoveInput{Floors: []int{1, 3}, Title: "你们用什么键盘", BoardID: b.ID})
		formErr(t, err, "floors", "err.move_first")
		_, _, err = s.MovePosts(ctx, admin, th.ID, forum.MoveInput{Floors: []int{99}, Title: "你们用什么键盘", BoardID: b.ID})
		formErr(t, err, "floors", "err.move_none")
		_, _, err = s.MovePosts(ctx, admin, th.ID, forum.MoveInput{Floors: []int{3}, Title: "", BoardID: b.ID})
		formErr(t, err, "title", "err.title_length")
		_, _, err = s.MovePosts(ctx, admin, th.ID, forum.MoveInput{Floors: []int{3}, Title: "你们用什么键盘", BoardID: 9999})
		formErr(t, err, "board", "err.board_missing")
		_, _, err = s.MovePosts(ctx, admin, th.ID, forum.MoveInput{Floors: []int{3}, To: th.ID})
		formErr(t, err, "to", "err.move_same")
		_, _, err = s.MovePosts(ctx, admin, th.ID, forum.MoveInput{Floors: []int{3}, To: 9999})
		formErr(t, err, "to", "err.move_gone")
		if n := len(postsOf(t, s, th.ID)); n != 6 {
			t.Fatalf("没挪成时不能动：%d 层", n)
		}
		stats, err := s.Stats(ctx)
		if err != nil {
			t.Fatal(err)
		}

		// 挪到新主题：先后不变，最前面的成为 1 楼，回复第几楼跟着改；原处留空位，别的楼层号不变。
		nt, first, err := s.MovePosts(ctx, admin, th.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		if first.ID != p3.ID || first.Floor != 1 || nt.AuthorID != bob.ID || nt.Title != in.Title || !nt.CreatedAt.Equal(p3.CreatedAt) {
			t.Fatalf("新主题：%+v %+v", nt, first)
		}
		if nt.ReactionCount != 1 || nt.ReplyCount != 2 || !nt.LastPostAt.Equal(p6.CreatedAt) || nt.LastPosterID == nil || *nt.LastPosterID != bob.ID {
			t.Fatalf("新主题的数：%+v", nt)
		}
		got := postsOf(t, s, nt.ID)
		if got[0].ID != p3.ID || got[1].ID != p4.ID || got[2].ID != p6.ID {
			t.Fatalf("先后不对：%v", got)
		}
		if *got[1].ReplyToFloor != 1 || *got[2].ReplyToFloor != 2 || *got[1].MovedFrom != th.ID {
			t.Fatalf("回复第几楼没跟着改：%+v %+v", got[1], got[2])
		}
		old := postsOf(t, s, th.ID)
		if old[1].ID != p2.ID || old[4].ID != p5.ID || *old[4].ReplyToFloor != 2 {
			t.Fatalf("没挪的楼层动了：%v", old)
		}
		for i, id := range map[int]int{2: p3.ID, 3: p4.ID, 5: p6.ID} {
			if !forum.Vacant(old[i]) || *old[i].MovedTo != id || old[i].DeletedAt == nil {
				t.Fatalf("%d 楼应该是空位：%+v", i+1, old[i])
			}
		}
		th = threadNow(t, s, th.ID)
		if th.ReactionCount != 0 || !th.LastPostAt.Equal(p5.CreatedAt) {
			t.Fatalf("原来的主题的数：%+v", th)
		}
		if after, err := s.Stats(ctx); err != nil || after.Posts != stats.Posts || after.Threads != stats.Threads+1 {
			t.Fatalf("全站的帖子数不该变：%+v → %+v（%v）", stats, after, err)
		}
		if bd, _ := s.Board(ctx, b.ID); bd.ThreadCount != 2 {
			t.Fatalf("版块主题数 = %d", bd.ThreadCount)
		}
		// 楼中楼、表态跟着走。
		if cs, _, _, err := s.Comments(ctx, p3.ID, 1); err != nil || len(cs) != 1 {
			t.Fatalf("楼中楼没跟着走：%v %v", cs, err)
		}

		// 空位不能恢复、不能删，不在回收站里。
		_, _, err = s.RestorePost(ctx, admin, old[2].ID)
		wantErr(t, err, forum.ErrNotFound)
		_, _, err = s.DeletePost(ctx, admin, old[2].ID, "")
		wantErr(t, err, forum.ErrNotFound)
		if bin, _, err := s.FindReplies(ctx, admin, forum.PostFilter{Deleted: true}); err != nil || len(bin) != 0 {
			t.Fatalf("回收站里不该有空位：%v %v", bin, err)
		}
		// 通知：作者各收到一条，管理日志记着挪了哪几层。
		for _, u := range []*ent.User{alice, bob} {
			ns, _, err := s.Notifications(ctx, u.ID, 1)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, x := range ns {
				if x.Kind == notification.KindMoved {
					n++
					if x.Edges.Post.ThreadID != nt.ID {
						t.Fatalf("通知指错了：%+v", x)
					}
				}
			}
			if n != 1 {
				t.Fatalf("%s 收到 %d 条被挪走的通知", u.Username, n)
			}
		}
		l := logs(t, s)[0]
		if l.Action != modlog.ActionPostMove || *l.ThreadID != th.ID || !strings.Contains(l.Detail, "#3-4 #6 → 你们用什么键盘") {
			t.Fatalf("管理日志：%+v", l)
		}
		ref, err := s.MovedTo(ctx, bob, []int{p6.ID})
		if err != nil || ref[p6.ID].Floor != 3 || ref[p6.ID].Title != nt.Title {
			t.Fatalf("去处：%+v %v", ref, err)
		}

		// 再在新主题里说两句，挪到第三个主题；从第一个主题的空位还找得到。
		p7 := say(alice, nt.ID, "静电容", 1)
		step()
		other, err := s.CreateThread(ctx, bob, b.ID, "外设讨论", "都来这里")
		if err != nil {
			t.Fatal(err)
		}
		if _, first, err = s.MovePosts(ctx, admin, nt.ID, forum.MoveInput{Floors: []int{3, 4}, To: other.ID}); err != nil || first.Floor != 2 {
			t.Fatalf("挪到已有的主题：%+v %v", first, err)
		}
		if ref, _ = s.MovedTo(ctx, bob, []int{p6.ID}); ref[p6.ID].ThreadID != other.ID || ref[p6.ID].Floor != 2 {
			t.Fatalf("挪了两次以后的去处：%+v", ref)
		}
		o := threadNow(t, s, other.ID)
		if o.ReplyCount != 2 || !o.LastPostAt.Equal(base) || *o.LastPosterID != bob.ID {
			t.Fatalf("最后发言按时间算：%+v", o)
		}
		// 挪回最早的主题：回到原来的空位上，回复第几楼也还原。
		if _, first, err = s.MovePosts(ctx, admin, other.ID, forum.MoveInput{Floors: []int{2}, To: th.ID}); err != nil || first.Floor != 6 || first.MovedFrom != nil || *first.ReplyToFloor != 4 {
			t.Fatalf("挪回去：%+v %v", first, err)
		}
		if old = postsOf(t, s, th.ID); len(old) != 6 || old[5].ID != p6.ID {
			t.Fatalf("没回到原来的空位：%v", old)
		}
		_ = p7
	})
}

// 拆出来的能整个放回去，和没拆过一样；有人回了新的就不能放了，不相干的帖子更放不过去。
func TestPutBack(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		th, err := s.CreateThread(ctx, alice, b.ID, "周末去哪玩", "求推荐")
		if err != nil {
			t.Fatal(err)
		}
		reply := func(u *ent.User, id int, body string) *ent.Post {
			t.Helper()
			p, err := s.Reply(ctx, u, id, body, 0)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		for i := range 5 {
			reply([]*ent.User{alice, bob}[i%2], th.ID, fmt.Sprintf("第 %d 条", i+1))
		}
		before := postsOf(t, s, th.ID)
		split := func() *ent.Thread {
			t.Helper()
			nt, _, err := s.MovePosts(ctx, admin, th.ID, forum.MoveInput{Floors: []int{3, 5}, Title: "先拆出去", BoardID: b.ID})
			if err != nil {
				t.Fatal(err)
			}
			return nt
		}
		from := func(id int, want int, grown bool) {
			t.Helper()
			x, err := s.Thread(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			got, g, err := s.SplitFrom(ctx, admin, x)
			if err != nil || g != grown || (got == nil) != (want == 0) || got != nil && got.ID != want {
				t.Fatalf("从哪拆出来的：%+v %v %v，应该是 %d %v", got, g, err, want, grown)
			}
		}
		same := func() {
			t.Helper()
			after := postsOf(t, s, th.ID)
			for i, p := range before {
				q := after[i]
				if p.ID != q.ID || p.Body != q.Body || q.MovedFrom != nil || q.DeletedAt != nil {
					t.Fatalf("%d 楼不一样了：\n%+v\n%+v", i+1, p, q)
				}
			}
		}

		nt := split()
		from(nt.ID, th.ID, false)
		from(th.ID, 0, false)
		if x, _, err := s.SplitFrom(ctx, bob, nt); err != nil || x != nil {
			t.Fatalf("管不了的人不该看到：%+v %v", x, err)
		}
		_, _, err = s.PutBack(ctx, bob, nt.ID)
		wantErr(t, err, forum.ErrForbidden)
		if _, err := s.SetBookmark(ctx, alice, nt.ID, true); err != nil {
			t.Fatal(err)
		}
		if err := s.SetWatch(ctx, bob, nt.ID, true); err != nil {
			t.Fatal(err)
		}
		got, first, err := s.PutBack(ctx, admin, nt.ID)
		if err != nil || got.ID != th.ID || first.Floor != 3 || got.ReplyCount != 5 || got.BookmarkCount != 1 {
			t.Fatalf("放回去：%+v %+v %v", got, first, err)
		}
		same()
		if on, _ := s.Watching(ctx, bob.ID, th.ID); !on {
			t.Fatal("关注没跟着过来")
		}
		if bd, _ := s.Board(ctx, b.ID); bd.ThreadCount != 1 {
			t.Fatalf("版块主题数 = %d", bd.ThreadCount)
		}
		if l := logs(t, s)[0]; l.Action != modlog.ActionPostMove || *l.ThreadID != nt.ID || l.Detail != fmt.Sprintf("#1-2 → 周末去哪玩 (/t/%d)", th.ID) {
			t.Fatalf("管理日志：%+v", l)
		}
		// 拆出来的那个打不开、恢复不了、不在回收站里，知道去哪了；不能再放一次。
		_, err = s.ThreadFor(ctx, nt.ID, admin)
		wantErr(t, err, forum.ErrNotFound)
		_, err = s.RestoreThread(ctx, admin, nt.ID)
		wantErr(t, err, forum.ErrNotFound)
		_, _, err = s.PutBack(ctx, admin, nt.ID)
		wantErr(t, err, forum.ErrNotFound)
		if id, err := s.MergedInto(ctx, nt.ID); err != nil || id != first.ID {
			t.Fatalf("去处：%d %v", id, err)
		}
		if id, _ := s.MergedInto(ctx, th.ID); id != 0 {
			t.Fatalf("还在的不该有去处：%d", id)
		}
		if bin, _, err := s.FindThreads(ctx, admin, forum.PostFilter{Deleted: true}); err != nil || len(bin) != 0 {
			t.Fatalf("回收站里不该有放回去的主题：%v %v", bin, err)
		}

		// 有人在拆出来的帖子里回了新的：不能整个放回去，那条删了就行。
		nt = split()
		p := reply(bob, nt.ID, "专门来回这个帖子的")
		from(nt.ID, th.ID, true)
		_, _, err = s.PutBack(ctx, admin, nt.ID)
		formErr(t, err, "back", "err.back_grown")
		if _, _, err := s.DeletePost(ctx, bob, p.ID, ""); err != nil {
			t.Fatal(err)
		}
		if _, _, err = s.PutBack(ctx, admin, nt.ID); err != nil {
			t.Fatal(err)
		}
		same()

		// 从别的帖子移进来的也算新的；抽过楼的、原来的帖子删了的放不回去；两个不相干的帖子没有"放回去"。
		other, err := s.CreateThread(ctx, bob, b.ID, "不相干的帖子", "如题")
		if err != nil {
			t.Fatal(err)
		}
		reply(alice, other.ID, "发错地方了")
		_, _, err = s.PutBack(ctx, admin, other.ID)
		formErr(t, err, "back", "err.back_gone")
		nt = split()
		if _, _, err := s.MovePosts(ctx, admin, other.ID, forum.MoveInput{Floors: []int{2}, To: nt.ID}); err != nil {
			t.Fatal(err)
		}
		_, _, err = s.PutBack(ctx, admin, nt.ID)
		formErr(t, err, "back", "err.back_grown")
		if _, _, err := s.MovePosts(ctx, admin, nt.ID, forum.MoveInput{Floors: []int{3}, To: other.ID}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Draw(ctx, admin, nt.ID, forum.DrawInput{Count: 1}); err != nil {
			t.Fatal(err)
		}
		_, _, err = s.PutBack(ctx, admin, nt.ID)
		formErr(t, err, "back", "err.back_draw")
		if _, err := s.DeleteThread(ctx, admin, th.ID, ""); err != nil {
			t.Fatal(err)
		}
		from(nt.ID, 0, false)
		_, _, err = s.PutBack(ctx, admin, nt.ID)
		formErr(t, err, "back", "err.move_gone")
	})
}

// 匿名的不能挪出去也不能挪进来，抽中的、采纳的楼层不能挪，版块版主只能在自己的版块之间挪。
func TestMoveLimits(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, bob := register(t, s, "alice"), register(t, s, "bob")
		b2, err := s.CreateBoard(ctx, "other", "另一个版", "", "", 9)
		if err != nil {
			t.Fatal(err)
		}
		anon, err := s.CreateBoardIn(ctx, forum.BoardInput{Name: "树洞", Slug: "anon", Anonymous: true})
		if err != nil {
			t.Fatal(err)
		}
		mk := func(in forum.ThreadInput) *ent.Thread {
			t.Helper()
			if in.Body == "" {
				in.Body = "内容"
			}
			th, err := s.CreateThreadIn(ctx, alice, in)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Reply(ctx, bob, th.ID, "回一个", 0); err != nil {
				t.Fatal(err)
			}
			return th
		}
		plain := mk(forum.ThreadInput{BoardID: b.ID, Title: "普通的帖子"})
		far := mk(forum.ThreadInput{BoardID: b2.ID, Title: "别的版块的"})
		hole := mk(forum.ThreadInput{BoardID: anon.ID, Title: "匿名的帖子"})
		drawn := mk(forum.ThreadInput{BoardID: b.ID, Title: "抽过楼的"})
		if _, err := s.Draw(ctx, alice, drawn.ID, forum.DrawInput{Count: 1}); err != nil {
			t.Fatal(err)
		}
		help := mk(forum.ThreadInput{BoardID: b.ID, Title: "求助的帖子", Help: &forum.HelpInput{}})
		if _, _, err := s.AcceptAnswer(ctx, alice, postsOf(t, s, help.ID)[1].ID); err != nil {
			t.Fatal(err)
		}

		move := func(from int, in forum.MoveInput, field, key string) {
			t.Helper()
			_, _, err := s.MovePosts(ctx, admin, from, in)
			formErr(t, err, field, key)
		}
		move(hole.ID, forum.MoveInput{Floors: []int{2}, To: plain.ID}, "floors", "err.move_anon")
		move(plain.ID, forum.MoveInput{Floors: []int{2}, To: hole.ID}, "to", "err.move_anon")
		move(plain.ID, forum.MoveInput{Floors: []int{2}, To: plain.ID}, "to", "err.move_same")
		move(plain.ID, forum.MoveInput{Floors: []int{1}, To: far.ID}, "floors", "err.move_first")
		move(drawn.ID, forum.MoveInput{Floors: []int{2}, To: plain.ID}, "floors", "err.move_drawn")
		move(help.ID, forum.MoveInput{Floors: []int{2}, To: plain.ID}, "floors", "err.move_answer")

		// 往匿名版块里拆出来的新主题不是匿名的：那几层本来就露着名字。
		if nt, _, err := s.MovePosts(ctx, admin, plain.ID, forum.MoveInput{Floors: []int{2}, Title: "拆到树洞", BoardID: anon.ID}); err != nil || nt.Anonymous {
			t.Fatalf("拆到匿名版块：%+v %v", nt, err)
		}

		if bob, err = s.SetBoardMod(ctx, admin, b.ID, bob, true); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, bob, plain.ID, "再回一个", 0); err != nil {
			t.Fatal(err)
		}
		_, _, err = s.MovePosts(ctx, bob, plain.ID, forum.MoveInput{Floors: []int{3}, To: far.ID})
		formErr(t, err, "to", "err.move_not_yours")
		_, _, err = s.MovePosts(ctx, bob, far.ID, forum.MoveInput{Floors: []int{2}, To: plain.ID})
		wantErr(t, err, forum.ErrForbidden)
		// 从管不了的版块拆过来的，放不回去。
		nt, _, err := s.MovePosts(ctx, admin, far.ID, forum.MoveInput{Floors: []int{2}, Title: "拆到这边来", BoardID: b.ID})
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = s.PutBack(ctx, bob, nt.ID)
		formErr(t, err, "back", "err.move_not_yours")
	})
}
