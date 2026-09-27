package web_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/db"
	"sunkenstar/internal/ent/thread"
)

func TestAdminBackup(t *testing.T) {
	e := newEnv(t)
	hx := map[string]string{"HX-Request": "true"}
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	member := e.client(true)
	e.do(member, "POST", "/register", url.Values{"username": {"路人"}, "email": {"m@example.com"}, "password": {"password-2"}}, nil)

	res, html := e.do(admin, "GET", "/admin", nil, nil)
	expect(t, res, 200)
	for _, want := range []string{`id="backup"`, "立即备份", "还没有备份", "生成迁移令牌", "sunkenstar restore "} {
		if !strings.Contains(html, want) {
			t.Errorf("管理页缺少 %q", want)
		}
	}

	// 普通用户、没登录的、跨站请求都不能动备份。
	for _, path := range []string{"/admin/backup", "/admin/backup/token"} {
		res, _ = e.do(member, "POST", path, url.Values{}, hx)
		expect(t, res, http.StatusForbidden)
	}
	res, _ = e.do(admin, "POST", "/admin/backup", url.Values{}, map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"})
	expect(t, res, http.StatusForbidden)

	// 立即备份：区块开始轮询，备份完成后出现在列表里。
	res, frag := e.do(admin, "POST", "/admin/backup", url.Values{}, hx)
	expect(t, res, 200)
	if strings.Contains(frag, "<html") {
		t.Fatal("HTMX 请求应该只返回区块")
	}
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(frag, "备份完成") {
		if time.Now().After(deadline) {
			t.Fatalf("备份一直没完成：%.600s", frag)
		}
		time.Sleep(50 * time.Millisecond)
		_, frag = e.do(admin, "GET", "/admin/backup", nil, hx)
	}
	if strings.Contains(frag, `hx-trigger="every 1s"`) {
		t.Fatal("备份完成以后不该再轮询")
	}
	name := regexp.MustCompile(`sunkenstar-backup-[0-9-]+\.tar\.zst`).FindString(frag)
	if name == "" {
		t.Fatalf("列表里没有备份文件：%.600s", frag)
	}

	// 下载：只有管理员能下，下下来是完整的备份包。
	res, _ = e.do(member, "GET", "/admin/backups/"+name, nil, nil)
	expect(t, res, http.StatusForbidden)
	res, body := e.do(admin, "GET", "/admin/backups/"+name, nil, nil)
	expect(t, res, 200)
	if cd := res.Header.Get("Content-Disposition"); !strings.Contains(cd, "attachment") || !strings.Contains(cd, name) {
		t.Fatalf("Content-Disposition 不对：%q", cd)
	}
	br, err := backup.NewReader(strings.NewReader(body))
	if err != nil {
		t.Fatalf("下载的不是备份包：%v", err)
	}
	br.Close()
	for _, bad := range []string{"..%2Ftest.db", "test.db", "nope.tar.zst"} {
		res, _ = e.do(admin, "GET", "/admin/backups/"+bad, nil, nil)
		expect(t, res, http.StatusNotFound)
	}

	// 删除。
	res, _ = e.do(member, "POST", "/admin/backups/"+name+"/delete", url.Values{}, hx)
	expect(t, res, http.StatusForbidden)
	res, frag = e.do(admin, "POST", "/admin/backups/"+name+"/delete", url.Values{}, hx)
	expect(t, res, 200)
	if strings.Contains(frag, "/admin/backups/"+name) || strings.Contains(frag, "备份完成") {
		t.Fatal("删掉的备份还在列表里")
	}
	if _, err := os.Stat(filepath.Join(e.cfg.BackupDir(), name)); !os.IsNotExist(err) {
		t.Fatal("备份文件没删掉")
	}
}

func TestMigrate(t *testing.T) {
	e := newEnv(t)
	hx := map[string]string{"HX-Request": "true"}
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	res, _ := e.do(admin, "POST", "/new", url.Values{"board": {"1"}, "title": {"搬家测试"}, "body": {"这条帖子要跟着搬过去"}}, nil)
	expect(t, res, 200)

	export := func(token string) (*http.Response, []byte) {
		req, _ := http.NewRequest("GET", e.srv.URL+"/migrate/export", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, b
	}
	if res, _ := export(""); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("没有令牌应该是 401，得到 %d", res.StatusCode)
	}
	if res, _ := export("guess"); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("没生成令牌时应该是 401，得到 %d", res.StatusCode)
	}

	// 生成令牌：命令里带着站点地址和令牌，令牌只显示这一次。
	res, frag := e.do(admin, "POST", "/admin/backup/token", url.Values{}, hx)
	expect(t, res, 200)
	m := regexp.MustCompile(`sunkenstar restore (http://127\.0\.0\.1:\d+) --token ([A-Za-z0-9_-]{40,})`).FindStringSubmatch(frag)
	if m == nil || m[1] != e.srv.URL {
		t.Fatalf("区块里没有迁移命令：%.800s", frag)
	}
	token := m[2]
	// 安装向导里要填的两项单独列出来
	if !strings.Contains(frag, "在新服务器的安装向导里填") || !strings.Contains(frag, "<dd><code>"+e.srv.URL+"</code></dd>") || !strings.Contains(frag, "<dd><code>"+token+"</code></dd>") {
		t.Errorf("没有列出安装向导要填的地址和令牌：%.1200s", frag)
	}
	if !strings.Contains(frag, "docker compose run --rm sunkenstar restore") {
		t.Error("缺少 Docker 的命令")
	}
	_, frag = e.do(admin, "GET", "/admin/backup", nil, hx)
	if strings.Contains(frag, token) {
		t.Fatal("令牌只该在生成时显示一次")
	}
	if !strings.Contains(frag, "有一个迁移令牌") {
		t.Fatal("应该提示有一个有效的令牌")
	}

	res, body := export(token)
	if res.StatusCode != 200 {
		t.Fatalf("拉取失败：%d %s", res.StatusCode, body)
	}
	dsn := filepath.Join(t.TempDir(), "new.db")
	man, err := backup.Restore(context.Background(), "sqlite", dsn, bytes.NewReader(body), backup.RestoreOptions{})
	if err != nil {
		t.Fatalf("拉到的数据恢复失败：%v", err)
	}
	if man.TotalRows() == 0 {
		t.Fatal("拉到的数据是空的")
	}
	moved, err := db.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer moved.Close()
	if n, _ := moved.Thread.Query().Where(thread.Title("搬家测试")).Count(context.Background()); n != 1 {
		t.Fatal("新数据库里没有那条帖子")
	}
	if res, _ := export(token); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("完整拉取一次以后令牌应该作废，得到 %d", res.StatusCode)
	}

	// 作废令牌。
	_, frag = e.do(admin, "POST", "/admin/backup/token", url.Values{}, hx)
	token = regexp.MustCompile(`--token ([A-Za-z0-9_-]{40,})`).FindStringSubmatch(frag)[1]
	e.do(admin, "POST", "/admin/backup/token/cancel", url.Values{}, hx)
	if res, _ := export(token); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("作废以后应该是 401，得到 %d", res.StatusCode)
	}
}

// 不是 HTTPS 的站不能用令牌迁移（令牌会被明文传输）。
func TestMigrateNeedsHTTPS(t *testing.T) {
	e := newEnv(t)
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	// 换掉 Host，装作从 http://forum.example.com 访问。Cookie 手动带上（Cookie 罐按 Host 挑 Cookie）。
	u, _ := url.Parse(e.srv.URL)
	req, _ := http.NewRequest("POST", e.srv.URL+"/admin/backup/token", strings.NewReader(""))
	req.Header.Set("HX-Request", "true")
	for _, c := range admin.Jar.Cookies(u) {
		req.AddCookie(c)
	}
	req.Host = "forum.example.com"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	frag := string(b)
	if strings.Contains(frag, "--token") || !strings.Contains(frag, "没有用 HTTPS") {
		t.Fatalf("HTTP 站点不该生成令牌：%d %.600s", res.StatusCode, frag)
	}
}
