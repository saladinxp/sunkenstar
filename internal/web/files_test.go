package web_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/color"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/ent/attachment"
	"sunkenstar/internal/forum"
)

func TestFiles(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin, alice, bob, guest := e.client(false), e.client(false), e.client(false), e.client(false)
	for name, c := range map[string]*http.Client{"站长": admin} {
		e.do(c, "POST", "/register", url.Values{"username": {name}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	}
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-3"}}, nil)
	zip := []byte("PK\x03\x04这里是压缩包")
	put := func(c *http.Client, name string, data []byte) (*http.Response, uploadJSON) {
		t.Helper()
		return e.uploadTo(c, "/files", name, data)
	}

	// 默认没开：没有按钮，传不了。
	_, html := e.do(alice, "GET", "/new", nil, nil)
	if strings.Count(html, "data-upload=") != 1 {
		t.Fatal("没开附件时只该有图片的按钮")
	}
	lacksText(t, "没开附件", html, "data-exts", ">附件<")
	res, out := put(alice, "a.zip", zip)
	expect(t, res, http.StatusNotFound)
	contains(t, "没开附件", out.Error, "本站未开放附件功能")

	e.cfg.FileMaxMB = 2
	_, html = e.do(alice, "GET", "/new", nil, nil)
	if strings.Count(html, "data-upload=") != 2 {
		t.Fatal("开了附件该有两个按钮")
	}
	contains(t, "开了附件", html, `data-exts="zip rar 7z pdf txt docx xlsx pptx epub"`, `data-file-max="2097152"`, `data-max="10485760"`, `data-pick=".zip,.rar,.7z,.pdf,.txt,.docx,.xlsx,.pptx,.epub"`, "每个最大 2 MB", ">附件<")
	// 只开附件不开图片。
	e.cfg.UploadMaxMB = 0
	_, html = e.do(alice, "GET", "/new", nil, nil)
	if strings.Count(html, "data-upload=") != 1 {
		t.Fatal("只开附件时该有一个按钮")
	}
	contains(t, "只开附件", html, "data-exts=", `data-bad="只能上传以下类型的附件`)
	lacksText(t, "只开附件", html, "data-max=", "WebP")
	e.cfg.UploadMaxMB = 10
	// 私信里不能放附件。
	_, html = e.do(alice, "GET", "/messages/bob", nil, nil)
	contains(t, "私信", html, `data-upload="#dm-body"`)
	lacksText(t, "私信", html, "data-exts")

	res, out = put(guest, "a.zip", zip)
	expect(t, res, http.StatusUnauthorized)
	contains(t, "没登录", out.Error, "登录")

	res, out = put(alice, `C:\桌面\我的_[资料] (1).ZIP`, zip)
	expect(t, res, http.StatusOK)
	if !strings.HasPrefix(out.URL, "/files/") || out.Markdown != `[我的\_\[资料\] \(1\).zip · `+strconv.Itoa(len(zip))+` B](`+out.URL+`)` {
		t.Fatalf("上传结果不对：%+v", out)
	}
	file := out

	// 不行的：别的类型、改了名字、空的、太大。
	for what, x := range map[string]struct {
		name   string
		data   []byte
		status int
		want   string
	}{
		"别的类型":  {"run.exe", []byte("MZ"), http.StatusUnsupportedMediaType, "ZIP RAR 7Z"},
		"改了名字":  {"a.pdf", []byte("MZ\x90"), http.StatusUnsupportedMediaType, "不一致"},
		"网页":    {"a.html", []byte("<script>"), http.StatusUnsupportedMediaType, "只能上传"},
		"空的":    {"a.txt", nil, http.StatusBadRequest, "文件内容为空"},
		"太大":    {"a.zip", append([]byte("PK\x03\x04"), make([]byte, 2<<20)...), http.StatusRequestEntityTooLarge, "2 MB"},
		"大得多的多": {"a.zip", append([]byte("PK\x03\x04"), make([]byte, 5<<20)...), http.StatusRequestEntityTooLarge, "2 MB"},
	} {
		c := e.client(false) // 换个人传，免得被限流
		e.do(c, "POST", "/register", url.Values{"username": {"u" + strconv.Itoa(len(x.data)) + x.name[:1] + x.name[2:]}, "email": {fmt.Sprintf("%d%s@example.com", len(x.data), x.name)}, "password": {"password-9"}}, nil)
		if res, _ := e.do(c, "GET", "/new", nil, nil); res.StatusCode != http.StatusOK {
			c = admin
		}
		res, out := put(c, x.name, x.data)
		if res.StatusCode != x.status || !strings.Contains(out.Error, x.want) {
			t.Errorf("%s：%d %q", what, res.StatusCode, out.Error)
		}
	}

	// 还没发出去：自己能下载，别人看不到。
	res, body := e.do(alice, "GET", file.URL, nil, nil)
	expect(t, res, http.StatusOK)
	if body != string(zip) {
		t.Fatalf("下载下来不一样：%q", body)
	}
	h := res.Header
	if h.Get("Content-Type") != "application/octet-stream" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Cache-Control") != "private, no-cache" ||
		h.Get("Content-Disposition") != `attachment; filename="file.zip"; filename*=utf-8''`+url.PathEscape("我的_")+`%5B`+url.PathEscape("资料")+`%5D%20%281%29.zip` {
		t.Fatalf("下载的响应头不对：%v", h)
	}
	res, _ = e.do(bob, "GET", file.URL, nil, nil)
	expect(t, res, http.StatusNotFound)

	// 发出去以后别人也能下载；没登录的先去登录，登录完回到下载。
	boards, _ := e.svc.Boards(ctx)
	res, _ = e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"分享资料"}, "body": {"拿去 " + file.Markdown}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(bob, "GET", location(res), nil, nil)
	contains(t, "帖子里", html, `<a href="`+file.URL+`" rel="nofollow ugc noopener" class="file-link">我的_[资料] (1).zip · `)
	res, body = e.do(bob, "GET", file.URL, nil, nil)
	expect(t, res, http.StatusOK)
	if body != string(zip) {
		t.Fatal("下载下来不一样")
	}
	res, part := e.do(bob, "GET", file.URL, nil, map[string]string{"Range": "bytes=0-1"})
	if res.StatusCode != http.StatusPartialContent || part != "PK" {
		t.Fatalf("断点续传：%d %q", res.StatusCode, part)
	}
	res, _ = e.do(bob, "GET", file.URL, nil, map[string]string{"If-None-Match": h.Get("ETag")})
	expect(t, res, http.StatusNotModified)
	res, _ = e.do(guest, "GET", file.URL, nil, nil)
	goesTo(t, "没登录", res, "/login?why=file&next="+url.QueryEscape(file.URL))
	_, html = e.do(guest, "GET", location(res), nil, nil)
	contains(t, "登录页", html, "登录后即可下载这个附件", `value="`+file.URL+`"`)
	res, _ = e.do(guest, "GET", "/files/00000000000000000000000000", nil, nil)
	expect(t, res, http.StatusNotFound)
	// 知道文件存在哪也不能绕过去：图片的地址不给附件。
	a, err := e.svc.DB().Attachment.Query().Where(attachment.Code(strings.TrimPrefix(file.URL, "/files/"))).Only(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []*http.Client{guest, alice} {
		res, _ = e.do(c, "GET", "/uploads/"+a.Key, nil, nil)
		expect(t, res, http.StatusNotFound)
	}
	_, robots := e.do(guest, "GET", "/robots.txt", nil, nil)
	contains(t, "robots.txt", robots, "Disallow: /files/")

	// 关掉以后：传不了，传过的照样能下载。
	e.cfg.FileMaxMB = 0
	res, _ = put(alice, "b.zip", zip)
	expect(t, res, http.StatusNotFound)
	res, _ = e.do(bob, "GET", file.URL, nil, nil)
	expect(t, res, http.StatusOK)
	e.cfg.FileMaxMB = 2

	// 今天的用完了。
	u, _ := e.svc.UserByName(ctx, "alice")
	for i := 0; ; i++ {
		_, err := e.svc.RecordFile(ctx, u, fmt.Sprintf("2026/12/%032x.zip", i), "x.zip", 1)
		if errors.Is(err, forum.ErrFileQuota) && i > 0 {
			break
		}
		if err != nil || i > forum.FilesPerDay {
			t.Fatalf("第 %d 个：%v", i+1, err)
		}
	}
	res, out = put(alice, "c.zip", zip)
	expect(t, res, http.StatusTooManyRequests)
	contains(t, "用完了", out.Error, "10 个")

	// 图片照样走图片那边；文件不见了是 404，不是报错。
	res, _ = e.upload(bob, "a.png", testPNG(t, 4, 4, color.White))
	expect(t, res, http.StatusOK)
	if err := os.Remove(e.cfg.UploadDir() + "/" + a.Key); err != nil {
		t.Fatal(err)
	}
	res, _ = e.do(bob, "GET", file.URL, nil, nil)
	expect(t, res, http.StatusNotFound)
}

// 连着下载太多会被拦一下。
func TestFileRate(t *testing.T) {
	e := newEnv(t)
	e.cfg.FileMaxMB = 1
	admin := e.client(false)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	res, out := e.uploadTo(admin, "/files", "a.txt", bytes.Repeat([]byte("好"), 10))
	expect(t, res, http.StatusOK)
	for range 40 {
		if res, html := e.do(admin, "GET", out.URL, nil, nil); res.StatusCode == http.StatusTooManyRequests {
			contains(t, "太快了", html, "下载过于频繁")
			return
		}
	}
	t.Fatal("连着下载太多应该被拦一下")
}

// 没人用的附件连文件一起删；刚传过一样内容的先留着，下次再看。
func TestFileCleanup(t *testing.T) {
	e := newEnv(t)
	e.cfg.FileMaxMB = 1
	ctx := context.Background()
	admin := regUser(t, e, "站长")
	zip := []byte("PK\x03\x04一份资料")
	up := func() {
		t.Helper()
		res, _ := e.uploadTo(admin, "/files", "a.zip", zip)
		expect(t, res, http.StatusOK)
	}
	up()
	a := e.svc.DB().Attachment.Query().OnlyX(ctx)
	p := filepath.Join(e.cfg.UploadDir(), filepath.FromSlash(a.Key))
	age := func() {
		t.Helper()
		old := time.Now().Add(-2 * time.Hour)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	clean := func(what string, want int, kept bool) {
		t.Helper()
		n, err := e.web.CleanupFiles(ctx)
		if err != nil || n != want {
			t.Fatalf("%s：删了 %d 个 %v", what, n, err)
		}
		if _, err := os.Stat(p); (err == nil) != kept {
			t.Fatalf("%s：文件还在不在应该是 %v：%v", what, kept, err)
		}
	}
	loose := func() { e.svc.DB().Attachment.Update().SetLooseAt(time.Now().Add(-2 * forum.FileKeep)).ExecX(ctx) }

	clean("刚传的", 0, true)
	loose()
	clean("记录删了，文件是刚写的", 1, true)
	up() // 又传了一次一样的
	age()
	clean("又有人用了", 0, true)
	loose()
	clean("没人用了", 1, false)
	clean("没什么可删的", 0, false)
}
