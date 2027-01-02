package forum_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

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

// TestSearchWideCase 测英文以外的字母也不分大小写：全角、俄文、带重音的。SQLite 自己的 LIKE 只管英文字母。
func TestSearchWideCase(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		cat := register(t, s, "阿猫") // 第一个注册的是管理员
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		th, err := s.CreateThread(ctx, cat, boards[0].ID, "ＡＢＣ 教程 ÉCLAIR", "正文 ПРИВЕТ [*?] ÅNGSTRÖM ß")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.CreateThread(ctx, cat, boards[0].ID, "别的", "ＡＣ ПРИВЕ eclair"); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Reply(ctx, cat, th.ID, "回复 ЖУК", 0); err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{"ＡＢＣ", "ａｂｃ", "ＡbＣ", "ÉCLAIR", "éclair", "Éclair", "ПРИВЕТ", "привет", "Привет [*?]", "ångström", "ÅNGSTRÖM", "ａｂｃ 教程 привет"} {
			ps, _, _, err := s.Search(ctx, forum.SearchOptions{Query: q})
			want := 1
			if q == "ＡbＣ" { // 夹着半角的不是同一个字
				want = 0
			}
			if err != nil || len(ps) != want || want == 1 && ps[0].ThreadID != th.ID {
				t.Errorf("搜 %q：%d 条，应该是 %d（%v）", q, len(ps), want, err)
			}
		}
		for _, q := range []string{"ａｂｃ", "ＡＢＣ", "éclair"} {
			if ts, _, err := s.FindThreads(ctx, cat, forum.PostFilter{Query: q}); err != nil || len(ts) != 1 {
				t.Errorf("后台找主题 %q：%d 条（%v）", q, len(ts), err)
			}
		}
		for _, q := range []string{"ЖУК", "жук"} {
			if ps, _, err := s.FindReplies(ctx, cat, forum.PostFilter{Replies: true, Query: q}); err != nil || len(ps) != 1 {
				t.Errorf("后台找楼层 %q：%d 条（%v）", q, len(ps), err)
			}
		}
	})
}

// TestSearchSpan 测时间范围：内容按楼层的时间，只搜标题按主题的时间；和页面上能选的几项。
// 只在回复可见的内容里命中的楼层拿掉以后要往后补：第一页照样是满的，最后一页不会是空的，
// 也看不出藏起来的内容里有那个词。
func TestSearchHiddenPaging(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		_, b := setup(t, s)
		alice := register(t, s, "alice")
		openHide(t, s, b, true)
		th, err := s.CreateThread(ctx, alice, b.ID, "资源", "一楼")
		if err != nil {
			t.Fatal(err)
		}
		say := func(n int, body string) {
			t.Helper()
			for range n {
				if _, err := s.Reply(ctx, alice, th.ID, body, 0); err != nil {
					t.Fatal(err)
				}
			}
		}
		const hid = "下面是地址\n\n:::hide 地址\n暗号在这\n:::"
		pages := func(want ...int) {
			t.Helper()
			for i, n := range want {
				ps, _, more, err := s.Search(ctx, forum.SearchOptions{Query: "暗号", Page: i + 1})
				if err != nil || len(ps) != n || more != (i < len(want)-1) {
					t.Fatalf("第 %d 页 %d 条，后面还有 %v，%v；应为 %d 条", i+1, len(ps), more, err, n)
				}
			}
		}
		both := func(want ...int) {
			t.Helper()
			pages(want...)
			if ok, err := s.EnsureSearchIndex(ctx, func() {}); err != nil {
				t.Fatal(err)
			} else if ok {
				pages(want...)
			}
		}
		say(3, hid)
		say(forum.SearchPerPage, "露在外面的暗号")
		both(forum.SearchPerPage) // 后面三条只在藏起来的内容里有，不该有第二页
		say(forum.SearchPerPage+5, hid)
		both(forum.SearchPerPage) // 前面夹着一整页藏起来的，第一页照样是满的
		say(2, "又一条暗号")
		both(forum.SearchPerPage, 2)
	})
}

func TestSearchSpan(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		cat := register(t, s, "阿猫")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		now := time.Now().UTC().Truncate(time.Second)
		at := now
		s.Now = func() time.Time { return at }
		// 两年前的主题，400 天、100 天、20 天、3 天前各回一层。
		at = now.AddDate(0, 0, -730)
		old, err := s.CreateThread(ctx, cat, boards[0].ID, "海底电缆", "从头讲起")
		if err != nil {
			t.Fatal(err)
		}
		for _, days := range []int{400, 100, 20, 3} {
			at = now.AddDate(0, 0, -days)
			if _, err := s.Reply(ctx, cat, old.ID, fmt.Sprintf("海底电缆，%d 天前", days), 0); err != nil {
				t.Fatal(err)
			}
		}
		// 刚好七天整的也算一周内。
		at = now.AddDate(0, 0, -7)
		edge, err := s.CreateThread(ctx, cat, boards[0].ID, "海底电缆又断了", "谁剪的")
		if err != nil {
			t.Fatal(err)
		}
		at = now
		search := func(span forum.SearchSpan, title bool) string {
			t.Helper()
			o := forum.SearchOptions{Query: "电缆", TitleOnly: title}
			o.After, o.Before = span.Range(now)
			ps, _, _, err := s.Search(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, p := range ps {
				out = append(out, fmt.Sprintf("%d#%d", p.ThreadID-old.ID, p.Floor))
			}
			return strings.Join(out, " ")
		}
		if edge.ID != old.ID+1 {
			t.Fatal("两个主题的编号应该挨着")
		}
		for span, want := range map[forum.SearchSpan][2]string{
			"":              {"0#5 1#1 0#4 0#3 0#2 0#1", "1#1 0#1"},
			forum.SpanWeek:  {"0#5 1#1", "1#1"},
			forum.SpanMonth: {"0#5 1#1 0#4", "1#1"},
			forum.SpanHalf:  {"0#5 1#1 0#4 0#3", "1#1"},
			forum.SpanYear:  {"0#5 1#1 0#4 0#3", "1#1"},
			forum.SpanOld:   {"0#2 0#1", "0#1"},
		} {
			if got := search(span, false); got != want[0] {
				t.Errorf("%q 标题和内容：%q，应该是 %q", span, got, want[0])
			}
			if got := search(span, true); got != want[1] {
				t.Errorf("%q 只搜标题：%q，应该是 %q", span, got, want[1])
			}
		}
	})
	if forum.ParseSpan("month") != forum.SpanMonth || forum.ParseSpan("7") != "" || forum.ParseSpan("") != "" {
		t.Error("时间范围解析不对")
	}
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

func TestSearchUsers(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		exp := map[string]int{"小猫咪钓鱼": 50, "猫咪": 1, "猫咪粮": 5, "猫咪罐头": 9, "Neko_猫咪": 99, "MOMO": 3, "a_b": 1, "axb": 1, "走了的猫咪": 500}
		ids := map[string]int{}
		for name, n := range exp {
			u, err := s.Register(ctx, name, fmt.Sprintf("u%d@example.com", len(ids)), "password123", "")
			if err != nil {
				t.Fatal(err)
			}
			ids[name] = u.ID
			if err := s.DB().User.UpdateOneID(u.ID).SetExp(n).Exec(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.DB().User.UpdateOneID(ids["走了的猫咪"]).SetDeletedAt(s.Now()).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		find := func(q string, page, limit int) (string, bool) {
			t.Helper()
			us, more, err := s.SearchUsers(ctx, q, page, limit)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, u := range us {
				names = append(names, u.Username)
			}
			return strings.Join(names, " "), more
		}
		check := func(how string) {
			for _, x := range []struct {
				q           string
				page, limit int
				want        string
				more        bool
			}{
				// 一样的在前，然后是以它开头的，再按经验；注销了的不算
				{" 猫咪 ", 1, 20, "猫咪 猫咪罐头 猫咪粮 Neko_猫咪 小猫咪钓鱼", false},
				{"猫咪", 1, 2, "猫咪 猫咪罐头", true},
				{"猫咪", 3, 2, "小猫咪钓鱼", false},
				{"咪粮", 1, 20, "猫咪粮", false},
				{"momo", 1, 20, "MOMO", false},
				{"NEKO_", 1, 20, "Neko_猫咪", false},
				{"a_b", 1, 20, "a_b", false}, // _ 和 % 不当通配符
				{"%", 1, 20, "", false},
				{"没有这个人", 1, 20, "", false},
				{"鱼", 1, 20, "小猫咪钓鱼", false}, // 一个字的拆不开，用不上索引
				{"咪猫", 1, 20, "", false},
				{"  ", 1, 20, "", false},
				{strings.Repeat("长", 200), 1, 20, "", false},
			} {
				if got, more := find(x.q, x.page, x.limit); got != x.want || more != x.more {
					t.Errorf("%s，%q 第 %d 页：%q %v，应为 %q %v", how, x.q, x.page, got, more, x.want, x.more)
				}
			}
		}
		check("从头扫")
		// PostgreSQL 上建好索引以后换一种找法，结果要一样
		if ok, err := s.EnsureSearchIndex(ctx, nil); err != nil {
			t.Fatal(err)
		} else if ok {
			check("用索引")
		}
	})
}

// 几个人同时搜得很久时，后面的排队，到点了就算了，不会把连接都占住。
func TestSearchTurns(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, b := setup(t, s)
		if _, err := s.CreateThread(ctx, u, b.ID, "路由器坏了", "重启也没用"); err != nil {
			t.Fatal(err)
		}
		free := s.HoldSearches()
		short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
		defer cancel()
		if _, _, _, err := s.Search(short, forum.SearchOptions{Query: "路由器"}); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("位子满了应当等到超时：%v", err)
		}
		if _, _, err := s.SearchUsers(short, "tester", 1, 5); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("找人也一样：%v", err)
		}
		if ts, _, err := s.ListThreads(ctx, forum.ListOptions{}); err != nil || len(ts) != 1 {
			t.Errorf("看帖不受影响：%v", err)
		}
		free()
		if ps, _, _, err := s.Search(ctx, forum.SearchOptions{Query: "路由器"}); err != nil || len(ps) != 1 {
			t.Errorf("空出来以后照常搜：%d %v", len(ps), err)
		}
	})
}
