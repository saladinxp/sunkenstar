package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/linkcard"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// ---- 链接卡片 ----
//
// 帖子页显示正文时，单独一行的网址换成卡片（见 markdown 包 solo.go、views 包 linkcard.go）：
//
//   - 站内的主题现查标题，看的人看不到那个版块时还是链接，不会漏出标题；
//   - 外面的网页看表里有没有抓来的（forum 包 linkcards.go），没有就排队去抓，这次先显示成链接。
//     页面隔几秒来问一次，抓到了就地换成卡片。
//
// 图片缩小以后存在本站：看帖的人不用去连那个网站，那边不知道谁在看。

const (
	cardWide    = 480 // 图片 3:2，高清屏上也够
	cardTall    = 320
	cardQueue   = 500              // 最多排着几个，满了就等下次有人看到
	cardWorkers = 2                // 同时去抓几个
	cardFresh   = 10 * time.Minute // 查过的在内存里记多久
	cardSeen    = 5000             // 最多记几个
	cardWait    = time.Minute      // 排上以后，页面最多等多久
)

type cardHub struct {
	queue chan string

	mu      sync.Mutex
	fetch   *linkcard.Fetcher
	seen    map[string]seenCard  // 按 forum.LinkHash
	pending map[string]time.Time // 排着的、正在抓的，从什么时候起
}

type seenCard struct {
	card *ent.LinkCard
	at   time.Time
}

func newCardHub(lang string) *cardHub {
	return &cardHub{queue: make(chan string, cardQueue), fetch: linkcard.New(userAgent, lang, nil), seen: map[string]seenCard{}, pending: map[string]time.Time{}}
}

func (h *cardHub) fetcher() *linkcard.Fetcher {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.fetch
}

func (h *cardHub) get(hash string) (*ent.LinkCard, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	x, ok := h.seen[hash]
	if !ok || time.Since(x.at) > cardFresh {
		return nil, false
	}
	return x.card, true
}

func (h *cardHub) put(hash string, c *ent.LinkCard) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.seen) >= cardSeen {
		h.seen = map[string]seenCard{}
	}
	h.seen[hash] = seenCard{c, time.Now()}
}

// ask 排队去抓。old 是刚才查到的（没有是 nil）。返回要不要让页面等着：排得太久了就不等，下次打开再看。
func (h *cardHub) ask(hash, link string, old *ent.LinkCard) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if x, ok := h.seen[hash]; ok && x.card != old {
		return true // 查完到现在这一会儿里刚好抓完了，页面再来问就有
	}
	if at, ok := h.pending[hash]; ok {
		return time.Since(at) < cardWait
	}
	select {
	case h.queue <- link:
		h.pending[hash] = time.Now()
		return true
	default:
		return false
	}
}

func (h *cardHub) done(hash string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.pending, hash)
}

// linkCards 给渲染用：这些网址各是一张什么样的卡片。r 是看的人的请求，start 为 false 时没抓过的不去抓（预览）。
func (s *Server) linkCards(r *http.Request) views.CardLookup {
	return func(ctx context.Context, links []string, start bool) map[string]views.LinkCard {
		if on, err := s.svc.LinkCardsOn(ctx); err != nil || !on {
			return nil
		}
		out := map[string]views.LinkCard{}
		cards := map[string]*ent.LinkCard{}
		var ask []string
		for _, l := range links {
			u, err := url.Parse(l)
			if err != nil {
				continue
			}
			if path, own := s.ownPath(r, u); own {
				if c, ok := s.insideCard(ctx, path, u.Fragment); ok {
					out[l] = c
				}
				continue
			}
			if !linkcard.Fetchable(u) {
				continue
			}
			if c, ok := s.cards.get(forum.LinkHash(l)); ok {
				cards[l] = c
			} else {
				ask = append(ask, l)
			}
		}
		found, err := s.svc.LinkCards(ctx, ask)
		if err != nil {
			if ctx.Err() == nil {
				s.log.Error("查链接卡片失败", "err", err)
			}
			return out
		}
		for _, l := range ask {
			h := forum.LinkHash(l)
			if cards[l] = found[h]; cards[l] != nil {
				s.cards.put(h, cards[l])
			}
		}
		for l, c := range cards {
			switch {
			case c != nil && c.Title != "":
				u, _ := url.Parse(l)
				out[l] = views.LinkCard{Title: c.Title, About: c.About, Image: c.Image, Host: strings.TrimPrefix(u.Hostname(), "www.")}
			case start && s.svc.LinkRefetch(c) && !s.svc.Gate().Frozen():
				if s.cards.ask(forum.LinkHash(l), l, c) {
					out[l] = views.LinkCard{Wait: true}
				}
			}
		}
		return out
	}
}

// ownPath 说明 u 是不是本站的，是的话返回站内的路径。
func (s *Server) ownPath(r *http.Request, u *url.URL) (string, bool) {
	site, _ := s.siteURL(r)
	own, err := url.Parse(site)
	if err != nil || !strings.EqualFold(u.Host, own.Host) && !strings.EqualFold(u.Host, r.Host) {
		return "", false
	}
	return strings.TrimPrefix(u.Path, s.base), true
}

// insideCard 是站内一个主题的卡片。看的人看不到的、删了的没有。
func (s *Server) insideCard(ctx context.Context, path, frag string) (views.LinkCard, bool) {
	kind, rest, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	id := atoi(rest, 0)
	if id <= 0 {
		return views.LinkCard{}, false
	}
	me := currentUser(ctx)
	floor := 0
	switch kind {
	case "t":
		if n, ok := strings.CutPrefix(frag, "f"); ok {
			floor = atoi(n, 0)
		}
	case "p":
		p, t, err := s.svc.PostFor(ctx, id, me)
		if err != nil || p.DeletedAt != nil {
			return views.LinkCard{}, false
		}
		id, floor = t.ID, p.Floor
	default:
		return views.LinkCard{}, false
	}
	t, err := s.svc.ThreadFor(ctx, id, me)
	if err != nil || t.DeletedAt != nil {
		return views.LinkCard{}, false
	}
	return views.InsideCard(ctx, t, floor), true
}

// cardLoop 在后台一个个去抓。
func (s *Server) cardLoop(ctx context.Context) {
	for range cardWorkers {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case link := <-s.cards.queue:
					s.fetchCard(ctx, link)
				}
			}
		}()
	}
}

func (s *Server) fetchCard(base context.Context, link string) {
	hash := forum.LinkHash(link)
	defer s.cards.done(hash)
	ctx, cancel := context.WithTimeout(base, time.Minute)
	defer cancel()
	f := s.cards.fetcher()
	var c *ent.LinkCard
	p, err := f.Fetch(ctx, link)
	switch {
	case base.Err() != nil:
		return // 程序正在退出，下次有人看到再抓
	case errors.Is(err, linkcard.ErrNone):
		c, err = s.svc.SaveLinkCard(ctx, link, "", "", "")
	case err != nil:
		s.log.Debug("网址没连上，过一阵再试", "err", err)
		c, err = s.svc.LinkCardLater(base, link) // ctx 可能已经超时了
	default:
		c, err = s.svc.SaveLinkCard(base, link, p.Title, p.About, s.cardImage(ctx, p.Image))
	}
	if err != nil {
		if base.Err() == nil && !errors.Is(err, db.ErrFrozen) {
			s.log.Error("记链接卡片失败", "err", err)
		}
		return
	}
	s.cards.put(hash, c)
}

// cardImage 把图缩小、存到本站，返回地址。做不成的（不是图片、太小、存不进去）就不要图。
func (s *Server) cardImage(ctx context.Context, data []byte) string {
	if len(data) == 0 {
		return ""
	}
	select {
	case s.imgSem <- struct{}{}:
	case <-ctx.Done():
		return ""
	}
	im, err := upload.CropThumb(data, cardWide, cardTall)
	<-s.imgSem
	if err != nil {
		return ""
	}
	x := s.ext()
	link, err := s.putPic(ctx, x.store, im.Key(s.svc.Now()), im.Data)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("保存链接卡片的图失败", "storage", x.cfg.UploadStorage, "err", err)
		}
		return ""
	}
	return link
}

// postBody 是 GET /p/{id}/body：正文里有网址正在抓时，页面隔几秒来看一次。还没好回 204，好了回整段正文，不用再来问（286）。
func (s *Server) postBody(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	p, t, err := s.svc.PostFor(ctx, id, currentUser(ctx))
	if err == nil && (t.DeletedAt != nil || p.DeletedAt != nil) {
		err = forum.ErrNotFound
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	noStore(w)
	look := s.linkCards(r)
	if views.CardsWaiting(look(ctx, views.CardLinks(p.BodyHTML), true)) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	v, err := s.viewerFor(r, t, []*ent.Post{p})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, 286, views.PostBody(t, p, v)) // 286 是 HTMX 的"不用再来了"
}

// cardsAdmin 是后台"图片和附件"页下面的开关。
func (s *Server) cardsAdmin(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	on := r.PostFormValue("on") == "1"
	if err := s.svc.SetLinkCards(r.Context(), currentUser(r.Context()), on); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员改了链接卡片", "user", currentUser(r.Context()).Username, "on", on)
	redirect(w, r, "/admin/storage?done=cards#cards")
}
