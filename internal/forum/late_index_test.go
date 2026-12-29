package forum_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
)

// 大表缺的索引，迁移时不建（论坛等着打开），论坛打开以后在后台建，建的时候照样能发帖。
func TestLateIndexes(t *testing.T) {
	dsn := os.Getenv("SUNKENSTAR_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("没有设置 SUNKENSTAR_TEST_PG_DSN")
	}
	defer func(n int64) { db.LateSize = n }(db.LateSize)
	ctx := context.Background()
	client, err := db.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	exec := func(q string) {
		t.Helper()
		if _, err := client.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	// 索引现在什么样：没有、不能用、能用。
	state := func(name string) string {
		t.Helper()
		var v string
		if err := db.Pool(client).QueryRowContext(ctx, `SELECT coalesce((SELECT CASE WHEN indisvalid THEN 'ok' ELSE 'broken' END FROM pg_index WHERE indexrelid = to_regclass($1)), 'none')`, name).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	def := func(name string) string {
		t.Helper()
		var v string
		if err := db.Pool(client).QueryRowContext(ctx, `SELECT pg_get_indexdef(to_regclass($1))`, name).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	missing := func() string {
		t.Helper()
		list, err := db.MissingIndexes(ctx, client)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, ix := range list {
			names = append(names, ix.Name+"@"+ix.Table)
		}
		return strings.Join(names, " ")
	}
	exec(`DROP SCHEMA public CASCADE; CREATE SCHEMA public`)
	if err := db.Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	if m := missing(); m != "" {
		t.Fatalf("新装的站什么都不缺：%s", m)
	}
	s := forum.New(client, "postgres")
	u, err := s.Register(ctx, "admin", "a@example.com", "password-1", "")
	if err != nil {
		t.Fatal(err)
	}
	b := s.DB().Board.Create().SetSlug("chat").SetName("闲聊").SaveX(ctx)
	th, err := s.CreateThread(ctx, u, b.ID, "标题", "正文")
	if err != nil {
		t.Fatal(err)
	}

	// 装成从没有这几个索引的旧版本升上来：普通的、带条件的、按算出来的值建的、小表的、唯一的。
	lost := []string{"post_author_id", "post_bin", "thread_help_reply", "report_status_created_at", "post_thread_id_floor"}
	want := map[string]string{}
	for _, n := range lost {
		if state(n) != "ok" {
			t.Fatalf("测试里写的索引 %s 不在了，换一个", n)
		}
		want[n] = def(n)
		exec("DROP INDEX " + n)
	}
	db.LateSize = 1 << 13 // 有一页数据就算大
	if err := db.Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	for n, w := range map[string]string{"post_author_id": "none", "post_bin": "none", "thread_help_reply": "none", "post_thread_id_floor": "ok", "report_status_created_at": "ok"} {
		if got := state(n); got != w {
			t.Errorf("迁移以后 %s 应该是 %s，得到 %s", n, w, got)
		}
	}
	if m := missing(); !strings.Contains(m, "post_author_id@posts") || !strings.Contains(m, "post_bin@posts") || !strings.Contains(m, "thread_help_reply@threads") {
		t.Fatalf("留下的：%s", m)
	}

	// 有人正在写的时候建：别人照样能发帖。建到一半断掉，下次接着来。
	tx, err := db.Pool(client).BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck // 后面会回滚
	if _, err := tx.ExecContext(ctx, `LOCK TABLE posts IN ROW EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	stopped := make(chan error, 1)
	started := make(chan string, 10)
	go func() {
		_, err := s.EnsureIndexes(short, func(ix db.Index) { started <- ix.Name })
		stopped <- err
	}()
	<-started
	time.Sleep(200 * time.Millisecond)
	if _, err := s.Reply(ctx, u, th.ID, "建索引时发的", 0); err != nil {
		t.Errorf("建索引时发不了帖：%v", err)
	}
	if err := <-stopped; err == nil {
		t.Fatal("被打断了应该报错")
	}
	for i := 0; ; i++ { // 等数据库那边也停下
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
	broken := 0
	for _, n := range lost {
		if state(n) == "broken" {
			broken++
		}
	}
	if broken != 1 {
		t.Fatalf("应该留下一个不能用的，得到 %d 个", broken)
	}

	// 重新启动：先迁移，再在后台建完。
	if err := db.Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	n, err := s.EnsureIndexes(ctx, func(db.Index) {})
	if err != nil || n < 3 {
		t.Fatalf("建了 %d 个：%v", n, err)
	}
	for _, n := range lost {
		if state(n) != "ok" || def(n) != want[n] {
			t.Errorf("%s 是 %s：\n%s\n应该和新装的站一样：\n%s", n, state(n), def(n), want[n])
		}
	}
	if m := missing(); m != "" {
		t.Errorf("还缺：%s", m)
	}
	if n, err := s.EnsureIndexes(ctx, func(ix db.Index) { t.Errorf("已经有了，不该再建 %s", ix.Name) }); n != 0 || err != nil {
		t.Errorf("再来一次：%d %v", n, err)
	}
}
