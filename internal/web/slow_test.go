package web_test

import (
	"bytes"
	"fmt"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"sunkenstar/internal/ent/emoji"
	"sunkenstar/internal/forum"
)

// slowPost 模拟网慢的人传文件：服务器的读、写超时都很短，请求体传到一半停一会儿再传完，比两个超时都久。
func slowPost(t *testing.T, h http.Handler, c *http.Client, path, contentType string, body []byte) (*http.Response, string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ReadTimeout, srv.Config.WriteTimeout = 200*time.Millisecond, 300*time.Millisecond
	srv.Start()
	defer srv.Close()
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write(body[:len(body)/2])
		time.Sleep(500 * time.Millisecond)
		_, _ = pw.Write(body[len(body)/2:])
		pw.Close()
	}()
	req, _ := http.NewRequest("POST", srv.URL+path, pr)
	req.Header.Set("Content-Type", contentType)
	req.ContentLength = int64(len(body))
	res, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s：传得慢就断开了：%v", path, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("%s：回话没收完：%v", path, err)
	}
	return res, string(b)
}

// 传图片、批量传表情、传首屏插画、在安装向导里传备份包：传得久的不会被服务器平常的读、写超时掐断。
func TestSlowUploads(t *testing.T) {
	const boundary = "sunkenstar-test"
	ct := "multipart/form-data; boundary=" + boundary
	form := func(field string, n int, data []byte) []byte {
		var b bytes.Buffer
		for i := range n {
			fmt.Fprintf(&b, "--%s\r\nContent-Disposition: form-data; name=%q; filename=\"p%d.png\"\r\nContent-Type: image/png\r\n\r\n", boundary, field, i)
			b.Write(data)
			b.WriteString("\r\n")
		}
		fmt.Fprintf(&b, "--%s--\r\n", boundary)
		return b.Bytes()
	}
	e := newEnv(t)
	admin := regUser(t, e, "站长")
	alice := regUser(t, e, "alice")
	pic := testPNG(t, 64, 48, color.RGBA{200, 80, 40, 255})

	res, html := slowPost(t, e.web, alice, "/upload", ct, form("file", 1, pic))
	expect(t, res, http.StatusOK)
	contains(t, "传图片", html, `"/uploads/`)

	pack, err := e.svc.CreateEmojiPack(t.Context(), mustUser(t, e, "站长"), forum.EmojiPackInput{Name: "猫猫"})
	if err != nil {
		t.Fatal(err)
	}
	res, html = slowPost(t, e.web, admin, "/admin/emoji/packs/"+strconv.Itoa(pack.ID)+"/upload", ct, form("files", 6, pic))
	if res.StatusCode >= 400 {
		t.Fatalf("传表情 %d：%.300s", res.StatusCode, html)
	}
	if n := e.svc.DB().Emoji.Query().Where(emoji.PackID(pack.ID)).CountX(t.Context()); n != 6 {
		t.Errorf("六张表情进来 %d 张：%.300s", n, html)
	}

	res, html = slowPost(t, e.web, admin, "/admin/hero", ct, form("file", 1, pic))
	if res.StatusCode >= 400 || e.svc.DB().Upload.Query().CountX(t.Context()) == 0 {
		t.Fatalf("传插画 %d：%.300s", res.StatusCode, html)
	}

	s := newSetupEnv(t, true)
	order := []string{"code", "mode"}
	mct, body := buildUpload(t, map[string]string{"code": s.setup.Code(), "mode": "file"}, order, bytes.Repeat([]byte("不是备份包"), 5000), "junk.tar.zst")
	raw, _ := io.ReadAll(body)
	res, html = slowPost(t, s.srv.Config.Handler, s.client(false), "/setup", mct, raw)
	if res.StatusCode != http.StatusSeeOther && res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("传备份包 %d：%.300s", res.StatusCode, html)
	}
	if res.StatusCode == http.StatusSeeOther {
		s.waitFailed(s.client(false))
	}
}
