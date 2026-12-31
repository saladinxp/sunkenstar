package web_test

import (
	"context"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/s3/s3test"
)

// postThread 发一个主题，返回编号。
func (e *env) postThread(c *http.Client, title, body string) int {
	e.t.Helper()
	boards, _ := e.svc.Boards(context.Background())
	res, _ := e.do(c, "POST", "/new", url.Values{"board": {strconv.Itoa(boards[0].ID)}, "title": {title}, "body": {body}}, nil)
	expect(e.t, res, http.StatusSeeOther)
	id, err := strconv.Atoi(strings.TrimPrefix(res.Header.Get("Location"), "/t/"))
	if err != nil {
		e.t.Fatalf("%s 没发出去：%s", title, res.Header.Get("Location"))
	}
	return id
}

func thumbMade(th *ent.Thread) bool { return th.ImageThumb != "" }
func thumbGone(th *ent.Thread) bool { return th.ImageTodo == forum.ImageDone }

// 发了带图的帖子：后台裁一张缩略图，纳米风格的卡片上亮出来，别的风格不放。
func TestImageThumbs(t *testing.T) {
	e := newEnvArgs(t, "--base-url", "http://forum.test")
	ctx := context.Background()
	alice := regUser(t, e, "alice")
	pic := func(w, h int, c color.Color) string {
		t.Helper()
		res, up := e.upload(alice, "a.png", testPNG(t, w, h, c))
		expect(t, res, 200)
		return up.URL
	}
	red, blue := pic(1200, 900, color.RGBA{220, 30, 30, 255}), pic(300, 900, color.RGBA{30, 30, 220, 255})

	id := e.postThread(alice, "三张图", "![]("+red+")\n\n![]("+blue+")\n\n![](https://x.example/a.jpg)")
	th := waitThread(t, e, id, thumbMade)
	if !strings.HasPrefix(th.ImageThumb, "/uploads/") || th.ImageThumb == red || th.ImageCount != 3 {
		t.Fatalf("缩略图 %q，一共 %d 张", th.ImageThumb, th.ImageCount)
	}
	_, body := e.do(alice, "GET", th.ImageThumb, nil, nil)
	if m, err := jpeg.DecodeConfig(strings.NewReader(body)); err != nil || m.Width != 480 || m.Height != 270 {
		t.Fatalf("缩略图：%v %+v", err, m)
	}
	list := func(skin string) string {
		t.Helper()
		e.do(alice, "GET", "/skin/"+skin+"?next=/", nil, nil)
		res, html := e.do(alice, "GET", "/", nil, nil)
		expect(t, res, 200)
		return html
	}
	html := list("nano")
	contains(t, "纳米", html, `<a class="v-thumb" href="/t/`+strconv.Itoa(id)+`" tabindex="-1" aria-hidden="true"><img src="`+th.ImageThumb+`" alt="" loading="lazy" decoding="async"> <span class="v-dur v-dur-pics">`)
	for _, skin := range []string{"muse", "tide", "clean"} {
		lacksText(t, skin, list(skin), "v-thumb")
	}

	// 换成另一张：旧的清掉，重新做；只有一张图时不写张数。
	posts, _ := e.svc.Posts(ctx, th, 1)
	res, _ := e.do(alice, "POST", "/p/"+strconv.Itoa(posts[0].ID)+"/edit", url.Values{"title": {"一张图"}, "body": {"![](" + blue + ")"}}, nil)
	expect(t, res, http.StatusSeeOther)
	old := th.ImageThumb
	th = waitThread(t, e, id, func(th *ent.Thread) bool { return th.ImageThumb != "" && th.ImageThumb != old })
	_, body = e.do(alice, "GET", th.ImageThumb, nil, nil)
	if m, err := jpeg.DecodeConfig(strings.NewReader(body)); err != nil || m.Width != 300 || m.Height != 169 && m.Height != 168 {
		t.Fatalf("窄图的缩略图：%v %+v", err, m)
	}
	html = list("nano")
	contains(t, "换图以后", html, th.ImageThumb)
	lacksText(t, "只有一张", html, "v-dur-pics")

	// 从浏览器里复制的地址带域名，也认得；剧透里的、太小的、别的网站的都不亮。
	id = e.postThread(alice, "带域名", "![](http://forum.test"+red+")")
	if th = waitThread(t, e, id, thumbMade); th.ImageThumb != old {
		t.Fatalf("同一张图的缩略图该是同一份：%q %q", th.ImageThumb, old)
	}
	if id = e.postThread(alice, "剧透", "||![]("+red+")||"); true {
		if th, _ = e.svc.Thread(ctx, id); th.ImageURL != "" || th.ImageCount != 0 {
			t.Fatalf("剧透里的图不该拿出来：%+v", th)
		}
	}
	for _, src := range []string{pic(64, 64, color.RGBA{1, 2, 3, 255}), "https://evil.example/a.jpg", "http://forum.test/uploads/../../etc/passwd"} {
		id = e.postThread(alice, "不该亮的", "![]("+src+")")
		if th = waitThread(t, e, id, thumbGone); th.ImageThumb != "" || th.ImageCount != 1 {
			t.Fatalf("%s：%+v", src, th)
		}
	}
}

// 升级以前的帖子启动时补上；原图不在（图片还没搬过来）的不算做不成，图回来以后再补。
func TestImageThumbsBackfill(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	alice := regUser(t, e, "alice")
	_, up := e.upload(alice, "a.png", testPNG(t, 600, 600, color.RGBA{220, 30, 30, 255}))
	_, up2 := e.upload(alice, "b.png", testPNG(t, 600, 600, color.RGBA{30, 220, 30, 255}))
	a, b := e.postThread(alice, "旧帖", "![]("+up.URL+")"), e.postThread(alice, "图不在", "![]("+up2.URL+")")
	c := e.postThread(alice, "暂无图片", "只有字")
	waitThread(t, e, a, thumbMade)
	waitThread(t, e, b, thumbMade)
	if err := e.svc.DB().Thread.Update().SetImageCount(0).SetImageURL("").SetImageThumb("").SetImageTodo(forum.ImageScan).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(e.cfg.UploadDir(), filepath.FromSlash(strings.TrimPrefix(up2.URL, "/uploads/")))
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	run, stop := context.WithCancel(ctx)
	e.web.StartBackground(run)
	waitThread(t, e, a, thumbMade)
	waitThread(t, e, c, func(th *ent.Thread) bool { return th.ImageTodo == forum.ImageDone })
	if th := waitThread(t, e, b, func(th *ent.Thread) bool { return th.ImageCount == 1 }); th.ImageURL != up2.URL || th.ImageThumb != "" {
		t.Fatalf("原图不在时先留着：%+v", th)
	}
	stop()
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	run, stop = context.WithCancel(ctx)
	defer stop()
	// 上一轮可能刚好还没收尾，那样这一轮会跳过，多叫几次。
	waitThread(t, e, b, func(th *ent.Thread) bool {
		e.web.BackfillCovers(run)
		return th.ImageThumb != ""
	})
}

// 图片存在对象存储：从那里取原图，缩略图也存进去；那边没有这张就不再试。
func TestImageThumbsS3(t *testing.T) {
	bucket := s3test.New()
	public := httptest.NewTLSServer(http.NotFoundHandler())
	defer public.Close()
	t.Setenv("SUNKENSTAR_S3_ACCESS_KEY_ID", bucket.AccessKey)
	t.Setenv("SUNKENSTAR_S3_SECRET_ACCESS_KEY", bucket.SecretKey)
	e := newEnvArgs(t, "--upload-storage", "s3", "--s3-endpoint", bucket.URL, "--s3-region", "auto", "--s3-bucket", bucket.Bucket,
		"--s3-public-url", public.URL)
	alice := regUser(t, e, "alice")
	res, up := e.upload(alice, "a.png", testPNG(t, 600, 600, color.RGBA{220, 30, 30, 255}))
	expect(t, res, 200)
	th := waitThread(t, e, e.postThread(alice, "在桶里", "![]("+up.URL+")"), thumbMade)
	if b, ok := bucket.Object(strings.TrimPrefix(th.ImageThumb, "/uploads/")); !ok || len(b) == 0 {
		t.Fatalf("缩略图没存进桶里：%q", th.ImageThumb)
	}
	if th = waitThread(t, e, e.postThread(alice, "桶里没有", "![](/uploads/2026/12/0123456789abcdef0123456789abcdef.jpg)"), thumbGone); th.ImageThumb != "" {
		t.Fatalf("桶里没有这张：%+v", th)
	}
}

// 站长设了外部图床：图床上的图直接用原图，别的网站的不用。
func TestImageThumbsImageHost(t *testing.T) {
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"url":"https://pics.example.com/up.png"}`)
	}))
	defer host.Close()
	e := newEnvArgs(t, "--upload-storage", "imghost", "--imghost-url", host.URL, "--imghost-result", "url")
	alice := regUser(t, e, "alice")
	_, up := e.upload(alice, "a.png", testPNG(t, 600, 600, color.RGBA{220, 30, 30, 255}))
	if th := waitThread(t, e, e.postThread(alice, "图床", "![]("+up.URL+")"), thumbMade); th.ImageThumb != up.URL {
		t.Fatalf("图床上的图直接用：%q", th.ImageThumb)
	}
	if th := waitThread(t, e, e.postThread(alice, "别处", "![](https://evil.example/a.png)"), thumbGone); th.ImageThumb != "" {
		t.Fatalf("别的网站的图不该用：%q", th.ImageThumb)
	}
}
