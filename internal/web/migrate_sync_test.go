package web_test

import (
	"bytes"
	"context"
	"errors"
	"image/color"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/db"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/web"
)

// syncToken 注册站长、生成迁移令牌，返回站长的浏览器和令牌（从"不停机"那条命令里取）。
func syncToken(t *testing.T, e *env) (*http.Client, string) {
	t.Helper()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	_, frag := e.do(admin, "POST", "/admin/backup/token", url.Values{}, map[string]string{"HX-Request": "true"})
	m := regexp.MustCompile(`sunkenstar sync (http://127\.0\.0\.1:\d+) --token ([A-Za-z0-9_-]{40,})`).FindStringSubmatch(frag)
	if m == nil || m[1] != e.srv.URL {
		t.Fatalf("区块里没有不停机搬家的命令：%.1500s", frag)
	}
	return admin, m[2]
}

// newSide 是新服务器：拉快照恢复到一个新的 SQLite，准备好追变更。
type newSide struct {
	job     *backup.SyncJob
	dsn     string
	uploads string
}

func startSync(t *testing.T, e *env, token string) *newSide {
	t.Helper()
	ctx := context.Background()
	client, err := backup.NewSyncClient(e.srv.URL, "", "sunkenstar-test")
	if err != nil {
		t.Fatal(err)
	}
	info, err := client.Begin(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	n := &newSide{dsn: filepath.Join(dir, "new.db"), uploads: filepath.Join(dir, "uploads")}
	rc, err := client.Export(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = backup.Restore(ctx, "sqlite", n.dsn, rc, backup.RestoreOptions{Uploads: n.uploads})
	rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	wdb, err := db.OpenSQL("sqlite", n.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wdb.Close() })
	ap, err := backup.NewApplier(ctx, wdb, "sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if d := backup.SameSchema(info.Tables, ap.Schema()); d != "" {
		t.Fatalf("同一个版本，两边的表结构应该一样：%s", d)
	}
	cur, err := backup.InitCursor(ctx, wdb, "sqlite", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	n.job = &backup.SyncJob{Client: client, Applier: ap, Cursor: cur, Uploads: n.uploads, Bucket: 16}
	return n
}

func TestSyncMove(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, token := syncToken(t, e)
	res, _ := e.do(admin, "POST", "/new", url.Values{"board": {"1"}, "title": {"搬家前的帖子"}, "body": {"快照里就有"}}, nil)
	expect(t, res, 200)

	// 令牌不对、同步密钥不对都不行。
	c0, _ := backup.NewSyncClient(e.srv.URL, "", "sunkenstar-test")
	var fe *backup.FetchError
	if _, err := c0.Begin(ctx, "guess"); !errors.As(err, &fe) || fe.Code != "token" {
		t.Fatalf("令牌不对：%v", err)
	}
	bad, _ := backup.NewSyncClient(e.srv.URL, "guess", "sunkenstar-test")
	var se *backup.SyncError
	if _, err := bad.Sums(ctx, backup.SumsRequest{Bucket: 16}); !errors.As(err, &se) || se.Status != http.StatusUnauthorized {
		t.Fatalf("同步密钥不对：%v", err)
	}

	n := startSync(t, e, token)
	if _, err := c0.Begin(ctx, token); !errors.As(err, &fe) || fe.Code != "token" {
		t.Fatalf("迁移令牌换成同步密钥以后应该作废：%v", err)
	}
	// 同步密钥拉快照不会作废，可以再拉。
	rc, err := n.job.Client.(*backup.SyncClient).Export(ctx)
	if err != nil {
		t.Fatalf("同步密钥再拉一次快照：%v", err)
	}
	rc.Close()

	// 旧站照常运行：发帖、回帖、传图。
	res, _ = e.do(admin, "POST", "/new", url.Values{"board": {"1"}, "title": {"同步期间的帖子"}, "body": {"跟着过去"}}, nil)
	expect(t, res, 200)
	th := e.db.Thread.Query().Where(thread.Title("同步期间的帖子")).OnlyX(ctx)
	res, _ = e.do(admin, "POST", "/t/"+strconv.Itoa(th.ID)+"/reply", url.Values{"body": {"二楼"}}, nil)
	expect(t, res, 200)
	res, up := e.upload(admin, "a.png", testPNG(t, 40, 30, color.RGBA{200, 80, 40, 255}))
	expect(t, res, 200)

	st, err := n.job.Pull(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Upserts == 0 || st.Behind != 0 {
		t.Fatalf("追变更：%+v", st)
	}
	moved, err := db.Open("sqlite", n.dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer moved.Close()
	if n, _ := moved.Thread.Query().Where(thread.Title("同步期间的帖子")).Count(ctx); n != 1 {
		t.Fatal("新站没有同步期间的帖子")
	}
	if got, _ := moved.Post.Query().Count(ctx); got != e.db.Post.Query().CountX(ctx) {
		t.Fatalf("楼层数 %d，旧站 %d", got, e.db.Post.Query().CountX(ctx))
	}

	// 后台能看到新服务器在同步、落后几条。
	_, frag := e.do(admin, "GET", "/admin/backup", nil, map[string]string{"HX-Request": "true"})
	contains(t, "后台的同步状态", frag, "新服务器正在同步", "落后 0 条变更", `action="/admin/backup/move/stop"`)

	// 切换：冻结、拉完、核对、补图、跳转。
	var steps []string
	err = n.job.Cutover(ctx, "https://new.example.com", time.Minute, func(s backup.CutoverStep) {
		if s.Done {
			steps = append(steps, s.Name)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"freeze", "pull", "verify", "uploads", "finish"}; !slices.Equal(steps, want) {
		t.Fatalf("切换步骤 %v，想要 %v", steps, want)
	}
	key := strings.TrimPrefix(up.URL, "/uploads/")
	if _, err := os.Stat(filepath.Join(n.uploads, filepath.FromSlash(key))); err != nil {
		t.Fatalf("图片没有补过去：%v", err)
	}

	// 新站上大小不对的图（比如写到一半硬盘满了）重新下载，已经好的不再下。
	path := filepath.Join(n.uploads, filepath.FromSlash(key))
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, good[:len(good)/2], 0o644); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{1, 0} {
		if got, _, err := n.job.Client.FetchUploads(ctx, n.uploads); err != nil || got != want {
			t.Fatalf("补了 %d 张，%v，应为 %d 张", got, err, want)
		}
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, good) {
		t.Error("坏了一半的图没有换成好的")
	}

	// 旧站：整站跳转到新地址，路径和查询串不变；读用 301，写用 308；健康检查照常。
	raw := e.client(false)
	res, _ = e.do(raw, "GET", "/t/"+strconv.Itoa(th.ID)+"?page=2", nil, nil)
	expect(t, res, http.StatusMovedPermanently)
	if loc := res.Header.Get("Location"); loc != "https://new.example.com/t/"+strconv.Itoa(th.ID)+"?page=2" {
		t.Fatalf("跳转到 %q", loc)
	}
	res, _ = e.do(raw, "POST", "/login", url.Values{"username": {"站长"}}, nil)
	expect(t, res, http.StatusPermanentRedirect)
	res, _ = e.do(raw, "GET", "/healthz", nil, nil)
	expect(t, res, 200)
	if _, err := e.svc.CreateThread(ctx, e.db.User.Query().FirstX(ctx), 1, "搬走以后", "不能写"); !errors.Is(err, db.ErrFrozen) {
		t.Fatalf("搬走以后旧站的数据库不能再写：%v", err)
	}
	if _, err := n.job.Client.Freeze(ctx, time.Minute); err == nil {
		t.Error("搬走以后不能再冻结")
	}

	// 重启以后照样跳转（状态存在数据目录里）。
	s2, err := web.New(e.cfg, e.svc, slog.New(slog.DiscardHandler), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r2 := httptest.NewRecorder()
	s2.ServeHTTP(r2, httptest.NewRequest("GET", "/", nil))
	if r2.Code != http.StatusMovedPermanently {
		t.Fatalf("重启以后：%d", r2.Code)
	}

	// sync --reset 解除。
	wasMoved, to, existed, err := web.ResetSyncState(e.cfg.DataDir)
	if err != nil || !wasMoved || to != "https://new.example.com" || !existed {
		t.Fatalf("重置：%v %q %v %v", wasMoved, to, existed, err)
	}
	e.svc.Gate().Thaw() // 真的重启是新进程，闸门本来就是开的
	s3, err := web.New(e.cfg, e.svc, slog.New(slog.DiscardHandler), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r3 := httptest.NewRecorder()
	s3.ServeHTTP(r3, httptest.NewRequest("GET", "/", nil))
	if r3.Code != 200 {
		t.Fatalf("重置以后：%d", r3.Code)
	}
}

func TestSyncFreeze(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, token := syncToken(t, e)
	n := startSync(t, e, token)
	hx := map[string]string{"HX-Request": "true"}

	fr, err := n.job.Client.Freeze(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Until(fr.Until); d < 50*time.Second || d > 70*time.Second {
		t.Fatalf("冻结到 %v", fr.Until)
	}
	// 冻结时：能看，页头下面有提示；写操作是 503 的搬家页。
	res, html := e.do(admin, "GET", "/", nil, nil)
	expect(t, res, 200)
	contains(t, "冻结时的首页", html, `class="ban-bar move-bar"`, "论坛正在切换到新服务器")
	res, html = e.do(admin, "POST", "/new", url.Values{"board": {"1"}, "title": {"冻结时发帖"}, "body": {"发不出去"}}, nil)
	expect(t, res, http.StatusServiceUnavailable)
	contains(t, "冻结时发帖", html, "论坛正在搬家")
	if res.Header.Get("Retry-After") == "" {
		t.Error("503 应该带 Retry-After")
	}
	if _, err := e.svc.CreateThread(ctx, e.db.User.Query().FirstX(ctx), 1, "冻结时直接写数据库", "写不进去"); !errors.Is(err, db.ErrFrozen) {
		t.Fatalf("冻结时绕过网页直接写：%v", err)
	}
	// 看的页面照常能打开，包括会顺手记点东西的（通知页记下新勋章看过了、今天的沉星还没挑）。
	for _, p := range []string{"/notifications", "/top", "/wallet", "/u/" + url.PathEscape("站长")} {
		res, _ := e.do(admin, "GET", p, nil, nil)
		expect(t, res, 200)
	}
	// 英文界面也有提示。
	_, html = e.do(admin, "GET", "/", nil, map[string]string{"Accept-Language": "en"})
	contains(t, "英文提示", html, "Switching to a new server")
	// 后台显示正在切换。
	_, frag := e.do(admin, "GET", "/admin/backup", nil, hx)
	contains(t, "后台冻结状态", frag, "写入已经冻结")

	// 重启以后照样冻结。
	s2, err := web.New(e.cfg, e.svc, slog.New(slog.DiscardHandler), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r2 := httptest.NewRecorder()
	s2.ServeHTTP(r2, httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(r2.Body.String(), "move-bar") {
		t.Fatal("重启以后应该还是冻结的")
	}

	// 新站放弃切换：恢复写入。
	if err := n.job.Client.Thaw(ctx); err != nil {
		t.Fatal(err)
	}
	res, html = e.do(admin, "POST", "/new", url.Values{"board": {"1"}, "title": {"恢复以后发帖"}, "body": {"能发"}}, nil)
	expect(t, res, 200)
	if strings.Contains(html, "move-bar") {
		t.Error("恢复以后不该再有搬家提示")
	}
	// 新站接着同步，能拿到恢复以后的帖子。
	if _, err := n.job.Pull(ctx); err != nil {
		t.Fatal(err)
	}

	// 管理员停止同步：冻结解除，同步密钥作废。
	if _, err := n.job.Client.Freeze(ctx, time.Minute); err != nil {
		t.Fatal(err)
	}
	_, frag = e.do(admin, "POST", "/admin/backup/move/stop", url.Values{}, hx)
	if strings.Contains(frag, "新服务器正在同步") || strings.Contains(frag, "写入已经冻结") {
		t.Errorf("停止以后不该再显示同步状态：%.600s", frag)
	}
	res, _ = e.do(admin, "POST", "/new", url.Values{"board": {"1"}, "title": {"停止同步以后"}, "body": {"能发"}}, nil)
	expect(t, res, 200)
	var se *backup.SyncError
	if _, err := n.job.Pull(ctx); !errors.As(err, &se) || se.Status != http.StatusUnauthorized {
		t.Fatalf("停止以后同步密钥应该作废：%v", err)
	}
	if !strings.Contains(e.logs.String(), "管理员停止了同步转移") {
		t.Error("日志里应该记下管理员停止了同步")
	}
}
