package forum_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
)

// TestSearchIndexSame 用随机的帖子和关键词比较：用索引找到的，和从头扫一遍找到的，一条不差，先后也一样。
func TestSearchIndexSame(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		if s.Dialect() != "postgres" {
			// SQLite 没有这种索引：不报错，搜索照旧。
			if ok, err := s.EnsureSearchIndex(ctx, func() { t.Error("SQLite 不该建索引") }); ok || err != nil || s.SearchIndexed() {
				t.Fatalf("SQLite：%v %v", ok, err)
			}
			return
		}
		if !s.SearchIndexed() {
			t.Fatal("索引应该建好了")
		}
		cat := register(t, s, "阿猫")
		if err := s.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
			t.Fatal(err)
		}
		boards, _ := s.Boards(ctx)
		rng := rand.New(rand.NewPCG(1, 2))
		alphabet := []rune(`快递站猫弄丢了ABab%_\'"😀İß．{}1 `)
		text := func(n int) string {
			var b strings.Builder
			for range n {
				b.WriteRune(alphabet[rng.IntN(len(alphabet))])
			}
			return b.String()
		}
		start := time.Now().Add(-time.Hour)
		at := start
		s.Now = func() time.Time { return at }
		for i := range 60 {
			at = at.Add(time.Second)
			th, err := s.CreateThread(ctx, cat, boards[i%3].ID, "题"+text(2+rng.IntN(8)), "楼"+text(rng.IntN(12)))
			if err != nil {
				t.Fatal(err)
			}
			if err := s.DB().Thread.UpdateOneID(th.ID).SetTag(rng.IntN(3)).Exec(ctx); err != nil {
				t.Fatal(err)
			}
			var last int
			for range rng.IntN(5) {
				if rng.IntN(3) > 0 { // 有的和上一层同一个时间，这时按编号排
					at = at.Add(time.Second)
				}
				p, err := s.Reply(ctx, cat, th.ID, "楼"+text(1+rng.IntN(12)), 0)
				if err != nil {
					t.Fatal(err)
				}
				last = p.ID
			}
			if last > 0 && rng.IntN(4) == 0 {
				if _, _, err := s.DeletePost(ctx, cat, last, ""); err != nil {
					t.Fatal(err)
				}
			}
			if rng.IntN(10) == 0 {
				if err := s.DB().Thread.UpdateOneID(th.ID).SetDeletedAt(at).Exec(ctx); err != nil {
					t.Fatal(err)
				}
			}
		}
		if _, err := s.DB().ExecContext(ctx, "ANALYZE"); err != nil {
			t.Fatal(err)
		}
		find := func(o forum.SearchOptions) string {
			t.Helper()
			ps, _, more, err := s.Search(ctx, o)
			if err != nil {
				t.Fatalf("%+v：%v", o, err)
			}
			var b strings.Builder
			for _, p := range ps {
				fmt.Fprintf(&b, "%d#%d ", p.ThreadID, p.Floor)
			}
			fmt.Fprint(&b, more)
			return b.String()
		}
		hits, filled := 0, 0
		for i := range 2000 {
			var terms []string
			for range 1 + rng.IntN(3) {
				terms = append(terms, strings.TrimSpace(text(1+rng.IntN(3))))
			}
			o := forum.SearchOptions{Query: strings.Join(terms, " "), TitleOnly: rng.IntN(4) == 0, Page: 1 + rng.IntN(3)}
			if rng.IntN(3) == 0 {
				o.BoardID = boards[rng.IntN(3)].ID
				o.Tag = rng.IntN(3)
			}
			moment := func() time.Time { return start.Add(time.Duration(rng.Int64N(int64(at.Sub(start))))) }
			if rng.IntN(4) == 0 {
				o.After = moment()
			}
			if rng.IntN(4) == 0 {
				o.Before = moment()
			}
			s.SetSearchIndexed(false)
			want := find(o)
			s.SetSearchIndexed(true)
			// 三条路都要走到：最近的楼层里就够、按密度往前多看一些、用索引。
			reset := forum.SetRecentPosts([]int{0, 1, 10, 40, 10000}[i%5])
			many := func() {}
			if i%2 == 0 { // 标题里有的很多时换一种写法，主题没超过那么多个时找到的一样
				many = forum.SetManyTitles(-1)
			}
			got := find(o)
			reset()
			many()
			if got != want {
				t.Fatalf("%+v：\n有索引 %s\n没索引 %s", o, got, want)
			}
			if want != "false" {
				hits++
			}
			if strings.HasSuffix(want, "true") {
				filled++
			}
		}
		if hits < 200 || filled < 50 {
			t.Fatalf("有结果的太少，比不出什么：%d %d", hits, filled)
		}
	})
}

// TestEnsureSearchIndex：建到一半断掉的删掉重来，两个进程一起启动也只建一份，已经有了就不再建。
func TestEnsureSearchIndex(t *testing.T) {
	dsn := os.Getenv("SUNKENSTAR_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("没有设置 SUNKENSTAR_TEST_PG_DSN")
	}
	ctx := context.Background()
	client, err := db.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	// 执行几条准备用的 SQL。
	exec := func(q string) {
		t.Helper()
		if _, err := client.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`DROP SCHEMA public CASCADE; CREATE SCHEMA public`)
	if err := db.Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	valid := func() (n int) {
		t.Helper()
		if err := db.Pool(client).QueryRowContext(ctx, `SELECT count(*) FROM pg_index WHERE indisvalid AND indexrelid::regclass::text IN ('post_body_grams', 'thread_title_grams', 'user_name_grams')`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			s := forum.New(client, "postgres")
			if ok, err := s.EnsureSearchIndex(ctx, nil); !ok || err != nil || !s.SearchIndexed() {
				t.Errorf("一起建：%v %v", ok, err)
			}
		})
	}
	wg.Wait()
	if valid() != 3 {
		t.Fatal("三个索引都应该能用")
	}

	// 建到一半关掉程序：有人正在写帖子时索引要等他，这时断开，会留下一个不能用的索引。
	exec(`DROP INDEX post_body_grams`)
	tx, err := db.Pool(client).BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck // 后面会回滚
	if _, err := tx.ExecContext(ctx, `LOCK TABLE posts IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	s := forum.New(client, "postgres")
	short, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if ok, err := s.EnsureSearchIndex(short, nil); ok || err == nil || s.SearchIndexed() {
		t.Fatalf("中途断开：%v %v", ok, err)
	}
	// 等数据库那边也停下再放锁，不然它可能抢着建完了。
	for i := 0; ; i++ {
		var n int
		if err := db.Pool(client).QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND state = 'active' AND query LIKE 'CREATE INDEX%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if i > 100 {
			t.Fatal("取消了十秒还在建")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var left bool
	if err := db.Pool(client).QueryRowContext(ctx, `SELECT NOT indisvalid FROM pg_index WHERE indexrelid = to_regclass('post_body_grams')`).Scan(&left); err != nil || !left {
		t.Fatalf("应该留下一个不能用的索引：%v %v", left, err)
	}
	started := 0
	if ok, err := s.EnsureSearchIndex(ctx, func() { started++ }); !ok || err != nil || started != 1 || valid() != 3 {
		t.Fatalf("重建：%v %v 开始了 %d 次，能用的 %d 个", ok, err, started, valid())
	}
	if ok, err := s.EnsureSearchIndex(ctx, func() { t.Error("已经有了，不该再建") }); !ok || err != nil {
		t.Fatalf("再来一次：%v %v", ok, err)
	}
	// 迁移不会动它们。
	if err := db.Migrate(ctx, client); err != nil || valid() != 3 {
		t.Fatalf("迁移以后：%v，能用的 %d 个", err, valid())
	}
}
