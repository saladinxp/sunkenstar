package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"sunkenstar/internal/forum"
)

type uploadJSON struct {
	URL, Markdown, Error string
	Width, Height        int
}

// upload 用 multipart 表单传一个文件，和页面上的脚本一样。
func (e *env) upload(c *http.Client, name string, data []byte) (*http.Response, uploadJSON) {
	e.t.Helper()
	return e.uploadTo(c, "/upload", name, data)
}

func (e *env) uploadTo(c *http.Client, path, name string, data []byte) (*http.Response, uploadJSON) {
	e.t.Helper()
	var body bytes.Buffer
	boundary := "sunkenstar-test"
	fmt.Fprintf(&body, "--%s\r\nContent-Disposition: form-data; name=\"file\"; filename=%q\r\nContent-Type: application/octet-stream\r\n\r\n", boundary, name)
	body.Write(data)
	fmt.Fprintf(&body, "\r\n--%s--\r\n", boundary)
	req, _ := http.NewRequest("POST", e.srv.URL+path, &body)
	req.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var out uploadJSON
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		e.t.Fatalf("上传接口应该总是返回 JSON（状态码 %d）：%v", res.StatusCode, err)
	}
	return res, out
}

func testPNG(t *testing.T, w, h int, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUploadFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	guest := e.client(false)
	pic := testPNG(t, 30, 20, color.RGBA{200, 80, 40, 255})

	// 发帖页上有"图片"按钮（脚本跑起来才显示），没登录的看不到。
	_, html := e.do(alice, "GET", "/new", nil, nil)
	if !strings.Contains(html, `data-upload="#body"`) || !strings.Contains(html, `data-max="10485760"`) {
		t.Fatal("发帖页应该有上传按钮")
	}

	// 没登录：返回 401 和 JSON，不跳转到登录页。
	res, out := e.upload(guest, "a.png", pic)
	expect(t, res, http.StatusUnauthorized)
	if !strings.Contains(out.Error, "登录") {
		t.Fatalf("没登录的提示不对：%+v", out)
	}

	// 正常上传。
	res, out = e.upload(alice, "猫.png", pic)
	expect(t, res, http.StatusOK)
	if !strings.HasPrefix(out.URL, "/uploads/") || out.Markdown != "![]("+out.URL+")" || out.Width != 30 || out.Height != 20 {
		t.Fatalf("上传结果不对：%+v", out)
	}
	key := strings.TrimPrefix(out.URL, "/uploads/")
	if _, err := os.Stat(filepath.Join(e.cfg.UploadDir(), filepath.FromSlash(key))); err != nil {
		t.Fatalf("图片应该存到数据目录：%v", err)
	}
	if n, _ := e.svc.DB().Upload.Query().Count(ctx); n != 1 {
		t.Fatalf("应该有 1 条上传记录，有 %d 条", n)
	}

	// 读图片：类型、长期缓存、ETag。
	res, body := e.do(guest, "GET", out.URL, nil, nil)
	expect(t, res, http.StatusOK)
	if res.Header.Get("Content-Type") != "image/png" || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") || body[:4] != "\x89PNG" {
		t.Fatalf("图片响应不对：%v", res.Header)
	}
	res, _ = e.do(guest, "GET", out.URL, nil, map[string]string{"If-None-Match": res.Header.Get("ETag")})
	expect(t, res, http.StatusNotModified)
	for _, bad := range []string{"/uploads/2026/12/00000000000000000000000000000000.png", "/uploads/..%2f..%2ftest.db", "/uploads/2026/12/x.svg"} {
		res, _ := e.do(guest, "GET", bad, nil, nil)
		expect(t, res, http.StatusNotFound)
	}

	// 发帖：图片包一层原图链接。
	boards, _ := e.svc.Boards(ctx)
	_, html = e.do(alice, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {"晒图"}, "body": {"看：\n" + out.Markdown}}, nil)
	if !strings.Contains(html, `<a href="`+out.URL+`" class="img-link" target="_blank" rel="nofollow ugc noopener"><img src="`+out.URL+`" alt="" loading="lazy"></a>`) {
		t.Fatal("帖子里应该显示图片")
	}

	// 不是图片：改了扩展名也不行。
	res, out = e.upload(alice, "evil.png", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"/>`))
	expect(t, res, http.StatusUnsupportedMediaType)
	if !strings.Contains(out.Error, "JPG") {
		t.Fatalf("不是图片的提示不对：%+v", out)
	}

	// 太大。
	e.cfg.UploadMaxMB = 1
	big := append(append([]byte{}, pic[:8]...), bytes.Repeat([]byte{0}, 1<<20+10)...)
	res, out = e.upload(alice, "big.png", big)
	expect(t, res, http.StatusRequestEntityTooLarge)
	if !strings.Contains(out.Error, "1 MB") {
		t.Fatalf("太大的提示不对：%+v", out)
	}
	e.cfg.UploadMaxMB = 10

	// 一天的数量用完了；管理员不限。
	u, _ := e.svc.UserByName(ctx, "alice")
	for i := 0; ; i++ {
		h := fmt.Sprintf("%032x", i)
		_, err := e.svc.RecordUpload(ctx, u, forum.UploadInfo{Key: "2026/12/" + h + ".png", Hash: h, URL: "/uploads/2026/12/" + h + ".png", Size: 1, Width: 1, Height: 1})
		if errors.Is(err, forum.ErrUploadQuota) && i > 0 {
			break // 前面真传的几张也算，所以记不满 UploadsPerDay 张
		}
		if err != nil || i >= forum.UploadsPerDay {
			t.Fatalf("第 %d 张：%v", i+1, err)
		}
	}
	res, out = e.upload(alice, "more.png", pic)
	expect(t, res, http.StatusTooManyRequests)
	if !strings.Contains(out.Error, "明天") {
		t.Fatalf("数量用完的提示不对：%+v", out)
	}
	res, out = e.upload(admin, "same.png", pic)
	expect(t, res, http.StatusOK)

	// 后台显示图片存在哪。
	_, html = e.do(admin, "GET", "/admin/storage", nil, nil)
	_, bak := e.do(admin, "GET", "/admin/backup", nil, nil)
	if !strings.Contains(html, "图片存储在这台服务器上") || !strings.Contains(bak, `name="uploads"`) {
		t.Fatal("后台应该显示图片存储方式和「包括图片和附件」选项")
	}

	// 关掉上传：接口 404，按钮不见了，已经传的图片照样能看。
	e.cfg.UploadMaxMB = 0
	res, out = e.upload(admin, "x.png", pic)
	expect(t, res, http.StatusNotFound)
	if out.Error == "" {
		t.Fatal("关掉上传时也返回 JSON 提示")
	}
	_, html = e.do(admin, "GET", "/new", nil, nil)
	if strings.Contains(html, "data-upload") {
		t.Fatal("关掉上传以后不该有按钮")
	}
	res, _ = e.do(guest, "GET", "/uploads/"+key, nil, nil)
	expect(t, res, http.StatusOK)
	e.cfg.UploadMaxMB = 10

	// 传得太快：同一个地址 5 秒一张，最多连着 10 张。
	limited := false
	for range 12 {
		if res, _ := e.upload(admin, "fast.png", pic); res.StatusCode == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("连着传太多应该被限流")
	}
}

func TestUploadMuted(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(true)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	bob := e.client(true)
	e.do(bob, "POST", "/register", url.Values{"username": {"bob"}, "email": {"bob@example.com"}, "password": {"password-2"}}, nil)
	a, _ := e.svc.UserByName(ctx, "站长")
	b, _ := e.svc.UserByName(ctx, "bob")
	if _, _, err := e.svc.Restrict(ctx, a, b.ID, forum.RestrictInput{Kind: "mute", Duration: "1d"}); err != nil {
		t.Fatal(err)
	}
	res, out := e.upload(bob, "a.png", testPNG(t, 4, 4, color.White))
	expect(t, res, http.StatusForbidden)
	if out.Error == "" {
		t.Fatal("被禁言时应该有提示")
	}
}

// 传得慢的人不占着处理图片的位置：两个人传到一半停住，别人的图照样马上处理。
func TestUploadSlow(t *testing.T) {
	e := newEnv(t)
	alice := e.client(true)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	pic := testPNG(t, 30, 20, color.RGBA{200, 80, 40, 255})
	head := "--slow\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\n\r\n"
	var ends []*io.PipeWriter
	done := make(chan int, 3)
	for range 3 {
		pr, pw := io.Pipe()
		ends = append(ends, pw)
		req, _ := http.NewRequest("POST", e.srv.URL+"/upload", pr)
		req.Header.Set("Content-Type", "multipart/form-data; boundary=slow")
		go func() {
			res, err := alice.Do(req)
			if err != nil {
				done <- 0
				return
			}
			res.Body.Close()
			done <- res.StatusCode
		}()
		pw.Write([]byte(head)) // 写得进去就是已经在读了
		pw.Write(pic[:len(pic)/2])
	}
	ok := make(chan struct{})
	go func() {
		defer close(ok)
		if res, out := e.upload(alice, "b.png", pic); res.StatusCode != http.StatusOK {
			t.Errorf("别人慢慢传的时候：%d %+v", res.StatusCode, out)
		}
	}()
	select {
	case <-ok:
	case <-time.After(10 * time.Second):
		t.Error("慢慢传的人把别人堵住了")
	}
	for _, pw := range ends {
		pw.Write(pic[len(pic)/2:])
		pw.Write([]byte("\r\n--slow--\r\n"))
		pw.Close()
	}
	for range ends {
		if code := <-done; code != http.StatusOK {
			t.Errorf("慢慢传完的也该成功：%d", code)
		}
	}
	// 收图用的临时文件都没了。
	if left, _ := filepath.Glob(filepath.Join(e.cfg.DataDir, ".image-*")); len(left) != 0 {
		t.Errorf("留下了临时文件：%v", left)
	}
}
