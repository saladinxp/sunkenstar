package forum_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// spy 记下程序真正执行的查询。
type spy struct {
	*entsql.Driver
	got *[]spied
}

type spied struct {
	q    string
	args []any
}

func (d spy) Query(ctx context.Context, q string, args, v any) error {
	a, _ := args.([]any)
	*d.got = append(*d.got, spied{q, a})
	return d.Driver.Query(ctx, q, args, v)
}

// 每个人每次打开都要查的，不能把整个版块、所有用户翻一遍：一百万个主题时一页要 0.8 秒，几个人就把 SQLite 占满了。
// SQLite 没有统计信息时怎么查和数据多少没有关系，空库就能看出来。
func TestQueryPlans(t *testing.T) {
	client, err := db.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ctx := context.Background()
	if err := db.Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	pool := db.Pool(client)
	var got []spied
	s := forum.New(ent.NewClient(ent.Driver(spy{entsql.OpenDB(dialect.SQLite, pool), &got})), dialect.SQLite)
	u, b := setup(t, s)
	th, err := s.CreateThread(ctx, u, b.ID, "置顶的", "早一点发的")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetPinned(ctx, u, th.ID, true); err != nil {
		t.Fatal(err)
	}

	list := func(o forum.ListOptions) func() error {
		return func() error { _, _, err := s.ListThreads(ctx, o); return err }
	}
	pics := func(at forum.PicAt) func() error {
		return func() error { _, _, err := s.Pics(ctx, at, nil); return err }
	}
	for name, run := range map[string]func() error{
		"版块 热门":    list(forum.ListOptions{BoardID: b.ID, Sort: forum.SortHot}),
		"版块 最新回复":  list(forum.ListOptions{BoardID: b.ID, Sort: forum.SortActive, Viewer: u.ID}),
		"版块 新帖 翻页": list(forum.ListOptions{BoardID: b.ID, Sort: forum.SortNew, Page: 9}),
		"版块 屏蔽了人":  list(forum.ListOptions{BoardID: b.ID, Sort: forum.SortHot, Hide: []int{77, 78}}),
		"版块 求助":    list(forum.ListOptions{BoardID: b.ID, Sort: forum.SortHelp}),
		"首页 求助":    list(forum.ListOptions{Sort: forum.SortHelp}),
		"版块 精华":    list(forum.ListOptions{BoardID: b.ID, Sort: forum.SortFeatured}),
		"首页 热门":    list(forum.ListOptions{Sort: forum.SortHot}),
		"首页 最新回复":  list(forum.ListOptions{Sort: forum.SortActive}),
		"首页 新帖":    list(forum.ListOptions{Sort: forum.SortNew}),
		"版块 订阅":    func() error { _, _, err := s.FeedThreads(ctx, b.ID); return err },
		"首页 订阅":    func() error { _, _, err := s.FeedThreads(ctx, 0); return err },
		"版块版主":     func() error { _, err := s.BoardMods(ctx, b.ID); return err },
		"所有版块版主":   func() error { _, err := s.AllBoardMods(ctx); return err },
		"还没看过的帖":   func() error { _, err := s.ScanFirstPosts(ctx, 10); return err },
		"接着看 版块":   func() error { _, err := s.MoreFrom(ctx, b.ID); return err },
		"接着看 首页":   func() error { _, err := s.MoreFrom(ctx, 0); return err },
		"读到哪了":     func() error { _, err := s.ReadsOf(ctx, u, th); return err },
		"要做的缩略图":   func() error { _, err := s.ThumbTodo(ctx, 99, 10); return err },
		"星图":       pics(forum.PicAt{}),
		"星图 翻页":    pics(forum.PicAt{Before: 9}),
		"星图 版块":    pics(forum.PicAt{Board: b.ID, Before: 9}),
		"星图 主题":    pics(forum.PicAt{Thread: th.ID, Before: 9}),
		"星图 随手翻":   pics(forum.PicAt{Mix: true}),
		"星图 版块随手翻": pics(forum.PicAt{Mix: true, Board: b.ID}),
		"星图 数版块":   func() error { _, err := s.BoardPics(ctx); return err },
		"星图 一个人的":  func() error { _, err := s.UserPics(ctx, u.ID); return err },
	} {
		got = nil
		if err := run(); err != nil {
			t.Fatalf("%s：%v", name, err)
		}
		seen := false
		for _, c := range got {
			big := strings.Contains(c.q, "FROM `threads`") || strings.Contains(c.q, "FROM `users`") || strings.Contains(c.q, "FROM `thread_reads`") || strings.Contains(c.q, "FROM `pics`")
			if !big || strings.Contains(c.q, "`users`.`id` ") || strings.Contains(c.q, "`users`.`id` =") {
				continue // 按编号取作者的
			}
			seen = true
			rows, err := pool.QueryContext(ctx, "EXPLAIN QUERY PLAN "+c.q, c.args...)
			if err != nil {
				t.Fatalf("%s：%v", name, err)
			}
			for rows.Next() {
				var id, parent, x int
				var step string
				if err := rows.Scan(&id, &parent, &x, &step); err != nil {
					t.Fatal(err)
				}
				scan := strings.HasPrefix(step, "SCAN") && (!strings.Contains(c.q, "LIMIT") || !strings.Contains(step, "USING INDEX"))
				if scan || strings.Contains(step, "TEMP B-TREE") && !strings.Contains(step, "LAST TERM") { // 只把一层楼的几张图再排一下的不算
					t.Errorf("%s 要翻很多行：%s\n%.300s", name, step, c.q)
				}
			}
			_ = rows.Close()
		}
		if !seen {
			t.Errorf("%s 没截到查询：%s", name, fmt.Sprint(got))
		}
	}
}

// 版块的订阅按发帖时间排，置顶的不排到前面去。
func TestBoardFeedOrder(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, b := setup(t, s)
		var ids []int
		for i := range forum.FeedLimit + 5 {
			th, err := s.CreateThread(ctx, u, b.ID, fmt.Sprint("第 ", i), "正文")
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, th.ID)
		}
		for _, i := range []int{0, 10} { // 最早的一个太旧了，进不来
			if _, err := s.SetPinned(ctx, u, ids[i], true); err != nil {
				t.Fatal(err)
			}
		}
		ts, first, err := s.FeedThreads(ctx, b.ID)
		if err != nil || len(ts) != forum.FeedLimit || len(first) != forum.FeedLimit {
			t.Fatal(len(ts), len(first), err)
		}
		for i, th := range ts {
			if want := ids[len(ids)-1-i]; th.ID != want || th.Edges.Board == nil || th.Edges.Author == nil {
				t.Errorf("第 %d 个是 %d，应为 %d", i, th.ID, want)
			}
		}
	})
}
