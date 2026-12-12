package forum_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/forum"
)

func tagNames(b *ent.Board) string {
	var out []string
	for _, t := range forum.TagsOf(b).List {
		out = append(out, fmt.Sprintf("%d%s", t.ID, t.Name))
	}
	return strings.Join(out, " ")
}

func newTags(names ...string) forum.TagsInput {
	var in forum.TagsInput
	for _, n := range names {
		in.List = append(in.List, forum.BoardTag{Name: n})
	}
	return in
}

// TestBoardTagsEdit 测改标签：编号不变、删掉的不再用、重名、太长、太多。
func TestBoardTagsEdit(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		_, b := setup(t, s)
		if b.Tags != "" || len(forum.TagsOf(b).List) != 0 || len(forum.TagsOf(nil).List) != 0 {
			t.Fatalf("新版块有标签：%q", b.Tags)
		}
		set := func(want string, in forum.TagsInput) {
			t.Helper()
			var err error
			if b, err = s.SetBoardTags(ctx, b.ID, in); err != nil {
				t.Fatal(err)
			}
			if got := tagNames(b); got != want {
				t.Fatalf("标签 %q，该是 %q", got, want)
			}
		}
		type tag = forum.BoardTag
		set("1电影 2剧集 3动 漫", newTags(" 电影 ", "剧集", "", "动  漫"))
		// 改名、换顺序，编号不变
		set("3动漫 1影片 2剧集", forum.TagsInput{List: []tag{{ID: 3, Name: "动漫"}, {ID: 1, Name: "影片"}, {ID: 2, Name: "剧集"}}})
		// 名字清空就是删掉；再加新的，编号接着往下
		set("3动漫 1影片 4综艺", forum.TagsInput{List: []tag{{ID: 3, Name: "动漫"}, {ID: 1, Name: "影片"}, {ID: 2, Name: " "}, {Name: "综艺"}}})
		// 互换名字
		set("3影片 1动漫 4综艺", forum.TagsInput{List: []tag{{ID: 3, Name: "影片"}, {ID: 1, Name: "动漫"}, {ID: 4, Name: "综艺"}}})
		// 只写名字（接口）：同名的还是原来的编号，不分大小写
		set("1动漫 3影片 5Rock", newTags("动漫", "影片", "Rock"))
		set("5rock 1动漫", newTags("rock", "动漫"))
		// 乱写的编号、写了两遍的编号都当作新的
		set("1动漫 6甲 7乙", forum.TagsInput{List: []tag{{ID: 1, Name: "动漫"}, {ID: 99, Name: "甲"}, {ID: 1, Name: "乙"}}})
		// 一个旧标签改了名，又新加一个用它原来的名字：两个都要在，编号不能一样
		set("1动画 8动漫", forum.TagsInput{List: []tag{{ID: 1, Name: "动画"}, {Name: "动漫"}}})
		for _, c := range []struct {
			in  forum.TagsInput
			key string
		}{
			{newTags("a", "A"), "err.tag_twice"},
			{newTags(strings.Repeat("长", 21)), "err.tag_name"},
			{newTags("a\u0007b"), "err.tag_name"},
			{func() forum.TagsInput {
				var in forum.TagsInput
				for i := range 21 {
					in.List = append(in.List, tag{Name: fmt.Sprint("t", i)})
				}
				return in
			}(), "err.tag_many"},
		} {
			_, err := s.SetBoardTags(ctx, b.ID, c.in)
			formErr(t, err, "tags", c.key)
		}
		b, _ = s.Board(ctx, b.ID)
		if got := tagNames(b); got != "1动画 8动漫" {
			t.Fatalf("没存成，标签却变了：%q", got)
		}
		set("9"+strings.Repeat("长", 20), newTags(strings.Repeat("长", 20)))
		// 全删掉以后编号还记着；没有标签时"必须选"不起作用
		set("", forum.TagsInput{Must: true})
		if ts := forum.TagsOf(b); ts.Must || ts.Next != 10 {
			t.Fatalf("%+v", ts)
		}
		set("10新", newTags("新"))
		if _, err := s.SetBoardTags(ctx, 9999, newTags("a")); !errors.Is(err, forum.ErrNotFound) {
			t.Fatal(err)
		}
		// 修改版块时没说标签的，标签不动
		b, err := s.UpdateBoard(ctx, b.ID, forum.BoardInput{Name: "改名", Color: "red"})
		if err != nil || tagNames(b) != "10新" {
			t.Fatal(tagNames(b), err)
		}
		in := newTags("一", "二")
		in.Must = true
		b, err = s.CreateBoardIn(ctx, forum.BoardInput{Slug: "tagged", Name: "带标签的", Tags: &in})
		if err != nil || tagNames(b) != "1一 2二" || !forum.TagsOf(b).Must {
			t.Fatal(tagNames(b), err)
		}
	})
}

// TestThreadTags 测主题的标签：发帖、筛选、改、移动、管理日志、待审核、数量。
func TestThreadTags(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		boards, _ := s.Boards(ctx)
		b2 := boards[1]
		alice, bob, carol := register(t, s, "alice"), register(t, s, "bob"), register(t, s, "carol")
		if _, err := s.SetBoardMod(ctx, admin, b.ID, carol, true); err != nil {
			t.Fatal(err)
		}
		carol = reload(t, s, carol)
		if _, err := s.SetBoardTags(ctx, b.ID, newTags("电影", "剧集")); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetBoardTags(ctx, b2.ID, newTags("别的", "剧集")); err != nil {
			t.Fatal(err)
		}
		post := func(title string, board, tag int) *ent.Thread {
			t.Helper()
			th, err := s.CreateThreadIn(ctx, alice, forum.ThreadInput{BoardID: board, Title: title, Body: "内容", Tag: tag})
			if err != nil {
				t.Fatal(err)
			}
			return th
		}
		_, err := s.CreateThreadIn(ctx, alice, forum.ThreadInput{BoardID: b.ID, Title: "乱选的", Body: "内容", Tag: 9})
		formErr(t, err, "tag", "err.tag_gone")
		m1, m2, tv, none := post("电影一", b.ID, 1), post("电影二", b.ID, 1), post("剧集一", b.ID, 2), post("没有标签", b.ID, 0)
		other := post("别的版块", b2.ID, 1)

		tagOf := func(id int) string {
			t.Helper()
			th, err := s.Thread(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			tag, _ := forum.TagOf(th)
			return tag.Name
		}
		if tagOf(m1.ID) != "电影" || tagOf(tv.ID) != "剧集" || tagOf(none.ID) != "" || tagOf(other.ID) != "别的" {
			t.Fatal("标签不对")
		}
		list := func(tag int, want ...int) {
			t.Helper()
			for _, sort := range []forum.Sort{forum.SortHot, forum.SortActive, forum.SortNew} {
				ths, more, err := s.ListThreads(ctx, forum.ListOptions{BoardID: b.ID, Tag: tag, Sort: sort})
				if err != nil || more {
					t.Fatal(more, err)
				}
				var got []int
				for _, th := range ths {
					got = append(got, th.ID)
				}
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Errorf("标签 %d、排序 %s：%v，该是 %v", tag, sort, got, want)
				}
			}
		}
		list(1, m1.ID, m2.ID)
		list(2, tv.ID)
		list(0, m1.ID, m2.ID, tv.ID, none.ID)
		if n, err := s.TagCounts(ctx, b.ID); err != nil || n[1] != 2 || n[2] != 1 || len(n) != 2 {
			t.Fatal(n, err)
		}

		// 作者编辑 1 楼时换标签：不算编辑，不留旧版本，不写日志；不给 Tag 的不动。
		zero, one, two, nine := 0, 1, 2, 9
		first, err := s.Posts(ctx, m1, 1)
		if err != nil {
			t.Fatal(err)
		}
		p := first[0]
		edit := func(u *ent.User, tag *int) error {
			_, err := s.EditPostIn(ctx, u, p.ID, forum.EditInput{Title: m1.Title, Body: p.Body, Tag: tag})
			return err
		}
		if err := edit(alice, &two); err != nil {
			t.Fatal(err)
		}
		if err := edit(alice, nil); err != nil || tagOf(m1.ID) != "剧集" {
			t.Fatal(tagOf(m1.ID), err)
		}
		formErr(t, edit(alice, &nine), "tag", "err.tag_gone")
		if err := edit(bob, &one); !errors.Is(err, forum.ErrForbidden) {
			t.Fatal(err)
		}
		if err := edit(alice, &zero); err != nil || tagOf(m1.ID) != "" {
			t.Fatal(tagOf(m1.ID), err)
		}
		if x, _ := s.DB().Post.Get(ctx, p.ID); x.EditedAt != nil {
			t.Error("只换标签也标了已编辑")
		}
		if n, _ := s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionThreadTag)).Count(ctx); n != 0 {
			t.Error("自己换标签写了管理日志")
		}

		// 版主换：别的版块的版主、普通成员都不行，写日志。
		for _, u := range []*ent.User{alice, bob} {
			if _, err := s.SetThreadTag(ctx, u, m1.ID, 1); !errors.Is(err, forum.ErrForbidden) {
				t.Fatal(err)
			}
		}
		if _, err := s.SetThreadTag(ctx, carol, other.ID, 2); !errors.Is(err, forum.ErrForbidden) {
			t.Fatal(err)
		}
		before, _ := s.Thread(ctx, m1.ID)
		if _, err := s.SetThreadTag(ctx, carol, m1.ID, 1); err != nil {
			t.Fatal(err)
		}
		if after, _ := s.Thread(ctx, m1.ID); !after.UpdatedAt.Equal(before.UpdatedAt) || !after.LastPostAt.Equal(before.LastPostAt) {
			t.Error("换标签把主题顶上去了")
		}
		if _, err := s.SetThreadTag(ctx, carol, m1.ID, 1); err != nil { // 没变的不再记一条
			t.Fatal(err)
		}
		_, err = s.SetThreadTag(ctx, carol, m1.ID, 9)
		formErr(t, err, "tag", "err.tag_gone")
		l, err := s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionThreadTag)).Only(ctx)
		if err != nil || !strings.Contains(l.Detail, "电影") {
			t.Fatal(l, err)
		}

		// 移动：那边有同名的就换成它，没有就不带
		if _, err := s.MoveThread(ctx, admin, tv.ID, b2.ID); err != nil || tagOf(tv.ID) != "剧集" {
			t.Fatal(tagOf(tv.ID), err)
		}
		if _, err := s.MoveThread(ctx, admin, m2.ID, b2.ID); err != nil || tagOf(m2.ID) != "" {
			t.Fatal(tagOf(m2.ID), err)
		}
		if th, _ := s.Thread(ctx, m2.ID); th.Tag != 0 {
			t.Fatal("移走以后还记着原来版块的编号", th.Tag)
		}

		// 必须选：没选的发不了；已经发了的没有标签的主题还能照常编辑
		in := newTags("电影", "剧集")
		in.Must = true
		if _, err := s.SetBoardTags(ctx, b.ID, in); err != nil {
			t.Fatal(err)
		}
		_, err = s.CreateThread(ctx, alice, b.ID, "没选", "内容")
		formErr(t, err, "tag", "err.tag_must")
		np, _ := s.Posts(ctx, none, 1)
		if _, err := s.EditPostIn(ctx, alice, np[0].ID, forum.EditInput{Title: "没有标签", Body: "改了", Tag: &zero}); err != nil {
			t.Fatal(err)
		}
		formErr(t, edit(alice, &zero), "tag", "err.tag_must")
		if tagOf(m1.ID) != "电影" {
			t.Fatal("必须选的版块里把标签去掉了")
		}

		// 删掉标签：帖子还在，当作没有标签；编号不再用，新标签不会接手它们
		if _, err := s.SetBoardTags(ctx, b.ID, newTags("剧集")); err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetBoardTags(ctx, b.ID, newTags("剧集", "新来的")); err != nil {
			t.Fatal(err)
		}
		if tagOf(m1.ID) != "" {
			t.Fatal("删掉的标签还在", tagOf(m1.ID))
		}
		list(3)

		// 先审后发：等着的时候标签留着，通过以后还在；这期间标签删了就没有标签
		setReview(t, s, admin, forum.ReviewSettings{Mode: forum.ReviewAll})
		hold := func(title string, tag int) int {
			t.Helper()
			_, err := s.CreateThreadIn(ctx, alice, forum.ThreadInput{BoardID: b.ID, Title: title, Body: "内容", Tag: tag})
			var h *forum.HeldError
			if !errors.As(err, &h) {
				t.Fatalf("应该等审核：%v", err)
			}
			return h.Item.ID
		}
		approve := func(id int) int {
			t.Helper()
			ap, err := s.Approve(ctx, admin, id)
			if err != nil {
				t.Fatal(err)
			}
			return ap.ThreadID
		}
		if tagOf(approve(hold("等审核一", 2))) != "剧集" {
			t.Fatal("通过以后标签没了")
		}
		id := hold("等审核二", 3)
		if _, err := s.SetBoardTags(ctx, b.ID, newTags("剧集")); err != nil {
			t.Fatal(err)
		}
		if tagOf(approve(id)) != "" {
			t.Fatal("删掉的标签又回来了")
		}
	})
}

func TestTagValue(t *testing.T) {
	for _, c := range []struct {
		board int
		v     string
		want  int
	}{
		{3, "", 0}, {3, forum.TagValue(3, 2), 2}, {3, "4-2", -1}, {3, "3-0", -1}, {3, "3-x", -1}, {3, "3--2", -1}, {3, "x", 0}, {0, "3-2", -1},
	} {
		if got := forum.ParseTagValue(c.board, c.v); got != c.want {
			t.Errorf("ParseTagValue(%d, %q) = %d，该是 %d", c.board, c.v, got, c.want)
		}
	}
}
