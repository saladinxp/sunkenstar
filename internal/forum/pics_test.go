package forum_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

// picRig 是测星图的站：不真的做小图，编一张记进去。
type picRig struct {
	*noteRig
	seq int
}

func newPicRig(t *testing.T, s *forum.Service) *picRig { return &picRig{noteRig: newNoteRig(t, s)} }

func (r *picRig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

// make 把等着做的小图都"做"出来，返回做了几张。
func (r *picRig) make() int {
	r.t.Helper()
	ctx, n := context.Background(), 0
	for before := 0; ; {
		jobs, next, err := r.s.PicTodo(ctx, before)
		r.must(err)
		for _, j := range jobs {
			have := j.Have()
			for _, p := range j.Pics {
				if p.State != 0 {
					continue
				}
				r.seq++
				tile := &forum.PicTile{Thumb: "/uploads/s" + p.Src, Hash: "h" + p.Src, Width: 480, Height: 300 + r.seq, Tone: "#112233"}
				if have == forum.PicsShown { // 放够了，和 web 包的 tilePost 一样
					tile = nil
				}
				good, err := r.s.SavePic(ctx, p.ID, tile)
				r.must(err)
				if n++; good {
					have++
				}
			}
		}
		if before = next; next == 0 {
			return n
		}
	}
}

// wall 是星图上的图，按先后，写成地址。
func (r *picRig) wall(at forum.PicAt, hide ...int) (srcs []string, next *forum.PicAt) {
	r.t.Helper()
	items, next, err := r.s.Pics(context.Background(), at, hide)
	r.must(err)
	for _, it := range items {
		srcs = append(srcs, it.Src)
	}
	return srcs, next
}

func (r *picRig) want(name string, want ...string) {
	r.t.Helper()
	r.make()
	if got, _ := r.wall(forum.PicAt{}); !slices.Equal(got, want) {
		r.t.Fatalf("%s：星图上是 %q，要 %q", name, got, want)
	}
}

func (r *picRig) in(b *ent.Board, by *ent.User, title, body string, more ...func(*forum.ThreadInput)) *ent.Thread {
	r.t.Helper()
	in := forum.ThreadInput{BoardID: b.ID, Title: title, Body: body}
	for _, f := range more {
		f(&in)
	}
	th, err := r.s.CreateThreadIn(context.Background(), by, in)
	r.must(err)
	return th
}

func (r *picRig) first(th *ent.Thread) *ent.Post {
	r.t.Helper()
	p, err := r.s.DB().Post.Query().Where(post.ThreadID(th.ID), post.Floor(1)).Only(context.Background())
	r.must(err)
	return p
}

func inputOf(b *ent.Board) forum.BoardInput {
	return forum.BoardInput{Slug: b.Slug, Name: b.Name, Description: b.Description, Color: b.Color, Position: b.Position,
		Anonymous: b.Anonymous, ReplyToView: b.ReplyToView, View: b.ViewAccess}
}

func TestPicsLimits(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPicRig(t, s)
		boards, err := s.Boards(ctx)
		r.must(err)
		open := boards[0]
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

		r.want("还没人发图")
		th := r.in(open, r.cat, "带图的帖子", "![](/uploads/1.jpg)\n\n||![](/uploads/spoiler.jpg)||\n\n> ![](/uploads/quote.jpg)\n\n`![](/uploads/code.jpg)` ![](https://x.example/2.jpg) ![](/uploads/1.jpg)")
		r.want("剧透、引用、代码里的和重复的不算", "/uploads/1.jpg", "https://x.example/2.jpg")

		// 有限制的都不放
		r.in(login, r.cat, "要登录的帖子", "![](/uploads/login.jpg)")
		r.in(anon, r.cat, "匿名的帖子", "![](/uploads/anon.jpg)")
		locked := r.in(hide, r.cat, "回复可见的帖子", "![](/uploads/out.jpg)\n\n:::hide\n![](/uploads/in.jpg)\n:::")
		if _, err := s.Reply(ctx, r.dog, locked.ID, "![](/uploads/reply.jpg)", 0); err != nil {
			t.Fatal(err)
		}
		no := r.in(open, r.cat, "自己不让放", "![](/uploads/no.jpg)", func(in *forum.ThreadInput) { in.NoPics = true })
		p, err := s.ReplyIn(ctx, r.dog, th.ID, "![](/uploads/3.jpg)", forum.ReplyInput{NoPics: true})
		r.must(err)
		r.want("有限制的都不放", "/uploads/1.jpg", "https://x.example/2.jpg")

		// 放回来；谁能动谁的
		wantErr := func(who string, u *ent.User, id int, off bool) {
			t.Helper()
			if _, _, err := s.SetPicsOff(ctx, u, id, off); !errors.Is(err, forum.ErrForbidden) {
				t.Fatalf("%s：%v", who, err)
			}
		}
		set := func(u *ent.User, id int, off bool) *ent.Post {
			t.Helper()
			p, _, err := s.SetPicsOff(ctx, u, id, off)
			r.must(err)
			return p
		}
		wantErr("别人不能动", r.cat, p.ID, false)
		wantErr("没登录不能动", nil, p.ID, false)
		wantErr("作者不让放的，版主放不回来", r.boss, p.ID, false)
		set(r.dog, p.ID, false)
		r.want("作者放回来", "/uploads/3.jpg", "/uploads/1.jpg", "https://x.example/2.jpg")
		was, err := s.DB().Post.Get(ctx, p.ID)
		r.must(err)
		if got := set(r.boss, p.ID, true); got.PicsOff != forum.PicsOffByMod || !got.UpdatedAt.Equal(was.UpdatedAt) {
			t.Fatalf("版主拿掉：%d，更新时间 %v 变成 %v", got.PicsOff, was.UpdatedAt, got.UpdatedAt)
		}
		r.want("版主拿掉", "/uploads/1.jpg", "https://x.example/2.jpg")
		wantErr("版主拿掉的，作者放不回来", r.dog, p.ID, false)
		if got := set(r.dog, p.ID, true); got.PicsOff != forum.PicsOffByMod {
			t.Fatal("作者再点一次，把版主拿掉的改成自己不让放了")
		}
		set(r.boss, p.ID, false)
		r.want("版主放回来", "/uploads/3.jpg", "/uploads/1.jpg", "https://x.example/2.jpg")
		l := logs(t, s)
		if len(l) != 3 || l[2].Action != modlog.ActionSetting || l[0].Action != modlog.ActionPicsOn || l[1].Action != modlog.ActionPicsOff || *l[1].TargetUserID != r.dog.ID {
			t.Fatalf("管理日志：%+v", l)
		}

		// 屏蔽的人的不给看；有人举报时先不放，忽略以后回来；删了就没了
		if got, _ := r.wall(forum.PicAt{}, r.dog.ID); len(got) != 2 {
			t.Fatalf("屏蔽了 dog 还有 %q", got)
		}
		if _, err := s.Report(ctx, r.cat, p.ID, report.ReasonSpam, ""); err != nil {
			t.Fatal(err)
		}
		r.want("有人举报", "/uploads/1.jpg", "https://x.example/2.jpg")
		if _, err := s.DismissReports(ctx, r.boss, p.ID); err != nil {
			t.Fatal(err)
		}
		r.want("举报被忽略", "/uploads/3.jpg", "/uploads/1.jpg", "https://x.example/2.jpg")
		if _, _, err := s.DeletePost(ctx, r.dog, p.ID, ""); err != nil {
			t.Fatal(err)
		}
		r.want("删了", "/uploads/1.jpg", "https://x.example/2.jpg")

		// 版块后来改了：不用动图，马上就对
		in := inputOf(open)
		in.View = board.ViewAccessMembers
		if _, err := s.UpdateBoard(ctx, open.ID, in); err != nil {
			t.Fatal(err)
		}
		in = inputOf(login)
		in.View = board.ViewAccessAll
		if _, err := s.UpdateBoard(ctx, login.ID, in); err != nil {
			t.Fatal(err)
		}
		r.want("两个版块换了", "/uploads/login.jpg")
		in = inputOf(open)
		in.View = board.ViewAccessAll
		if _, err := s.UpdateBoard(ctx, open.ID, in); err != nil {
			t.Fatal(err)
		}
		if err := s.SetPics(ctx, r.cat, forum.PicSettings{}); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("用户改了站长的设置：%v", err)
		}
		r.must(s.SetPics(ctx, r.boss, forum.PicSettings{On: true, Skip: []int{open.ID}}))
		r.want("站长勾掉了版块", "/uploads/login.jpg")
		r.must(s.SetPics(ctx, r.boss, forum.PicSettings{On: true}))

		// 改帖：没变的留着小图，去掉的没了，新的等着做
		op := r.first(th)
		if _, err := s.EditPost(ctx, r.cat, op.ID, "带图的帖子", "![](/uploads/new.jpg) ![](/uploads/1.jpg)"); err != nil {
			t.Fatal(err)
		}
		if got, _ := r.wall(forum.PicAt{}); !slices.Equal(got, []string{"/uploads/login.jpg", "/uploads/1.jpg"}) {
			t.Fatalf("改完帖子：%q", got)
		}
		if n := r.make(); n != 1 {
			t.Fatalf("改完帖子又做了 %d 张小图，应该只有新的那张", n)
		}
		r.want("改完帖子", "/uploads/login.jpg", "/uploads/new.jpg", "/uploads/1.jpg")

		// 别的楼层转了一样的图：只放一次
		if _, err := s.Reply(ctx, r.dog, th.ID, "转一下 ![](/uploads/new.jpg)", 0); err != nil {
			t.Fatal(err)
		}
		r.want("重复的图", "/uploads/login.jpg", "/uploads/new.jpg", "/uploads/1.jpg")

		if _, _, err := s.SetPicsOff(ctx, r.cat, r.first(no).ID, false); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DeleteThread(ctx, r.boss, th.ID, ""); err != nil {
			t.Fatal(err)
		}
		r.want("删了整个主题", "/uploads/no.jpg", "/uploads/login.jpg")
	})
}

// 翻页：不重不漏，同一层楼的不拆开，一个主题一批里不超过几张；随手翻也能翻完。
func TestPicsPaging(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPicRig(t, s)
		boards, err := s.Boards(ctx)
		r.must(err)
		s.SetRole(ctx, r.boss, r.cat.ID, user.RoleModerator)
		cat, err := s.DB().User.Get(ctx, r.cat.ID)
		r.must(err)
		want := map[string]bool{}
		for i := range 50 {
			body := ""
			for n := range 1 + i%3 {
				src := fmt.Sprintf("/uploads/%d-%d.jpg", i, n)
				body += "![](" + src + ")\n"
				want[src] = true
			}
			r.in(boards[0], cat, fmt.Sprintf("第 %d 个带图的帖子", i), body)
			r.pass(1e9 * 60)
		}
		r.make()
		for _, first := range []forum.PicAt{{}, {Mix: true}, {Mix: true, At: 1 << 30, To: 1 << 30}} {
			seen := map[string]bool{}
			at, pages := first, 0
			for {
				got, next := r.wall(at)
				for _, src := range got {
					if seen[src] {
						t.Fatalf("%+v：%s 出现了两次", first, src)
					}
					seen[src] = true
				}
				if pages++; next == nil {
					break
				}
				if len(got) < forum.PicsBatch || len(got) > forum.PicsBatch+2 || pages > 10 {
					t.Fatalf("%+v：第 %d 批有 %d 张", first, pages, len(got))
				}
				at = *next
			}
			if len(seen) != len(want) {
				t.Fatalf("%+v：一共翻到 %d 张，要 %d 张", first, len(seen), len(want))
			}
		}

		// 一个主题发了一堆：一批里最多几张，别人的不会被挤没
		th := r.in(boards[0], cat, "刷屏的帖子", "![](/uploads/z0.jpg)")
		for i := range 20 {
			r.pass(1e9 * 60)
			if _, err := s.Reply(ctx, cat, th.ID, fmt.Sprintf("![](/uploads/z%d.jpg)", i+1), 0); err != nil {
				t.Fatal(err)
			}
		}
		r.make()
		got, _ := r.wall(forum.PicAt{})
		n := 0
		for _, src := range got {
			if len(src) > 9 && src[9] == 'z' {
				n++
			}
		}
		if n != 4 || len(got) < forum.PicsBatch {
			t.Fatalf("刷屏的占了 %d 张，一共 %d 张", n, len(got))
		}
	})
}

// 星图出现以前的帖子（pics 表里没有）：一段段找出来，找完就不再找；以后发的自己会记。
func TestPicsScan(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newPicRig(t, s)
		boards, err := s.Boards(ctx)
		r.must(err)
		r.in(boards[0], r.cat, "旧的帖子", "![](/uploads/old.jpg)")
		if _, err := s.DB().Pic.Delete().Exec(ctx); err != nil {
			t.Fatal(err)
		}
		r.pass(1e9 * 60)
		r.in(boards[0], r.cat, "新的帖子", "![](/uploads/new.jpg)")
		r.want("还没找旧的", "/uploads/new.jpg")
		for i := 0; ; i++ {
			more, err := s.ScanPics(ctx)
			r.must(err)
			if !more {
				break
			}
			if i > 3 {
				t.Fatal("找不完")
			}
		}
		r.want("找过旧的", "/uploads/new.jpg", "/uploads/old.jpg")
		if _, err := s.DB().Pic.Delete().Exec(ctx); err != nil {
			t.Fatal(err)
		}
		if more, err := s.ScanPics(ctx); more || err != nil {
			t.Fatalf("找完了又找：%v %v", more, err)
		}
		r.want("找完就不再找")
	})
}
