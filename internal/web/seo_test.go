package web_test

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// seoEnv 是一个设置了对外地址的站：版块里一个带图的帖子（中间一楼被删了），匿名版块里一个帖子，一个删掉的主题。
type seoEnv struct {
	*env
	t1, t2, t3       int // 带图的帖子、匿名帖子、删掉的主题
	slug, holeSlug   string
	deletedFloorText string
}

func newSEOEnv(t *testing.T) *seoEnv {
	ctx := context.Background()
	e := newEnvArgs(t, "--base-url", "https://forum.example.com")
	e.do(e.client(true), "POST", "/register", url.Values{"username": {"站长"}, "email": {"a@example.com"}, "password": {"password-1"}}, nil)
	e.do(e.client(true), "POST", "/register", url.Values{"username": {"阿猫"}, "email": {"b@example.com"}, "password": {"password-1"}}, nil)
	admin, _ := e.svc.UserByName(ctx, "站长")
	cat, _ := e.svc.UserByName(ctx, "阿猫")
	boards, _ := e.svc.Boards(ctx)
	b, hole := boards[0], boards[1]
	e.db.Board.UpdateOneID(hole.ID).SetAnonymous(true).ExecX(ctx)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	t1, err := e.svc.CreateThread(ctx, admin, b.ID, "带图的帖子", "先看图\n\n![](/uploads/2026/12/abc.png)\n\n还有[站内链接](/t/1)和 :happy: 表情")
	must(err)
	_, err = e.svc.Reply(ctx, cat, t1.ID, "二楼说 <b>粗</b> & 细", 0)
	must(err)
	p3, err := e.svc.Reply(ctx, admin, t1.ID, "这一楼会被删掉", 0)
	must(err)
	e.db.Post.UpdateOneID(p3.ID).SetDeletedAt(time.Now()).ExecX(ctx)
	time.Sleep(10 * time.Millisecond) // 让主题的发帖时间有先后
	t2, err := e.svc.CreateThread(ctx, cat, hole.ID, "树洞的帖子", "不想署名")
	must(err)
	_, err = e.svc.Reply(ctx, admin, t2.ID, "抱抱", 0)
	must(err)
	t3, err := e.svc.CreateThread(ctx, admin, b.ID, "已删除的主题", "看不见")
	must(err)
	e.db.Thread.UpdateOneID(t3.ID).SetDeletedAt(time.Now()).ExecX(ctx)
	return &seoEnv{env: e, t1: t1.ID, t2: t2.ID, t3: t3.ID, slug: b.Slug, holeSlug: hole.Slug, deletedFloorText: "这一楼会被删掉"}
}

func (e *seoEnv) get(path string, headers map[string]string) (*http.Response, string) {
	e.t.Helper()
	return e.do(e.client(false), "GET", path, nil, headers)
}

func notContains(t *testing.T, what, body string, bad ...string) {
	t.Helper()
	for _, b := range bad {
		if strings.Contains(body, b) {
			t.Errorf("%s 里不该有 %q", what, b)
		}
	}
}

const site = "https://forum.example.com"

func TestRobotsAndSitemap(t *testing.T) {
	e := newSEOEnv(t)
	res, body := e.get("/robots.txt", nil)
	if res.StatusCode != 200 {
		t.Fatalf("robots.txt：%d", res.StatusCode)
	}
	contains(t, "robots.txt", body, "Disallow: /admin\n", "Disallow: /search\n", "Disallow: /skin/\n", "Sitemap: "+site+"/sitemap.xml\n")

	res, body = e.get("/sitemap.xml", nil)
	if res.StatusCode != 200 || !strings.HasPrefix(res.Header.Get("Content-Type"), "application/xml") {
		t.Fatalf("站点地图索引：%d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	var idx struct {
		Maps []struct {
			Loc string `xml:"loc"`
		} `xml:"sitemap"`
	}
	if err := xml.Unmarshal([]byte(body), &idx); err != nil {
		t.Fatal(err)
	}
	if len(idx.Maps) != 2 || idx.Maps[0].Loc != site+"/sitemap.xml?part=site" || idx.Maps[1].Loc != site+"/sitemap.xml?part=threads-1" {
		t.Fatalf("站点地图索引：%+v", idx.Maps)
	}

	type urlset struct {
		URLs []struct {
			Loc     string `xml:"loc"`
			LastMod string `xml:"lastmod"`
		} `xml:"url"`
	}
	var set urlset
	_, body = e.get("/sitemap.xml?part=site", nil)
	if err := xml.Unmarshal([]byte(body), &set); err != nil {
		t.Fatal(err)
	}
	contains(t, "站点页面", body, "<loc>"+site+"/</loc>", "<loc>"+site+"/top</loc>", "<loc>"+site+"/privacy</loc>", "<loc>"+site+"/terms</loc>", "<loc>"+site+"/b/"+e.slug+"</loc>")

	set = urlset{}
	_, body = e.get("/sitemap.xml?part=threads-1", nil)
	if err := xml.Unmarshal([]byte(body), &set); err != nil {
		t.Fatal(err)
	}
	if len(set.URLs) != 2 || set.URLs[0].Loc != site+"/t/"+strconv.Itoa(e.t1) || set.URLs[1].Loc != site+"/t/"+strconv.Itoa(e.t2) {
		t.Fatalf("主题段：%+v", set.URLs)
	}
	if _, err := time.Parse(time.RFC3339, set.URLs[0].LastMod); err != nil {
		t.Errorf("lastmod：%v", err)
	}
	notContains(t, "主题段", body, "/t/"+strconv.Itoa(e.t3)+"<")

	for _, p := range []string{"/sitemap.xml?part=threads-2", "/sitemap.xml?part=threads-0", "/sitemap.xml?part=threads-x", "/sitemap.xml?part=nope"} {
		if res, _ := e.get(p, nil); res.StatusCode != 404 {
			t.Errorf("%s：%d，应为 404", p, res.StatusCode)
		}
	}
}

type atomFeed struct {
	Lang    string `xml:"lang,attr"`
	Title   string `xml:"title"`
	ID      string `xml:"id"`
	Updated string `xml:"updated"`
	Links   []struct {
		Rel  string `xml:"rel,attr"`
		Href string `xml:"href,attr"`
	} `xml:"link"`
	Entries []struct {
		Title  string `xml:"title"`
		ID     string `xml:"id"`
		Author struct {
			Name string `xml:"name"`
			URI  string `xml:"uri"`
		} `xml:"author"`
		Category struct {
			Term string `xml:"term,attr"`
		} `xml:"category"`
		Content string `xml:"content"`
	} `xml:"entry"`
}

func parseFeed(t *testing.T, res *http.Response, body string) atomFeed {
	t.Helper()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/atom+xml; charset=utf-8" {
		t.Fatalf("订阅：%d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	var f atomFeed
	if err := xml.Unmarshal([]byte(body), &f); err != nil {
		t.Fatalf("订阅不是合法的 XML：%v\n%s", err, body)
	}
	return f
}

func TestFeeds(t *testing.T) {
	e := newSEOEnv(t)
	t1, t2 := strconv.Itoa(e.t1), strconv.Itoa(e.t2)

	// 全站：新的在前，删掉的主题不在，正文里的站内地址是绝对地址，匿名帖子只有代号
	res, body := e.get("/feed.xml", nil)
	f := parseFeed(t, res, body)
	if f.Lang != "zh-CN" || f.ID != site+"/" || f.Title != "沉星 · 最新主题" {
		t.Errorf("全站订阅：%q %q %q", f.Lang, f.ID, f.Title)
	}
	if len(f.Entries) != 2 || f.Entries[0].ID != site+"/t/"+t2 || f.Entries[1].ID != site+"/t/"+t1 {
		t.Fatalf("全站订阅的条目：%+v", f.Entries)
	}
	if a := f.Entries[0].Author; !strings.HasPrefix(a.Name, "匿名") || a.URI != "" {
		t.Errorf("匿名帖子的作者：%+v", a)
	}
	if a := f.Entries[1].Author; a.Name != "站长" || a.URI != site+"/u/%E7%AB%99%E9%95%BF" {
		t.Errorf("作者：%+v", a)
	}
	if f.Entries[1].Category.Term != e.slug {
		t.Errorf("版块：%+v", f.Entries[1].Category)
	}
	contains(t, "1 楼正文", f.Entries[1].Content, `src="`+site+`/uploads/2026/12/abc.png"`, `href="`+site+`/t/1"`, `src="`+site+`/static/emoji/`)
	notContains(t, "全站订阅", body, "已删除的主题", "看不见", "阿猫</name>")
	if res.Header.Get("ETag") == "" || res.Header.Get("Last-Modified") == "" {
		t.Errorf("缓存头：%v", res.Header)
	}
	if cc := res.Header.Get("Cache-Control"); cc != "public, max-age=300" {
		t.Errorf("Cache-Control：%q", cc)
	}
	if _, err := time.Parse(time.RFC3339, f.Updated); err != nil {
		t.Errorf("updated：%v", err)
	}

	// 内容没变时回 304
	res, body = e.get("/feed.xml", map[string]string{"If-None-Match": res.Header.Get("ETag")})
	if res.StatusCode != http.StatusNotModified || body != "" {
		t.Errorf("If-None-Match：%d %q", res.StatusCode, body)
	}
	res, _ = e.do(e.client(false), "HEAD", "/feed.xml", nil, nil)
	if res.StatusCode != 200 {
		t.Errorf("HEAD：%d", res.StatusCode)
	}

	// 版块：只有这个版块的
	res, body = e.get("/b/"+e.slug+"/feed.xml", nil)
	f = parseFeed(t, res, body)
	if len(f.Entries) != 1 || f.Entries[0].ID != site+"/t/"+t1 {
		t.Fatalf("版块订阅：%+v", f.Entries)
	}
	if res, _ := e.get("/b/no-such/feed.xml", nil); res.StatusCode != 404 {
		t.Errorf("没有的版块：%d", res.StatusCode)
	}

	// 主题的回复：新的在前，删掉的楼不在，HTML 转义正确
	res, body = e.get("/t/"+t1+"/feed.xml", nil)
	f = parseFeed(t, res, body)
	if len(f.Entries) != 2 || f.Entries[0].ID != site+"/t/"+t1+"#f2" || f.Entries[1].ID != site+"/t/"+t1+"#f1" {
		t.Fatalf("回复订阅：%+v", f.Entries)
	}
	if f.Entries[0].Title != "沙发 · 阿猫" {
		t.Errorf("回复的标题：%q", f.Entries[0].Title)
	}
	contains(t, "二楼正文", f.Entries[0].Content, "粗", " &amp; 细")
	notContains(t, "二楼正文", f.Entries[0].Content, "<b>")
	notContains(t, "回复订阅", body, e.deletedFloorText)

	// 匿名主题：整个订阅里都不出现真名
	res, body = e.get("/t/"+t2+"/feed.xml", nil)
	f = parseFeed(t, res, body)
	if len(f.Entries) != 2 {
		t.Fatalf("匿名主题的回复：%+v", f.Entries)
	}
	notContains(t, "匿名主题的订阅", body, "阿猫", "站长", "/u/")

	// 删掉的主题、不存在的主题
	for _, p := range []string{"/t/" + strconv.Itoa(e.t3) + "/feed.xml", "/t/999/feed.xml"} {
		if res, _ := e.get(p, nil); res.StatusCode != 404 {
			t.Errorf("%s：%d，应为 404", p, res.StatusCode)
		}
	}
}

var ldRe = regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`)

func TestPageMeta(t *testing.T) {
	e := newSEOEnv(t)
	t1, t2 := strconv.Itoa(e.t1), strconv.Itoa(e.t2)

	// 帖子页：规范地址去掉引用之类的参数，描述是 1 楼开头，配图是 1 楼第一张图
	_, page := e.get("/t/"+t1+"?quote=2&sort=x", nil)
	contains(t, "帖子页", page,
		`<link rel="canonical" href="`+site+`/t/`+t1+`">`,
		`<meta property="og:url" content="`+site+`/t/`+t1+`">`,
		`<meta name="description" content="先看图 还有站内链接和`,
		`<meta property="og:type" content="article">`,
		`<meta property="og:image" content="`+site+`/uploads/2026/12/abc.png">`,
		`<meta name="twitter:card" content="summary_large_image">`,
		`<link rel="alternate" type="application/atom+xml" title="带图的帖子 · 最新回复" href="/t/`+t1+`/feed.xml">`,
		`<p class="foot-feed"><a href="/t/`+t1+`/feed.xml"`,
	)
	notContains(t, "帖子页", page, `name="robots"`)
	m := ldRe.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("帖子页没有结构化数据")
	}
	var ld struct {
		Graph []map[string]any `json:"@graph"`
	}
	if err := json.Unmarshal([]byte(m[1]), &ld); err != nil {
		t.Fatal(err)
	}
	if len(ld.Graph) != 2 || ld.Graph[0]["@type"] != "DiscussionForumPosting" || ld.Graph[1]["@type"] != "BreadcrumbList" {
		t.Fatalf("结构化数据：%v", ld.Graph)
	}
	post := ld.Graph[0]
	if post["headline"] != "带图的帖子" || post["url"] != site+"/t/"+t1 || post["author"].(map[string]any)["name"] != "站长" {
		t.Errorf("讨论帖：%v", post)
	}
	if cs, _ := post["comment"].([]any); len(cs) != 1 || cs[0].(map[string]any)["url"] != site+"/t/"+t1+"#f2" {
		t.Errorf("回复（删掉的不算）：%v", post["comment"])
	}

	// 匿名帖子：结构化数据里只有代号
	_, page = e.get("/t/"+t2, nil)
	m = ldRe.FindStringSubmatch(page)
	if m == nil {
		t.Fatal("匿名帖子没有结构化数据")
	}
	notContains(t, "匿名帖子的结构化数据", m[1], "阿猫", "站长", "/u/")
	contains(t, "匿名帖子的结构化数据", m[1], `"name":"匿名`)

	// 删掉的主题：版主看得到，但不让收录，也没有订阅
	admin := e.client(true)
	e.do(admin, "POST", "/login", url.Values{"login": {"站长"}, "password": {"password-1"}}, nil)
	res, page := e.do(admin, "GET", "/t/"+strconv.Itoa(e.t3), nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("版主看删掉的主题：%d", res.StatusCode)
	}
	contains(t, "删掉的主题", page, `<meta name="robots" content="noindex">`)
	notContains(t, "删掉的主题", page, `/t/`+strconv.Itoa(e.t3)+`/feed.xml`, "application/ld+json")

	// 首页：网站的结构化数据和全站订阅；第二页的规范地址带页码，排序参数不算
	_, page = e.get("/?sort=new", nil)
	contains(t, "首页", page, `<link rel="canonical" href="`+site+`/">`, `"@type":"WebSite"`, `href="/feed.xml"`, `<meta property="og:type" content="website">`)
	_, page = e.get("/?page=2&sort=new", nil)
	contains(t, "首页第二页", page, `<link rel="canonical" href="`+site+`/?page=2">`)
	notContains(t, "首页第二页", page, "application/ld+json")

	// 版块页：描述是版块介绍，订阅本版
	_, page = e.get("/b/"+e.slug, nil)
	contains(t, "版块页", page, `<link rel="canonical" href="`+site+`/b/`+e.slug+`">`, `href="/b/`+e.slug+`/feed.xml"`, "订阅本版")

	// 个人主页和排行榜
	_, page = e.get("/u/"+url.PathEscape("阿猫")+"?tab=replies&x=1", nil)
	contains(t, "个人主页", page, `<link rel="canonical" href="`+site+`/u/%E9%98%BF%E7%8C%AB?tab=replies">`)
	_, page = e.get("/top?period=day&x=1", nil)
	contains(t, "排行榜", page, `<link rel="canonical" href="`+site+`/top?period=day">`)
	_, page = e.get("/top", nil)
	contains(t, "排行榜", page, `<link rel="canonical" href="`+site+`/top">`)
}

// 没设置对外地址时按请求的域名写地址，不让共享缓存存下来。
func TestFeedWithoutBaseURL(t *testing.T) {
	e := newEnv(t)
	res, body := e.do(e.client(false), "GET", "/feed.xml", nil, map[string]string{"Host": "other.example"})
	f := parseFeed(t, res, body)
	if f.ID != "http://other.example/" {
		t.Errorf("订阅的 id：%q", f.ID)
	}
	if cc := res.Header.Get("Cache-Control"); cc != "private, max-age=300" {
		t.Errorf("Cache-Control：%q", cc)
	}
	_, page := e.do(e.client(false), "GET", "/robots.txt", nil, map[string]string{"Host": "other.example"})
	contains(t, "robots.txt", page, "Sitemap: http://other.example/sitemap.xml")
}
