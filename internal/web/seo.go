package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/version"
	"sunkenstar/internal/web/views"
)

// 给搜索引擎和订阅阅读器的东西：robots.txt、站点地图、Atom 订阅。都只给游客能看到的内容。
// 地址都是绝对地址：设置了 SUNKENSTAR_BASE_URL 用它，否则按请求推断（见 siteURL）。

// robotsDisallow 是不让搜索引擎抓的地址：要登录的、只是切换外观和语言的链接、给页面脚本用的片段。
var robotsDisallow = []string{
	"/admin", "/new", "/login", "/register", "/forgot", "/reset/", "/mail/off/", "/verify", "/settings",
	"/notifications", "/messages", "/wallet", "/shop/orders", "/drafts/", "/search", "/random", "/files/", "/oauth/", "/setup", "/migrate/", "/upload", "/live", "/api/",
	"/lang/", "/skin/", "/theme/", "/mode/", "/density/", "/emoji/",
	"/p/", "/t/*/new", "/t/*/poll", "/t/*/draw", "/t/*?by=", "/preview", "/pics?",
}

func (s *Server) robots(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	if s.base != "" {
		// 搜索引擎只读域名根上的 robots.txt。装在子路径下时这一份读不到，按完整路径写好，给站长抄过去。
		b.WriteString("# 搜索引擎只读域名根上的 /robots.txt：把下面几行加进那个文件。\n# Search engines only read /robots.txt at the domain root: add the lines below to that file.\n")
	}
	b.WriteString("User-agent: *\n")
	for _, p := range robotsDisallow {
		b.WriteString("Disallow: " + s.base + p + "\n")
	}
	site, _ := s.siteURL(r)
	b.WriteString("\nSitemap: " + strings.TrimRight(site, "/") + "/sitemap.xml\n")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

// ---- 站点地图（sitemaps.org） ----
//
// /sitemap.xml 是索引，列出 ?part=site（首页、排行榜、条款页、版块）和 ?part=threads-N（主题按 ID 分段，
// 见 forum.SitemapChunkSize）。都放在站点根目录下：协议规定站点地图只能列它所在目录下面的地址。

const sitemapNS = "http://www.sitemaps.org/schemas/sitemap/0.9"

type sitemapLoc struct {
	Loc     string `xml:"loc"`
	LastMod string `xml:"lastmod,omitempty"`
}

type sitemapIndex struct {
	XMLName xml.Name     `xml:"sitemapindex"`
	NS      string       `xml:"xmlns,attr"`
	Maps    []sitemapLoc `xml:"sitemap"`
}

type urlSet struct {
	XMLName xml.Name     `xml:"urlset"`
	NS      string       `xml:"xmlns,attr"`
	URLs    []sitemapLoc `xml:"url"`
}

func (s *Server) sitemap(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	site, _ := s.siteURL(r)
	site = strings.TrimRight(site, "/")
	part := r.URL.Query().Get("part")
	var v any
	var mod time.Time
	switch {
	case part == "":
		chunks, err := s.sitemaps.get(ctx, struct{}{}, s.svc.SitemapChunks) // 要把所有主题的编号看一遍
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		idx := sitemapIndex{NS: sitemapNS, Maps: []sitemapLoc{{Loc: site + "/sitemap.xml?part=site"}}}
		for _, k := range chunks {
			idx.Maps = append(idx.Maps, sitemapLoc{Loc: site + "/sitemap.xml?part=threads-" + strconv.Itoa(k)})
		}
		v = idx
	case part == "site":
		boards, err := s.svc.ViewableBoards(ctx, nil)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		set := urlSet{NS: sitemapNS, URLs: []sitemapLoc{{Loc: site + "/"}, {Loc: site + "/top"}, {Loc: site + "/privacy"}, {Loc: site + "/terms"}}}
		if s.picsReady(ctx) {
			set.URLs = append(set.URLs, sitemapLoc{Loc: site + "/pics"})
		}
		for _, b := range boards {
			set.URLs = append(set.URLs, sitemapLoc{Loc: site + "/b/" + b.Slug})
		}
		v = set
	case strings.HasPrefix(part, "threads-"):
		k, err := strconv.Atoi(strings.TrimPrefix(part, "threads-"))
		if err != nil || k < 1 {
			s.notFound(w, r)
			return
		}
		entries, err := s.svc.SitemapThreads(ctx, k)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if len(entries) == 0 {
			s.notFound(w, r)
			return
		}
		set := urlSet{NS: sitemapNS, URLs: make([]sitemapLoc, len(entries))}
		for i, e := range entries {
			set.URLs[i] = sitemapLoc{Loc: site + "/t/" + strconv.Itoa(e.ID), LastMod: e.Updated.UTC().Format(time.RFC3339)}
			if e.Updated.After(mod) {
				mod = e.Updated
			}
		}
		v = set
	default:
		s.notFound(w, r)
		return
	}
	s.serveXML(w, r, "application/xml; charset=utf-8", v, mod, time.Hour)
}

// ---- Atom 订阅 ----

func (s *Server) feedHead(r *http.Request, page, title string) views.FeedHead {
	site, _ := s.siteURL(r)
	return views.FeedHead{
		Origin: strings.TrimRight(site, "/"), Self: r.URL.Path, Page: page,
		Title: title, Version: version.Version, Icon: s.siteIcon(r.Context()).url,
	}
}

// feedCtx 是渲染订阅用的 context：看的人当作游客，匿名主题里只显示代号。
func (s *Server) feedCtx(r *http.Request) *http.Request {
	return r.WithContext(views.WithAnon(r.Context(), nil, s.svc.ThreadAliases))
}

func (s *Server) siteFeed(w http.ResponseWriter, r *http.Request) {
	r = s.feedCtx(r)
	ctx := r.Context()
	ts, first, err := s.svc.FeedThreads(ctx, 0)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	site := s.siteName(r)
	h := s.feedHead(r, "/", i18n.T(ctx, "feed.site", site))
	h.Subtitle = s.site().Desc
	if h.Subtitle == "" {
		h.Subtitle = i18n.T(ctx, "site.desc")
	}
	a := views.ThreadsAtom(ctx, h, ts, first)
	s.serveXML(w, r, "application/atom+xml; charset=utf-8", a, a.Modified, 5*time.Minute)
}

// noFeed 表示那里要登录、要会员才能看：订阅阅读器登录不了，当作没有。
func noFeed(err error) bool {
	var gate *forum.VIPError
	return errors.Is(err, forum.ErrLogin) || errors.As(err, &gate)
}

func (s *Server) boardFeed(w http.ResponseWriter, r *http.Request) {
	r = s.feedCtx(r)
	ctx := r.Context()
	b, err := s.svc.BoardFor(ctx, r.PathValue("slug"), nil)
	if errors.Is(err, forum.ErrNotFound) && s.goneBoard(w, r, "/feed.xml") {
		return
	}
	if noFeed(err) {
		err = forum.ErrNotFound
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	ts, first, err := s.svc.FeedThreads(ctx, b.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	h := s.feedHead(r, "/b/"+b.Slug, i18n.T(ctx, "feed.board", b.Name, s.siteName(r)))
	h.Subtitle = b.Description
	a := views.ThreadsAtom(ctx, h, ts, first)
	s.serveXML(w, r, "application/atom+xml; charset=utf-8", a, a.Modified, 5*time.Minute)
}

func (s *Server) threadFeed(w http.ResponseWriter, r *http.Request) {
	r = s.feedCtx(r)
	ctx := r.Context()
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	t, err := s.svc.ThreadFor(ctx, id, nil) // 按游客看：删掉的、不是谁都能看的一律当作没有
	if noFeed(err) {
		err = forum.ErrNotFound
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	ps, err := s.svc.FeedPosts(ctx, t.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	h := s.feedHead(r, "/t/"+strconv.Itoa(t.ID), i18n.T(ctx, "feed.thread", t.Title))
	a := views.PostsAtom(ctx, h, t, ps)
	s.serveXML(w, r, "application/atom+xml; charset=utf-8", a, a.Modified, 5*time.Minute)
}

// serveXML 把 v 编成 XML 发出去。带上 ETag（内容的哈希）和 Last-Modified（mod 不为零时），
// 阅读器和搜索引擎下次带着它们来问、内容没变时回 304；HEAD 只回头部。maxAge 是缓存多久。
func (s *Server) serveXML(w http.ResponseWriter, r *http.Request, ctype string, v any, mod time.Time, maxAge time.Duration) {
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	if err := xml.NewEncoder(&buf).Encode(v); err != nil {
		s.serverError(w, r, err)
		return
	}
	buf.WriteByte('\n')
	sum := sha256.Sum256(buf.Bytes())
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:12])+`"`)
	// 没设置对外地址时，里面的地址是按请求的域名写的：不让 CDN、反向代理这些共享缓存存下来，
	// 免得有人用伪造的域名请求一次，别人就拿到指向那个域名的订阅。
	scope := "public"
	if s.baseURL() == "" {
		scope = "private"
	}
	w.Header().Set("Cache-Control", scope+", max-age="+strconv.Itoa(int(maxAge.Seconds())))
	if mod.Before(time.Unix(1, 0)) {
		mod = time.Time{} // 没有时间（空的订阅）时不发 Last-Modified
	}
	http.ServeContent(w, r, "", mod, bytes.NewReader(buf.Bytes()))
}
