package web_test

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"sunkenstar/internal/theme"
)

func (e *env) sendPack(c *http.Client, css string) (*http.Response, string) {
	e.t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	w, _ := mw.CreateFormFile("pack", "x.css")
	_, _ = io.WriteString(w, css)
	_ = mw.Close()
	req, _ := http.NewRequest("POST", e.srv.URL+"/admin/site/packs", &b)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, string(body)
}

var packLinkRe = regexp.MustCompile(`href="(/site/pack/(x[0-9a-f]{10})\.css\?v=[0-9a-f]{10})"`)

// 装一个风格包：访客能在外观菜单里选、站长能当默认的，更新、删掉以后各是什么样，写坏了也救得回来。
func TestPacks(t *testing.T) {
	e := newEnv(t)
	admin, cat := regUser(t, e, "站长"), regUser(t, e, "阿猫")
	guest := e.client(false)

	res, _ := e.do(cat, "GET", "/admin/site/packs", nil, nil)
	expect(t, res, 403)
	res, _ = e.sendPack(cat, theme.SamplePack)
	expect(t, res, 403)
	res, html := e.do(admin, "GET", "/admin/site", nil, nil)
	expect(t, res, 200)
	contains(t, "站名和外观里有入口", html, `href="/admin/site/packs"`)
	res, sample := e.do(admin, "GET", "/admin/site/packs/sample.css", nil, nil)
	expect(t, res, 200)
	if sample != theme.SamplePack || !strings.Contains(res.Header.Get("Content-Disposition"), "attachment") {
		t.Error("样板下载下来不对")
	}

	for css, want := range map[string]string{
		".a{}":                "这不是风格包",
		"/* 名字: x\n基于: 没有 */": "只能是 muse、nano、clean、tide",
		"/* 名字: x\n基于: tide */ .a{background:url(//evil.example/x)}": "该文件引用了其他网站的内容（图片、字体或样式）",
	} {
		res, html = e.sendPack(admin, css)
		expect(t, res, 422)
		contains(t, css, html, want)
	}
	res, html = e.sendPack(admin, "/* 名字: x\n基于: tide */"+strings.Repeat("a", theme.MaxPackCSS))
	expect(t, res, 413)
	contains(t, "太大", html, "最大 400 KB")
	res, html = e.sendPack(admin, "/* 名字: x\n基于: tide */"+strings.Repeat("a", 2*theme.MaxPackCSS))
	expect(t, res, 413)
	contains(t, "大得多", html, "最大 400 KB")

	const v1 = "/* 名字: <深海>\n基于: tide\n作者: 小鱼\n版本: 1.0 */\nbody{display:none}"
	res, _ = e.sendPack(admin, v1)
	goesTo(t, "装上", res, "/admin/site/packs?done=new")
	_, html = e.do(admin, "GET", "/admin/site/packs?done=new", nil, nil)
	contains(t, "装好了", html, "已安装。", "&lt;深海&gt;", "基于潮汐 · 1.0 · 小鱼")
	id := regexp.MustCompile(`id="pack-(x[0-9a-f]{10})"`).FindStringSubmatch(html)[1]

	// 菜单里有，没选的人不加载
	_, html = e.do(guest, "GET", "/", nil, nil)
	contains(t, "菜单里有", html, `/skin/`+id, `data-skin="tide"`)
	if packLinkRe.MatchString(html) {
		t.Error("没选的人不该加载")
	}
	res, _ = e.do(guest, "GET", "/skin/x0123456789?next=/", nil, nil)
	expect(t, res, 404)
	res, _ = e.do(guest, "GET", "/skin/"+id+"?next=/", nil, nil)
	expect(t, res, 303)
	_, html = e.do(guest, "GET", "/", nil, nil)
	contains(t, "选上以后是它基于的那种结构", html, `data-skin="tide"`, `skin-tide.css`, `class="top-search"`)
	m := packLinkRe.FindStringSubmatch(html)
	if m == nil || strings.Index(html, m[1]) < strings.Index(html, "skin-tide.css") {
		t.Fatal("要在自带风格的后面加载")
	}
	res, css := e.do(guest, "GET", m[1], nil, nil)
	expect(t, res, 200)
	if css != v1 || res.Header.Get("Content-Type") != "text/css; charset=utf-8" || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("样式：%q %v", css, res.Header)
	}
	res, _ = e.do(guest, "GET", "/site/pack/"+id+".css?v=old", nil, nil)
	if res.Header.Get("Cache-Control") != "no-cache" {
		t.Error("版本号对不上的不能长期存")
	}
	for _, p := range []string{"/site/pack/" + id, "/site/pack/x0123456789.css"} {
		res, _ = e.do(guest, "GET", p, nil, nil)
		expect(t, res, 404)
	}

	// 当默认的；后台改外观的两页不加载它，写坏了也能改回来
	_, html = e.do(admin, "GET", "/admin/site", nil, nil)
	contains(t, "默认风格里能选", html, `value="`+id+`"`)
	res, _ = e.do(admin, "POST", "/admin/site", url.Values{"site_name": {"测试站"}, "skin": {id}, "theme": {"rose"}}, nil)
	expect(t, res, 303)
	fresh := e.client(false)
	_, html = e.do(fresh, "GET", "/", nil, nil)
	contains(t, "默认就是它", html, `data-skin="tide"`, m[1])
	for _, p := range []string{"/admin/site", "/admin/site/packs"} {
		_, html = e.do(admin, "GET", p, nil, nil)
		lacks := packLinkRe.MatchString(html)
		if lacks {
			t.Errorf("%s 不该加载它", p)
		}
	}
	contains(t, "写着是默认", html, ">默认</span>")
	_, html = e.do(admin, "GET", "/admin/site", nil, nil)
	contains(t, "勾着它", html, `value="`+id+`" checked`)

	// 更新：地址变了，选过的人还是它
	res, _ = e.sendPack(admin, strings.Replace(v1, "display:none", "color:red", 1))
	goesTo(t, "更新", res, "/admin/site/packs?done=update")
	_, html = e.do(guest, "GET", "/", nil, nil)
	if n := packLinkRe.FindStringSubmatch(html); n == nil || n[2] != id || n[1] == m[1] {
		t.Errorf("更新以后：%v", n)
	}

	// 删掉：选过的、默认的都换回自带的，留着它基于的那一种
	res, _ = e.do(admin, "POST", "/admin/site/packs/"+id+"/delete", nil, nil)
	goesTo(t, "删掉", res, "/admin/site/packs?done=delete")
	for _, c := range []*http.Client{guest, fresh} {
		_, html = e.do(c, "GET", "/", nil, nil)
		contains(t, "删掉以后", html, `data-skin="tide"`)
		notContains(t, "删掉以后", html, "/site/pack/", "深海")
	}
	res, _ = e.do(admin, "POST", "/admin/site/packs/"+id+"/delete", nil, nil)
	expect(t, res, 404)
}

// 默认风格用启动参数定下时，风格包当不了默认的：装的包写坏了、连后台都进不去，站长靠它救回来。
func TestPackLocked(t *testing.T) {
	e := newEnvArgs(t, "--skin", "nano")
	admin := regUser(t, e, "站长")
	res, _ := e.sendPack(admin, theme.SamplePack)
	expect(t, res, 303)
	ps, _ := e.svc.Packs(t.Context())
	id := ps.Items[0].ID
	me, _ := e.svc.UserByName(t.Context(), "站长")
	if err := e.svc.SetDefaultPack(t.Context(), me, id); err != nil {
		t.Fatal(err)
	}
	_, html := e.do(e.client(false), "GET", "/", nil, nil)
	contains(t, "锁着的听启动参数", html, `data-skin="nano"`)
	if packLinkRe.MatchString(html) {
		t.Error("不该加载风格包")
	}
}

// 风格包把颜色写在 :root 里就要管用：自带风格改配色的那几条不能比它重，站长自己选的颜色除外。
func TestPackColorsWin(t *testing.T) {
	rule := regexp.MustCompile(`(?m)^([^\n{}/]+)\{([^{}]*)\}`)
	for _, skin := range theme.Skins {
		css, err := os.ReadFile("static/skin-" + skin + ".css")
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range rule.FindAllStringSubmatch(string(css), -1) {
			if !strings.Contains(m[2], "--l-") && !strings.Contains(m[2], "--d-") || !regexp.MustCompile(`--[ld]-[a-z0-9-]+:`).MatchString(m[2]) {
				continue
			}
			for sel := range strings.SplitSeq(regexp.MustCompile(`:is\([^)]*\)`).ReplaceAllString(m[1], "[data-theme]"), ",") {
				sel = strings.TrimSpace(sel)
				rest := regexp.MustCompile(`:where\(.*?\)`).ReplaceAllString(sel, "")
				if !strings.Contains(sel, `"custom"`) && strings.Count(rest, "[")+strings.Count(rest, ".")+strings.Count(rest, ":") > 1 {
					t.Errorf("%s 里的 %q 压过了风格包的 :root", skin, sel)
				}
			}
		}
	}
	if !strings.Contains(theme.SamplePack, ":root {\n  --l-bg:") {
		t.Error("样板的颜色要写在 :root 里：换了默认配色也看得到")
	}
}
