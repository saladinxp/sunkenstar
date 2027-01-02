package forum_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/piccheck"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/picscan"
)

// 图片审查的规则。不真的去问服务商，回答由测试给；图都是编的地址，没有真图。

var (
	surePorn  = picscan.Verdict{Porn: picscan.Mark{Level: picscan.Sure, Score: 98}}
	maybePorn = picscan.Verdict{Porn: picscan.Mark{Level: picscan.Maybe, Score: 61}}
	sexyOnly  = picscan.Verdict{Sexy: picscan.Mark{Level: picscan.Sure, Score: 90}}
	cleanPic  = picscan.Verdict{}
)

// img 是第 n 张图在论坛里的地址，key 是它在 pic_checks 里的 key。
func img(n int) string    { return fmt.Sprintf("/uploads/2026/12/%032x.jpg", n) }
func imgKey(n int) string { return fmt.Sprintf("%032x", n) }
func md(ns ...int) string {
	var b strings.Builder
	b.WriteString("看图")
	for _, n := range ns {
		fmt.Fprintf(&b, "\n\n![图](%s)", img(n))
	}
	return b.String()
}

func newPicEnv(t *testing.T, s *forum.Service) *aiEnv {
	e := newAIEnv(t, s)
	s.AIOn.Store(false)
	s.PicsOn.Store(true)
	if err := s.LoadVeils(e.ctx); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *aiEnv) postThread(u *ent.User, body string) (*ent.Thread, *ent.Post) {
	e.t.Helper()
	t, err := e.s.CreateThread(e.ctx, u, e.b.ID, "出片了", body)
	if err != nil {
		e.t.Fatal(err)
	}
	p, err := e.s.PostAt(e.ctx, t.ID, 1)
	if err != nil {
		e.t.Fatal(err)
	}
	return t, p
}

// look 把排着队的都看一遍：v 里有的照它回答，没有的是没问题。返回看了哪几张。
func (e *aiEnv) look(v map[string]picscan.Verdict) []string {
	e.t.Helper()
	var keys []string
	for range 100 {
		a, err := e.s.NextPic(e.ctx)
		if err != nil {
			e.t.Fatal(err)
		}
		if a == nil {
			if _, err := e.s.DealPics(e.ctx); err != nil {
				e.t.Fatal(err)
			}
			return keys
		}
		keys = append(keys, a.Key)
		ans := v[a.Key]
		if a.Known != nil {
			ans = *a.Known
		}
		if _, _, err := e.s.FinishPic(e.ctx, a, ans, forum.PicShape{Blur: "data:image/jpeg;base64,AAAA", Width: 800, Height: 600}); err != nil {
			e.t.Fatal(err)
		}
	}
	e.t.Fatal("队一直排不完")
	return nil
}

func (e *aiEnv) pic(n int) *ent.PicCheck {
	e.t.Helper()
	c, err := e.s.DB().PicCheck.Query().Where(piccheck.Key(imgKey(n))).Only(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *aiEnv) picIs(n int, want piccheck.Status) {
	e.t.Helper()
	if got := e.pic(n).Status; got != want {
		e.t.Fatalf("第 %d 张图是 %s，应该是 %s", n, got, want)
	}
}

// openPics 是楼层 p 还有几条没处理的图片举报。
func (e *aiEnv) openPics(p *ent.Post) int {
	e.t.Helper()
	n, err := e.s.DB().Report.Query().Where(report.PostID(p.ID), report.ReasonEQ(report.ReasonImage), report.StatusEQ(report.StatusOpen)).Count(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *aiEnv) hidden(t *ent.Thread, p *ent.Post) bool {
	e.t.Helper()
	t2, err := e.s.DB().Thread.Get(e.ctx, t.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	p2, err := e.s.DB().Post.Get(e.ctx, p.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return forum.Hidden(t2, p2)
}

// 拿不准的：图盖住，帖子照常在，进举报队列；版主说没问题就放回来，以后再用也不拦。
func TestPicUnsure(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newPicEnv(t, s)
		bob, _ := s.Register(e.ctx, "bob", "bob@example.com", "correct horse battery", "")
		th, p := e.postThread(bob, md(1, 2))
		if s.Veiled(img(1)) != nil {
			t.Fatal("还没看就盖住了")
		}
		if got := e.look(map[string]picscan.Verdict{imgKey(2): maybePorn}); len(got) != 2 {
			t.Fatalf("应该看两张：%v", got)
		}
		e.picIs(1, piccheck.StatusOk)
		e.picIs(2, piccheck.StatusVeiled)
		v := s.Veiled(img(2))
		if v == nil || v.Gone || v.Sure || v.Score != 61 || v.Width != 800 || v.Blur == "" || s.Veiled(img(1)) != nil {
			t.Fatalf("盖住的不对：%+v", v)
		}
		if e.hidden(th, p) || e.openPics(p) != 1 {
			t.Fatal("拿不准的帖子应该还在，并且进了举报队列")
		}
		if at, _, _ := s.VeiledIn(p.BodyHTML); len(at) != 1 || at[0] != 2 {
			t.Fatalf("盖住的应该是第 2 张：%v", at)
		}
		carol, _ := s.Register(e.ctx, "carol", "carol@example.com", "correct horse battery", "")
		if !forum.CanUnveil(bob, th, p, v) || !forum.CanUnveil(e.admin, th, p, v) || forum.CanUnveil(carol, th, p, v) || forum.CanUnveil(nil, th, p, v) {
			t.Fatal("谁能点开不对")
		}

		// 别人再用同一张图：不用再看，那层楼也进队列
		r := e.reply(carol, th, md(2))
		if got := e.look(nil); len(got) != 0 || e.openPics(r) != 1 {
			t.Fatalf("又看了 %v，举报 %d", got, e.openPics(r))
		}
		if err := s.JudgePics(e.ctx, bob, p.ID, true, ""); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("不是版主也处理了：%v", err)
		}
		e.must(s.JudgePics(e.ctx, e.admin, p.ID, true, ""))
		if s.Veiled(img(2)) != nil || e.openPics(p) != 0 {
			t.Fatal("没放回来")
		}
		e.look(nil)
		if e.openPics(r) != 0 {
			t.Fatal("别处的举报没有一起处理掉")
		}
		e.picIs(2, piccheck.StatusCleared)
		e.reply(carol, th, md(2, 2))
		if got := e.look(nil); len(got) != 0 {
			t.Fatal("版主说过没问题的又看了一遍")
		}
		if n, _ := s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionPicClear)).Count(e.ctx); n != 1 {
			t.Fatalf("管理日志有 %d 条", n)
		}
	})
}

// 把握大的色情图：帖子先藏起来。移除图片时帖子放回来，图不给看；以后还能反悔。
func TestPicHide(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newPicEnv(t, s)
		bob, _ := s.Register(e.ctx, "bob", "bob@example.com", "correct horse battery", "")
		carol, _ := s.Register(e.ctx, "carol", "carol@example.com", "correct horse battery", "")
		th, p := e.postThread(bob, md(1))
		r := e.reply(carol, th, "不错")
		r2 := e.reply(bob, th, md(2))
		solo, sp := e.postThread(bob, md(3))
		e.look(map[string]picscan.Verdict{imgKey(1): surePorn, imgKey(2): surePorn, imgKey(3): surePorn})
		if e.hidden(th, p) {
			t.Fatal("别人回过的主题不能整个藏掉")
		}
		if !e.hidden(th, r2) || !e.hidden(solo, sp) || e.hidden(th, r) {
			t.Fatal("该藏的没藏")
		}
		if e.openPics(p) != 1 || e.openPics(r2) != 1 || e.openPics(sp) != 1 {
			t.Fatal("没进举报队列")
		}
		c, err := s.DB().AICheck.Query().Where(aicheck.PostID(sp.ID)).Only(e.ctx)
		if err != nil || c.HiddenBy != aicheck.HiddenByImages {
			t.Fatalf("记的不对：%v %v", c, err)
		}
		if h, err := s.HiddenIn(e.ctx, th); err != nil || !h[3].Images {
			t.Fatalf("帖子页上看不出是图片藏的：%v %v", h, err)
		}

		// 移除图片，帖子留着
		e.must(s.JudgePics(e.ctx, e.admin, sp.ID, false, ""))
		if e.hidden(solo, sp) || e.openPics(sp) != 0 {
			t.Fatal("移除图片以后帖子应该放回来")
		}
		if v := s.Veiled(img(3)); v == nil || !v.Gone || forum.CanUnveil(bob, solo, sp, v) || !forum.CanUnveil(e.admin, solo, sp, v) {
			t.Fatalf("移除的图不对：%+v", v)
		}
		e.look(nil)
		e.must(s.JudgePics(e.ctx, e.admin, sp.ID, true, "没有这张"))
		e.picIs(3, piccheck.StatusRemoved)
		e.must(s.JudgePics(e.ctx, e.admin, sp.ID, true, imgKey(3)))
		e.picIs(3, piccheck.StatusCleared)
		e.must(s.JudgePics(e.ctx, e.admin, sp.ID, false, imgKey(3)))
		e.picIs(3, piccheck.StatusRemoved)

		// 确认删除：图也算移除；恢复帖子，图一起回来
		if _, _, err := s.DeletePost(e.ctx, e.admin, r2.ID, ""); err != nil {
			t.Fatal(err)
		}
		e.picIs(2, piccheck.StatusDropped)
		if e.openPics(r2) != 0 {
			t.Fatal("删了以后还在队列里")
		}
		if _, _, err := s.RestorePost(e.ctx, e.admin, r2.ID); err != nil {
			t.Fatal(err)
		}
		e.picIs(2, piccheck.StatusCleared)

		// 忽略举报：没问题
		if _, err := s.DismissReports(e.ctx, e.admin, p.ID); err != nil {
			t.Fatal(err)
		}
		e.picIs(1, piccheck.StatusCleared)
	})
}

// 先藏起来的，忽略举报时帖子和图都放回来；设成不藏时只盖图；置顶、精华不藏。
func TestPicHideOff(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newPicEnv(t, s)
		bob, _ := s.Register(e.ctx, "bob", "bob@example.com", "correct horse battery", "")
		th, p := e.postThread(bob, md(1))
		e.look(map[string]picscan.Verdict{imgKey(1): surePorn})
		if !e.hidden(th, p) {
			t.Fatal("没藏")
		}
		if _, err := s.DismissReports(e.ctx, e.admin, p.ID); err != nil {
			t.Fatal(err)
		}
		e.look(nil)
		if e.hidden(th, p) || s.Veiled(img(1)) != nil {
			t.Fatal("没放回来")
		}

		set := forum.PicDefaults
		set.Hide, set.Sexy = false, true
		if err := s.SetPicReview(e.ctx, bob, set); !errors.Is(err, forum.ErrForbidden) {
			t.Fatal("普通人改了设置")
		}
		e.must(s.SetPicReview(e.ctx, e.admin, set))
		th, p = e.postThread(bob, md(2, 3))
		e.look(map[string]picscan.Verdict{imgKey(2): surePorn, imgKey(3): sexyOnly})
		if e.hidden(th, p) || e.openPics(p) != 1 || s.Veiled(img(2)) == nil || s.Veiled(img(3)) == nil {
			t.Fatal("只该盖图")
		}
		e.must(s.SetPicReview(e.ctx, e.admin, forum.PicDefaults))
		th, p = e.postThread(bob, md(4))
		if err := s.DB().Thread.UpdateOneID(th.ID).SetPinned(true).Exec(e.ctx); err != nil {
			t.Fatal(err)
		}
		e.look(map[string]picscan.Verdict{imgKey(4): surePorn})
		if e.hidden(th, p) || s.Veiled(img(4)) == nil {
			t.Fatal("置顶的不藏，只盖图")
		}
		for _, bad := range []forum.PicReview{{Posts: true}, {Posts: true, PerDay: forum.MaxPicsPerDay + 1}} {
			formErr(t, s.SetPicReview(e.ctx, e.admin, bad), "per_day", "err.pic_per_day")
		}
		formErr(t, s.SetPicReview(e.ctx, e.admin, forum.PicReview{PerDay: 5}), "posts", "err.pic_none")
	})
}

// 谁发的不看、改了要查什么、超过一天的上限、没看成。
func TestPicQueue(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newPicEnv(t, s)
		bob, _ := s.Register(e.ctx, "bob", "bob@example.com", "correct horse battery", "")
		e.postThread(e.admin, md(1))
		if got := e.look(nil); len(got) != 0 {
			t.Fatalf("管理员发的也看了：%v", got)
		}
		// 以前看过没问题的，打开"性感低俗"以后再用：照上次的回答重新判断，不用再问
		e.postThread(bob, md(2))
		e.look(map[string]picscan.Verdict{imgKey(2): sexyOnly})
		e.picIs(2, piccheck.StatusOk)
		set := forum.PicDefaults
		set.Sexy, set.PerDay = true, 2
		e.must(s.SetPicReview(e.ctx, e.admin, set))
		_, p := e.postThread(bob, md(2))
		e.look(nil)
		e.picIs(2, piccheck.StatusVeiled)
		if used, per, err := s.PicsUsed(e.ctx); err != nil || used != 1 || per != 2 {
			t.Fatalf("今天看了 %d/%d %v", used, per, err)
		}
		if e.openPics(p) != 1 {
			t.Fatal("没进队列")
		}
		// 一天最多两张：第三张不看，照常显示；再有人用时重新排
		e.postThread(bob, md(3, 4))
		if got := e.look(nil); len(got) != 1 {
			t.Fatalf("超过上限还在看：%v", got)
		}
		e.picIs(4, piccheck.StatusSkipped)
		e.clock = e.clock.Add(24 * time.Hour)
		th, p := e.postThread(bob, md(4))
		if got := e.look(nil); len(got) != 1 {
			t.Fatal("第二天再用应该重新看")
		}
		// 关掉：新的不看，盖着的还盖着，再有人用还是盖着
		s.PicsOn.Store(false)
		r := e.reply(bob, th, md(5, 2))
		if got := e.look(nil); len(got) != 0 || e.openPics(r) != 1 {
			t.Fatalf("关掉以后 %v %d", got, e.openPics(r))
		}
		s.PicsOn.Store(true)
		// 没取到图：隔一阵再试，最多三次
		e.postThread(bob, md(6))
		for i := range 3 {
			a, err := s.NextPic(e.ctx)
			if err != nil || a == nil {
				t.Fatalf("第 %d 次：%v %v", i, a, err)
			}
			e.must(s.FailPic(e.ctx, a, true, false))
			if b, _ := s.NextPic(e.ctx); b != nil {
				t.Fatal("马上又来了")
			}
			e.clock = e.clock.Add(11 * time.Minute)
		}
		e.picIs(6, piccheck.StatusFailed)
		// 帖子删掉了就不用看
		th, _ = e.postThread(bob, md(7))
		if _, err := s.DeleteThread(e.ctx, bob, th.ID, ""); err != nil {
			t.Fatal(err)
		}
		if got := e.look(nil); len(got) != 0 {
			t.Fatal("删掉的帖子还在看")
		}
		e.picIs(7, piccheck.StatusSkipped)
		_ = p
		st, err := s.PicStats(e.ctx)
		if err != nil || st.Caught != 1 || st.Missed != 2 || st.Open != 3 || st.Checked != 3 {
			t.Fatalf("统计不对：%+v %v", st, err)
		}
		e.clock = e.clock.Add(forum.PicKeep + time.Hour)
		if n, err := s.CleanupPics(e.ctx); err != nil || n != 4 {
			t.Fatalf("清理了 %d 行 %v", n, err)
		}
		if s.Veiled(img(2)) == nil {
			t.Fatal("盖着的被清掉了")
		}
	})
}

// 作者改帖：加了图要看；盖着的图拿掉了，举报就不用看了。别的网站上的图只认地址。
func TestPicEdit(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newPicEnv(t, s)
		bob, _ := s.Register(e.ctx, "bob", "bob@example.com", "correct horse battery", "")
		_, p := e.postThread(bob, "没有图，先发着")
		edit := func(body string) {
			t.Helper()
			if _, err := s.EditPost(e.ctx, bob, p.ID, "出片了", body); err != nil {
				t.Fatal(err)
			}
		}
		edit(md(1))
		if got := e.look(map[string]picscan.Verdict{imgKey(1): maybePorn}); len(got) != 1 || e.openPics(p) != 1 {
			t.Fatalf("改的时候加的图没看：%v", got)
		}
		edit("还是不放图了")
		if e.openPics(p) != 0 {
			t.Fatal("图拿掉了，举报还在")
		}
		if _, err := s.EditPost(e.ctx, e.admin, p.ID, "出片了", md(8)); err != nil {
			t.Fatal(err)
		}
		if got := e.look(nil); len(got) != 0 {
			t.Fatal("版主加的图不用看")
		}
		// 外面的图：只认地址，名字起成没问题的图也没用；过一天再用要重新看
		out := "https://img.example.org/" + imgKey(1) + ".jpg?a=1&b=2"
		th, err := s.CreateThread(e.ctx, bob, e.b.ID, "外链", "![]("+out+")")
		e.must(err)
		if k := s.PicKey(out); k == imgKey(1) || !strings.HasPrefix(k, "x") {
			t.Fatalf("外链的 key：%s", k)
		}
		if got := e.look(nil); len(got) != 1 {
			t.Fatalf("外链没看：%v", got)
		}
		e.clock = e.clock.Add(25 * time.Hour)
		r := e.reply(bob, th, "再来一次\n\n![]("+out+")")
		first, err := s.PostAt(e.ctx, th.ID, 1)
		e.must(err)
		// 主楼也用了它，先藏起来的是整个主题
		if got := e.look(map[string]picscan.Verdict{s.PicKey(out): surePorn}); len(got) != 1 || !e.hidden(th, first) || e.openPics(r) != 1 || s.Veiled(out) == nil {
			t.Fatalf("换掉了的外链没看出来：%v", got)
		}
	})
}

// 头像：盖住以后单独列出来，全站版主才能处理。
func TestPicAvatar(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newPicEnv(t, s)
		bob, _ := s.Register(e.ctx, "bob", "bob@example.com", "correct horse battery", "")
		mod, _ := s.Register(e.ctx, "mod", "mod@example.com", "correct horse battery", "")
		e.must(s.DB().User.UpdateOneID(mod.ID).SetRole(user.RoleModerator).Exec(e.ctx))
		mod, _ = s.DB().User.Get(e.ctx, mod.ID)
		e.must(s.SetAvatar(e.ctx, bob, bob.ID, img(1)))
		e.must(s.SetAvatar(e.ctx, mod, mod.ID, img(2)))
		if got := e.look(map[string]picscan.Verdict{imgKey(1): surePorn}); len(got) != 1 {
			t.Fatalf("看了 %v", got)
		}
		if v := s.Veiled(img(1)); v == nil || v.AvatarOf != bob.ID {
			t.Fatalf("头像没盖住：%+v", v)
		}
		if l, err := s.VeiledAvatars(e.ctx, bob); err != nil || len(l) != 0 {
			t.Fatal("普通人看到了名单")
		}
		l, err := s.VeiledAvatars(e.ctx, mod)
		if err != nil || len(l) != 1 || l[0].User.ID != bob.ID || l[0].Veil.Score != 98 {
			t.Fatalf("名单不对：%+v %v", l, err)
		}
		if n, err := s.OpenReportCount(e.ctx, mod); err != nil || n != 1 {
			t.Fatalf("待处理 %d %v", n, err)
		}
		if err := s.JudgeAvatar(e.ctx, bob, bob.ID, true); !errors.Is(err, forum.ErrForbidden) {
			t.Fatal("自己放回来了")
		}
		e.must(s.JudgeAvatar(e.ctx, mod, bob.ID, false))
		if l, _ := s.VeiledAvatars(e.ctx, mod); len(l) != 0 || !s.Veiled(img(1)).Gone {
			t.Fatal("移除以后不对")
		}
		e.must(s.JudgeAvatar(e.ctx, mod, bob.ID, true))
		if s.Veiled(img(1)) != nil {
			t.Fatal("没放回来")
		}
		e.look(nil)
		// 换掉了的不用再看
		e.must(s.SetAvatar(e.ctx, bob, bob.ID, img(3)))
		e.look(map[string]picscan.Verdict{imgKey(3): maybePorn})
		e.must(s.SetAvatar(e.ctx, bob, bob.ID, img(4)))
		if l, _ := s.VeiledAvatars(e.ctx, mod); len(l) != 0 {
			t.Fatal("换掉了的还列着")
		}
	})
}

// 很多人同时发同一张图、后台同时在看：最后每一层楼都进了队列，一层也不漏。
func TestPicRace(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		e := newPicEnv(t, s)
		var us []*ent.User
		for i := range 8 {
			u, err := s.Register(e.ctx, fmt.Sprintf("u%d", i), fmt.Sprintf("u%d@example.com", i), "correct horse battery", "")
			e.must(err)
			us = append(us, u)
		}
		var wg sync.WaitGroup
		errs := make(chan error, 100)
		stop := make(chan struct{})
		for i, u := range us {
			wg.Go(func() {
				for n := range 4 {
					if _, err := s.CreateThread(context.Background(), u, e.b.ID, "同一张图", md(1+(i+n)%2, 2-(i+n)%2)); err != nil {
						errs <- err
					}
				}
			})
		}
		var back sync.WaitGroup
		back.Go(func() {
			for {
				a, err := s.NextPic(e.ctx)
				if err == nil && a != nil {
					_, _, err = s.FinishPic(e.ctx, a, maybePorn, forum.PicShape{})
				}
				if err == nil {
					_, err = s.DealPics(e.ctx)
				}
				if err != nil {
					errs <- err
					return
				}
				select {
				case <-stop:
					return
				case <-time.After(time.Millisecond):
				}
			}
		})
		wg.Wait()
		close(stop)
		back.Wait()
		close(errs)
		for err := range errs {
			t.Error(err)
		}
		e.look(map[string]picscan.Verdict{imgKey(1): maybePorn, imgKey(2): maybePorn})
		n, err := s.DB().Report.Query().Where(report.ReasonEQ(report.ReasonImage), report.StatusEQ(report.StatusOpen)).Count(e.ctx)
		if err != nil || n != 32 {
			t.Fatalf("32 层楼里进了队列的有 %d 层 %v", n, err)
		}
	})
}
