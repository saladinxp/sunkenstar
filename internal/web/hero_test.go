package web_test

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"image/color"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
)

// heroPost 用 multipart 表单提交首屏插画（和后台页面上的表单一样）。file 为 nil 时文件那一段是空的，和没选文件时浏览器发的一样。
func (e *env) heroPost(c *http.Client, fields map[string]string, file []byte) (*http.Response, string) {
	e.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", map[bool]string{true: "", false: "art.png"}[file == nil])
	fw.Write(file)
	// 和浏览器一样，每个字段都发（没填的是空字符串）。
	for _, k := range []string{"image", "layout", "focus", "credit", "credit_url", "tone"} {
		mw.WriteField(k, fields[k])
	}
	mw.Close()
	req, _ := http.NewRequest("POST", e.srv.URL+"/admin/hero", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var out bytes.Buffer
	out.ReadFrom(res.Body)
	return res, out.String()
}

func TestHeroArtAdmin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	admin := e.client(false)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	alice := e.client(false)
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, nil)
	guest := e.client(true)

	// 还没放插画：首屏是默认的星和刻度，管理页能选文件。
	e.wear(guest, "muse")
	_, page := e.do(guest, "GET", "/", nil, nil)
	if !strings.Contains(page, `class="m-hero"`) || !strings.Contains(page, `class="m-art"`) || strings.Contains(page, "m-illust") {
		t.Fatal("没设置插画时首屏应该是默认的图案")
	}
	_, page = e.do(admin, "GET", "/admin/front", nil, nil)
	for _, want := range []string{`id="hero"`, `action="/admin/hero"`, `enctype="multipart/form-data"`, `name="file" type="file"`, "尚未设置插画", `value="side" checked`, `value="top" checked`} {
		if !strings.Contains(page, want) {
			t.Fatalf("管理页的首屏插画区块里应该有 %s", want)
		}
	}
	if strings.Contains(page, "/admin/hero/remove") {
		t.Fatal("没有插画时不显示“去掉插画”")
	}

	// 只有管理员能改。
	res, _ := e.heroPost(alice, map[string]string{"image": "https://img.example.com/a.png"}, nil)
	expect(t, res, http.StatusForbidden)
	res, _ = e.do(alice, "POST", "/admin/hero/remove", url.Values{}, nil)
	expect(t, res, http.StatusForbidden)

	// 传一张图片：存好、写上传记录，首页马上就能看到。
	pic := testPNG(t, 64, 40, color.RGBA{40, 90, 200, 255})
	res, _ = e.heroPost(admin, map[string]string{
		"image": "https://ignored.example.com/x.png", "layout": "cover", "focus": "center",
		"credit": "星野", "credit_url": "https://example.com/@hoshino",
	}, pic)
	expect(t, res, http.StatusSeeOther)
	if loc := res.Header.Get("Location"); loc != "/admin/front#hero" {
		t.Fatalf("保存后应该回到管理页的区块：%q", loc)
	}
	art, err := e.svc.HeroArt(ctx)
	if err != nil || !strings.HasPrefix(art.Image, "/uploads/") || art.Layout != forum.HeroCover || art.Focus != forum.FocusCenter || art.Credit != "星野" {
		t.Fatalf("选了图片就用传的这张：%+v %v", art, err)
	}
	if _, err := os.Stat(filepath.Join(e.cfg.UploadDir(), filepath.FromSlash(strings.TrimPrefix(art.Image, "/uploads/")))); err != nil {
		t.Fatalf("图片应该存到数据目录：%v", err)
	}
	if n, _ := e.svc.DB().Upload.Query().Count(ctx); n != 1 {
		t.Fatalf("应该有 1 条上传记录，有 %d 条", n)
	}

	res, page = e.do(guest, "GET", "/", nil, nil)
	for _, want := range []string{
		`class="m-hero has-art art-cover focus-center"`,
		`<div class="m-illust" aria-hidden="true"><img src="` + art.Image + `" alt=""`,
		`referrerpolicy="no-referrer"`,
		`<p class="m-credit"><span>插画</span> <a href="https://example.com/@hoshino" target="_blank" rel="noopener noreferrer nofollow">星野</a></p>`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("首页应该有 %s", want)
		}
	}
	if strings.Contains(page, `class="m-art"`) || strings.Contains(page, ` style=`) {
		t.Fatal("有插画时不显示默认图案，也不能用内联样式（内容安全策略不允许）")
	}
	if !strings.Contains(res.Header.Get("Content-Security-Policy"), "img-src 'self' https:") {
		t.Fatal("内容安全策略应该照旧")
	}
	// 版块页和第二页不显示首屏。
	boards, _ := e.svc.Boards(ctx)
	if _, page = e.do(guest, "GET", "/b/"+boards[0].Slug, nil, nil); strings.Contains(page, art.Image) {
		t.Fatal("版块页没有首屏插画")
	}
	// 纳米风格：顶上那片夜海里；简洁风格没有首屏。
	e.do(guest, "GET", "/skin/nano?next=/", nil, nil)
	_, page = e.do(guest, "GET", "/", nil, nil)
	if !strings.Contains(page, `class="n-top has-art art-cover focus-center"`) || !strings.Contains(page, `<div class="n-illust" aria-hidden="true"><img src="`+art.Image) ||
		!strings.Contains(page, `<p class="n-credit">`) || !strings.Contains(page, `<dl class="n-stats">`) {
		t.Fatal("纳米风格顶上的横幅里应该有插画，站名和数字照样在")
	}
	e.do(guest, "GET", "/skin/clean?next=/", nil, nil)
	_, page = e.do(guest, "GET", "/", nil, nil)
	if _, body, _ := strings.Cut(page, "<body"); strings.Contains(body, art.Image) {
		t.Fatal("简洁风格不显示插画")
	}
	// 首页的分享卡片用插画当配图（<head> 里，哪种风格都有）。
	if !strings.Contains(page, `<meta property="og:image" content="http://`) || !strings.Contains(page, art.Image+`">`) {
		t.Fatal("首页的分享卡片应该用插画")
	}

	// 管理页：预览已经保存的插画，表单里是当前设置，有“去掉插画”。
	_, page = e.do(admin, "GET", "/admin/front", nil, nil)
	for _, want := range []string{`class="hero-preview art-cover focus-center"`, `value="` + art.Image + `"`, `value="cover" checked`, `value="center" checked`, `value="星野"`, `formaction="/admin/hero/remove"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("管理页应该有 %s", want)
		}
	}

	// 只填外链地址。
	res, _ = e.heroPost(admin, map[string]string{"image": "https://img.example.com/a.webp", "layout": "side", "focus": "top"}, nil)
	expect(t, res, http.StatusSeeOther)
	if art, _ = e.svc.HeroArt(ctx); art.Image != "https://img.example.com/a.webp" || art.Layout != forum.HeroSide || art.Credit != "" {
		t.Fatalf("外链：%+v", art)
	}

	// 地址不对：显示错误，填的内容留着，设置不变。
	res, page = e.heroPost(admin, map[string]string{"image": "http://img.example.com/b.png", "layout": "cover", "focus": "bottom", "credit": "小明"}, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(page, "https 开头的完整地址") || !strings.Contains(page, `value="http://img.example.com/b.png"`) ||
		!strings.Contains(page, `value="cover" checked`) || !strings.Contains(page, `value="小明"`) {
		t.Fatal("地址不对时应该显示错误，保留填的内容")
	}
	// 预览还是已经保存的那张。
	if !strings.Contains(page, `class="hero-preview art-side focus-top"`) {
		t.Fatal("出错时预览的是已经保存的插画")
	}
	if a, _ := e.svc.HeroArt(ctx); a != art {
		t.Fatalf("出错时不该改设置：%+v", a)
	}

	// 传的不是图片：显示上传的错误，别的字段留着。
	res, page = e.heroPost(admin, map[string]string{"image": art.Image, "layout": "cover", "credit": "小红"}, []byte("not an image"))
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(page, "只能上传 JPG、PNG、GIF 或 WebP 图片") || !strings.Contains(page, `value="小红"`) {
		t.Fatal("传的不是图片时应该提示")
	}

	// 图片传好了、别的字段不对：图片地址填进表单，改好再保存时不用重新传。
	pic2 := testPNG(t, 50, 50, color.RGBA{200, 40, 90, 255})
	res, page = e.heroPost(admin, map[string]string{"layout": "side", "credit": strings.Repeat("长", 61)}, pic2)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(page, "署名最多 60 个字") {
		t.Fatal("署名太长应该提示")
	}
	if n, _ := e.svc.DB().Upload.Query().Count(ctx); n != 2 {
		t.Fatalf("第二张图片应该已经存好：%d", n)
	}
	up, _ := e.svc.DB().Upload.Query().All(ctx)
	if !strings.Contains(page, `id="hero-image" name="image" type="text" inputmode="url" value="`+html.EscapeString(up[1].URL)+`"`) {
		t.Fatal("表单里应该填上刚传好的图片地址")
	}

	// 图片太大：提示上限；文件后面的字段没读，表单里是现在的设置。
	e.cfg.UploadMaxMB = 1
	big := append(append([]byte{}, pic[:8]...), bytes.Repeat([]byte{0}, 1<<20+10)...)
	res, page = e.heroPost(admin, map[string]string{"layout": "cover", "credit": "大图"}, big)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(page, "图片过大，最大 1 MB") || strings.Contains(page, `value="大图"`) {
		t.Fatal("图片太大时应该提示")
	}
	e.cfg.UploadMaxMB = 10
	if a, _ := e.svc.HeroArt(ctx); a != art {
		t.Fatalf("出错时不该改设置：%+v", a)
	}

	// 去掉插画：首屏回到默认图案，布局和焦点留着。
	res, _ = e.do(admin, "POST", "/admin/hero/remove", url.Values{"image": {art.Image}}, nil)
	expect(t, res, http.StatusSeeOther)
	if art, _ = e.svc.HeroArt(ctx); art.On() || art.Layout != forum.HeroSide {
		t.Fatalf("去掉插画：%+v", art)
	}
	e.do(guest, "GET", "/skin/muse?next=/", nil, nil)
	if _, page = e.do(guest, "GET", "/", nil, nil); !strings.Contains(page, `class="m-art"`) || strings.Contains(page, "m-illust") {
		t.Fatal("去掉以后首屏应该回到默认图案")
	}
	// 底色：默认一直深色；选了跟着白天黑夜，没放插画也管用，去掉插画时留着。
	if strings.Contains(page, "tone-auto") {
		t.Fatal("没选过时首屏应该一直是深色")
	}
	res, _ = e.heroPost(admin, map[string]string{"tone": "auto"}, nil)
	expect(t, res, http.StatusSeeOther)
	if _, page = e.do(guest, "GET", "/", nil, nil); !strings.Contains(page, `class="m-hero tone-auto"`) {
		t.Fatal("选了跟着白天黑夜，首屏应该带上 tone-auto")
	}
	e.heroPost(admin, map[string]string{"image": "https://img.example.com/a.webp", "layout": "side", "focus": "top", "tone": "auto"}, nil)
	if _, page = e.do(guest, "GET", "/", nil, nil); !strings.Contains(page, `class="m-hero tone-auto has-art art-side focus-top"`) {
		t.Fatal("有插画时也要带上 tone-auto")
	}
	if _, page = e.do(admin, "GET", "/admin/front", nil, nil); !strings.Contains(page, `value="auto" checked`) || !strings.Contains(page, `class="hero-preview art-side focus-top tone-auto"`) {
		t.Fatal("后台应该显示选着的底色")
	}
	e.do(admin, "POST", "/admin/hero/remove", url.Values{}, nil)
	if art, _ = e.svc.HeroArt(ctx); art.On() || !art.Follow {
		t.Fatalf("去掉插画时底色应该留着：%+v", art)
	}
	e.heroPost(admin, map[string]string{"tone": "dark"}, nil)
	if art, _ = e.svc.HeroArt(ctx); art.Follow {
		t.Fatalf("改回一直深色：%+v", art)
	}

	// 清空地址再保存也是去掉。
	e.heroPost(admin, map[string]string{"image": "https://img.example.com/a.webp"}, nil)
	res, _ = e.heroPost(admin, map[string]string{"image": " "}, nil)
	expect(t, res, http.StatusSeeOther)
	if art, _ = e.svc.HeroArt(ctx); art.On() {
		t.Fatalf("清空地址：%+v", art)
	}
}

// 没开上传时：只能填地址，硬传文件会被拒绝。
func TestHeroArtNoUpload(t *testing.T) {
	e := newEnvArgs(t, "--upload-max-mb", "0")
	admin := e.client(false)
	e.do(admin, "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)

	_, page := e.do(admin, "GET", "/admin/front", nil, nil)
	if strings.Contains(page, `type="file"`) || !strings.Contains(page, "本站未开放图片上传") {
		t.Fatal("没开上传时不显示选文件，提示用图床")
	}
	res, page := e.heroPost(admin, map[string]string{"image": "https://img.example.com/a.png"}, testPNG(t, 10, 10, color.White))
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(page, "本站未开放图片上传") {
		t.Fatal("没开上传时传文件应该提示")
	}
	// 普通表单提交也行。
	res, _ = e.do(admin, "POST", "/admin/hero", url.Values{"image": {"https://img.example.com/a.png"}, "layout": {"cover"}}, nil)
	expect(t, res, http.StatusSeeOther)
	if art, _ := e.svc.HeroArt(context.Background()); art.Image != "https://img.example.com/a.png" || art.Layout != forum.HeroCover {
		t.Fatalf("普通表单：%+v", art)
	}
	if n, _ := e.svc.DB().Upload.Query().Count(context.Background()); n != 0 {
		t.Fatal(fmt.Sprintf("没开上传时不该有上传记录：%d", n))
	}
}
