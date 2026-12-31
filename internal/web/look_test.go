package web_test

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// lookEnv 起一个论坛：阿猫是管理员，alice 是普通用户，guest 没登录。
func lookEnv(t *testing.T) (e *env, admin, alice, guest *http.Client) {
	e = newEnvArgs(t, "--base-url", "https://forum.example.com")
	admin, alice, guest = e.client(false), e.client(false), e.client(false)
	e.do(admin, "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"cat@example.com"}, "password": {"password-1"}}, from("203.0.113.1"))
	e.do(alice, "POST", "/register", url.Values{"username": {"alice"}, "email": {"alice@example.com"}, "password": {"password-2"}}, from("203.0.113.2"))
	return e, admin, alice, guest
}

// TestOwnColor：站长自己选颜色，全站都换；访客照样能换别的；改回现成的配色就没有了。
func TestOwnColor(t *testing.T) {
	e, admin, alice, guest := lookEnv(t)
	_, html := e.do(guest, "GET", "/", nil, nil)
	if strings.Contains(html, "color.css") || strings.Contains(html, `data-set-theme="custom"`) {
		t.Fatal("没选过颜色时不该有")
	}
	if res, _ := e.do(alice, "GET", "/theme/custom", nil, nil); res.StatusCode != http.StatusNotFound {
		t.Fatal("没有自选颜色时选不了", res.StatusCode)
	}
	f := siteForm("", "", "muse", "custom")
	f.Set("color", "#1E88E5")
	res, _ := e.do(admin, "POST", "/admin/site", f, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(guest, "GET", "/", nil, nil)
	if !strings.Contains(html, `data-theme="custom"`) || !strings.Contains(html, `href="/site/color.css?c=1e88e5&amp;v=`) || !strings.Contains(html, `data-set-theme="custom"`) {
		t.Fatal("应该马上换成自选颜色")
	}
	if strings.Contains(e.configFile(), "custom") {
		t.Fatal("配置文件里不该有 custom：旧版本不认识，会起不来")
	}
	res, css := e.do(guest, "GET", "/site/color.css?c=1e88e5", nil, nil)
	expect(t, res, http.StatusOK)
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/css") || !strings.Contains(css, `[data-theme="custom"]`) || !strings.Contains(css, "--d-accent:") {
		t.Fatal(res.Header.Get("Content-Type"), css)
	}
	// 版本号对得上的才长期存着。
	if strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Fatal("没带版本号的不能长期存着")
	}
	_, after, _ := strings.Cut(html, `href="/site/color.css?c=1e88e5&amp;v=`)
	v, _, _ := strings.Cut(after, `"`)
	if res, _ = e.do(guest, "GET", "/site/color.css?c=1e88e5&v="+v, nil, nil); !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Fatal(v, res.Header.Get("Cache-Control"))
	}
	for _, bad := range []string{"", "red", "12345", "%22%7D", "1e88e5%7D"} {
		if res, _ := e.do(guest, "GET", "/site/color.css?c="+bad, nil, nil); res.StatusCode != http.StatusNotFound {
			t.Fatal(bad, res.StatusCode)
		}
	}
	// 访客选别的、再选回来。
	e.do(alice, "GET", "/theme/teal", nil, nil)
	if _, html = e.do(alice, "GET", "/", nil, nil); !strings.Contains(html, `data-theme="teal"`) {
		t.Fatal("访客自己选的应该留着")
	}
	e.do(alice, "GET", "/theme/custom", nil, nil)
	if _, html = e.do(alice, "GET", "/", nil, nil); !strings.Contains(html, `data-theme="custom"`) {
		t.Fatal("能选回本站配色")
	}
	// 颜色不对时不存，填的留着。
	f.Set("color", "blue")
	res, html = e.do(admin, "POST", "/admin/site", f, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "颜色格式不正确") {
		t.Fatal("应该说颜色不对")
	}
	// 改回现成的：选过"本站配色"的访客也回到站点默认。
	res, _ = e.do(admin, "POST", "/admin/site", siteForm("", "", "muse", "ice"), nil)
	expect(t, res, http.StatusSeeOther)
	for _, c := range []*http.Client{guest, alice} {
		if _, html = e.do(c, "GET", "/", nil, nil); !strings.Contains(html, `data-theme="ice"`) || strings.Contains(html, "color.css") {
			t.Fatal("应该回到冰蓝")
		}
	}
}

func pngOf(t *testing.T, w, h int, inner image.Rectangle) []byte {
	t.Helper()
	m := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := inner.Min.Y; y < inner.Max.Y; y++ {
		for x := inner.Min.X; x < inner.Max.X; x++ {
			m.Set(x, y, color.NRGBA{30, 136, 229, 255})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func (e *env) sendParts(c *http.Client, path string, vals map[string]string, files map[string][]byte) (*http.Response, string) {
	e.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	for k, v := range vals {
		_ = mw.WriteField(k, v)
	}
	for _, k := range []string{"logo", "icon"} {
		data := files[k]
		name := k + ".png"
		if data == nil {
			name = "" // 没选文件时浏览器发一段空的
		}
		w, err := mw.CreateFormFile(k, name)
		if err != nil {
			e.t.Fatal(err)
		}
		_, _ = w.Write(data)
	}
	_ = mw.Close()
	req, _ := http.NewRequest("POST", e.srv.URL+path, &b)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, string(body)
}

// TestLogoAndCSS：传 logo 和图标、写自定义样式，所有页面都用上；去掉以后回到沉星的。
func TestLogoAndCSS(t *testing.T) {
	e, admin, alice, guest := lookEnv(t)
	if res, _ := e.sendParts(alice, "/admin/site/logo", nil, nil); res.StatusCode != http.StatusForbidden {
		t.Fatal("别人不能传", res.StatusCode)
	}
	res, _ := e.sendParts(admin, "/admin/site/logo", map[string]string{"logo_only": "1"},
		map[string][]byte{"logo": pngOf(t, 400, 400, image.Rect(50, 150, 350, 250)), "icon": pngOf(t, 300, 200, image.Rect(0, 0, 300, 200))})
	expect(t, res, http.StatusSeeOther)
	_, html := e.do(guest, "GET", "/", nil, nil)
	_, after, ok := strings.Cut(html, `<img class="site-logo" src="`)
	if !ok || !strings.Contains(html, `class="brand brand-only"`) || !strings.Contains(html, `rel="apple-touch-icon"`) || strings.Contains(html, "/site/icon.svg") {
		t.Fatal("首页应该用上 logo 和图标")
	}
	link, _, _ := strings.Cut(after, `"`)
	res, body := e.do(guest, "GET", link, nil, nil)
	expect(t, res, http.StatusOK)
	im, err := png.DecodeConfig(strings.NewReader(body))
	if err != nil || im.Width != 300 || im.Height != 100 {
		t.Fatal("透明的边应该裁掉", im.Width, im.Height, err)
	}
	if res, _ = e.do(guest, "GET", "/favicon.ico", nil, nil); !strings.HasPrefix(res.Header.Get("Location"), "/uploads/") {
		t.Fatal(res.Header.Get("Location"))
	}
	// 只改勾、不传图：图还在。
	res, _ = e.sendParts(admin, "/admin/site/logo", nil, nil)
	expect(t, res, http.StatusSeeOther)
	if _, html = e.do(guest, "GET", "/", nil, nil); !strings.Contains(html, "site-logo") || strings.Contains(html, "brand-only") {
		t.Fatal("logo 应该还在，站名要显示出来")
	}
	// 不是图片的不收。
	res, html = e.sendParts(admin, "/admin/site/logo", nil, map[string][]byte{"logo": []byte("<svg onload=alert(1)>")})
	expect(t, res, http.StatusUnsupportedMediaType)
	if !strings.Contains(html, `role="alert"`) {
		t.Fatal("应该说为什么没传成")
	}

	// 自定义样式。
	css := ".brand-name { color: teal } /* 注释 </style> */"
	res, _ = e.do(admin, "POST", "/admin/site/css", url.Values{"css": {css}}, nil)
	expect(t, res, http.StatusSeeOther)
	_, html = e.do(guest, "GET", "/", nil, nil)
	_, after, ok = strings.Cut(html, `href="/site/style.css?v=`)
	if !ok {
		t.Fatal("首页应该加载自定义样式")
	}
	v, _, _ := strings.Cut(after, `"`)
	res, body = e.do(guest, "GET", "/site/style.css?v="+v, nil, nil)
	if body != css || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Fatal(body, res.Header.Get("Cache-Control"))
	}
	// 版本号对不上的（页面是改之前打开的）不能长期存着：改回原来那份时，浏览器和 CDN 会一直用错的。
	if res, body = e.do(guest, "GET", "/site/style.css?v=0123456789", nil, nil); body != css || strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Fatal(body, res.Header.Get("Cache-Control"))
	}
	if _, html = e.do(admin, "GET", "/admin/site", nil, nil); strings.Contains(html, "/site/style.css") || !strings.Contains(html, "注释 &lt;/style&gt;") {
		t.Fatal("改样式的那一页不该加载它")
	}
	res, _ = e.do(admin, "POST", "/admin/site/css", url.Values{"css": {strings.Repeat("a", 50001)}}, nil)
	expect(t, res, http.StatusUnprocessableEntity)

	// 都去掉。
	e.sendParts(admin, "/admin/site/logo", map[string]string{"logo_off": "1", "icon_off": "1", "logo_only": "1"}, nil)
	e.do(admin, "POST", "/admin/site/css", url.Values{"css": {" "}}, nil)
	if _, html = e.do(guest, "GET", "/", nil, nil); strings.Contains(html, "site-logo") || strings.Contains(html, "brand-only") || strings.Contains(html, "/site/style.css") || !strings.Contains(html, "/site/icon.svg") {
		t.Fatal("应该回到沉星自己的")
	}
}

// TestLogoSlow：logo 传到一半，别处改了自定义样式，传完不能把样式盖回去。
func TestLogoSlow(t *testing.T) {
	e, admin, _, guest := lookEnv(t)
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	req, _ := http.NewRequest("POST", e.srv.URL+"/admin/site/logo", pr)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	done := make(chan error, 1)
	go func() {
		res, err := admin.Do(req)
		if err == nil {
			res.Body.Close()
			if res.StatusCode != http.StatusSeeOther {
				err = errors.New(res.Status)
			}
		}
		done <- err
	}()
	w, _ := mw.CreateFormFile("logo", "logo.png")
	_, _ = w.Write(pngOf(t, 40, 40, image.Rect(0, 0, 40, 40)))
	if _, err := mw.CreateFormFile("icon", ""); err != nil { // 开了下一段，前一段才算传完
		t.Fatal(err)
	}
	for i := 0; e.svc.DB().Upload.Query().CountX(t.Context()) == 0; i++ { // 等前一段存好
		if i > 500 {
			t.Fatal("logo 一直没存好")
		}
		time.Sleep(10 * time.Millisecond)
	}
	res, _ := e.do(admin, "POST", "/admin/site/css", url.Values{"css": {".brand { color: teal }"}}, nil)
	expect(t, res, http.StatusSeeOther)
	_ = mw.Close()
	_ = pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_, html := e.do(guest, "GET", "/", nil, nil)
	contains(t, "logo 和样式都在", html, "site-logo", "/site/style.css")
}

// TestSiteLinks：导航、页脚、友情链接和备案号。
func TestSiteLinks(t *testing.T) {
	e, admin, alice, guest := lookEnv(t)
	form := url.Values{
		"nav": {"站规 | /t/1\n博客 | https://blog.example.com/"}, "foot": {"联系 | mailto:me@example.com"},
		"friends": {"朋友 | https://friend.example"}, "icp": {"沪ICP备12345678号-1"}, "police": {"沪公网安备 31010602000001号"}, "copyright": {"© 2026 <星海>"},
	}
	if res, _ := e.do(alice, "POST", "/admin/links", form, nil); res.StatusCode != http.StatusForbidden {
		t.Fatal("别人不能改", res.StatusCode)
	}
	res, _ := e.do(admin, "POST", "/admin/links", form, nil)
	expect(t, res, http.StatusSeeOther)
	_, home := e.do(guest, "GET", "/", nil, nil)
	_, login := e.do(guest, "GET", "/login", nil, nil)
	for _, want := range []string{
		`href="/t/1">站规</a>`, `href="https://blog.example.com/" rel="noopener">博客</a>`, `href="mailto:me@example.com"`,
		"https://beian.miit.gov.cn/", "code=31010602000001", "© 2026 &lt;星海&gt;",
	} {
		if !strings.Contains(home, want) || !strings.Contains(login, want) {
			t.Errorf("首页或者登录页没有 %s", want)
		}
	}
	if !strings.Contains(home, "https://friend.example") || strings.Contains(login, "https://friend.example") {
		t.Error("友情链接只在首页")
	}
	form.Set("nav", "坏 | javascript:alert(1)")
	res, html := e.do(admin, "POST", "/admin/links", form, nil)
	expect(t, res, http.StatusUnprocessableEntity)
	if !strings.Contains(html, "网址不正确") || !strings.Contains(html, "坏 | javascript:alert(1)</textarea>") {
		t.Error("应该说哪里不对，写的东西留着")
	}
	if _, html = e.do(guest, "GET", "/login", nil, nil); strings.Contains(html, "javascript:") {
		t.Error("没通过的不该存")
	}
}

// TestNotice：公告显示、关掉、改了内容再显示，只给登录的人看，按时间显示。
func TestNotice(t *testing.T) {
	e, admin, alice, guest := lookEnv(t)
	save := func(status int, kv ...string) string {
		t.Helper()
		f := url.Values{"on": {"1"}, "text": {"周六停机"}}
		for i := 0; i < len(kv); i += 2 {
			f.Set(kv[i], kv[i+1])
		}
		res, html := e.do(admin, "POST", "/admin/notice", f, nil)
		expect(t, res, status)
		return html
	}
	sees := func(c *http.Client, text string) bool {
		_, html := e.do(c, "GET", "/", nil, nil)
		_, after, ok := strings.Cut(html, `data-notice="`)
		return ok && strings.Contains(after[:min(400, len(after))], text)
	}
	sees(guest, "") // 先存进游客的缓存
	save(http.StatusSeeOther, "link_url", "/t/1")
	if !sees(guest, "周六停机") || !sees(alice, "周六停机") {
		t.Fatal("都该看到公告")
	}
	_, html := e.do(alice, "GET", "/", nil, nil)
	_, id, _ := strings.Cut(html, `data-notice="`)
	id, _, _ = strings.Cut(id, `"`)
	for _, c := range []*http.Client{alice, guest} {
		res, _ := e.do(c, "POST", "/notice/close", url.Values{"id": {id}, "next": {"/top"}}, nil)
		if res.StatusCode != http.StatusSeeOther || res.Header.Get("Location") != "/top" {
			t.Fatal(res.StatusCode, res.Header.Get("Location"))
		}
		if sees(c, "周六停机") {
			t.Error("关掉以后不该再显示")
		}
	}
	other := e.client(false)
	if !sees(other, "周六停机") {
		t.Error("别的游客还没关，要看得到（不能串到缓存里）")
	}
	save(http.StatusSeeOther, "text", "改到周日")
	if !sees(alice, "改到周日") || !sees(guest, "改到周日") {
		t.Error("改了内容要再显示")
	}
	save(http.StatusSeeOther, "members", "1")
	if sees(guest, "") || !sees(admin, "周六停机") {
		t.Error("只给登录的人看")
	}
	at := func(d time.Duration) string { return time.Now().Add(d).Format("2006-01-02T15:04") }
	save(http.StatusSeeOther, "from", at(48*time.Hour))
	if sees(admin, "") {
		t.Error("还没到时间")
	}
	save(http.StatusSeeOther, "until", at(-48*time.Hour))
	if sees(admin, "") {
		t.Error("过了时间")
	}
	save(http.StatusSeeOther, "from", at(-48*time.Hour), "until", at(48*time.Hour))
	if !sees(admin, "周六停机") {
		t.Error("在时间里")
	}
	if !strings.Contains(save(http.StatusUnprocessableEntity, "from", at(0), "until", at(-time.Hour)), "必须晚于开始时间") {
		t.Error("时间反了")
	}
	save(http.StatusUnprocessableEntity, "from", "明天")
	save(http.StatusUnprocessableEntity, "text", "")
	res, _ := e.do(guest, "POST", "/notice/close", url.Values{"id": {"x; path=/"}}, nil)
	expect(t, res, http.StatusBadRequest)
}

// TestClosed：关站以后只有管理员能进，别人看到说明；管理员还能登录进来。
func TestClosed(t *testing.T) {
	e, admin, alice, guest := lookEnv(t)
	if res, _ := e.do(alice, "POST", "/admin/closed", url.Values{"closed": {"1"}}, nil); res.StatusCode != http.StatusForbidden {
		t.Fatal("别人不能关站", res.StatusCode)
	}
	e.do(guest, "GET", "/", nil, nil) // 存进游客的缓存
	res, _ := e.do(admin, "POST", "/admin/closed", url.Values{"closed": {"1"}, "closed_text": {"搬服务器，\n晚上回来"}}, nil)
	expect(t, res, http.StatusSeeOther)
	for _, c := range []*http.Client{alice, guest} {
		for _, p := range []string{"/", "/search", "/register", "/oauth/signup", "/feed.xml", "/loginx", "/admin/site"} {
			res, html := e.do(c, "GET", p, nil, nil)
			if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(html, "晚上回来") || res.Header.Get("Retry-After") == "" {
				t.Fatal(p, res.StatusCode)
			}
		}
		if res, _ := e.do(c, "POST", "/new", url.Values{"title": {"x"}}, nil); res.StatusCode != http.StatusServiceUnavailable {
			t.Fatal("关站时不能发帖", res.StatusCode)
		}
	}
	for _, p := range []string{"/login", "/privacy", "/healthz", "/robots.txt", "/static/app.css"} {
		if res, _ := e.do(guest, "GET", p, nil, nil); res.StatusCode != http.StatusOK {
			t.Error(p, res.StatusCode)
		}
	}
	if _, html := e.do(admin, "GET", "/", nil, nil); !strings.Contains(html, `/admin/notice#closed`) {
		t.Error("管理员要看到提醒")
	}
	// 管理员在别的电脑上登录进来。
	again := e.client(false)
	res, _ = e.do(again, "POST", "/login", url.Values{"login": {"阿猫"}, "password": {"password-1"}}, from("203.0.113.9"))
	expect(t, res, http.StatusSeeOther)
	res, _ = e.do(again, "GET", "/", nil, nil)
	expect(t, res, http.StatusOK)
	// 结束。
	e.do(again, "POST", "/admin/closed", url.Values{"closed_text": {"搬服务器"}}, nil)
	for _, c := range []*http.Client{alice, guest} {
		res, _ := e.do(c, "GET", "/", nil, nil)
		expect(t, res, http.StatusOK)
	}
}
