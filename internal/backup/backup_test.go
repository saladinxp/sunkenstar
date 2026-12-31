package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/schema/field"
	"github.com/klauspost/compress/zstd"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/seed"
)

// 设置了 SUNKENSTAR_TEST_PG_DSN 时也测 PostgreSQL。这里的测试只用自己的 schema（backup_test_*，
// 用 search_path 指定），不碰 public：go test ./... 会同时跑 forum 包的测试，它们用的是 public。
func pgDSN(t *testing.T, name string) string {
	t.Helper()
	dsn := os.Getenv("SUNKENSTAR_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("没有设置 SUNKENSTAR_TEST_PG_DSN")
	}
	schema := "backup_test_" + name
	sdb, err := db.OpenSQL("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer sdb.Close()
	if _, err := sdb.Exec(`DROP SCHEMA IF EXISTS ` + schema + ` CASCADE; CREATE SCHEMA ` + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if sdb, err := db.OpenSQL("postgres", dsn); err == nil {
			sdb.Exec(`DROP SCHEMA IF EXISTS ` + schema + ` CASCADE`) //nolint:errcheck // 清理失败不影响结果
			sdb.Close()
		}
	})
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		return u.String()
	}
	return dsn + " search_path=" + schema
}

func sqliteDSN(t *testing.T) string { return filepath.Join(t.TempDir(), "sunkenstar.db") }

func openSvc(t *testing.T, driver, dsn string) *forum.Service {
	t.Helper()
	client, err := db.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	if err := db.Migrate(context.Background(), client); err != nil {
		t.Fatal(err)
	}
	return forum.New(client, driver)
}

// fill 写入演示数据，再加几条容易出问题的：HTML 特殊字符、表情、换行、可为空的列、纳秒时间。
func fill(t *testing.T, svc *forum.Service) {
	t.Helper()
	ctx := context.Background()
	if err := svc.EnsureDefaultBoards(ctx, "zh-CN"); err != nil {
		t.Fatal(err)
	}
	if err := seed.Run(ctx, svc, "zh-CN"); err != nil {
		t.Fatal(err)
	}
	u, err := svc.UserByName(ctx, "阿猫")
	if err != nil || u == nil {
		users, _ := svc.DB().User.Query().All(ctx)
		if len(users) == 0 {
			t.Fatal("演示数据里没有用户")
		}
		u = users[0]
	}
	boards, err := svc.Boards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	th, err := svc.CreateThread(ctx, u, boards[0].ID, `<script>alert("x")</script> & "引号" 🌊`, "第一行\n第二行\t制表\n\n```go\nfmt.Println(\"<b>\")\n```\n\\u0000 不是空字符")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Reply(ctx, u, th.ID, "回复 **二楼** 😀", 1); err != nil {
		t.Fatal(err)
	}
	// 版务：删除楼层、锁定、编辑别人的帖子，让软删除字段和管理日志也进备份。
	mod, err := svc.Register(ctx, "管事的", "mod@example.com", "password123", "")
	if err != nil {
		t.Fatal(err)
	}
	if mod, err = svc.DB().User.UpdateOne(mod).SetRole(user.RoleModerator).Save(ctx); err != nil {
		t.Fatal(err)
	}
	gone, err := svc.Reply(ctx, u, th.ID, "要被删掉的三楼", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.DeletePost(ctx, mod, gone.ID, `广告 <b>&</b> "引号" 🚫`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetLocked(ctx, mod, th.ID, true); err != nil {
		t.Fatal(err)
	}
	// 举报和处罚：举报表、用户身上的处罚字段也要进备份。
	reporter, err := svc.Register(ctx, "举报人", "reporter@example.com", "password123", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.DB().Post.Query().Where(post.ThreadID(th.ID), post.Floor(2)).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Report(ctx, reporter, second.ID, report.ReasonOther, `<i>说明</i> "引号" 🙈`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.Restrict(ctx, mod, reporter.ID, forum.RestrictInput{Kind: user.BanKindMute, Duration: "7d", Reason: "刷屏 <b>&</b>"}); err != nil {
		t.Fatal(err)
	}
	// 纳秒精度的时间：PostgreSQL 只存到微秒，备份统一截到微秒。
	odd := time.Date(2026, 12, 19, 3, 15, 0, 123456789, time.UTC)
	if err := svc.DB().Post.Update().Where(post.ThreadID(th.ID), post.Floor(2)).SetEditedAt(odd).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.CreateSession(ctx, u.ID, "203.0.113.9", "Mozilla/5.0 (测试)"); err != nil {
		t.Fatal(err)
	}
	// 通知：一条读过的、一条没读的，读过的时间也是纳秒精度。
	if _, err := svc.Reply(ctx, reporter, th.ID, "@阿猫 看这里", 0); err == nil {
		t.Fatal("被禁言的人不该能回帖")
	}
	if _, err := svc.SetLocked(ctx, mod, th.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Reply(ctx, mod, th.ID, "@阿猫 解锁了", 2); err != nil {
		t.Fatal(err)
	}
	if err := svc.DB().Notification.Update().Where(notification.UserID(u.ID)).SetReadAt(odd).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateThread(ctx, mod, boards[0].ID, "点名", "@阿猫 @举报人 新的通知"); err != nil {
		t.Fatal(err)
	}
	if n, _ := svc.DB().Notification.Query().Where(notification.ReadAtIsNil()).Count(ctx); n == 0 {
		t.Fatal("应该有没读的通知")
	}
}

type snapshot struct {
	Users     []*ent.User
	Boards    []*ent.Board
	Threads   []*ent.Thread
	Posts     []*ent.Post
	Reactions []*ent.Reaction
	Sessions  []*ent.Session
	ModLogs   []*ent.ModLog
	Reports   []*ent.Report
	Notices   []*ent.Notification
	Changes   int
}

// snap 读出所有数据，时间统一成微秒 UTC，方便两个数据库之间比较。
func snap(t *testing.T, svc *forum.Service) string {
	t.Helper()
	ctx := context.Background()
	c := svc.DB()
	var s snapshot
	var err error
	if s.Users, err = c.User.Query().Order(ent.Asc("id")).All(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Boards, err = c.Board.Query().Order(ent.Asc("id")).All(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Threads, err = c.Thread.Query().Order(ent.Asc("id")).All(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Posts, err = c.Post.Query().Order(ent.Asc("id")).All(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Reactions, err = c.Reaction.Query().Order(ent.Asc("id")).All(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Sessions, err = c.Session.Query().Order(ent.Asc("id")).All(ctx); err != nil {
		t.Fatal(err)
	}
	if s.ModLogs, err = c.ModLog.Query().Order(ent.Asc("id")).All(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Reports, err = c.Report.Query().Order(ent.Asc("id")).All(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Notices, err = c.Notification.Query().Order(ent.Asc("id")).All(ctx); err != nil {
		t.Fatal(err)
	}
	if s.Changes, err = c.ChangeLog.Query().Count(ctx); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	// 密码哈希和令牌哈希被 Ent 标成了敏感字段，不进 JSON，单独比。
	var extra []string
	for _, u := range s.Users {
		extra = append(extra, u.PasswordHash)
	}
	for _, x := range s.Sessions {
		extra = append(extra, x.TokenHash)
	}
	return normTimes(string(b)) + strings.Join(extra, ",")
}

// normTimes 把 JSON 里的时间都换成微秒精度的 UTC 写法。
func normTimes(s string) string {
	var v any
	_ = json.Unmarshal([]byte(s), &v)
	var walk func(any) any
	walk = func(x any) any {
		switch y := x.(type) {
		case map[string]any:
			for k, vv := range y {
				y[k] = walk(vv)
			}
		case []any:
			for i, vv := range y {
				y[i] = walk(vv)
			}
		case string:
			if tm, err := time.Parse(time.RFC3339Nano, y); err == nil {
				return tm.UTC().Truncate(time.Microsecond).Format(timeLayout)
			}
		}
		return x
	}
	b, _ := json.Marshal(walk(v))
	return string(b)
}

func roundTrip(t *testing.T, fromDriver, fromDSN, toDriver, toDSN string) {
	ctx := context.Background()
	src := openSvc(t, fromDriver, fromDSN)
	fill(t, src)
	want := snap(t, src)

	var buf bytes.Buffer
	m, err := Dump(ctx, Source{Driver: fromDriver, DSN: fromDSN, Version: "v0.1.0", TempDir: t.TempDir()}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if m.Driver != fromDriver || m.TotalRows() == 0 {
		t.Fatalf("manifest 不对：%+v", m)
	}

	var progress []string
	got, err := Restore(ctx, toDriver, toDSN, bytes.NewReader(buf.Bytes()), RestoreOptions{
		Progress: func(table string, rows int64) { progress = append(progress, table) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalRows() != m.TotalRows() || len(progress) != len(m.Tables) {
		t.Fatalf("恢复了 %d 行、%d 张表，想要 %d 行、%d 张表", got.TotalRows(), len(progress), m.TotalRows(), len(m.Tables))
	}

	dst := openSvc(t, toDriver, toDSN)
	if have := snap(t, dst); have != want {
		t.Fatalf("恢复后的数据和原来不一样\n原来：%.600s\n现在：%.600s", want, have)
	}

	// 自增 ID 要接着原来的最大值往后发，新发的帖子不能撞上旧 ID；变更日志照常写。
	users, _ := dst.DB().User.Query().All(ctx)
	th, err := dst.CreateThread(ctx, users[0], 1, "恢复以后的新帖子", "能发帖")
	if err != nil {
		t.Fatalf("恢复以后发帖失败：%v", err)
	}
	maxID := 0
	for _, x := range m.Tables {
		if x.Name == "threads" {
			maxID = int(x.Rows)
		}
	}
	if th.ID <= maxID {
		t.Fatalf("新帖子 ID %d 没有排在旧帖子（%d 个）后面", th.ID, maxID)
	}
	if _, err := dst.Register(ctx, "新来的", "new@example.com", "password123", ""); err != nil {
		t.Fatalf("恢复以后注册失败：%v", err)
	}
	// 已有用户的数据库，不加 Force 不让覆盖。
	if _, err := Restore(ctx, toDriver, toDSN, bytes.NewReader(buf.Bytes()), RestoreOptions{}); !errors.Is(err, ErrNotEmpty) {
		t.Fatalf("想要 ErrNotEmpty，得到 %v", err)
	}
	if _, err := Restore(ctx, toDriver, toDSN, bytes.NewReader(buf.Bytes()), RestoreOptions{Force: true}); err != nil {
		t.Fatalf("Force 覆盖失败：%v", err)
	}
	if have := snap(t, dst); have != want {
		t.Fatal("Force 覆盖以后的数据和备份不一样")
	}
}

// 备份的时候有人在不停地发帖：发帖不受影响，备份是开始那一刻的样子，主题、楼层、计数、变更日志都对得上，
// 不会有"主题在、一楼不在"这种半截的数据。所以备份时不用停站。
func dumpWhilePosting(t *testing.T, driver, dsn string) {
	ctx := context.Background()
	src := openSvc(t, driver, dsn)
	fill(t, src)
	u, err := src.UserByName(ctx, "阿猫")
	if err != nil {
		t.Fatal(err)
	}
	count := func(svc *forum.Service) (threads, posts int) {
		t.Helper()
		var err error
		if threads, err = svc.DB().Thread.Query().Count(ctx); err != nil {
			t.Fatal(err)
		}
		if posts, err = svc.DB().Post.Query().Count(ctx); err != nil {
			t.Fatal(err)
		}
		return threads, posts
	}
	t0, p0 := count(src)

	stop, done := make(chan struct{}), make(chan error, 1)
	var made atomic.Int64
	go func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
			th, err := src.CreateThread(ctx, u, 1, fmt.Sprintf("备份时发的第 %d 帖", i), "一楼")
			if err == nil {
				_, err = src.Reply(ctx, u, th.ID, "二楼", 0)
			}
			if err != nil {
				done <- fmt.Errorf("备份时发帖失败：%w", err)
				return
			}
			made.Add(1)
		}
	}()
	waitMade := func(n int64) {
		t.Helper()
		for end := time.Now().Add(20 * time.Second); made.Load() < n; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("20 秒里只发了 %d 帖，想要 %d 帖", made.Load(), n)
			}
		}
	}
	waitMade(3)
	var bufs []*bytes.Buffer
	for range 3 {
		before := made.Load()
		buf := new(bytes.Buffer)
		if _, err := Dump(ctx, Source{Driver: driver, DSN: dsn, Version: "v0.1.0", TempDir: t.TempDir()}, buf); err != nil {
			t.Fatalf("有人在发帖时备份失败：%v", err)
		}
		bufs = append(bufs, buf)
		waitMade(before + 2) // 备份没把发帖卡住
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n, _ := count(src); n != t0+int(made.Load()) {
		t.Fatalf("备份时发的帖子丢了：现在 %d 个主题，原来 %d 个，新发了 %d 个", n, t0, made.Load())
	}

	last := t0
	for i, buf := range bufs {
		toDSN := sqliteDSN(t)
		if _, err := Restore(ctx, "sqlite", toDSN, buf, RestoreOptions{}); err != nil {
			t.Fatalf("第 %d 份恢复不了：%v", i+1, err)
		}
		dst := openSvc(t, "sqlite", toDSN)
		nt, np := count(dst)
		if nt < last {
			t.Fatalf("第 %d 份只有 %d 个主题，比上一份的 %d 个还少", i+1, nt, last)
		}
		last = nt
		// 发主题带着一楼、回帖是二楼：正好卡在两步中间时少一层，别的数目都不对。
		if want := p0 + 2*(nt-t0); np != want && np != want-1 {
			t.Fatalf("第 %d 份：%d 个主题、%d 层楼，对不上（想要 %d 层）", i+1, nt, np, want)
		}
		ths, err := dst.DB().Thread.Query().Where(thread.TitleHasPrefix("备份时发的")).All(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(ths) == 0 {
			t.Fatalf("第 %d 份里应该有开始备份以前发的帖子", i+1)
		}
		for _, th := range ths {
			n, err := dst.DB().Post.Query().Where(post.ThreadID(th.ID)).Count(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if n == 0 || n != th.ReplyCount+1 {
				t.Fatalf("第 %d 份：主题“%s”记着 %d 个回复，实际有 %d 层楼", i+1, th.Title, th.ReplyCount, n)
			}
		}
	}
}

func TestDumpWhilePostingSQLite(t *testing.T)   { dumpWhilePosting(t, "sqlite", sqliteDSN(t)) }
func TestDumpWhilePostingPostgres(t *testing.T) { dumpWhilePosting(t, "postgres", pgDSN(t, "a")) }

func TestSQLiteToSQLite(t *testing.T) {
	roundTrip(t, "sqlite", sqliteDSN(t), "sqlite", sqliteDSN(t))
}

func TestSQLiteToPostgres(t *testing.T) {
	roundTrip(t, "sqlite", sqliteDSN(t), "postgres", pgDSN(t, "a"))
}

func TestPostgresToSQLite(t *testing.T) {
	roundTrip(t, "postgres", pgDSN(t, "a"), "sqlite", sqliteDSN(t))
}

func TestPostgresToPostgres(t *testing.T) {
	roundTrip(t, "postgres", pgDSN(t, "a"), "postgres", pgDSN(t, "b"))
}

// dumpSample 导出一份演示数据，返回备份包的字节。
func dumpSample(t *testing.T) []byte {
	t.Helper()
	dsn := sqliteDSN(t)
	fill(t, openSvc(t, "sqlite", dsn))
	var buf bytes.Buffer
	if _, err := Dump(context.Background(), Source{Driver: "sqlite", DSN: dsn, Version: "v0.1.0"}, &buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type entry struct {
	name string
	data []byte
}

func unpack(t *testing.T, b []byte) []entry {
	t.Helper()
	zr, err := zstd.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	var out []entry
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(tr)
		out = append(out, entry{h.Name, data})
	}
}

func pack(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, _ := zstd.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		if err := writeEntry(tw, e.name, e.data, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	zw.Close()
	return buf.Bytes()
}

// 一行大得恢复时不收的，备份的时候就要说，不能装作备份好了。
func TestDumpHugeRow(t *testing.T) {
	old := maxLine
	maxLine = 8 << 10
	defer func() { maxLine = old }()
	dsn := sqliteDSN(t)
	svc := openSvc(t, "sqlite", dsn)
	fill(t, svc)
	p := svc.DB().Post.Query().FirstX(context.Background())
	svc.DB().Post.UpdateOne(p).SetBodyHTML(strings.Repeat("x", 9<<10)).ExecX(context.Background())
	_, err := Dump(context.Background(), Source{Driver: "sqlite", DSN: dsn, Version: "v0.1.0"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "posts") || !strings.Contains(err.Error(), fmt.Sprintf("ID 是 %d ", p.ID)) {
		t.Fatalf("要说清楚是哪张表哪一行：%v", err)
	}
}

func TestFormat(t *testing.T) {
	old := chunkSize
	chunkSize = 2 << 10 // 2 KB 一段，演示数据里的帖子表会切成好几段
	defer func() { chunkSize = old }()

	b := dumpSample(t)
	es := unpack(t, b)
	if es[0].name != manifestName || es[len(es)-1].name != checksumsName {
		t.Fatalf("第一个文件应该是 manifest.json、最后一个是 checksums.json：%s … %s", es[0].name, es[len(es)-1].name)
	}
	var m Manifest
	if err := json.Unmarshal(es[0].data, &m); err != nil {
		t.Fatal(err)
	}
	if m.Product != Product || m.Format != Format || m.Version != "v0.1.0" || m.Driver != "sqlite" {
		t.Fatalf("manifest 不对：%+v", m)
	}
	// 被引用的表在前：users、boards 在 threads 前面，threads 在 posts 前面。
	pos := map[string]int{}
	for i, x := range m.Tables {
		pos[x.Name] = i
	}
	if !(pos["users"] < pos["threads"] && pos["boards"] < pos["threads"] && pos["threads"] < pos["posts"] && pos["posts"] < pos["reactions"]) {
		t.Fatalf("表的顺序不对：%v", pos)
	}
	posts := 0
	for _, e := range es {
		if strings.HasPrefix(e.name, "data/posts.") {
			posts++
			if !bytes.HasSuffix(e.data, []byte("\n")) {
				t.Fatalf("%s 没有以换行结尾", e.name)
			}
		}
		if strings.Contains(string(e.data), `\u003c`) {
			t.Fatalf("%s 里的 < 被转义了，不方便直接看", e.name)
		}
	}
	if posts < 2 {
		t.Fatalf("帖子表应该被切成好几段，只有 %d 段", posts)
	}
	// 切成好几段也能恢复。
	if _, err := Restore(context.Background(), "sqlite", sqliteDSN(t), bytes.NewReader(b), RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
}

// 恢复失败时数据库保持原样。
func assertUntouched(t *testing.T, dsn string, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("想要包含 %q 的错误，得到 %v", want, err)
	}
	svc := openSvc(t, "sqlite", dsn)
	n, _ := svc.DB().Board.Query().Count(context.Background())
	if n != 1 {
		t.Fatalf("恢复失败以后数据库被改了（版块数 %d，想要 1）", n)
	}
}

func targetWithBoard(t *testing.T) string {
	dsn := sqliteDSN(t)
	svc := openSvc(t, "sqlite", dsn)
	if _, err := svc.CreateBoard(context.Background(), "keep", "留着", "", "ink", 0); err != nil {
		t.Fatal(err)
	}
	return dsn
}

func TestCorrupt(t *testing.T) {
	ctx := context.Background()
	b := dumpSample(t)

	t.Run("改了一条记录", func(t *testing.T) {
		es := unpack(t, b)
		for i, e := range es {
			if strings.HasPrefix(e.name, "data/posts.") {
				es[i].data = bytes.Replace(e.data, []byte("二楼"), []byte("三楼"), 1)
			}
		}
		dsn := targetWithBoard(t)
		_, err := Restore(ctx, "sqlite", dsn, bytes.NewReader(pack(t, es)), RestoreOptions{})
		assertUntouched(t, dsn, err, "校验值对不上")
	})
	t.Run("文件被截断", func(t *testing.T) {
		dsn := targetWithBoard(t)
		_, err := Restore(ctx, "sqlite", dsn, bytes.NewReader(b[:len(b)*2/3]), RestoreOptions{})
		if err == nil {
			t.Fatal("截断的备份包应该恢复失败")
		}
		assertUntouched(t, dsn, err, "")
	})
	t.Run("少了 checksums.json", func(t *testing.T) {
		es := unpack(t, b)
		dsn := targetWithBoard(t)
		_, err := Restore(ctx, "sqlite", dsn, bytes.NewReader(pack(t, es[:len(es)-1])), RestoreOptions{})
		assertUntouched(t, dsn, err, "checksums.json")
	})
	t.Run("不是备份包", func(t *testing.T) {
		_, err := Restore(ctx, "sqlite", sqliteDSN(t), strings.NewReader("hello"), RestoreOptions{})
		if err == nil {
			t.Fatal("应该报错")
		}
	})
}

func TestNewerBackup(t *testing.T) {
	ctx := context.Background()
	b := dumpSample(t)
	edit := func(fn func(m *Manifest)) []byte {
		es := unpack(t, b)
		var m Manifest
		_ = json.Unmarshal(es[0].data, &m)
		fn(&m)
		es[0].data, _ = json.Marshal(m)
		return pack(t, es)
	}
	for name, fn := range map[string]func(m *Manifest){
		"格式更新":  func(m *Manifest) { m.Format = Format + 1; m.Version = "v9.0.0" },
		"多了一列":  func(m *Manifest) { m.Tables[0].Columns = append(m.Tables[0].Columns, "shiny") },
		"多了一张表": func(m *Manifest) { m.Tables = append(m.Tables, Table{Name: "medals", Columns: []string{"id"}}) },
		"不是沉星":  func(m *Manifest) { m.Product = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			dsn := targetWithBoard(t)
			var checked bool
			_, err := Restore(ctx, "sqlite", dsn, bytes.NewReader(edit(fn)), RestoreOptions{Check: func(*Manifest) error { checked = true; return nil }})
			if err == nil || checked {
				t.Fatalf("应该在动数据库之前就报错：%v", err)
			}
			assertUntouched(t, dsn, err, "")
		})
	}
}

// 旧版本的备份里没有新加的列：导入时用默认值。
func TestOlderBackup(t *testing.T) {
	es := unpack(t, dumpSample(t))
	var m Manifest
	_ = json.Unmarshal(es[0].data, &m)
	var cols []string // 去掉两列以后 boards 剩下的列，数据行也只写这些
	for i, x := range m.Tables {
		if x.Name != "boards" {
			continue
		}
		for _, c := range x.Columns {
			if c != "color" && c != "description" {
				cols = append(cols, c)
			}
		}
		m.Tables[i].Columns = cols
	}
	es[0].data, _ = json.Marshal(m)
	var sums checksums
	for i, e := range es {
		if !strings.HasPrefix(e.name, "data/boards.") {
			continue
		}
		var out []byte
		for _, line := range bytes.SplitAfter(e.data, []byte("\n")) {
			if len(line) == 0 {
				continue
			}
			var rec map[string]json.RawMessage
			_ = json.Unmarshal(line, &rec)
			out = append(out, '{')
			first := true
			for _, c := range cols {
				if !first {
					out = append(out, ',')
				}
				first = false
				out = append(out, appendString(nil, c)...)
				out = append(out, ':')
				out = append(out, rec[c]...)
			}
			out = append(out, '}', '\n')
		}
		es[i].data = out
	}
	// 重新算 boards 的校验值。
	_ = json.Unmarshal(es[len(es)-1].data, &sums)
	for i, x := range sums.Tables {
		if x.Name == "boards" {
			h := sha256.New()
			for _, e := range es {
				if strings.HasPrefix(e.name, "data/boards.") {
					h.Write(e.data)
				}
			}
			sums.Tables[i].SHA256 = hex.EncodeToString(h.Sum(nil))
		}
	}
	es[len(es)-1].data, _ = json.Marshal(sums)

	dsn := sqliteDSN(t)
	if _, err := Restore(context.Background(), "sqlite", dsn, bytes.NewReader(pack(t, es)), RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	boards, err := openSvc(t, "sqlite", dsn).Boards(context.Background())
	if err != nil || len(boards) == 0 {
		t.Fatal(err)
	}
	for _, b := range boards {
		if b.Color != "ink" || b.Description != "" {
			t.Fatalf("备份里没有的列应该用默认值，得到 color=%q description=%q", b.Color, b.Description)
		}
	}
}

// 上一个版本的备份里还没有管理日志表：照样能恢复，这张表是空的。
func TestBackupWithoutTable(t *testing.T) {
	es := unpack(t, dumpSample(t))
	var m Manifest
	_ = json.Unmarshal(es[0].data, &m)
	m.Tables = slices.DeleteFunc(m.Tables, func(x Table) bool { return x.Name == "mod_logs" })
	es[0].data, _ = json.Marshal(m)
	var sums checksums
	_ = json.Unmarshal(es[len(es)-1].data, &sums)
	sums.Tables = slices.DeleteFunc(sums.Tables, func(x Table) bool { return x.Name == "mod_logs" })
	es[len(es)-1].data, _ = json.Marshal(sums)
	es = slices.DeleteFunc(es, func(e entry) bool { return strings.HasPrefix(e.name, "data/mod_logs.") })

	dsn := sqliteDSN(t)
	got, err := Restore(context.Background(), "sqlite", dsn, bytes.NewReader(pack(t, es)), RestoreOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.table("mod_logs") != nil {
		t.Fatal("manifest 里不该有 mod_logs")
	}
	c := openSvc(t, "sqlite", dsn).DB()
	if n, _ := c.ModLog.Query().Count(context.Background()); n != 0 {
		t.Fatalf("mod_logs 应该是空的，得到 %d 行", n)
	}
	if n, _ := c.Post.Query().Where(post.DeletedAtNotNil()).Count(context.Background()); n != 1 {
		t.Fatalf("删除标记没有恢复：%d", n)
	}
}

// 数据库里多出来、程序已经不用的列不导出。
func TestExtraColumn(t *testing.T) {
	ctx := context.Background()
	dsn := sqliteDSN(t)
	svc := openSvc(t, "sqlite", dsn)
	fill(t, svc)
	if _, err := svc.DB().ExecContext(ctx, `ALTER TABLE boards ADD COLUMN legacy TEXT DEFAULT 'old'`); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	m, err := Dump(ctx, Source{Driver: "sqlite", DSN: dsn}, &buf)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range m.Tables {
		for _, c := range x.Columns {
			if c == "legacy" {
				t.Fatal("不该导出程序不认识的列")
			}
		}
	}
	if _, err := Restore(ctx, "sqlite", sqliteDSN(t), &buf, RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
}

// 升级前的备份边写边看进度，直接写到给的那个文件，不另外放临时文件。
func TestWriteTo(t *testing.T) {
	ctx := context.Background()
	dsn := sqliteDSN(t)
	fill(t, openSvc(t, "sqlite", dsn))
	path := filepath.Join(t.TempDir(), ".part-x"+Ext)
	if err := WriteTo(ctx, Source{Driver: "sqlite", DSN: dsn, TempDir: t.TempDir()}, path); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := Restore(ctx, "sqlite", sqliteDSN(t), f, RestoreOptions{}); err != nil {
		t.Errorf("恢复不了：%v", err)
	}
	if err := WriteTo(ctx, Source{Driver: "sqlite", DSN: dsn, TempDir: t.TempDir()}, path); err == nil {
		t.Error("文件已存在时应该报错")
	}
}

func TestWriteFile(t *testing.T) {
	ctx := context.Background()
	dsn := sqliteDSN(t)
	fill(t, openSvc(t, "sqlite", dsn))
	dir := filepath.Join(t.TempDir(), "backups")
	path := filepath.Join(dir, "sunkenstar-backup-"+Stamp(time.Now())+Ext)
	if _, err := WriteFile(ctx, Source{Driver: "sqlite", DSN: dsn}, path); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("备份文件权限是 %v，想要 0600", fi.Mode().Perm())
	}
	if _, err := WriteFile(ctx, Source{Driver: "sqlite", DSN: dsn}, path); err == nil {
		t.Error("文件已存在时应该报错")
	}
	// 目录里只剩备份文件：快照和临时文件都删掉了。
	left, _ := os.ReadDir(dir)
	if len(left) != 1 {
		var names []string
		for _, e := range left {
			names = append(names, e.Name())
		}
		t.Fatalf("目录里应该只有一个备份文件：%v", names)
	}
	f, _ := os.Open(path)
	defer f.Close()
	br, err := NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	br.Close()
}

func TestValues(t *testing.T) {
	cases := []struct {
		typ  field.Type
		in   any
		want string
	}{
		{field.TypeBool, int64(1), "true"},
		{field.TypeBool, false, "false"},
		{field.TypeInt, int32(-7), "-7"},
		{field.TypeFloat64, 0.1, "0.1"},
		{field.TypeFloat64, float64(3), "3"},
		{field.TypeTime, "2026-12-19 03:15:00.123456789+08:00", `"2026-12-18T19:15:00.123456Z"`},
		{field.TypeTime, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), `"2026-01-02T03:04:05.000000Z"`},
		{field.TypeTime, "2026-12-19 03:15:00.5 +0000 UTC m=+0.000123", ""},
		{field.TypeString, `<a href="x">&</a>`, `"<a href=\"x\">&</a>"`},
		{field.TypeString, []byte("字节"), `"字节"`},
		{field.TypeString, "空\x00坏\xff", "\"空\uFFFD坏\uFFFD\""},
		{field.TypeBytes, []byte{0, 1, 2}, `"AAEC"`},
		{field.TypeJSON, `{"b": 1.50, "a": [1, 2]}`, `{"a":[1,2],"b":1.50}`},
		{field.TypeString, nil, "null"},
	}
	for _, c := range cases {
		got, err := encodeValue(nil, c.typ, c.in)
		if c.want == "" {
			if err == nil {
				// 能解析就行（带单调时钟读数的写法）
				continue
			}
			t.Errorf("%v %#v：%v", c.typ, c.in, err)
			continue
		}
		if err != nil || string(got) != c.want {
			t.Errorf("%v %#v = %s（%v），想要 %s", c.typ, c.in, got, err, c.want)
			continue
		}
		// 解码回来再编码，写法不变。
		v, err := decodeValue(c.typ, got)
		if err != nil {
			t.Errorf("解码 %s：%v", got, err)
			continue
		}
		again, err := encodeValue(nil, c.typ, v)
		if err != nil || string(again) != c.want {
			t.Errorf("%s 解码再编码变成了 %s（%v）", c.want, again, err)
		}
	}
	if _, err := encodeValue(nil, field.TypeFloat64, math.NaN()); err == nil {
		t.Error("NaN 应该报错")
	}
}

// SQLite 里存着空字符、坏掉的 UTF-8（v0.12.1 和更早的版本什么都收）：备份、恢复到哪种数据库都要过得去，
// 旧版本照原样写着空字符的备份包也一样。
func TestOddText(t *testing.T) {
	ctx := context.Background()
	dsn := sqliteDSN(t)
	svc := openSvc(t, "sqlite", dsn)
	fill(t, svc)
	id := svc.DB().Post.Query().FirstIDX(ctx)
	// 绕过论坛直接写，像旧版本存下来的那样
	if _, err := db.Pool(svc.DB()).ExecContext(ctx, "UPDATE posts SET body = ? WHERE id = ?", "空\x00坏\xff一\\u0000", id); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := Dump(ctx, Source{Driver: "sqlite", DSN: dsn, Version: "v0.12.1"}, &buf); err != nil {
		t.Fatal(err)
	}
	es := unpack(t, buf.Bytes())
	was, now := `"空\u0000坏`+"\uFFFD"+`一\\u0000"`, "\"空\uFFFD坏\uFFFD"+`一\\u0000"`
	sum, sums := sha256.New(), checksums{}
	hit := false
	for i, e := range es {
		if m := dataName.FindStringSubmatch(e.name); m != nil && m[1] == "posts" {
			hit = hit || bytes.Contains(e.data, []byte(now))
			es[i].data = bytes.Replace(e.data, []byte(now), []byte(was), 1)
			sum.Write(es[i].data)
		}
		if e.name == checksumsName {
			if err := json.Unmarshal(e.data, &sums); err != nil {
				t.Fatal(err)
			}
			for j := range sums.Tables {
				if sums.Tables[j].Name == "posts" {
					sums.Tables[j].SHA256 = hex.EncodeToString(sum.Sum(nil))
				}
			}
			es[i].data, _ = json.Marshal(sums)
		}
	}
	if !hit {
		t.Fatal("备份包里没有收拾过的那一层")
	}
	for name, pkg := range map[string][]byte{"新备份": buf.Bytes(), "旧备份": pack(t, es)} {
		for _, driver := range []string{"sqlite", "postgres"} {
			t.Run(name+"/"+driver, func(t *testing.T) {
				to := ""
				if driver == "postgres" {
					to = pgDSN(t, "odd")
				} else {
					to = sqliteDSN(t)
				}
				if _, err := Restore(ctx, driver, to, bytes.NewReader(pkg), RestoreOptions{}); err != nil {
					t.Fatal(err)
				}
				if got := openSvc(t, driver, to).DB().Post.GetX(ctx, id).Body; got != "空\uFFFD坏\uFFFD一\\u0000" {
					t.Errorf("恢复成了 %q", got)
				}
			})
		}
	}
}
