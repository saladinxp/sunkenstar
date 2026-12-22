package web

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"

	"sunkenstar/internal/i18n"
	"sunkenstar/internal/theme"
)

// 没登录的人看到的首页和版块页都一样，渲染好以后存十秒（SUNKENSTAR_GUEST_CACHE），十秒里不管来多少人都不再查数据库。
// 被搜索引擎、被别的网站带来一大波人时，扛住的是这一层。
//
// 登录的人不走这里：他们的页面带着未读数、屏蔽的人和看得到的版块，各不相同。帖子页也不用存：
// 它一次只查几条索引，本来就快，存了反而容易让人看到旧的回复。
//
// 管理员、版主做了什么（删帖、置顶、改设置）马上扔掉重算，见 withUser。

// guestPages 是最多存多少页。一页六十 KB 左右，加上压好的，五百页是 35 MB。
const guestPages = 500

// guestKey 是决定页面长什么样的所有东西。
type guestKey struct {
	uri                              string // 路径和参数，页面里的"登录后回到这里"要用
	origin                           string // 对外的地址
	lang, skin, theme, mode, density string
	notice                           string // 没关掉的公告
}

// guestPage 是存着的一页。它也当 http.ResponseWriter 用，渲染时把写给访客的都接住。
type guestPage struct {
	header http.Header
	status int
	body   bytes.Buffer
	gz     func() []byte // 压好的那一份，第一次有人要的时候压；nil 是不压
}

func (p *guestPage) Header() http.Header { return p.header }

func (p *guestPage) WriteHeader(status int) {
	if p.status == 0 {
		p.status = status
	}
}

func (p *guestPage) Write(b []byte) (int, error) {
	p.WriteHeader(http.StatusOK)
	return p.body.Write(b)
}

func (p *guestPage) send(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	for k, v := range p.header {
		h[k] = slices.Clone(v)
	}
	if p.gz != nil && acceptsGzip(r) {
		// 存着的一页只压一次，来多少人都发这一份
		z := p.gz()
		h.Add("Vary", "Accept-Encoding")
		h.Set("Content-Encoding", "gzip")
		h.Set("Content-Length", strconv.Itoa(len(z)))
		w.WriteHeader(p.status)
		_, _ = w.Write(z)
		return
	}
	if p.status != 0 {
		w.WriteHeader(p.status)
	}
	_, _ = w.Write(p.body.Bytes()) // 不能用 WriteTo，读过一次就空了
}

// notStored 是不能存的一页：跳转、出错的、带 Cookie 的。照样给等着的人，下次重新来。
type notStored struct{ page *guestPage }

func (notStored) Error() string { return "web: page not stored" }

// guestCached 是给没登录的人看的列表页：存着的直接给，没有就让 show 渲染一份存起来。别的请求照常交给 show。
func (s *Server) guestCached(w http.ResponseWriter, r *http.Request, show http.HandlerFunc) {
	if s.guest == nil || r.Method != http.MethodGet || currentUser(r.Context()) != nil || isHTMX(r) ||
		movingOf(r.Context()) != "" || !plainList(r) {
		show(w, r)
		return
	}
	site, _ := s.siteURL(r)
	key := guestKey{
		uri: r.URL.RequestURI(), origin: site,
		lang: i18n.Lang(r.Context()), theme: s.themeOf(r), mode: modeOf(r), density: densityOf(r),
	}
	var pack *theme.Pack
	if key.skin, pack = s.styleOf(r); pack != nil {
		key.skin = pack.CSSURL()
	}
	if n := s.noticeFor(r); n != nil {
		key.notice = n.ID()
	}
	p, err := s.guest.get(r.Context(), key, func(ctx context.Context) (*guestPage, error) {
		p := &guestPage{header: http.Header{}}
		show(p, r.WithContext(ctx))
		if p.status != http.StatusOK || p.header.Get("Set-Cookie") != "" {
			return nil, notStored{p}
		}
		p.gz = sync.OnceValue(func() []byte {
			if s.base == "" {
				return gzipBest(p.body.Bytes())
			}
			// 压过的那一层改不了里面的地址，先加好子路径
			return gzipBest((&basePath{prefix: s.base}).html(p.body.Bytes()))
		})
		return p, nil
	})
	var no notStored
	switch {
	case errors.As(err, &no):
		no.page.send(w, r)
	case err != nil:
		s.serverError(w, r, err)
	default:
		p.send(w, r)
	}
}

// plainList 表示地址里只有排序、页码和版块标签。带别的参数的（广告跟踪之类）不存：参数随便写一个就是新的一页，会把有用的挤掉。
func plainList(r *http.Request) bool {
	for k, v := range r.URL.Query() {
		if k != "sort" && k != "page" && (k != "tag" || !strings.HasPrefix(r.URL.Path, "/b/")) || len(v) != 1 {
			return false
		}
	}
	return true
}

// forgetGuest 让存着的列表页下次重算。
func (s *Server) forgetGuest() {
	if s.guest != nil {
		s.guest.forget()
	}
}
