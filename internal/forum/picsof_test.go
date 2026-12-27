package forum_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/forum"
)

// mine 是 u 的个人星图，写成地址；顺便对一遍数的张数和取出来的一样多。
func (r *picRig) mine(u *ent.User) (srcs []string) {
	r.t.Helper()
	ctx := context.Background()
	ps, err := r.s.UserPics(ctx, u.ID)
	r.must(err)
	items, err := r.s.PicsOf(ctx, ps)
	r.must(err)
	if len(items) != len(ps) {
		r.t.Fatalf("数出来 %d 张，取出来 %d 张", len(ps), len(items))
	}
	for _, it := range items {
		srcs = append(srcs, it.Src)
	}
	return srcs
}

func (r *picRig) wantMine(name string, u *ent.User, want ...string) {
	r.t.Helper()
	r.make()
	if got := r.mine(u); !slices.Equal(got, want) {
		r.t.Fatalf("%s：个人星图上是 %q，要 %q", name, got, want)
	}
}

// counts 对一遍：每个版块数出来的张数，和按版块一批批翻完的一样。
func (r *picRig) counts(name string) map[int]int {
	r.t.Helper()
	ctx := context.Background()
	n, err := r.s.BoardPics(ctx)
	r.must(err)
	bs, err := r.s.Boards(ctx)
	r.must(err)
	for _, b := range bs {
		got := 0
		for at := (&forum.PicAt{Board: b.ID}); at != nil; {
			items, next, err := r.s.Pics(ctx, *at, nil)
			r.must(err)
			for _, it := range items {
				got += 1 + it.Rest
			}
			at = next
		}
		if got != n[b.ID] {
			r.t.Fatalf("%s：%s 数出来 %d 张，翻完是 %d 张", name, b.Name, n[b.ID], got)
		}
	}
	return n
}

// settle 把发出来的"图不在了"都理一遍，和网页层做的一样。
func (r *picRig) settle(f func()) {
	r.t.Helper()
	var hashes []string
	r.s.Events = func(e forum.Event) {
		if e.Kind == forum.EventPicsFree {
			hashes = append(hashes, e.Text)
		}
	}
	f()
	r.s.Events = nil
	for _, h := range hashes {
		r.must(r.s.SettlePics(context.Background(), strings.Fields(h)...))
	}
}

// 个人星图：有限制的自己看也没有；别人先发过的也算，自己发过两次的只算第一次；数字和看到的一样。按版块看也一样。
func TestPicsOfUser(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPicRig(t, s)
		boards, err := s.Boards(ctx)
		r.must(err)
		open, other := boards[0], boards[1]
		mk := func(name string, set func(*forum.BoardInput)) *ent.Board {
			t.Helper()
			in := forum.BoardInput{Slug: name, Name: name, Color: "blue"}
			set(&in)
			b, err := s.CreateBoardIn(ctx, in)
			r.must(err)
			return b
		}
		login := mk("members", func(in *forum.BoardInput) { in.View = board.ViewAccessMembers })
		anon := mk("anon", func(in *forum.BoardInput) { in.Anonymous = true })
		hide := mk("hide", func(in *forum.BoardInput) { in.ReplyToView = true })

		r.wantMine("没发过图", r.cat)
		first := r.in(open, r.cat, "带图的帖子", "![](/uploads/1.jpg) ![](/uploads/2.jpg) ![](/uploads/3.jpg) ![](/uploads/4.jpg)")
		r.pass(1e9 * 60)
		r.in(login, r.cat, "要登录的帖子", "![](/uploads/login.jpg)")
		r.in(anon, r.cat, "匿名的帖子", "![](/uploads/anon.jpg)")
		locked := r.in(hide, r.dog, "回复可见的帖子", "![](/uploads/out.jpg)\n\n:::hide\n![](/uploads/in.jpg)\n:::")
		if _, err := s.Reply(ctx, r.cat, locked.ID, "![](/uploads/reply.jpg)", 0); err != nil {
			t.Fatal(err)
		}
		r.in(open, r.cat, "自己不让放", "![](/uploads/no.jpg)", func(in *forum.ThreadInput) { in.NoPics = true })
		r.wantMine("有限制的都没有", r.cat, "/uploads/1.jpg", "/uploads/2.jpg", "/uploads/3.jpg")

		// dog 转了一张 cat 的，自己又发了一张；整面墙上只有 cat 的那张，dog 的个人星图上两张都有
		r.pass(1e9 * 60)
		again := r.in(other, r.dog, "转一张", "![](/uploads/1.jpg) ![](/uploads/dog.jpg)")
		r.want("转的只放一次", "/uploads/dog.jpg", "/uploads/1.jpg", "/uploads/2.jpg", "/uploads/3.jpg")
		r.wantMine("转的也算自己的", r.dog, "/uploads/1.jpg", "/uploads/dog.jpg")
		r.pass(1e9 * 60)
		r.in(other, r.dog, "又发一次", "![](/uploads/dog.jpg)")
		r.wantMine("自己发过两次的算一次", r.dog, "/uploads/1.jpg", "/uploads/dog.jpg")

		if n := r.counts("按版块"); n[open.ID] != 3 || n[other.ID] != 1 || len(n) != 2 {
			t.Fatalf("按版块：%v", n)
		}

		// 挪了地方跟着走
		if _, err := s.MoveThread(ctx, r.boss, first.ID, other.ID); err != nil {
			t.Fatal(err)
		}
		if n := r.counts("移版"); n[open.ID] != 0 || n[other.ID] != 4 {
			t.Fatalf("移版以后：%v", n)
		}
		if _, err := s.Report(ctx, r.dog, r.first(first).ID, report.ReasonSpam, ""); err != nil {
			t.Fatal(err)
		}
		r.wantMine("有人举报", r.cat)
		if n := r.counts("有人举报"); n[other.ID] != 1 {
			t.Fatalf("有人举报：%v", n)
		}
		if _, err := s.DismissReports(ctx, r.boss, r.first(first).ID); err != nil {
			t.Fatal(err)
		}
		r.must(s.SetPics(ctx, r.boss, forum.PicSettings{On: true, Skip: []int{other.ID}}))
		r.wantMine("站长勾掉了版块", r.dog)
		if n := r.counts("站长勾掉了版块"); len(n) != 0 {
			t.Fatalf("站长勾掉了版块：%v", n)
		}
		r.must(s.SetPics(ctx, r.boss, forum.PicSettings{On: true}))
		if _, err := s.DeleteThread(ctx, r.boss, again.ID, ""); err != nil {
			t.Fatal(err)
		}
		r.wantMine("删了的没有", r.dog, "/uploads/dog.jpg")
		r.counts("删了主题")

		// 看大图时旁边要的
		if p, ps, err := s.PostPics(ctx, r.first(first).ID); err != nil || len(ps) != 3 || ps[0].Total != 4 || p.Edges.Author.ID != r.cat.ID || p.BodyHTML == "" {
			t.Fatalf("看大图：%+v %d %v", p, len(ps), err)
		}
		if _, _, err := s.PostPics(ctx, r.first(again).ID); err != forum.ErrNotFound {
			t.Fatalf("删了的还能看大图：%v", err)
		}
		if _, _, err := s.PostPics(ctx, r.first(locked).ID); err != forum.ErrNotFound {
			t.Fatalf("回复可见的还能看大图：%v", err)
		}
	})
}

// 接龙帖：一批里放四张，最后一张写着后面还有几张，点开从它往后翻，一张不漏；随手翻不写。
func TestPicsChain(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPicRig(t, s)
		boards, err := s.Boards(ctx)
		r.must(err)
		for i := range 40 {
			r.in(boards[0], r.dog, fmt.Sprintf("别的帖子 %d", i), fmt.Sprintf("![](/uploads/o%d.jpg)", i))
			r.pass(1e9 * 60)
		}
		th := r.in(boards[1], r.cat, "接龙", "![](/uploads/z0.jpg)")
		for i := range 59 {
			r.pass(1e9 * 60)
			if _, err := s.Reply(ctx, r.cat, th.ID, fmt.Sprintf("![](/uploads/z%d.jpg)", i+1), 0); err != nil {
				t.Fatal(err)
			}
		}
		r.make()
		gone, err := s.DB().Post.Query().Where(post.ThreadID(th.ID), post.Floor(10)).Only(ctx)
		r.must(err)
		if _, _, err := s.DeletePost(ctx, r.cat, gone.ID, ""); err != nil {
			t.Fatal(err)
		}
		items, next, err := s.Pics(ctx, forum.PicAt{}, nil)
		r.must(err)
		if len(items) < forum.PicsBatch || next == nil {
			t.Fatalf("第一批 %d 张", len(items))
		}
		for i, it := range items {
			if want := map[int]int{3: 55}[i]; it.Rest != want { // 60 张，删了一张，放出来四张
				t.Fatalf("第 %d 张（%s）写着还有 %d 张，要 %d", i, it.Src, it.Rest, want)
			}
		}
		// 点开那张：从它往后，这个帖子的都翻得到
		last, seen := items[3], 0
		for at := (&forum.PicAt{Thread: th.ID, Before: last.PostID + 1}); at != nil; {
			got, next, err := s.Pics(ctx, *at, nil)
			r.must(err)
			for i, it := range got {
				if it.Post.ThreadID != th.ID || it.Rest != 0 || seen+i == 0 && it.ID != last.ID {
					t.Fatalf("翻到了 %s，还有 %d", it.Src, it.Rest)
				}
			}
			seen += len(got)
			at = next
		}
		if seen != 1+last.Rest {
			t.Fatalf("点开翻到 %d 张，写的是还有 %d 张", seen, last.Rest)
		}
		mix, _, err := s.Pics(ctx, forum.PicAt{Mix: true}, nil)
		r.must(err)
		for _, it := range mix {
			if it.Rest != 0 {
				t.Fatal("随手翻也写了还有几张")
			}
		}
		if n := r.counts("接龙"); n[boards[1].ID] != 59 || n[boards[0].ID] != 40 {
			t.Fatalf("数出来 %v", n)
		}
		// 屏蔽了接龙的人，就没有他的
		if got, _ := r.wall(forum.PicAt{Board: boards[1].ID}, r.cat.ID); len(got) != 0 {
			t.Fatalf("屏蔽了还有 %q", got)
		}
		// 个人星图上没有四张的限制
		if got := r.mine(r.cat); len(got) != 59 || got[0] != "/uploads/z59.jpg" || got[58] != "/uploads/z0.jpg" {
			t.Fatalf("个人星图有 %d 张", len(got))
		}
	})
}

// 一样的图：放着的那张不在了，别处的顶上；回来以后也不会放两次；版主拿掉的不换。
func TestPicsSame(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPicRig(t, s)
		boards, err := s.Boards(ctx)
		r.must(err)
		where := func(name string, want ...*ent.Thread) {
			t.Helper()
			r.make()
			items, _, err := s.Pics(ctx, forum.PicAt{}, nil)
			r.must(err)
			var got, w []int
			for _, it := range items {
				got = append(got, it.Post.ThreadID)
			}
			for _, th := range want {
				w = append(w, th.ID)
			}
			if !slices.Equal(got, w) {
				t.Fatalf("%s：在主题 %v 里，要 %v", name, got, w)
			}
		}
		a := r.in(boards[0], r.cat, "先发的", "![](/uploads/x.jpg)")
		r.make()
		b := r.in(boards[0], r.dog, "后发的", "![](/uploads/x.jpg)")
		c := r.in(boards[1], r.dog, "再后来的", "![](/uploads/x.jpg)")
		where("只放先发的", a)

		r.settle(func() { _, err = s.DeleteThread(ctx, r.boss, a.ID, "") })
		r.must(err)
		where("先发的删了", b)
		r.settle(func() { _, err = s.RestoreThread(ctx, r.boss, a.ID) })
		r.must(err)
		where("恢复了也不放两次", b)
		r.settle(func() { _, _, err = s.SetPicsOff(ctx, r.dog, r.first(b).ID, true) })
		r.must(err)
		where("作者不让放", a)
		r.settle(func() { _, _, err = s.SetPicsOff(ctx, r.dog, r.first(b).ID, false) })
		r.must(err)
		where("放回来也不放两次", a)
		r.settle(func() {
			_, err = s.EditPost(ctx, r.cat, r.first(a).ID, "先发的", "换了一张 ![](/uploads/y.jpg)")
		})
		r.must(err)
		where("改帖去掉了", b, a)

		// 移到不是谁都能看的版块
		in := inputOf(boards[2])
		in.View = board.ViewAccessMembers
		if _, err := s.UpdateBoard(ctx, boards[2].ID, in); err != nil {
			t.Fatal(err)
		}
		r.settle(func() { _, err = s.MoveThread(ctx, r.boss, b.ID, boards[2].ID) })
		r.must(err)
		where("移到了有限制的版块", c, a)
		r.settle(func() { _, err = s.MoveThread(ctx, r.boss, b.ID, boards[0].ID) })
		r.must(err)

		// 改版块设置不发事件，每小时理一遍
		in = inputOf(boards[1])
		in.View = board.ViewAccessMembers
		if _, err := s.UpdateBoard(ctx, boards[1].ID, in); err != nil {
			t.Fatal(err)
		}
		where("版块改成要登录，还没理", a)
		r.must(s.SettlePics(ctx))
		where("理过了", b, a)

		r.settle(func() { _, _, err = s.SetPicsOff(ctx, r.boss, r.first(b).ID, true) })
		r.must(err)
		r.must(s.SettlePics(ctx))
		in.View = board.ViewAccessAll
		if _, err := s.UpdateBoard(ctx, boards[1].ID, in); err != nil {
			t.Fatal(err)
		}
		r.must(s.SettlePics(ctx))
		where("版主拿掉的不换一张上来", a)
		if n, err := s.DB().Pic.Query().Where(pic.State(1), pic.Src("/uploads/x.jpg")).Count(ctx); err != nil || n != 1 {
			t.Fatalf("放着的有 %d 张 %v", n, err)
		}
	})
}

// 从别的帖子拆出来的，跟着到新主题、新版块；老版本记的图补上是谁的、在哪，那时当成重复的也认得出来。
func TestPicsMoveAndFill(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPicRig(t, s)
		boards, err := s.Boards(ctx)
		r.must(err)
		th := r.in(boards[0], r.cat, "一个帖子", "![](/uploads/1.jpg)")
		r.make()
		p, err := s.Reply(ctx, r.dog, th.ID, "![](/uploads/2.jpg) ![](/uploads/1.jpg)", 0)
		r.must(err)
		r.make()
		to, _, err := s.MovePosts(ctx, r.boss, th.ID, forum.MoveInput{Floors: []int{p.Floor}, Title: "拆出来的", BoardID: boards[1].ID})
		r.must(err)
		if n := r.counts("拆出来"); n[boards[0].ID] != 1 || n[boards[1].ID] != 1 {
			t.Fatalf("拆出来以后：%v", n)
		}
		all := func() (out []string) {
			ps, err := s.DB().Pic.Query().Order(pic.ByID()).All(ctx)
			r.must(err)
			for _, p := range ps {
				out = append(out, fmt.Sprint(p.Src, " ", p.State, " ", p.AuthorID, " ", p.ThreadID, " ", p.BoardID))
			}
			return out
		}
		want := []string{
			fmt.Sprint("/uploads/1.jpg 1 ", r.cat.ID, " ", th.ID, " ", boards[0].ID),
			fmt.Sprint("/uploads/2.jpg 1 ", r.dog.ID, " ", to.ID, " ", boards[1].ID),
			fmt.Sprint("/uploads/1.jpg 3 ", r.dog.ID, " ", to.ID, " ", boards[1].ID),
		}
		if got := all(); !slices.Equal(got, want) {
			t.Fatalf("记下的是 %q，要 %q", got, want)
		}
		// 改成老版本记的样子
		s.DB().Pic.Update().SetAuthorID(0).SetThreadID(0).SetBoardID(0).ExecX(ctx)
		s.DB().Pic.Update().Where(pic.State(3)).SetState(2).SetHash("").SetThumb("").ExecX(ctx)
		if more, err := s.FillPics(ctx); more || err != nil {
			t.Fatalf("补：%v %v", more, err)
		}
		if n := r.make(); n != 1 {
			t.Fatalf("补完又做了 %d 张小图，应该只有当成重复的那张", n)
		}
		if got := all(); !slices.Equal(got, want) {
			t.Fatalf("补完是 %q，要 %q", got, want)
		}
	})
}
