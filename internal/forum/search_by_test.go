package forum_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/forum"
)

// 按作者、标签搜：可以没有关键词；匿名主题里的不管谁搜都没有；看不到的版块、删掉的不算。
func TestSearchByAuthorAndTag(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		boards, _ := s.Boards(ctx)
		staff := boards[1]
		cat, dog := register(t, s, "cat"), register(t, s, "dog")
		must := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.SetBoardTags(ctx, b.ID, newTags("电影", "剧集")); err != nil {
			t.Fatal(err)
		}
		b, err := s.DB().Board.Get(ctx, b.ID)
		must(err)
		show := forum.TagsOf(b).List[1].ID

		_, err = s.CreateThreadIn(ctx, cat, forum.ThreadInput{BoardID: b.ID, Title: "快递站的剧", Body: "好看", Tag: show})
		must(err)
		c, err := s.CreateThread(ctx, dog, b.ID, "狗的主题", "快递来了")
		must(err)
		_, err = s.Reply(ctx, cat, c.ID, "快递在哪", 0)
		must(err)
		gone, err := s.Reply(ctx, cat, c.ID, "删掉的快递", 0)
		must(err)
		_, _, err = s.DeletePost(ctx, cat, gone.ID, "")
		must(err)
		must(s.DB().Board.UpdateOneID(boards[2].ID).SetAnonymous(true).Exec(ctx))
		x, err := s.CreateThread(ctx, cat, boards[2].ID, "匿名的快递", "不告诉你")
		must(err)
		if !x.Anonymous {
			t.Fatal("没匿名")
		}
		_, err = s.Reply(ctx, dog, x.ID, "匿名里的快递", 0)
		must(err)
		_, err = s.CreateThread(ctx, cat, staff.ID, "别处的快递", "正文")
		must(err)
		must(s.DB().Board.UpdateOneID(staff.ID).SetViewAccess(board.ViewAccessStaff).Exec(ctx))

		find := func(o forum.SearchOptions) string {
			t.Helper()
			ps, _, _, err := s.Search(ctx, o)
			must(err)
			var out []string
			for _, p := range ps {
				out = append(out, fmt.Sprintf("%s#%d", p.Edges.Thread.Title, p.Floor))
			}
			return strings.Join(out, " ")
		}
		for _, c := range []struct {
			name string
			o    forum.SearchOptions
			want string
		}{
			{"什么都没填", forum.SearchOptions{}, ""},
			{"只有标签", forum.SearchOptions{BoardID: b.ID, Tag: show}, ""},
			{"只填作者", forum.SearchOptions{Author: cat.ID}, "狗的主题#2 快递站的剧#1"},
			{"他自己搜自己", forum.SearchOptions{Author: cat.ID, Viewer: cat.ID}, "狗的主题#2 快递站的剧#1"},
			{"站长搜", forum.SearchOptions{Author: cat.ID, Viewer: admin.ID}, "别处的快递#1 狗的主题#2 快递站的剧#1"},
			{"匿名里回帖的", forum.SearchOptions{Author: dog.ID, Query: "快递"}, "狗的主题#1"},
			{"作者和词", forum.SearchOptions{Author: cat.ID, Query: "快递"}, "狗的主题#2 快递站的剧#1"},
			{"作者和标题", forum.SearchOptions{Author: cat.ID, Query: "快递", TitleOnly: true}, "快递站的剧#1"},
			{"作者的主题", forum.SearchOptions{Author: cat.ID, TitleOnly: true}, "快递站的剧#1"},
			{"标签和词", forum.SearchOptions{BoardID: b.ID, Tag: show, Query: "快递"}, "快递站的剧#1"},
			{"标签和标题", forum.SearchOptions{BoardID: b.ID, Tag: show, Query: "快递", TitleOnly: true}, "快递站的剧#1"},
			{"标签和作者", forum.SearchOptions{BoardID: b.ID, Tag: show, Author: dog.ID}, ""},
		} {
			if got := find(c.o); got != c.want {
				t.Errorf("%s：%q，应为 %q", c.name, got, c.want)
			}
		}
	})
}
