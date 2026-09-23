package forum_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

func segText(segs []forum.Seg) string {
	var b strings.Builder
	for _, s := range segs {
		if s.Hit {
			b.WriteString("[" + s.Text + "]")
		} else {
			b.WriteString(s.Text)
		}
	}
	return b.String()
}

// TestSearch 测搜索：多个关键词都要出现、标题和内容、只搜标题、版块、删除的不算、分页、高亮和摘要。
func TestSearch(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		cat := register(t, s, "阿猫")
		dog := register(t, s, "小狗子")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		t1, _ := s.CreateThread(ctx, cat, boards[0].ID, "快递站被猫占领了", "货架上趴着三只猫。")
		t2, _ := s.CreateThread(ctx, dog, boards[1].ID, "Pizza 讨论", "菠萝 pizza 到底行不行？100% 认真的")
		r1, _ := s.Reply(ctx, dog, t1.ID, "建议快递站改名叫猫站", 0)
		r2, _ := s.Reply(ctx, cat, t2.ID, "我选 PIZZA 不加菠萝", 0)
		gone, _ := s.Reply(ctx, cat, t1.ID, "快递 猫 这层会被删掉", 0)
		if _, _, err := s.DeletePost(ctx, cat, gone.ID, ""); err != nil {
			t.Fatal(err)
		}

		search := func(o forum.SearchOptions) string {
			t.Helper()
			ps, _, _, err := s.Search(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, p := range ps {
				if p.Edges.Thread == nil || p.Edges.Thread.Edges.Board == nil || p.Edges.Author == nil {
					t.Fatal("结果应该带着主题、版块和作者")
				}
				out = append(out, fmt.Sprintf("%d#%d", p.ThreadID, p.Floor))
			}
			return strings.Join(out, " ")
		}
		id := func(tid, floor int) string { return fmt.Sprintf("%d#%d", tid, floor) }

		// 两个词都要出现；1 楼可以一个在标题里、一个在内容里；最新的在前；删除的不算。
		if got, want := search(forum.SearchOptions{Query: "快递 猫"}), id(t1.ID, r1.Floor)+" "+id(t1.ID, 1); got != want {
			t.Fatalf("快递 猫 = %q，应该是 %q", got, want)
		}
		if got := search(forum.SearchOptions{Query: "三只猫 占领"}); got != id(t1.ID, 1) {
			t.Fatalf("标题加内容 = %q", got)
		}
		// 不分大小写；% 不是通配符。
		if got, want := search(forum.SearchOptions{Query: "pizza"}), id(t2.ID, r2.Floor)+" "+id(t2.ID, 1); got != want {
			t.Fatalf("pizza = %q，应该是 %q", got, want)
		}
		if got := search(forum.SearchOptions{Query: "100%"}); got != id(t2.ID, 1) {
			t.Fatalf("100%% = %q", got)
		}
		if got := search(forum.SearchOptions{Query: "%"}); got != id(t2.ID, 1) {
			t.Fatalf("%% 应该只匹配写了 %% 的楼层：%q", got)
		}
		// 只搜标题、按版块。
		if got := search(forum.SearchOptions{Query: "快递", TitleOnly: true}); got != id(t1.ID, 1) {
			t.Fatalf("只搜标题 = %q", got)
		}
		if got := search(forum.SearchOptions{Query: "猫", BoardID: boards[1].ID}); got != "" {
			t.Fatalf("别的版块不该有结果：%q", got)
		}
		if got := search(forum.SearchOptions{Query: "   "}); got != "" {
			t.Fatalf("空的搜索词不该有结果：%q", got)
		}

		// 分页：每页 20 条，第三个返回值表示后面还有。
		for i := 0; i <= forum.SearchPerPage; i++ {
			if _, err := s.Reply(ctx, dog, t2.ID, fmt.Sprintf("翻页测试 %d", i), 0); err != nil {
				t.Fatal(err)
			}
		}
		ps, terms, more, _ := s.Search(ctx, forum.SearchOptions{Query: "翻页测试"})
		if len(ps) != forum.SearchPerPage || !more || len(terms) != 1 {
			t.Fatalf("第 1 页：%d 条 more=%v", len(ps), more)
		}
		ps, _, more, _ = s.Search(ctx, forum.SearchOptions{Query: "翻页测试", Page: 2})
		if len(ps) != 1 || more {
			t.Fatalf("第 2 页：%d 条 more=%v", len(ps), more)
		}
	})
}

func TestSearchText(t *testing.T) {
	if got := forum.SearchTerms("  猫  快递 猫 PIZZA pizza a b c d e "); strings.Join(got, ",") != "猫,快递,PIZZA,a,b" {
		t.Errorf("SearchTerms = %q", got)
	}
	if got := forum.PlainText(`<p>第一段<br>第二行 &amp; <a href="/u/x">@x</a></p><ul><li>一</li><li>二</li></ul><p>Tom&#39;s</p>`); got != "第一段 第二行 & @x 一 二 Tom's" {
		t.Errorf("PlainText = %q", got)
	}
	if got := segText(forum.Highlight("Pizza 和 pizza 还有披萨", []string{"PIZZA", "披萨"})); got != "[Pizza] 和 [pizza] 还有[披萨]" {
		t.Errorf("Highlight = %q", got)
	}
	// 同一位置命中几个时取最长的。
	if got := segText(forum.Highlight("快递站", []string{"快递", "快递站"})); got != "[快递站]" {
		t.Errorf("Highlight longest = %q", got)
	}
	long := "<p>" + strings.Repeat("前", 100) + "关键词" + strings.Repeat("后", 200) + "</p>"
	got := segText(forum.SearchExcerpt(long, []string{"关键词"}))
	if want := "…" + strings.Repeat("前", 30) + "[关键词]" + strings.Repeat("后", 107) + "…"; got != want {
		t.Errorf("SearchExcerpt =\n%q\nwant\n%q", got, want)
	}
	if got := segText(forum.SearchExcerpt("<p>短短的</p>", []string{"标题里的词"})); got != "短短的" {
		t.Errorf("没命中时取开头：%q", got)
	}
}
