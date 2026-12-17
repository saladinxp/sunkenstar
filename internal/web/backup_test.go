package web_test

import (
	"bytes"
	"context"
	"image/color"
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
	"sunkenstar/internal/s3/s3test"
)

func TestAdminBackup(t *testing.T) {
	e := newEnv(t)
	hx := map[string]string{"HX-Request": "true"}
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	member := e.client(true)
	e.do(member, "POST", "/register", url.Values{"username": {"路人"}, "email": {"m@example.com"}, "password": {"password-2"}}, nil)

	res, html := e.do(admin, "GET", "/admin/backup", nil, nil)
	expect(t, res, 200)
	for _, want := range []string{`id="backup"`, "立即备份", "还没有备份", "生成迁移令牌", "sunkenstar restore ", "异地备份", "在下面的“备份设置”里填一个对象存储", `id="bak-set"`} {
		if !strings.Contains(html, want) {
			t.Errorf("备份页缺少 %q", want)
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

// TestAdminBackupRemote：设置了对象存储，备份完自动传上去，后台显示远端的情况，失败了能重试。
func TestAdminBackupRemote(t *testing.T) {
	srv := s3test.New()
	defer srv.Close()
	t.Setenv("SUNKENSTAR_BACKUP_S3_ACCESS_KEY_ID", srv.AccessKey)
	t.Setenv("SUNKENSTAR_BACKUP_S3_SECRET_ACCESS_KEY", srv.SecretKey)
	e := newEnvArgs(t, "--backup-s3-bucket", srv.Bucket, "--backup-s3-endpoint", srv.URL, "--backup-s3-keep", "2")
	hx := map[string]string{"HX-Request": "true"}
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	member := e.client(true)
	e.do(member, "POST", "/register", url.Values{"username": {"路人"}, "email": {"m@example.com"}, "password": {"password-2"}}, nil)

	// 第一次打开：远端列表在后台读，区块轮询到读完。
	_, frag := e.do(admin, "GET", "/admin/backup", nil, hx)
	host := strings.TrimPrefix(srv.URL, "http://")
	for _, want := range []string{"异地备份", "每次备份完传一份到", "forum/backups/ @ " + host, "远端保留最近 2 份", "立即上传", "sunkenstar restore remote:latest <span class=\"cmd-flag\">--force</span>"} {
		if !strings.Contains(frag, want) {
			t.Errorf("区块里缺少 %q", want)
		}
	}
	waitFor := func(want string) string {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for {
			_, frag := e.do(admin, "GET", "/admin/backup", nil, hx)
			if strings.Contains(frag, want) && !strings.Contains(frag, `hx-trigger="every 1s"`) {
				return frag
			}
			if time.Now().After(deadline) {
				t.Fatalf("一直没等到 %q：%.1500s", want, frag)
			}
			time.Sleep(30 * time.Millisecond)
		}
	}
	waitFor("远端还没有备份")

	// 普通用户不能点上传。
	res, _ := e.do(member, "POST", "/admin/backup/sync", url.Values{}, hx)
	expect(t, res, http.StatusForbidden)

	// 立即备份：备份完传上去。
	e.do(admin, "POST", "/admin/backup", url.Values{}, hx)
	frag = waitFor("已上传 1 份")
	name := regexp.MustCompile(`sunkenstar-backup-[0-9-]+\.tar\.zst`).FindString(frag)
	if !strings.Contains(frag, "远端有 1 份") || !strings.Contains(frag, `badge-ok`) {
		t.Fatalf("应该显示远端有 1 份，本地那份标上已上传：%.2000s", frag)
	}
	if _, ok := srv.Object("backups/" + name); !ok {
		t.Fatalf("对象存储里没有 %s：%v", name, srv.Keys())
	}

	// 上传失败：显示原因和重试按钮，本地备份照样在。
	srv.SetFail("PUT", http.StatusForbidden)
	time.Sleep(1100 * time.Millisecond) // 备份文件名精确到秒
	e.do(admin, "POST", "/admin/backup", url.Values{}, hx)
	frag = waitFor("上传到对象存储失败")
	for _, want := range []string{"还有 1 份没传", "HTTP 403", "本地的备份不受影响", "立即上传", "备份完成"} {
		if !strings.Contains(frag, want) {
			t.Errorf("失败时区块里缺少 %q：%.2500s", want, frag)
		}
	}
	if !strings.Contains(e.logs.String(), "上传备份到对象存储失败") {
		t.Error("日志里应该记下上传失败")
	}

	// 重试成功。
	srv.SetFail("PUT", 0)
	res, _ = e.do(admin, "POST", "/admin/backup/sync", url.Values{}, hx)
	expect(t, res, 200)
	frag = waitFor("已上传 1 份")
	if strings.Contains(frag, "上传到对象存储失败") || !strings.Contains(frag, "远端有 2 份") {
		t.Fatalf("重试以后应该是两份：%.2000s", frag)
	}
	if !strings.Contains(e.logs.String(), "管理员开始上传备份到对象存储") {
		t.Error("日志里应该记下谁点了上传")
	}
	// 再点一次：没有要传的。
	if strings.Contains(frag, "图片和附件也会传过去") || strings.Contains(frag, "restore remote:images") {
		t.Fatalf("还没有人传过图片，不该提图片：%.2500s", frag)
	}
	e.do(admin, "POST", "/admin/backup/sync", url.Values{}, hx)
	waitFor("备份包都已经在远端")

	// 有人传了图片：说明会传过去，点一次就传上去，图片在远端的 uploads/ 里。
	_, up := e.upload(admin, "a.png", testPNG(t, 40, 30, color.RGBA{200, 80, 40, 255}))
	if !strings.HasPrefix(up.URL, "/uploads/") {
		t.Fatalf("上传图片失败：%+v", up)
	}
	_, frag = e.do(admin, "GET", "/admin/backup", nil, hx)
	for _, want := range []string{"图片和附件也会传过去", "sunkenstar restore remote:images"} {
		if !strings.Contains(frag, want) {
			t.Errorf("区块里缺少 %q：%.3000s", want, frag)
		}
	}
	srv.SetFail("PUT /forum/backups/uploads/", http.StatusForbidden)
	e.do(admin, "POST", "/admin/backup/sync", url.Values{}, hx)
	frag = waitFor("图片和附件没传完，还有 1 个")
	if !strings.Contains(frag, "HTTP 403") || !strings.Contains(frag, "已经传上去的不用重传") {
		t.Errorf("应该说清楚原因：%.3000s", frag)
	}
	_, home := e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "没传完时的概况", home, "图片备份", "上次没传完")
	srv.SetFail("PUT /forum/backups/uploads/", 0)
	e.do(admin, "POST", "/admin/backup/sync", url.Values{}, hx)
	waitFor("图片和附件：1 个都在远端")
	_, home = e.do(admin, "GET", "/admin", nil, nil)
	contains(t, "传好以后的概况", home, "图片备份", "新图片每天传到异地")
	if _, ok := srv.Object("backups" + up.URL); !ok {
		t.Fatalf("对象存储里没有图片 %s：%v", up.URL, srv.Keys())
	}
	e.do(admin, "GET", "/lang/en?next=/", nil, nil)
	_, frag = e.do(admin, "GET", "/admin/backup", nil, hx)
	if !strings.Contains(frag, "Images and files stored there: 1, none missing") {
		t.Errorf("英文的结果不对：%.3000s", frag)
	}
	e.do(admin, "GET", "/lang/zh-CN?next=/", nil, nil)
	e.do(admin, "POST", "/admin/backup/sync", url.Values{}, hx)
	frag = waitFor("核对）。")
	if n := srv.Count("PUT /forum/backups/uploads/"); n != 2 {
		t.Fatalf("传过的图片不该再传，一共发了 %d 次", n)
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

	// 老是拿不对的令牌来试：限流，日志也不再一条条写。对的令牌不受影响。
	limited := false
	for range 40 {
		if res, _ := export("guess"); res.StatusCode == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("一直用不对的令牌应该被限流")
	}
	_, frag = e.do(admin, "POST", "/admin/backup/token", url.Values{}, hx)
	token = regexp.MustCompile(`--token ([A-Za-z0-9_-]{40,})`).FindStringSubmatch(frag)[1]
	if res, _ := export(token); res.StatusCode != 200 {
		t.Fatalf("限流不该拦住对的令牌：%d", res.StatusCode)
	}

	// 作废令牌。
	_, frag = e.do(admin, "POST", "/admin/backup/token", url.Values{}, hx)
	token = regexp.MustCompile(`--token ([A-Za-z0-9_-]{40,})`).FindStringSubmatch(frag)[1]
	e.do(admin, "POST", "/admin/backup/token/cancel", url.Values{}, hx)
	if res, _ := export(token); res.StatusCode != http.StatusUnauthorized && res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("作废以后不能再拉，得到 %d", res.StatusCode)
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
