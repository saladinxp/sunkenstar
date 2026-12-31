package web_test

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/backup"
	"sunkenstar/internal/db"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/web"
)

var hxReq = map[string]string{"HX-Request": "true"}

// oldSite 是要搬走的旧站：一个管理员、一条帖子。token 每调用一次生成一个新的迁移令牌。
func oldSite(t *testing.T) (old *env, token func() string) {
	t.Helper()
	old = newEnv(t)
	admin := old.client(true)
	old.do(admin, "POST", "/register", url.Values{"username": {"老站长"}, "email": {"old@example.com"}, "password": {"old-password-1"}}, nil)
	res, _ := old.do(admin, "POST", "/new", url.Values{"board": {"1"}, "title": {"跟着搬家的帖子"}, "body": {"旧站的内容"}}, nil)
	expect(t, res, http.StatusOK)
	return old, func() string {
		_, frag := old.do(admin, "POST", "/admin/backup/token", url.Values{}, hxReq)
		m := regexp.MustCompile(`--token ([A-Za-z0-9_-]{40,})`).FindStringSubmatch(frag)
		if m == nil {
			t.Fatalf("没生成迁移令牌：%.600s", frag)
		}
		return m[1]
	}
}

// waitFailed 轮询进度，等后台恢复失败、页面被叫回表单，返回要跳去的地址。
// 只在知道会失败时用：成功以后的请求要等论坛接手才有回应。
func (e *setupEnv) waitFailed(c *http.Client) string {
	e.t.Helper()
	for range 500 {
		res, _ := e.do(c, "GET", "/setup/progress", nil, hxReq)
		if to := res.Header.Get("HX-Redirect"); to != "" {
			return to
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.t.Fatal("后台恢复一直没结束")
	return ""
}

// movedThreads 数新数据库里那条搬过来的帖子。
func movedThreads(t *testing.T, driver, dsn string) int {
	t.Helper()
	client, err := db.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	n, err := client.Thread.Query().Where(thread.Title("跟着搬家的帖子")).Count(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func contains(t *testing.T, what, body string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(body, w) {
			t.Errorf("%s里没有 %q", what, w)
		}
	}
}

func TestSetupMove(t *testing.T) {
	old, newToken := oldSite(t)
	// 旧站前面挡一道闸：闸打开之前拉取一直停在"正在连接"，好看进度页。
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	target, _ := url.Parse(old.srv.URL)
	rp := httputil.NewSingleHostReverseProxy(target)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-gate
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	t.Cleanup(release) // 先开闸再关服务器，免得测试失败时卡住

	e := newSetupEnv(t, true)
	c := e.client(false)
	c.Timeout = 10 * time.Second

	// 换到"从旧站搬过来"：最后一步是旧站地址和令牌，不建管理员
	res, body := e.do(c, "GET", "/setup?mode=move", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "搬家表单", body, `name="move_url"`, `name="move_token"`, `name="mode" value="move"`, "从旧站迁移", "邮件密码")
	if strings.Contains(body, `name="username"`) || strings.Contains(body, "multipart") {
		t.Error("搬家时不该填管理员，也不用上传文件")
	}

	// 地址检查：别的主机要用 https
	res, body = e.do(c, "POST", "/setup", e.form("mode", "move", "move_url", "http://forum.example.com", "move_token", "x"), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "表单检查", body, "须使用 https://")
	res, body = e.do(c, "POST", "/setup", e.form("mode", "move", "move_url", "https://forum.example.com", "move_token", ""), nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(body, `value="https://forum.example.com"`) {
		t.Error("出错时地址没留在表单里")
	}

	// 令牌不对：后台拉取失败，回到表单说明原因，数据库里什么都没写
	res, _ = e.do(c, "POST", "/setup", e.form("mode", "move", "move_url", old.srv.URL, "move_token", "wrong-token"), nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/setup?mode=move" {
		t.Fatalf("提交以后跳到 %q", loc) // 后台很快失败时，这个地址要直接显示原来的表单
	}
	if to := e.waitFailed(c); to != "/setup?mode=move" {
		t.Fatalf("失败以后跳到 %q", to)
	}
	_, body = e.do(c, "GET", "/setup?mode=move", nil, nil)
	contains(t, "失败以后的表单", body, "旧站提示迁移令牌不正确或已过期", `name="move_url"`, `value="`+old.srv.URL+`"`, `value="星海茶馆"`)
	if strings.Contains(body, "wrong-token") {
		t.Error("令牌不该放回表单")
	}
	if strings.Count(body, "旧站提示迁移令牌不正确或已过期") != 1 {
		t.Error("失败原因说了不止一遍")
	}
	if _, body = e.do(e.client(false), "GET", "/setup?mode=move", nil, nil); strings.Contains(body, "旧站提示迁移令牌不正确或已过期") {
		t.Error("别的浏览器不该看到失败原因")
	}
	if n := movedThreads(t, "sqlite", filepath.Join(e.dir, "sunkenstar.db")); n != 0 {
		t.Fatal("失败了却写进了数据")
	}

	// 交对的令牌：页面换成进度，每秒刷新
	res, _ = e.do(c, "POST", "/setup", e.form("mode", "move", "move_url", front.URL, "move_token", newToken()), nil)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/setup?mode=move" {
		t.Fatalf("开始搬以后跳到 %q", loc)
	}
	host := strings.TrimPrefix(front.URL, "http://")
	res, body = e.do(c, "GET", "/setup", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "进度页", body, "正在从旧站迁移数据", "正在连接 "+host, `hx-get="/setup/progress"`, `hx-trigger="every 1s"`)
	_, body = e.do(c, "GET", "/setup/progress", nil, hxReq)
	contains(t, "进度", body, `id="setup-progress"`, "正在连接 "+host)
	if strings.Contains(body, "<html") {
		t.Error("进度只该返回那一块")
	}
	// 别的浏览器只看到"正在恢复"，看不到旧站地址；这时再交表单是 409
	other := e.client(false)
	_, body = e.do(other, "GET", "/setup?mode=new", nil, nil)
	contains(t, "别人看到的进度页", body, "安装向导正在恢复数据")
	if strings.Contains(body, host) {
		t.Error("别的浏览器不该看到旧站地址")
	}
	res, body = e.do(other, "POST", "/setup", e.form(), nil)
	expect(t, res, http.StatusConflict)
	contains(t, "恢复中再提交", body, "正在恢复数据，请等待完成后再试")

	// 开闸：搬完以后论坛接手
	release()
	cfg, svc := e.boot()
	if n := movedThreads(t, cfg.DBDriver, cfg.DBDSN); n != 1 {
		t.Fatalf("帖子没搬过来：%d", n)
	}
	if u, err := svc.UserByName(context.Background(), "老站长"); err != nil || u.Role != "admin" {
		t.Fatalf("旧站的管理员：%v %v", u, err)
	}
	if cfg.SiteName != "星海茶馆" {
		t.Errorf("站点名称：%q", cfg.SiteName)
	}
	if _, err := os.Stat(filepath.Join(e.dir, web.SetupCodeFile)); !os.IsNotExist(err) {
		t.Error("安装码文件没删")
	}
	if !strings.Contains(e.logs.String(), "数据已从旧站恢复") {
		t.Error("日志里没有记下安装完成")
	}
	// 页面还在轮询进度：论坛让它跳到登录页，用旧站的账号登录
	res, _ = e.do(c, "GET", "/setup/progress", nil, hxReq)
	if to := res.Header.Get("HX-Redirect"); to != "/login?moved=1" {
		t.Fatalf("搬完以后进度跳到 %q", to)
	}
	_, body = e.do(c, "GET", "/login?moved=1", nil, nil)
	contains(t, "登录页", body, "迁移已完成，请使用原来的账号登录。")
	if _, body = e.do(c, "GET", "/login", nil, nil); strings.Contains(body, "迁移已完成") {
		t.Error("平时的登录页不该有搬好了的提示")
	}
	res, _ = e.do(c, "POST", "/login", url.Values{"login": {"老站长"}, "password": {"old-password-1"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if st, _ := svc.Stats(context.Background()); st.Users != 1 {
		t.Errorf("用户数 %d，不该多建管理员", st.Users)
	}
}

// 旧站是 SQLite，新站在安装向导里选 PostgreSQL：搬家顺带换了数据库。
func TestSetupMovePostgres(t *testing.T) {
	fields, name := pgSetupFields(t)
	old, newToken := oldSite(t)
	e := newSetupEnv(t, true)
	c := e.client(false)
	c.Timeout = 30 * time.Second
	res, _ := e.do(c, "POST", "/setup", e.form(append(fields, "mode", "move", "move_url", old.srv.URL, "move_token", newToken())...), nil)
	expect(t, res, http.StatusSeeOther)
	cfg, svc := e.boot()
	if cfg.DBDriver != "postgres" || !strings.Contains(cfg.DBDSN, "/"+name+"?") {
		t.Fatalf("新配置：%q %q", cfg.DBDriver, cfg.DBDSN)
	}
	if n := movedThreads(t, cfg.DBDriver, cfg.DBDSN); n != 1 {
		t.Fatalf("帖子没搬过来：%d", n)
	}
	// 按原 ID 写入以后，自增序列要接着往后发：新帖子不能撞上搬过来的 ID
	u, err := svc.UserByName(context.Background(), "老站长")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateThread(context.Background(), u, 1, "搬家以后的新帖子", "新内容"); err != nil {
		t.Fatalf("搬完发新帖：%v", err)
	}
}

// buildUpload 拼一张上传备份文件的表单。文件放在最后，和浏览器一样按表单里的顺序发。
func buildUpload(t *testing.T, fields map[string]string, order []string, file []byte, fileName string) (string, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, k := range order {
		if err := mw.WriteField(k, fields[k]); err != nil {
			t.Fatal(err)
		}
	}
	fw, err := mw.CreateFormFile("backup", fileName)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(file)
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return mw.FormDataContentType(), &buf
}

func (e *setupEnv) postUpload(c *http.Client, code string, file []byte, fileName string) (*http.Response, string) {
	e.t.Helper()
	f := e.form("mode", "file", "code", code)
	order := []string{"code", "mode", "db", "site_name", "site_desc", "base_url", "lang", "skin", "theme"}
	fields := map[string]string{}
	for _, k := range order {
		fields[k] = f.Get(k)
	}
	ct, body := buildUpload(e.t, fields, order, file, fileName)
	req, _ := http.NewRequest("POST", e.srv.URL+"/setup", body)
	req.Header.Set("Content-Type", ct)
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

func uploadTemps(t *testing.T, dir string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(dir, ".setup-upload-*"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSetupRestoreFile(t *testing.T) {
	old, _ := oldSite(t)
	var pack bytes.Buffer
	if _, err := backup.Dump(context.Background(), backup.Source{Driver: old.cfg.DBDriver, DSN: old.cfg.DBDSN, Version: "test"}, &pack); err != nil {
		t.Fatal(err)
	}

	e := newSetupEnv(t, true)
	c := e.client(false)
	c.Timeout = 10 * time.Second

	res, body := e.do(c, "GET", "/setup?mode=file", nil, nil)
	expect(t, res, http.StatusOK)
	contains(t, "恢复表单", body, `enctype="multipart/form-data"`, `type="file"`, `name="backup"`, `name="mode" value="file"`)
	if strings.Contains(body, `name="username"`) {
		t.Error("从备份恢复时不该填管理员")
	}

	// 安装码不对：不收文件，也不留临时文件
	res, body = e.postUpload(c, "WRONG-CODE-0000", pack.Bytes(), "sunkenstar.tar.zst")
	expect(t, res, http.StatusForbidden)
	contains(t, "安装码不对时", body, "安装码不正确")
	if tmp := uploadTemps(t, e.dir); len(tmp) != 0 {
		t.Fatalf("安装码不对还收了文件：%v", tmp)
	}
	// 没选文件
	res, body = e.postUpload(c, e.setup.Code(), nil, "")
	expect(t, res, http.StatusUnprocessableEntity)
	contains(t, "没选文件时", body, "请选择一个备份文件")
	// 不是备份包：后台恢复失败，回到表单，临时文件删掉
	res, _ = e.postUpload(c, e.setup.Code(), []byte("not a backup"), "junk.tar.zst")
	expect(t, res, http.StatusSeeOther)
	if to := e.waitFailed(c); to != "/setup?mode=file" {
		t.Fatalf("失败以后跳到 %q", to)
	}
	_, body = e.do(c, "GET", "/setup?mode=file", nil, nil)
	contains(t, "失败以后的表单", body, "callout-danger")
	if tmp := uploadTemps(t, e.dir); len(tmp) != 0 {
		t.Fatalf("恢复失败后临时文件没删：%v", tmp)
	}

	// 正确的备份包
	res, _ = e.postUpload(c, e.setup.Code(), pack.Bytes(), "sunkenstar.tar.zst")
	expect(t, res, http.StatusSeeOther)
	cfg, svc := e.boot()
	if n := movedThreads(t, cfg.DBDriver, cfg.DBDSN); n != 1 {
		t.Fatalf("帖子没恢复：%d", n)
	}
	if _, err := svc.UserByName(context.Background(), "老站长"); err != nil {
		t.Fatal(err)
	}
	if tmp := uploadTemps(t, e.dir); len(tmp) != 0 {
		t.Fatalf("恢复完临时文件没删：%v", tmp)
	}
}
