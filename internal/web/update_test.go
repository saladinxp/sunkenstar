package web_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/config"
	"sunkenstar/internal/update"
)

// newFeed 起一个更新源，发布 v0.2.0。返回清单地址和公钥。
func newFeed(t *testing.T) (feed, pub string) {
	t.Helper()
	feed, pub, publish := newFeeds(t)
	publish("v0.2.0")
	return feed, pub
}

// newFeeds 起一个空的更新源，publish 往上面发一版。
func newFeeds(t *testing.T) (feed, pub string, publish func(version string)) {
	t.Helper()
	pub, priv, err := update.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte("new-binary")
	_ = tw.WriteHeader(&tar.Header{Name: "sunkenstar", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
	_, _ = tw.Write(body)
	_ = tw.Close()
	_ = gz.Close()
	pkg := buf.Bytes()
	sum, bin := sha256.Sum256(pkg), sha256.Sum256(body)
	var mu sync.Mutex
	files := map[string][]byte{"/pkg.tar.gz": pkg}
	publish = func(version string) {
		m, _ := json.Marshal(update.Manifest{
			Product: update.Product, Version: version, Date: time.Now().UTC(), Notes: "- 加了**在线升级**",
			URL:    "https://example.com/releases/" + version,
			Assets: map[string]update.Asset{update.Platform(): {URL: "pkg.tar.gz", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(pkg)), BinSHA256: hex.EncodeToString(bin[:])}},
		})
		sig, err := update.Sign(priv, m)
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		files["/latest.json"], files["/latest.json.sig"] = m, []byte(sig)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		b, ok := files[r.URL.Path]
		mu.Unlock()
		if ok {
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/latest.json", pub, publish
}

func TestAdminUpdate(t *testing.T) {
	feed, pub := newFeed(t)
	exe := filepath.Join(t.TempDir(), "sunkenstar")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	restarted := make(chan string, 1)
	e := newEnvWith(t, func(cfg *config.Config) *update.Updater {
		return update.New(update.Options{
			Feed: feed, PublicKey: pub, Current: "0.1.0", DataDir: cfg.DataDir, Exe: exe,
			Container: func() bool { return false },
			SelfTest:  func(context.Context, string, string) error { return nil },
			OnRestart: func(exe string) { restarted <- exe },
		})
	})
	hx := map[string]string{"HX-Request": "true"}

	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	member := e.client(true)
	e.do(member, "POST", "/register", url.Values{"username": {"路人"}, "email": {"m@example.com"}, "password": {"password-2"}}, nil)

	res, html := e.do(admin, "GET", "/admin/update", nil, nil)
	expect(t, res, 200)
	for _, want := range []string{`id="update"`, "v0.1.0", "尚未检查过更新", "检查更新", `class="nav-admin"`} {
		if !strings.Contains(html, want) {
			t.Errorf("升级页缺少 %q", want)
		}
	}
	if strings.Contains(html, "upd-dot") {
		t.Error("还没检查就不该有新版本小点")
	}

	// 普通用户和跨站请求都不能检查或升级。
	res, _ = e.do(member, "POST", "/admin/update/check", url.Values{}, hx)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(member, "POST", "/admin/update/apply", url.Values{}, hx)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(admin, "POST", "/admin/update/apply", url.Values{}, map[string]string{
		"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site",
	})
	expect(t, res, http.StatusForbidden)

	// 检查更新：HTMX 请求只返回区块。
	res, frag := e.do(admin, "POST", "/admin/update/check", url.Values{}, hx)
	expect(t, res, 200)
	if strings.Contains(frag, "<html") {
		t.Fatal("HTMX 请求应该只返回区块")
	}
	for _, want := range []string{"发现新版本 v0.2.0", "<strong>在线升级</strong>", "升级到 v0.2.0", `hx-confirm=`, "https://example.com/releases/v0.2.0"} {
		if !strings.Contains(frag, want) {
			t.Errorf("检查结果缺少 %q：%.600s", want, frag)
		}
	}
	// 管理员在其他页面也能看到小点，普通用户看不到。
	if _, html := e.do(admin, "GET", "/", nil, nil); !strings.Contains(html, "upd-dot") {
		t.Error("管理员应该看到新版本小点")
	}
	if _, html := e.do(member, "GET", "/", nil, nil); strings.Contains(html, "upd-dot") {
		t.Error("普通用户不该看到新版本小点")
	}

	// 不带 HTMX 的表单提交跳回升级页，那一页是整页。
	noFollow := e.client(false)
	noFollow.Jar = admin.Jar
	res, _ = e.do(noFollow, "POST", "/admin/update/check", url.Values{}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/update" {
		t.Fatalf("普通请求应跳回升级页，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, html := e.do(admin, "GET", "/admin/update", nil, nil); !strings.Contains(html, "<html") || !strings.Contains(html, "发现新版本 v0.2.0") {
		t.Fatal("升级页应该是整页，写着新版本")
	}
	// 后台首页的运行状况里也写着。
	if _, html := e.do(admin, "GET", "/admin", nil, nil); !strings.Contains(html, "v0.1.0 · 发现新版本 v0.2.0") {
		t.Fatal("后台首页应该写着有新版本")
	}

	// 升级：换好程序文件后请求重启，区块进入轮询。
	res, frag = e.do(admin, "POST", "/admin/update/apply", url.Values{}, hx)
	expect(t, res, 200)
	if !strings.Contains(frag, `hx-trigger="every 1s"`) {
		t.Fatalf("点升级后返回的区块应该开始轮询：%.500s", frag)
	}
	select {
	case got := <-restarted:
		if got != exe {
			t.Fatalf("重启的程序是 %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("没有请求重启")
	}
	if b, _ := os.ReadFile(exe); string(b) != "new-binary" {
		t.Fatalf("程序文件没换：%q", b)
	}
	_, frag = e.do(admin, "GET", "/admin/update", nil, hx)
	if !strings.Contains(frag, `hx-trigger="every 1s"`) || !strings.Contains(frag, "正在重启") {
		t.Fatalf("重启前区块应该在轮询并显示正在重启：%.500s", frag)
	}
}

// 页面开着的时候又出了新的：点升级先查一次，同一个大版本的直接装最新的，跨了大版本的先给他看。
func TestAdminUpdateNewer(t *testing.T) {
	feed, pub, publish := newFeeds(t)
	exe := filepath.Join(t.TempDir(), "sunkenstar")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	restarted := make(chan string, 1)
	e := newEnvWith(t, func(cfg *config.Config) *update.Updater {
		return update.New(update.Options{
			Feed: feed, PublicKey: pub, Current: "0.1.0", DataDir: cfg.DataDir, Exe: exe,
			Container: func() bool { return false },
			SelfTest:  func(context.Context, string, string) error { return nil },
			OnRestart: func(exe string) { restarted <- exe },
		})
	})
	hx := map[string]string{"HX-Request": "true"}
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)

	publish("v0.2.0")
	_, frag := e.do(admin, "POST", "/admin/update/check", url.Values{}, hx)
	if !strings.Contains(frag, `name="version" value="v0.2.0"`) {
		t.Fatalf("升级按钮要带上写的是哪个版本：%.1500s", frag)
	}

	// 跨了大版本：不装，写明原因，按钮换成新的那个。
	publish("v1.0.0")
	res, frag := e.do(admin, "POST", "/admin/update/apply", url.Values{"version": {"v0.2.0"}}, hx)
	expect(t, res, 200)
	for _, want := range []string{"刚刚检查到 v1.0.0，暂未安装", "该版本与 v0.2.0 不属于同一个大版本", `name="version" value="v1.0.0"`} {
		if !strings.Contains(frag, want) {
			t.Errorf("跨大版本时缺少 %q：%.1500s", want, frag)
		}
	}
	if strings.Contains(frag, `hx-trigger="every 1s"`) {
		t.Error("没有开始装就不该轮询")
	}
	// 没开脚本的跳回升级页，原因还在；再查一次就没有了。
	noFollow := e.client(false)
	noFollow.Jar = admin.Jar
	res, _ = e.do(noFollow, "POST", "/admin/update/apply", url.Values{"version": {"v0.2.0"}}, nil)
	if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/admin/update?clicked=v0.2.0" {
		t.Fatalf("应跳回升级页，得到 %d %s", res.StatusCode, res.Header.Get("Location"))
	}
	if _, html := e.do(admin, "GET", res.Header.Get("Location"), nil, nil); !strings.Contains(html, "刚刚检查到 v1.0.0，暂未安装") {
		t.Error("跳回来以后没写原因")
	}
	if _, frag := e.do(admin, "POST", "/admin/update/check", url.Values{}, hx); strings.Contains(frag, "暂未安装") {
		t.Error("又查了一次，不用再写")
	}
	// 地址里乱写的不理。
	if _, html := e.do(admin, "GET", "/admin/update?clicked=%3Cb%3Ehi", nil, nil); strings.Contains(html, "暂未安装") {
		t.Error("乱写的版本号不该显示")
	}

	// 点的撤下来了。
	publish("v0.1.0")
	if _, frag := e.do(admin, "POST", "/admin/update/apply", url.Values{"version": {"v1.0.0"}}, hx); !strings.Contains(frag, "v1.0.0 已撤回，未安装") || !strings.Contains(frag, "已经是最新版本") {
		t.Errorf("撤下来的要说：%.1500s", frag)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old-binary" {
		t.Fatalf("前面都不该动程序：%q", b)
	}

	// 同一个大版本：直接装最新的，日志里记的也是装的那个。
	publish("v0.2.0")
	e.do(admin, "POST", "/admin/update/check", url.Values{}, hx)
	publish("v0.2.1")
	_, frag = e.do(admin, "POST", "/admin/update/apply", url.Values{"version": {"v0.2.0"}}, hx)
	if !strings.Contains(frag, "正在升级到 v0.2.1") || !strings.Contains(frag, `hx-trigger="every 1s"`) {
		t.Fatalf("应该在装 v0.2.1：%.800s", frag)
	}
	select {
	case <-restarted:
	case <-time.After(5 * time.Second):
		t.Fatal("没有请求重启")
	}
	if _, html := e.do(admin, "GET", "/admin/log", nil, nil); !strings.Contains(html, "v0.2.1") {
		t.Error("管理日志里要写装的是 v0.2.1")
	}
}

func TestAdminUpdateDisabled(t *testing.T) {
	e := newEnv(t) // 没有传升级器：等于关闭
	c := e.client(true)
	e.do(c, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	_, html := e.do(c, "GET", "/admin/update", nil, nil)
	if !strings.Contains(html, "在线升级已关闭") || strings.Contains(html, "检查更新</button>") {
		t.Fatalf("关闭时应该只显示原因：%.300s", html)
	}
}

// 容器里也能点一下就升：新版本放进数据目录，镜像里的程序不动，从镜像里那份重新启动。
func TestAdminUpdateContainer(t *testing.T) {
	feed, pub := newFeed(t)
	exe := filepath.Join(t.TempDir(), "sunkenstar")
	if err := os.WriteFile(exe, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	restarted := make(chan string, 1)
	mode := update.ModeManual
	var dir string
	start := func() (*env, *http.Client) {
		e := newEnvWith(t, func(cfg *config.Config) *update.Updater {
			dir = cfg.DataDir
			return update.New(update.Options{
				Feed: feed, PublicKey: pub, Current: "0.1.0", DataDir: dir, Exe: exe, Mode: mode,
				Container: func() bool { return true },
				SelfTest:  func(context.Context, string, string) error { return nil },
				OnRestart: func(exe string) { restarted <- exe },
			})
		})
		admin := e.client(true)
		e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
		return e, admin
	}
	hx := map[string]string{"HX-Request": "true"}
	e, admin := start()
	_, frag := e.do(admin, "POST", "/admin/update/check", url.Values{}, hx)
	if !strings.Contains(frag, "升级到 v0.2.0") || !strings.Contains(frag, "新版本存放在数据目录中") || strings.Contains(frag, "docker compose pull") {
		t.Fatalf("应该能直接升：%.1500s", frag)
	}
	res, _ := e.do(admin, "POST", "/admin/update/apply", url.Values{}, hx)
	expect(t, res, 200)
	select {
	case got := <-restarted:
		if got != exe {
			t.Fatalf("应该从镜像里那份重新启动，得到 %s", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("没有请求重启")
	}
	if b, _ := os.ReadFile(exe); string(b) != "old-binary" {
		t.Error("镜像里的程序不能动")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "upgrade", "app", "v0.2.0", "sunkenstar")); string(b) != "new-binary" {
		t.Error("数据目录里没有新版本")
	}

	// 设成只提示的，写明怎么拉新镜像。
	mode = update.ModeNotify
	e, admin = start()
	_, frag = e.do(admin, "POST", "/admin/update/check", url.Values{}, hx)
	if strings.Contains(frag, `action="/admin/update/apply"`) || !strings.Contains(frag, "docker compose pull") {
		t.Fatalf("不能直接升的要说怎么拉新镜像：%.1500s", frag)
	}
}
