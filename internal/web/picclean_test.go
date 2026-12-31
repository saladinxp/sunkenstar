package web_test

import (
	"image/color"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/s3/s3test"
)

// 后台"没用上的图"：默认关；打开就数一遍，页面上有数字；到时候只删没用上的那个文件。
func TestPicCleanPage(t *testing.T) {
	e := newEnv(t)
	admin, bob := e.signup(t, "alice"), e.signup(t, "bob")
	_, used := e.upload(bob, "a.png", testPNG(t, 40, 40, color.RGBA{1, 2, 3, 255}))
	_, lost := e.upload(bob, "b.png", testPNG(t, 40, 40, color.RGBA{200, 2, 3, 255}))
	boards, _ := e.svc.Boards(t.Context())
	res, _ := e.do(bob, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"带图的帖子"}, "body": {"![](" + used.URL + ")"}}, nil)
	expect(t, res, 200)

	res, body := e.do(admin, "GET", "/admin/storage", nil, nil)
	expect(t, res, 200)
	contains(t, "图片和附件页", body, "未使用的图片", "关闭时不清理任何图片", "保留 7 天，以备后续发布", "再保留 30 天，如被使用则恢复", "仅删除始终未被使用的图片")
	notContains(t, "图片和附件页", body, `class="pc-bar"`, `class="pc-aside"`)
	res, _ = e.do(bob, "POST", "/admin/storage/clean", url.Values{"on": {"1"}}, nil)
	expect(t, res, http.StatusForbidden)

	res, body = e.do(admin, "POST", "/admin/storage/clean", url.Values{"on": {"1"}}, nil)
	expect(t, res, 200)
	contains(t, "图片和附件页", body, "已保存并生效。", "上次统计：今天 ", `class="pc-bar"`, `<rect class="pc-used"`, `<rect class="pc-fresh"`, "<b>1<em>张</em></b>", "<b>0<em>张</em></b>")
	notContains(t, "图片和附件页", body, `<rect class="pc-aside"`)
	res, body = e.do(admin, "GET", "/admin/log", nil, nil)
	expect(t, res, 200)
	contains(t, "图片和附件页", body, "自动清理未使用的图片")

	real := e.svc.Now
	pass := func(d time.Duration) {
		t.Helper()
		e.svc.Now = func() time.Time { return real().Add(d) }
		if !e.web.CleanPics(t.Context()) {
			t.Fatal("没跑成")
		}
	}
	file := func(u string) bool {
		_, err := os.Stat(filepath.Join(e.cfg.UploadDir(), filepath.FromSlash(strings.TrimPrefix(u, "/uploads/"))))
		return err == nil
	}
	if pass(8 * 24 * time.Hour); !file(lost.URL) || !file(used.URL) {
		t.Fatal("放一边的图还要打得开")
	}
	if pass(39 * 24 * time.Hour); file(lost.URL) || !file(used.URL) {
		t.Fatalf("到时候只删没用上的那张：没用上的还在 %v，用着的还在 %v", file(lost.URL), file(used.URL))
	}
	e.svc.Now = real
	res, body = e.do(admin, "GET", "/admin/storage", nil, nil)
	expect(t, res, 200)
	contains(t, "图片和附件页", body, "共释放 ")

	res, body = e.do(admin, "POST", "/admin/storage/clean", nil, nil)
	expect(t, res, 200)
	contains(t, "图片和附件页", body, "关闭时不清理任何图片")
}

// 图片存在对象存储：删的是桶里的；密钥不让删时图留着，页面上说一声。
func TestPicCleanS3(t *testing.T) {
	bucket := s3test.New()
	t.Cleanup(bucket.Close)
	public := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(public.Close)
	t.Setenv("SUNKENSTAR_S3_ACCESS_KEY_ID", bucket.AccessKey)
	t.Setenv("SUNKENSTAR_S3_SECRET_ACCESS_KEY", bucket.SecretKey)
	e := newEnvArgs(t, "--upload-storage", "s3", "--s3-endpoint", bucket.URL, "--s3-region", "auto", "--s3-bucket", bucket.Bucket,
		"--s3-public-url", public.URL)
	admin := e.signup(t, "alice")
	_, lost := e.upload(admin, "a.png", testPNG(t, 40, 40, color.RGBA{1, 2, 3, 255}))
	key := strings.TrimPrefix(lost.URL, "/uploads/")
	res, _ := e.do(admin, "POST", "/admin/storage/clean", url.Values{"on": {"1"}}, nil)
	expect(t, res, 200)
	real := e.svc.Now
	pass := func(d time.Duration) bool {
		t.Helper()
		e.svc.Now = func() time.Time { return real().Add(d) }
		if !e.web.CleanPics(t.Context()) {
			t.Fatal("没跑成")
		}
		_, ok := bucket.Object(key)
		return ok
	}
	if !pass(8 * 24 * time.Hour) {
		t.Fatal("放一边的图还要在桶里")
	}
	bucket.SetFail("DELETE", http.StatusForbidden)
	pass(39 * 24 * time.Hour)
	if _, ok := bucket.Object(key); !ok {
		t.Fatal("不让删的图还要在")
	}
	e.svc.Now = real // 不然登录过期了
	res, body := e.do(admin, "GET", "/admin/storage", nil, nil)
	expect(t, res, 200)
	contains(t, "图片和附件页", body, "部分图片未能删除")
	bucket.SetFail("DELETE", 0)
	if pass(40 * 24 * time.Hour) {
		t.Fatal("到时候桶里的要删掉")
	}
}
