package backup

import (
	"bytes"
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/migrate"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func TestEntityTables(t *testing.T) {
	// 每张表（除了变更日志本身）都要能从变更日志里的类型名找到。
	have := map[string]bool{}
	for _, table := range entityTables {
		if findTable(migrate.Tables, table) == nil {
			t.Errorf("entityTables 里的表 %s 不存在", table)
		}
		have[table] = true
	}
	for _, tb := range migrate.Tables {
		if !have[tb.Name] {
			t.Errorf("表 %s 不在 db.EntityTables 里：加了新的实体要在那里加一行", tb.Name)
		}
	}
	for _, tb := range syncTables(migrate.Tables) {
		if tb.Name == "change_logs" {
			t.Error("变更日志本身不该同步")
		}
	}
}

func TestSyncCursor(t *testing.T) {
	now := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	c := &SyncCursor{After: 3}
	c.Advance(&ChangesHeader{Logs: []int64{5, 7}}, nil, now)
	if c.After != 7 || len(c.Gaps) != 2 || c.Gaps[4].IsZero() || c.Gaps[6].IsZero() {
		t.Fatalf("拿到 5、7 以后：after=%d gaps=%v，想要 7 和 {4,6}", c.After, c.Gaps)
	}
	req := c.Request(100)
	if req.After != 7 || !slices.Equal(req.Gaps, []int64{4, 6}) {
		t.Fatalf("请求 %+v", req)
	}
	// 缺的 4 后来提交了；6 等太久，是回滚了。
	c.Advance(&ChangesHeader{Logs: []int64{4, 8}}, []RowError{{Table: "posts", ID: 9}}, now.Add(time.Second))
	if c.After != 8 || len(c.Gaps) != 1 || c.Gaps[6].IsZero() {
		t.Fatalf("after=%d gaps=%v", c.After, c.Gaps)
	}
	if !slices.Equal(c.Retry["posts"], []int64{9}) || !slices.Equal(c.Request(1).Rows["posts"], []int64{9}) {
		t.Fatalf("没写进去的行要点名再要：%v", c.Retry)
	}
	c.Advance(&ChangesHeader{}, nil, now.Add(staleGap+time.Minute))
	if len(c.Gaps) != 0 || c.Retry != nil {
		t.Fatalf("等太久的不等了：%v，重试 %v", c.Gaps, c.Retry)
	}
	c.Gaps[100] = now
	c.Settle()
	if len(c.Request(1).Gaps) != 0 {
		t.Error("Settle 以后不再缺")
	}
	// 缺的太多时只留最近的。
	c.Advance(&ChangesHeader{Logs: []int64{8 + 3*MaxGaps}}, nil, now)
	if len(c.Gaps) != MaxGaps {
		t.Fatalf("缺 %d 个，最多留 %d 个", len(c.Gaps), MaxGaps)
	}
	if _, ok := c.Gaps[8+3*MaxGaps-1]; !ok {
		t.Error("应该留下最近的")
	}
}

func TestBucketRanges(t *testing.T) {
	got := bucketRanges([]int64{5, 1, 2, 2, 7, 6}, 10)
	want := []idRange{{10, 30}, {50, 80}}
	if !slices.Equal(got, want) {
		t.Fatalf("%v，想要 %v", got, want)
	}
	a := TableSums{Buckets: []Bucket{{I: 0, N: 1, H: "a"}, {I: 1, N: 1, H: "b"}, {I: 3, N: 1, H: "c"}}}
	b := TableSums{Buckets: []Bucket{{I: 0, N: 1, H: "a"}, {I: 1, N: 2, H: "b"}, {I: 2, N: 1, H: "d"}}}
	if d := a.Diff(b); !slices.Equal(d, []int64{1, 2, 3}) {
		t.Fatalf("Diff = %v", d)
	}
}

// 段号来自网络：负的、乘出来会溢出的不收。
func TestCheckRows(t *testing.T) {
	name := syncTables(migrate.Tables)[0].Name
	for _, c := range []struct {
		size, b int64
		ok      bool
	}{
		{16, 0, true}, {16, 5, true}, {16, math.MaxInt64/16 - 1, true},
		{16, -1, false}, {16, math.MaxInt64 / 16, false}, {16, math.MaxInt64, false},
		{1, math.MaxInt64 - 1, true}, {1, math.MaxInt64, false}, {0, 1, false}, {-1, 1, false},
	} {
		err := checkRows(syncTables(migrate.Tables), RowsRequest{Bucket: c.size, Tables: map[string][]int64{name: {c.b}}})
		if (err == nil) != c.ok {
			t.Errorf("每段 %d，段号 %d：%v", c.size, c.b, err)
		}
	}
	if err := checkRows(syncTables(migrate.Tables), RowsRequest{Bucket: 16, Tables: map[string][]int64{"没有": {1}}}); err == nil {
		t.Error("没有的表应该拒绝")
	}
}

// syncPair 是同步测试里的旧站和新站。
type syncPair struct {
	t   *testing.T
	src *forum.Service
	dst *forum.Service
	ss  *SyncSource
	ap  *Applier
	cur *SyncCursor
	now time.Time
}

func newSyncPair(t *testing.T, fromDriver, fromDSN, toDriver, toDSN string) *syncPair {
	t.Helper()
	ctx := context.Background()
	src := openSvc(t, fromDriver, fromDSN)
	fill(t, src)
	var buf bytes.Buffer
	if _, err := Dump(ctx, Source{Driver: fromDriver, DSN: fromDSN, Version: "v0.1.0", TempDir: t.TempDir()}, &buf); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, toDriver, toDSN, &buf, RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	rdb, err := db.OpenReader(fromDriver, fromDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { rdb.Close() })
	wdb, err := db.OpenSQL(toDriver, toDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wdb.Close() })
	p := &syncPair{t: t, src: src, dst: openSvc(t, toDriver, toDSN), ss: NewSyncSource(rdb, fromDriver), now: time.Now()}
	if p.ap, err = NewApplier(ctx, wdb, toDriver); err != nil {
		t.Fatal(err)
	}
	remote, err := p.ss.Schema(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if d := SameSchema(remote, p.ap.Schema()); d != "" {
		t.Fatalf("两边的表结构应该一样：%s", d)
	}
	if p.cur, err = InitCursor(ctx, wdb, toDriver, p.now); err != nil {
		t.Fatal(err)
	}
	if p.cur.After == 0 {
		t.Fatal("恢复以后应该有变更日志")
	}
	return p
}

// pull 一直拉变更直到拉完，limit 故意设得很小，测分几次拉。返回写入和删除的行数。
func (p *syncPair) pull(limit int) (int, int) {
	p.t.Helper()
	ctx := context.Background()
	ups, dels := 0, 0
	for range 1000 {
		var buf bytes.Buffer
		if _, err := p.ss.Changes(ctx, p.cur.Request(limit), &buf); err != nil {
			p.t.Fatal(err)
		}
		res, err := p.ap.ApplyChanges(ctx, &buf)
		if err != nil {
			p.t.Fatal(err)
		}
		ups += res.Upserts
		dels += res.Deletes
		p.cur.Advance(res.Header, res.Failed, p.now)
		if !res.Header.More && len(res.Failed) == 0 {
			if res.Header.Latest != p.cur.After {
				p.t.Fatalf("拉完了 after=%d，旧站最新 %d", p.cur.After, res.Header.Latest)
			}
			return ups, dels
		}
	}
	p.t.Fatal("拉不完")
	return 0, 0
}

// diff 比较两边每段的校验值，返回对不上的表和段。
func (p *syncPair) diff() map[string][]int64 {
	p.t.Helper()
	ctx := context.Background()
	var buf bytes.Buffer
	if err := p.ss.Sums(ctx, SumsRequest{Bucket: 4}, &buf); err != nil {
		p.t.Fatal(err)
	}
	remote, err := ReadSums(&buf)
	if err != nil {
		p.t.Fatal(err)
	}
	local, err := p.ap.Sums(ctx, nil, 4)
	if err != nil {
		p.t.Fatal(err)
	}
	if len(remote) != len(local) {
		p.t.Fatalf("两边的表数不一样：%d 和 %d", len(remote), len(local))
	}
	out := map[string][]int64{}
	for i := range remote {
		if remote[i].Table != local[i].Table {
			p.t.Fatalf("表的顺序不一样：%s 和 %s", remote[i].Table, local[i].Table)
		}
		if d := remote[i].Diff(local[i]); len(d) > 0 {
			out[remote[i].Table] = d
		}
	}
	return out
}

func (p *syncPair) repair(diff map[string][]int64) *ApplyResult {
	p.t.Helper()
	ctx := context.Background()
	req := RowsRequest{Tables: diff, Bucket: 4}
	var buf bytes.Buffer
	if err := p.ss.Rows(ctx, req, &buf); err != nil {
		p.t.Fatal(err)
	}
	res, err := p.ap.ApplyRows(ctx, &buf, req)
	if err != nil {
		p.t.Fatal(err)
	}
	return res
}

func tables(d map[string][]int64) []string {
	var out []string
	for name := range d {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func syncTest(t *testing.T, fromDriver, fromDSN, toDriver, toDSN string) {
	ctx := context.Background()
	p := newSyncPair(t, fromDriver, fromDSN, toDriver, toDSN)
	if d := p.diff(); len(d) != 0 {
		t.Fatalf("刚恢复完两边应该一样，对不上的：%v", d)
	}
	src := p.src
	c := src.DB()
	admin, err := src.UserByName(ctx, "阿猫")
	if err != nil {
		t.Fatal(err)
	}
	boards, err := src.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// 旧站照常运行：发帖、回帖、编辑、表态、注册、删东西。
	th, err := src.CreateThread(ctx, admin, boards[0].ID, "同步期间的新帖子", "正文 <b>&</b> 🌊")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		if _, err := src.Reply(ctx, admin, th.ID, strings.Repeat("回复", i+1), 0); err != nil {
			t.Fatal(err)
		}
	}
	first, err := c.Post.Query().Where(post.ThreadID(th.ID), post.Floor(1)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.EditPost(ctx, admin, first.ID, "改过的标题", "改过的正文"); err != nil {
		t.Fatal(err)
	}
	reactions, err := c.Reaction.Query().Limit(2).All(ctx)
	if err != nil || len(reactions) == 0 {
		t.Fatalf("演示数据里应该有表态：%v", err)
	}
	if err := c.Reaction.DeleteOne(reactions[0]).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	// 用户名换来换去：小 ID 的人改成大 ID 的人刚放掉的名字，一批里先写小 ID 会撞上唯一约束。
	a, err := src.Register(ctx, "甲乙", "jiayi@example.com", "password123", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := src.Register(ctx, "丙丁", "bingding@example.com", "password123", "")
	if err != nil {
		t.Fatal(err)
	}
	// 分区和 API 令牌：建了又删的、改过的都要跟过去。
	sec, err := src.CreateSection(ctx, "同步期间的分区", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Board.UpdateOneID(boards[0].ID).SetSectionID(sec.ID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	gone, err := src.CreateSection(ctx, "马上删掉的分区", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := src.DeleteSection(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	token, _, err := src.CreateAPIToken(ctx, admin, forum.APITokenInput{Name: "助手", Scopes: forum.APIScopes})
	if err != nil {
		t.Fatal(err)
	}
	ups, _ := p.pull(1000)
	if ups == 0 {
		t.Fatal("应该写进去一些行")
	}
	if err := c.User.UpdateOne(b).SetUsername("戊己").SetUsernameKey("戊己").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.User.UpdateOne(a).SetUsername("丙丁").SetUsernameKey("丙丁").Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Reply(ctx, admin, th.ID, "最后一条", 0); err != nil {
		t.Fatal(err)
	}
	ups, dels := p.pull(3)
	if ups == 0 || dels != 0 {
		t.Fatalf("写入 %d、删除 %d", ups, dels)
	}
	if got := p.dst.DB().User.Query().Where(user.ID(a.ID)).OnlyX(ctx).Username; got != "丙丁" {
		t.Fatalf("改名没跟过去：%q", got)
	}

	// 变更日志跟不到的：会话、通知不记日志，绕过 Ent 直接改的也不记。逐段核对能找出来，整段重拉。
	sdb, err := db.OpenSQL(fromDriver, fromDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer sdb.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if p.ss.Dialect == "postgres" {
			q = strings.ReplaceAll(q, "?", "$1")
		}
		if _, err := sdb.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE "posts" SET "body" = 'SQL 直接改的' WHERE "id" = ?`, first.ID)
	exec(`DELETE FROM "reactions" WHERE "id" = ?`, reactions[1].ID)
	if _, _, err := src.CreateSession(ctx, admin.ID, "203.0.113.1", "test"); err != nil {
		t.Fatal(err)
	}
	if ups, dels := p.pull(100); ups != 0 || dels != 0 {
		t.Fatalf("没有记日志的改动，拉变更应该拉不到：写入 %d、删除 %d", ups, dels)
	}
	// 通知那一项是上面同步期间阿猫发的新帖子：演示数据里有人关注了阿猫，粉丝收到"发了新主题"。
	d := p.diff()
	if got := tables(d); !slices.Equal(got, []string{"notifications", "posts", "reactions", "sessions"}) {
		t.Fatalf("对不上的表 %v，想要 notifications、posts、reactions、sessions", got)
	}
	res := p.repair(d)
	if len(res.Failed) != 0 || res.Deletes != 1 {
		t.Fatalf("修复：%+v", res)
	}
	if d := p.diff(); len(d) != 0 {
		t.Fatalf("修复以后还有对不上的：%v", d)
	}
	if got := p.dst.DB().Post.GetX(ctx, first.ID).Body; got != "SQL 直接改的" {
		t.Fatalf("修复以后正文 %q", got)
	}

	// 新站这边多出来的行（比如有人在新站上发了帖）也能靠整段重拉删掉。
	extra := p.dst.DB().Post.Query().Order(ent.Desc(post.FieldID)).FirstX(ctx)
	exec2 := func(q string) {
		if _, err := p.ap.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec2(`UPDATE "posts" SET "body" = '新站上乱改的' WHERE "id" = ` + strconv.Itoa(extra.ID))
	if d := p.diff(); !slices.Equal(tables(d), []string{"posts"}) {
		t.Fatalf("新站改了一行：%v", d)
	}
	p.repair(p.diff())
	if d := p.diff(); len(d) != 0 {
		t.Fatalf("修复以后还有对不上的：%v", d)
	}

	// 序列要接着最大的 ID 往后发。
	if err := p.ap.ResetSequences(ctx); err != nil {
		t.Fatal(err)
	}
	if secs, err := p.dst.Sections(ctx); err != nil || len(secs) != 1 || p.dst.DB().Board.GetX(ctx, boards[0].ID).SectionID != secs[0].ID {
		t.Fatalf("新站的分区：%v %v", secs, err)
	}
	if x, err := p.dst.APITokenOf(ctx, token); err != nil || x == nil {
		t.Fatalf("搬过来以后令牌不能用了：%v", err)
	}
	nt, err := p.dst.CreateThread(ctx, p.dst.DB().User.GetX(ctx, admin.ID), boards[0].ID, "新站的第一个帖子", "切换以后")
	if err != nil {
		t.Fatalf("同步完在新站发帖：%v", err)
	}
	if nt.ID <= th.ID {
		t.Fatalf("新帖子 ID %d 没排在同步过来的 %d 后面", nt.ID, th.ID)
	}
}

func TestSyncSQLiteToSQLite(t *testing.T) {
	syncTest(t, "sqlite", sqliteDSN(t), "sqlite", sqliteDSN(t))
}

func TestSyncSQLiteToPostgres(t *testing.T) {
	syncTest(t, "sqlite", sqliteDSN(t), "postgres", pgDSN(t, "sync_a"))
}

func TestSyncPostgresToSQLite(t *testing.T) {
	syncTest(t, "postgres", pgDSN(t, "sync_b"), "sqlite", sqliteDSN(t))
}

// 旧站有人正在写（SQLite 的写锁被拿着）时，同步读数据不能被挡住，也不能挡住它。
func TestSyncReadDoesNotBlock(t *testing.T) {
	ctx := context.Background()
	dsn := sqliteDSN(t)
	src := openSvc(t, "sqlite", dsn)
	fill(t, src)
	tx, err := src.DB().Tx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck // 测试
	if _, err := tx.Board.Create().SetSlug("x").SetName("x").Save(ctx); err != nil {
		t.Fatal(err)
	}
	rdb, err := db.OpenReader("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	ss := NewSyncSource(rdb, "sqlite")
	short, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var buf bytes.Buffer
	if err := ss.Sums(short, SumsRequest{Bucket: DefaultBucket}, &buf); err != nil {
		t.Fatalf("有人在写时读不了：%v", err)
	}
	if _, err := ss.Changes(short, ChangesRequest{}, &buf); err != nil {
		t.Fatalf("有人在写时读不了变更：%v", err)
	}
	if _, err := rdb.ExecContext(ctx, `DELETE FROM "boards"`); err == nil {
		t.Error("读的连接不该能写")
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("读完以后写的那边提交不了：%v", err)
	}
}
