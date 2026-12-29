package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/theme"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// 站长自己配的门面：自选颜色、logo、网站图标、自定义样式（"站名和外观"页），导航和页脚的链接、
// 备案号、友情链接（"导航和页脚"页），公告和关站（"公告和关站"页）。都存在数据库的 settings 表里，改了马上生效。

// look 是站长配的外观。读不出来时用默认的，不影响打开页面。
func (s *Server) look(ctx context.Context) forum.Look {
	l, err := s.svc.Look(ctx)
	if err != nil {
		s.log.Warn("读外观设置失败", "err", err)
	}
	return l
}

// dressUp 给每个页面填上站长配的门面。
func (s *Server) dressUp(r *http.Request, p *views.Page) {
	ctx := r.Context()
	p.Look = s.look(ctx)
	if p.Look.Icon == "" {
		p.IconURL, p.TouchIcon = s.siteIcon(ctx).url, s.appIconURL(ctx, "app-touch.png")
	}
	if p.Look.Color != "" {
		p.ColorCSS = colorURL(p.Look.Color)
	}
	if p.Look.CSS != "" {
		p.StyleCSS = "/site/style.css?v=" + cssVersion(p.Look.CSS)
	}
	var err error
	if p.Links, err = s.svc.SiteLinks(ctx); err != nil {
		s.log.Warn("读导航和页脚的设置失败", "err", err)
	}
	if n := s.noticeFor(r); n != nil {
		p.Notice = n
	}
	p.Closed = p.IsAdmin() && s.closed(ctx).On
}

// ---- 样式 ----

// lastColor 记着上次算的那个地址：一个站就一个颜色，每打开一页都要用。
var lastColor atomic.Pointer[[2]string]

// colorURL 是一个颜色配出来的整套配色的地址。带着版本号：同一个颜色，以后的版本配出来的可能不一样，不能一直用浏览器存着的。
func colorURL(color string) string {
	if p := lastColor.Load(); p != nil && p[0] == color {
		return p[1]
	}
	u := "/site/color.css?c=" + strings.TrimPrefix(color, "#") + "&v=" + cssVersion(theme.CustomCSS(color))
	lastColor.Store(&[2]string{color, u})
	return u
}

// siteColor 是一个颜色配出来的配色 GET /site/color.css?c=1e88e5。只看地址里的颜色，不读设置：后台挑颜色时当场看效果也用它（那时没有版本号）。
func (s *Server) siteColor(w http.ResponseWriter, r *http.Request) {
	css := theme.CustomCSS("#" + r.URL.Query().Get("c"))
	if css == "" {
		http.NotFound(w, r)
		return
	}
	sendCSS(w, css, r.URL.Query().Get("v") == cssVersion(css))
}

// cssVersion 是样式地址里的版本号，跟着内容变。
func cssVersion(css string) string {
	sum := sha256.Sum256([]byte(css))
	return hex.EncodeToString(sum[:5])
}

// siteStyle 是站长写的自定义样式 GET /site/style.css。版本号对得上才让人长期存着：改样式的时候正好开着页面的人，
// 会拿旧的版本号来要，给他存一年的话，以后改回原来那份，他（和 CDN）用的还是错的。
func (s *Server) siteStyle(w http.ResponseWriter, r *http.Request) {
	css := s.look(r.Context()).CSS
	sendCSS(w, css, r.URL.Query().Get("v") == cssVersion(css))
}

func sendCSS(w http.ResponseWriter, css string, forever bool) {
	sendText(w, "text/css; charset=utf-8", css, forever)
}

func sendText(w http.ResponseWriter, kind, body string, forever bool) {
	w.Header().Set("Content-Type", kind)
	if forever {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	_, _ = io.WriteString(w, body)
}

// favicon 是有的浏览器和爬虫直接来要的 /favicon.ico。
func (s *Server) favicon(w http.ResponseWriter, r *http.Request) {
	to := s.look(r.Context()).Icon
	if to == "" {
		to = s.siteIcon(r.Context()).url
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	http.Redirect(w, r, to, http.StatusFound)
}

// light 是站点默认配色白天的颜色，邮件和标签上的小图标用。不看访客自己选的配色。
func (s *Server) light(ctx context.Context) theme.Light {
	if c := s.look(ctx).Color; c != "" {
		if l, ok := theme.ParseLight(theme.CustomCSS(c), theme.Custom); ok {
			return l
		}
	}
	if l, ok := s.lights[s.site().Theme]; ok {
		return l
	}
	return s.lights[theme.Default]
}

// siteIcon 是没传网站图标时标签上的那个站标：static/favicon.svg 画的是默认配色，换成站点配色的颜色。
type siteIcon struct {
	color theme.Light
	svg   string
	url   string // 带版本号，跟着颜色变
}

func (s *Server) siteIcon(ctx context.Context) *siteIcon {
	to := s.light(ctx)
	if p := s.iconNow.Load(); p != nil && p.color == to {
		return p
	}
	from := s.lights[theme.Default]
	svg := strings.NewReplacer(from.Accent, to.Accent, from.Sea, to.Sea, from.OnAccent, to.OnAccent).Replace(s.iconSVG)
	p := &siteIcon{color: to, svg: svg, url: "/site/icon.svg?v=" + cssVersion(svg)}
	s.iconNow.Store(p)
	return p
}

// iconSVGFile 是那个站标 GET /site/icon.svg。版本号对得上才让人长期存着，同自定义样式。
func (s *Server) iconSVGFile(w http.ResponseWriter, r *http.Request) {
	p := s.siteIcon(r.Context())
	sendText(w, "image/svg+xml", p.svg, r.URL.Query().Get("v") == cssVersion(p.svg))
}

// lookLogo 保存 logo 和网站图标 POST /admin/site/logo。表单按顺序一段一段读，图片不存成临时文件。
func (s *Server) lookLogo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	var logo, icon string // 新传的
	fail := func(status int, key string, args ...any) {
		s.renderSiteAdmin(w, r, status, func(d *views.SiteData) { d.LogoErr = i18n.T(ctx, key, args...) })
	}
	limit := int64(maxFormBytes)
	if s.uploadEnabled() {
		limit = 2*s.uploadMax() + 1<<20
		slowBody(w, uploadTime)
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	pics := map[string]struct {
		to   *string
		make func(io.Reader, int64) (*upload.Image, error)
	}{"logo": {&logo, upload.Logo}, "icon": {&icon, upload.Avatar}}
	vals := map[string]string{}
	for range 16 {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		var big *http.MaxBytesError
		switch {
		case errors.As(err, &big):
			fail(http.StatusRequestEntityTooLarge, "upload.too_large", s.ext().cfg.UploadMaxMB)
			return
		case err != nil:
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		name := p.FormName()
		if p.FileName() == "" {
			b, err := io.ReadAll(io.LimitReader(p, heroFieldMax))
			if err != nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			vals[name] = strings.TrimSpace(string(b))
			continue
		}
		pic, ok := pics[name]
		if !ok {
			continue
		}
		if !s.uploadEnabled() {
			fail(http.StatusNotFound, "upload.disabled")
			return
		}
		saved, uerr := s.saveImageAs(ctx, u, p, pic.make)
		if uerr != nil {
			if uerr.status != 0 {
				fail(uerr.status, uerr.key, uerr.args...)
			}
			return
		}
		*pic.to = saved.URL
	}
	// 图片可能传了好一会儿，传完再读现在的设置，这中间改的颜色、样式不会被盖掉。
	s.lookMu.Lock()
	defer s.lookMu.Unlock()
	next := s.look(ctx)
	// 去掉的勾和新选的图片都有时，听图片的：选了图片就是想换。
	if logo != "" || vals["logo_off"] == "1" {
		next.Logo = logo
	}
	if icon != "" || vals["icon_off"] == "1" {
		next.Icon = icon
	}
	next.LogoOnly = vals["logo_only"] == "1" && next.Logo != ""
	if err := s.svc.SetLook(ctx, u, next); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员改了 logo 和网站图标", "user", u.Username, "logo", next.Logo, "icon", next.Icon)
	redirect(w, r, "/admin/site?done=1")
}

// cssFormBytes 是自定义样式的表单最大多大：中文注释编码以后会长到三倍。
const cssFormBytes = 4 * forum.MaxCSS

// lookCSS 保存自定义样式 POST /admin/site/css。
func (s *Server) lookCSS(w http.ResponseWriter, r *http.Request) {
	if !s.parseFormLimit(w, r, cssFormBytes) {
		return
	}
	ctx := r.Context()
	s.lookMu.Lock()
	next := s.look(ctx)
	next.CSS = r.PostForm.Get("css")
	err := s.svc.SetLook(ctx, currentUser(ctx), next)
	s.lookMu.Unlock()
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.renderSiteAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.SiteData) { d.CSS, d.Errors = next.CSS, fe })
	case err != nil:
		s.handleErr(w, r, err)
	default:
		s.log.Info("管理员改了自定义样式", "user", currentUser(ctx).Username, "bytes", len(next.CSS))
		redirect(w, r, "/admin/site?done=1")
	}
}

// ---- 导航和页脚 ----

func (s *Server) linksAdmin(w http.ResponseWriter, r *http.Request) {
	l, err := s.svc.SiteLinks(r.Context())
	if err != nil {
		s.log.Error("读导航和页脚的设置失败", "err", err) // 存的内容坏了：照样打开，重新填就好
	}
	s.renderLinksAdmin(w, r, http.StatusOK, views.LinksAdminData{Form: l.Input(), Done: r.URL.Query().Get("done") == "1"})
}

func (s *Server) renderLinksAdmin(w http.ResponseWriter, r *http.Request, status int, d views.LinksAdminData) {
	s.render(w, r, status, views.LinksAdminPage(s.page(r, i18n.T(r.Context(), "links.heading")), d))
}

func (s *Server) linksSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseFormLimit(w, r, 256<<10) {
		return
	}
	ctx := r.Context()
	f := r.PostForm
	in := forum.LinksInput{
		Nav: f.Get("nav"), Foot: f.Get("foot"), Friends: f.Get("friends"),
		ICP: f.Get("icp"), Police: f.Get("police"), Copyright: f.Get("copyright"),
	}
	err := s.svc.SetSiteLinks(ctx, currentUser(ctx), in)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.renderLinksAdmin(w, r, http.StatusUnprocessableEntity, views.LinksAdminData{Form: in, Errors: fe})
	case err != nil:
		s.handleErr(w, r, err)
	default:
		s.log.Info("管理员改了导航和页脚", "user", currentUser(ctx).Username)
		redirect(w, r, "/admin/links?done=1")
	}
}

// ---- 公告 ----

// noticeCookie 记着关掉的是哪条公告。公告改了内容就是新的一条，会再显示。
const noticeCookie = "notice"

// noticeFor 是这个人现在该看到的公告，没有就是 nil。
func (s *Server) noticeFor(r *http.Request) *forum.Notice {
	n, err := s.svc.Notice(r.Context())
	if err != nil {
		s.log.Warn("读公告失败", "err", err)
	}
	if !n.Showing(s.svc.Now()) || n.Members && currentUser(r.Context()) == nil {
		return nil
	}
	if c, err := r.Cookie(noticeCookie); err == nil && c.Value == n.ID() && !n.Warn {
		return nil
	}
	return &n
}

// noticeClose 关掉公告 POST /notice/close。页面脚本自己记 Cookie、不刷新页面，这里给没开脚本的人用。
func (s *Server) noticeClose(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	id := r.PostForm.Get("id")
	if len(id) > 32 || strings.Trim(id, "0123456789abcdef") != "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: noticeCookie, Value: id, Path: "/", MaxAge: 180 * 24 * 3600,
		Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
	redirect(w, r, safeNext(r.PostForm.Get("next")))
}

// noticeTime 是表单里时间的写法（<input type="datetime-local">），按站点的时区。
const noticeTime = "2006-01-02T15:04"

func (s *Server) noticeAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderNoticeAdmin(w, r, http.StatusOK, nil)
}

// renderNoticeAdmin 显示"公告和关站"。fill 用来填上没存成的表单。
func (s *Server) renderNoticeAdmin(w http.ResponseWriter, r *http.Request, status int, fill func(*views.NoticeAdminData)) {
	ctx := r.Context()
	n, err := s.svc.Notice(ctx)
	if err != nil {
		s.log.Error("读公告失败", "err", err)
	}
	c := s.closed(ctx)
	now := s.svc.LocalNow()
	local := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.In(now.Location()).Format(noticeTime)
	}
	d := views.NoticeAdminData{Form: n, From: local(n.From), Until: local(n.Until), Closed: c, Clock: now, Done: r.URL.Query().Get("done")}
	switch {
	case !n.On:
	case n.Showing(now):
		d.State = "on"
	case now.Before(n.From):
		d.State = "wait"
	default:
		d.State = "over"
	}
	if fill != nil {
		fill(&d)
	}
	s.render(w, r, status, views.NoticeAdminPage(s.page(r, i18n.T(ctx, "notice.heading")), d))
}

func (s *Server) noticeSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	f := r.PostForm
	n := forum.Notice{
		On: f.Get("on") == "1", Text: f.Get("text"), LinkText: f.Get("link_text"), LinkURL: f.Get("link_url"),
		Warn: f.Get("warn") == "1", Members: f.Get("members") == "1",
	}
	fe := forum.FormError{}
	when := func(field string) time.Time {
		v := strings.TrimSpace(f.Get(field))
		if v == "" {
			return time.Time{}
		}
		t, err := time.ParseInLocation(noticeTime, v, s.svc.LocalNow().Location())
		if err != nil {
			// 有的浏览器带着秒
			if t, err = time.ParseInLocation(noticeTime+":05", v, s.svc.LocalNow().Location()); err != nil {
				fe[field] = "err.notice_time"
			}
		}
		return t
	}
	// "马上""7 天"这些不用填时间；没有这两项的（选了定个时间）看填的
	if f.Get("start") != "now" {
		n.From = when("from")
	}
	if days, err := strconv.Atoi(f.Get("last")); err == nil && slices.Contains(views.NoticeDays, days) {
		from := n.From
		if from.IsZero() {
			from = s.svc.LocalNow().Truncate(time.Minute)
		}
		n.Until = from.AddDate(0, 0, days)
	} else if f.Get("last") != "ever" {
		n.Until = when("until")
	}
	var err error = fe
	if len(fe) == 0 {
		err = s.svc.SetNotice(ctx, currentUser(ctx), n)
	}
	switch {
	case errors.As(err, &fe):
		s.renderNoticeAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.NoticeAdminData) {
			d.Form, d.From, d.Until, d.Start, d.Last, d.Errors = n, f.Get("from"), f.Get("until"), f.Get("start"), f.Get("last"), fe
			d.State = ""
		})
	case err != nil:
		s.handleErr(w, r, err)
	default:
		s.log.Info("管理员改了公告", "user", currentUser(ctx).Username, "on", n.On)
		redirect(w, r, "/admin/notice?done=notice")
	}
}

// ---- 关站维护 ----

func (s *Server) closed(ctx context.Context) forum.Closed {
	c, err := s.svc.Closed(ctx)
	if err != nil {
		s.log.Warn("读关站设置失败", "err", err)
	}
	return c
}

func (s *Server) closedSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	c := forum.Closed{On: r.PostForm.Get("closed") == "1", Text: r.PostForm.Get("closed_text")}
	err := s.svc.SetClosed(ctx, currentUser(ctx), c)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.renderNoticeAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.NoticeAdminData) { d.Closed, d.Errors = c, fe })
	case err != nil:
		s.handleErr(w, r, err)
	default:
		s.log.Info("管理员改了关站维护", "user", currentUser(ctx).Username, "on", c.On)
		redirect(w, r, "/admin/notice?done=closed")
	}
}

// closedOpen 是关站时别人也能打开的地址：样式和图片、登录（管理员要登录进来）、条款、开放接口（令牌是管理员给的）、搬家和健康检查。
var closedOpen = []string{
	"/static/", "/site/", "/uploads/", "/captcha/", "/lang/", "/mode/", "/migrate/", apiPrefix,
	"/login", "/logout", "/oauth/", "/forgot", "/reset/", "/mail/off/", "/privacy", "/terms", "/healthz", "/favicon.ico", "/robots.txt", "/manifest.webmanifest", "/sw.js",
}

// closedGuard 在关站时只让管理员进，别人看到一页说明（503，搜索引擎知道是暂时的，不会删掉收录）。
func (s *Server) closedGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		u := currentUser(ctx)
		if u != nil && u.Role == user.RoleAdmin || strings.HasPrefix(r.URL.Path, "/static/") {
			next.ServeHTTP(w, r)
			return
		}
		c := s.closed(ctx)
		if !c.On {
			next.ServeHTTP(w, r)
			return
		}
		if openPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Retry-After", "600")
		w.Header().Set("Cache-Control", "no-store")
		p := s.page(r, i18n.T(ctx, "closed.title"))
		p.Bare, p.NoIndex = true, true
		p.Notice = nil
		text := c.Text
		if text == "" {
			text = i18n.T(ctx, "closed.body")
		}
		s.render(w, r, http.StatusServiceUnavailable, views.StopPage(p, "MAINTENANCE", i18n.T(ctx, "closed.title"), text, "/login?next="+url.QueryEscape("/")))
	})
}
