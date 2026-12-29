package web

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/hook"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/version"
	"sunkenstar/internal/web/views"
)

// 外接应用的卡片：在首页、帖子里、个人主页上画出来，按钮按下去替用户去问应用（见 forum 包 appcards.go）。
//
//	浏览器 → 论坛 POST /apps/cards/{id}/press → 应用登记的地址
//
// 浏览器从头到尾只和论坛说话。发给应用的和群通知是同一个格式、同一种签名，密钥是应用密钥的 SHA-256
// （库里只有它）。应用回一张卡片，只给按的人看；要换大家看的那张，它自己先调 set_card。
//
// 一次点击有一个编号，应用拿它当扣星砂的 key：没收到回话时用户再试一次还是这个编号，就不会扣两次。

const (
	askWait     = 8 * time.Second // 问一次最多等多久
	askMost     = 20              // 一个应用同时最多问几个
	askReply    = 64 << 10
	askPing     = 5 * time.Minute  // 多久看一次应用还在不在
	wakeGap     = 5 * time.Second  // 它自己来说话了，离上次看至少隔这么久
	appsFresh   = 30 * time.Second // 能露面的应用记多久，后台一改马上重看
	cardEvPress = "card.pressed"
	cardEvPlace = "card.placed"
	cardEvTake  = "card.removed"
)

// appHub 记着每个应用现在答不答话，只在内存里，重启了重新看。
type appHub struct {
	client *http.Client
	shown  *cache[struct{}, []*ent.App]

	mu     sync.Mutex
	state  map[int]*appState
	busy   map[string]bool // 谁在按哪一张：一次一下
	asking map[int]int     // 每个应用现在有几个在等
}

type appState struct {
	down   bool
	why    string // 没答好是为什么（文案键），答好了就清掉
	at     time.Time
	pinged time.Time
	waking bool // 它刚来说过话，过一会儿就去看
}

func newAppHub() *appHub {
	c := hook.NewClient()
	c.Timeout = askWait
	return &appHub{
		client: c, shown: newCache[struct{}, []*ent.App](appsFresh, 2, 1),
		state: map[int]*appState{}, busy: map[string]bool{}, asking: map[int]int{},
	}
}

func (h *appHub) of(id int) appState {
	h.mu.Lock()
	defer h.mu.Unlock()
	if st := h.state[id]; st != nil {
		return *st
	}
	return appState{}
}

func (h *appHub) edit(id int, fn func(*appState)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.state[id]
	if st == nil {
		st = &appState{}
		h.state[id] = st
	}
	fn(st)
}

// enter 占住一个位置，占不到返回 false：同一个人在同一张卡片上的上一下还没回来，或者这个应用正忙着。
func (h *appHub) enter(app int, who string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.busy[who] || h.asking[app] >= askMost {
		return false
	}
	h.busy[who] = true
	h.asking[app]++
	return true
}

func (h *appHub) leave(app int, who string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.busy, who)
	if h.asking[app]--; h.asking[app] <= 0 {
		delete(h.asking, app)
	}
}

// ---- 问应用 ----

// askErr 是没问成。why 是给站长看的原因；sent 是话已经送出去了，应用可能做了，只是没听到回话；down 是它像是没开着。
type askErr struct {
	why        string
	sent, down bool
}

func (e *askErr) Error() string { return "app: " + e.why }

// askApp 把一件事告诉应用，返回它回的话。
func (s *Server) askApp(ctx context.Context, a *ent.App, event, id string, data any) ([]byte, *askErr) {
	msg := hookBody{Event: event, ID: id, Time: s.svc.Now().UTC().Truncate(time.Second), Site: hookSite{Name: s.site().Name, URL: s.hookURL("/")}, Data: data}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(msg); err != nil {
		return nil, &askErr{why: err.Error()}
	}
	body := bytes.TrimSpace(b.Bytes())
	ctx, cancel := context.WithTimeout(ctx, askWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.CardURL, bytes.NewReader(body))
	if err != nil {
		return nil, &askErr{why: "err.app_url"}
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "SunkenStar/"+version.Version)
	req.Header.Set("X-SunkenStar-Event", event)
	req.Header.Set("X-SunkenStar-Delivery", id)
	req.Header.Set("X-SunkenStar-Signature", hook.Sign(a.KeyHash, body))
	// 接着用上次的连接时，对方可能刚好把它关了（不少程序空闲 5 秒就关），读到的是"断了"。编号是同一个，重发不会扣两次，
	// 让 net/http 自己换一条连接再发；值是 nil 的头不会真的发出去
	req.Header["Idempotency-Key"] = nil
	res, err := s.apps.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		var op *net.OpError
		dial := errors.As(err, &op) && op.Op == "dial"
		if errors.Is(err, context.DeadlineExceeded) || timedOut(err) {
			return nil, &askErr{why: i18n.With("card.why_slow", strconv.Itoa(int(askWait/time.Second))), sent: !dial, down: true}
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			return nil, &askErr{why: "card.why_off", down: true}
		}
		return nil, &askErr{why: i18n.With("card.why_net", err.Error()), sent: !dial, down: true}
	}
	defer res.Body.Close()
	out, err := io.ReadAll(io.LimitReader(res.Body, askReply+1))
	switch {
	case res.StatusCode < 200 || res.StatusCode > 299:
		return nil, &askErr{why: i18n.With("card.why_status", strconv.Itoa(res.StatusCode)), sent: true, down: res.StatusCode >= 500}
	case err != nil:
		return nil, &askErr{why: i18n.With("card.why_net", err.Error()), sent: true, down: true}
	case len(out) > askReply:
		return nil, &askErr{why: "card.why_big", sent: true}
	}
	return out, nil
}

func timedOut(err error) bool {
	var t interface{ Timeout() bool }
	return errors.As(err, &t) && t.Timeout()
}

// answered 记下应用刚才答得怎么样。
func (s *Server) answered(a *ent.App, e *askErr) {
	was := s.apps.of(a.ID)
	s.apps.edit(a.ID, func(st *appState) {
		if e == nil {
			*st = appState{pinged: st.pinged}
			return
		}
		st.down, st.why, st.at = e.down, e.why, s.svc.Now()
	})
	if was.down != (e != nil && e.down) {
		s.forgetGuest() // 给游客存着的页面上，卡片也跟着变灰、亮回来
	}
	if e != nil && e.down && !was.down {
		s.log.Warn("外接应用没有回应，卡片先变灰", "app", a.Name, "why", views.CardWhy(context.Background(), e.why))
	}
}

// pingApp 看看应用还在不在。
func (s *Server) pingApp(ctx context.Context, a *ent.App) *askErr {
	s.apps.edit(a.ID, func(st *appState) { st.pinged = s.svc.Now() })
	_, e := s.askApp(ctx, a, forum.HookPing, "ping_"+randomKey(), struct{}{})
	if e != nil {
		s.answered(a, e)
		return e
	}
	if s.apps.of(a.ID).down { // 上次按按钮时回得不对的原因留着，那不是"没开着"
		s.answered(a, nil)
	}
	return nil
}

// wakeApp 是应用自己来说话了，论坛却还当它没开着：去看一眼，不等下一分钟。刚看过的隔几秒再看
// （站长先存好设置再把程序开起来，就是这样），它一直发也不会一直去问。
func (s *Server) wakeApp(a *ent.App) {
	if a.CardURL == "" {
		return
	}
	var wait time.Duration
	ask := false
	s.apps.edit(a.ID, func(st *appState) {
		if st.down && !st.waking {
			ask, st.waking = true, true
			wait = min(wakeGap, max(0, wakeGap-s.svc.Now().Sub(st.pinged)))
		}
	})
	if !ask {
		return
	}
	time.AfterFunc(wait, func() {
		defer s.apps.edit(a.ID, func(st *appState) { st.waking = false })
		_ = s.pingApp(context.Background(), a)
	})
}

// cardsLoop 一直看着有按钮的应用还在不在：停了的，别等有人按了才知道。停着的一分钟看一次，好了马上亮回来。
func (s *Server) cardsLoop(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		apps, err := s.shownApps(ctx)
		if err != nil && ctx.Err() == nil {
			s.log.Warn("读外接应用失败", "err", err)
		}
		var wg sync.WaitGroup
		for _, a := range apps {
			st := s.apps.of(a.ID)
			if a.CardURL == "" || !st.down && s.svc.Now().Sub(st.pinged) < askPing {
				continue
			}
			wg.Go(func() { s.pingApp(ctx, a) })
		}
		wg.Wait()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func randomKey() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ---- 画 ----

// shownApps 是现在能露面的应用。每一页都要问，所以记一小会儿；大多数站是空的，后面就什么都不用查。
func (s *Server) shownApps(ctx context.Context) ([]*ent.App, error) {
	return s.apps.shown.get(ctx, struct{}{}, s.svc.ShownApps)
}

// forgetApps 让改了的应用马上算数。
func (s *Server) forgetApps() {
	s.apps.shown.forget()
	s.forgetGuest()
}

// drawn 是画出来要的那些：应用在不在、看的人能做什么。
func (s *Server) drawn(v *forum.CardView, u *ent.User) *views.AppCard {
	if v == nil {
		return nil
	}
	return &views.AppCard{CardView: v, Down: s.apps.of(v.App.ID).down, LoggedIn: u != nil, Zone: s.svc.LocalNow().Location()}
}

// homeCards 是首页上的卡片。读不出来时首页照常，只是没有卡片。
func (s *Server) homeCards(ctx context.Context) []*views.AppCard {
	u := currentUser(ctx)
	apps, err := s.shownApps(ctx)
	if err == nil && len(apps) > 0 {
		var vs []*forum.CardView
		if vs, err = s.svc.HomeCards(ctx, apps, u); err == nil {
			out := make([]*views.AppCard, len(vs))
			for i, v := range vs {
				out[i] = s.drawn(v, u)
			}
			return out
		}
	}
	if err != nil && ctx.Err() == nil {
		s.log.Warn("读应用卡片失败", "err", err)
	}
	return nil
}

// threadCard 是帖子里的那张，can 是楼主现在还能不能放一张。
func (s *Server) threadCard(ctx context.Context, t *ent.Thread, u *ent.User) (c *views.AppCard, can bool) {
	apps, err := s.shownApps(ctx)
	if err == nil && len(apps) > 0 {
		var v *forum.CardView
		if v, err = s.svc.ThreadCard(ctx, apps, t.ID, u); err == nil {
			if c = s.drawn(v, u); c != nil {
				c.CanTake = u != nil && (u.ID == t.AuthorID || forum.CanModerateThread(u, t))
			}
			return c, v == nil && forum.CanPlaceCard(u, t) && len(threadApps(apps, u)) > 0
		}
	}
	if err != nil && ctx.Err() == nil {
		s.log.Warn("读应用卡片失败", "err", err)
	}
	return nil, false
}

// threadApps 是 u 能放进帖子里的应用。
func threadApps(apps []*ent.App, u *ent.User) []*ent.App {
	return slices.DeleteFunc(slices.Clone(apps), func(a *ent.App) bool {
		return !forum.AppIn(a, forum.PlaceThread) || !forum.AppSeen(a, u)
	})
}

// userCards 是个人主页上"在玩什么"的几行。
func (s *Server) userCards(ctx context.Context, owner int) []*views.AppCard {
	u := currentUser(ctx)
	apps, err := s.shownApps(ctx)
	if err == nil && len(apps) > 0 {
		var vs []*forum.CardView
		if vs, err = s.svc.UserCards(ctx, apps, owner, u); err == nil {
			out := make([]*views.AppCard, len(vs))
			for i, v := range vs {
				out[i] = s.drawn(v, u)
			}
			return out
		}
	}
	if err != nil && ctx.Err() == nil {
		s.log.Warn("读应用卡片失败", "err", err)
	}
	return nil
}

// ---- 按一下 ----

// cardAt 找 {id} 那张卡片，找不到、看不到的已经回过话了，返回 nil。
func (s *Server) cardAt(w http.ResponseWriter, r *http.Request, id int) (*views.AppCard, *ent.Thread) {
	ctx, u := r.Context(), currentUser(r.Context())
	apps, err := s.shownApps(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return nil, nil
	}
	v, err := s.svc.Card(ctx, apps, id, u)
	if err != nil {
		s.handleErr(w, r, err)
		return nil, nil
	}
	var t *ent.Thread
	c := s.drawn(v, u)
	if v.Thread != 0 {
		if t, err = s.svc.ThreadFor(ctx, v.Thread, u); err != nil { // 看不到那个主题的，也看不到里面的卡片
			s.handleErr(w, r, err)
			return nil, nil
		}
		c.CanTake = u != nil && (u.ID == t.AuthorID || forum.CanModerateThread(u, t))
	}
	return c, t
}

// showCard 回一张卡片：在页面上点的只换那一块，没开 JS 的给一整页。
func (s *Server) showCard(w http.ResponseWriter, r *http.Request, c *views.AppCard) {
	w.Header().Set("Cache-Control", "no-store")
	if isHTMX(r) {
		s.render(w, r, http.StatusOK, views.AppCardBox(c))
		return
	}
	back := "/"
	if c.Thread != 0 {
		back = views.ThreadURL(c.Thread)
	}
	s.render(w, r, http.StatusOK, views.AppCardPage(s.page(r, c.App.Name), c, back))
}

// pressData 是按了按钮时发给应用的。
type pressData struct {
	Card   pressCard  `json:"card"`
	Button string     `json:"button,omitempty"`
	Member memberJSON `json:"member"`
}

type pressCard struct {
	ID     int             `json:"id"`
	Place  string          `json:"place"`
	Thread *hookThreadData `json:"thread,omitempty"`
}

// pressReply 是应用回的。
type pressReply struct {
	Card    json.RawMessage `json:"card"`    // 给按的人看的，不写就还是大家看的那张
	Minutes int             `json:"minutes"` // 给他留多久，不写就只这一下，刷新了看回大家的
	Need    int             `json:"need"`    // 星砂不够，一共要多少：论坛写好怎么说
}

// cardPress 是 POST /apps/cards/{id}/press。
func (s *Server) cardPress(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	c, t := s.cardAt(w, r, id)
	if c == nil {
		return
	}
	ctx, u, a, do := r.Context(), currentUser(r.Context()), c.App, r.PostForm.Get("do")
	b, ok := c.Find(do)
	if !ok || c.Stale || a.CardURL == "" { // 刚换了内容，没有这个按钮了，给他看新的
		s.showCard(w, r, c)
		return
	}
	c.Press = b
	g, err := s.svc.Grant(ctx, u.ID, a.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !forum.GrantCovers(g, a) {
		if r.PostForm.Get("agree") != "1" {
			c.State = views.CardAsk
			s.showCard(w, r, c)
			return
		}
		if err := s.svc.AllowApp(ctx, u, a); err != nil {
			s.handleErr(w, r, err)
			return
		}
		s.log.Info("用户在卡片上同意了应用", "user", u.Username, "app", a.Name)
	}
	if !s.allowMe(s.cardLimit, r) {
		s.errorPage(w, r, http.StatusTooManyRequests)
		return
	}
	who := strconv.Itoa(u.ID) + "/" + strconv.Itoa(c.ID)
	if !s.apps.enter(a.ID, who) {
		s.errorPage(w, r, http.StatusTooManyRequests)
		return
	}
	defer s.apps.leave(a.ID, who)

	c.Key = r.PostForm.Get("key")
	if !s.pressKeyOK(c.Key, who, do) {
		c.Key = s.pressKey(who, do)
	}
	start := s.svc.Now()
	m, err := s.memberFor(ctx, r, a, u)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	data := pressData{Card: s.pressCard(r, c.CardView, t), Button: do, Member: m}
	// 他中途关了页面也问完：应用可能已经扣了，结果要记得下来。
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*askWait)
	defer cancel()
	raw, bad := s.askApp(bg, a, cardEvPress, c.Key, data)
	var next *views.AppCard
	if bad == nil {
		if next, bad, err = s.pressed(bg, c, t, u, raw); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.answered(a, bad)
	if bad == nil {
		s.showCard(w, r, next)
		return
	}
	c.State, c.Sent = views.CardFail, bad.sent
	if c.Coins = slices.Contains(m.Allowed, forum.ScopeCoins); c.Coins {
		if c.Charged, err = s.svc.AppCharged(bg, a, u.ID, c.Key, start); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.showCard(w, r, c)
}

func (s *Server) pressCard(r *http.Request, v *forum.CardView, t *ent.Thread) pressCard {
	x := pressCard{ID: v.ID, Place: v.Place}
	if t != nil {
		x.Thread = s.hookThread(r.Context(), t)
		x.Thread.URL = s.absURL(r, views.ThreadURL(t.ID)) // 有请求在，没设对外地址也知道网址
	}
	return x
}

// pressed 照应用回的话换成下一张卡片。回得不对的返回 askErr。
func (s *Server) pressed(ctx context.Context, c *views.AppCard, t *ent.Thread, u *ent.User, raw []byte) (*views.AppCard, *askErr, error) {
	var re pressReply
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &re); err != nil {
			return nil, &askErr{why: "card.why_json", sent: true}, nil
		}
	}
	if re.Need > 0 {
		me, err := s.svc.Member(ctx, u.ID)
		if err != nil {
			return nil, nil, err
		}
		next := *c
		next.State, next.Need, next.Have, next.CanCheckin = views.CardPoor, re.Need, me.Coins, s.svc.CanCheckin(me)
		return &next, nil, nil
	}
	var card *forum.Card
	if len(re.Card) > 0 && string(re.Card) != "null" {
		var err error
		if card, err = forum.ParseCard(c.App, re.Card); err == nil {
			if re.Minutes > 0 {
				at := forum.CardAt{Place: c.Place, Thread: c.Thread, Viewer: u.ID}
				_, err = s.svc.SetCard(ctx, c.App, at, card, cardUntil(s.svc.Now(), at, re.Minutes))
			} else {
				err = s.svc.CardImage(ctx, c.App, card)
			}
		}
		if err != nil {
			why, err := badCard(err)
			return nil, why, err
		}
	}
	apps, err := s.shownApps(ctx)
	if err != nil {
		return nil, nil, err
	}
	v, err := s.svc.Card(ctx, apps, c.ID, u)
	if errors.Is(err, forum.ErrNotFound) { // 问的时候刚好被拿掉了
		next := *c
		next.State = views.CardGone
		return &next, nil, nil
	}
	if err == nil && card != nil && re.Minutes <= 0 {
		v, err = s.svc.CardWith(ctx, v, card, u)
	}
	if err != nil {
		return nil, nil, err
	}
	next := s.drawn(v, u)
	next.Down, next.CanTake, next.Fresh = false, c.CanTake, true
	return next, nil, nil
}

// badCard 把卡片不对的原因写成一句给站长和写应用的人看。
func badCard(err error) (*askErr, error) {
	var fe forum.FormError
	if !errors.As(err, &fe) {
		if errors.Is(err, forum.ErrAppPlace) || errors.Is(err, forum.ErrAppSlot) {
			return &askErr{why: "api.err.place", sent: true}, nil
		}
		return nil, err
	}
	keys := make([]string, 0, len(fe))
	for k := range fe {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return &askErr{why: i18n.With("card.why_card", keys[0]+i18n.ArgSep+fe[keys[0]]), sent: true}, nil
}

// pressKey 是一次点击的编号。后半截是签名：再试一次时页面带回来的，得是论坛自己给这个人、这个按钮的。
func (s *Server) pressKey(who, do string) string {
	k := "press_" + randomKey()
	return k + s.pressMAC(k, who, do)
}

func (s *Server) pressMAC(k, who, do string) string {
	m := hmac.New(sha256.New, s.liveKey)
	m.Write([]byte("card\x00" + k + "\x00" + who + "\x00" + do))
	return hex.EncodeToString(m.Sum(nil)[:8])
}

func (s *Server) pressKeyOK(key, who, do string) bool {
	n := len(key) - 16
	return n > 0 && strings.HasPrefix(key, "press_") && hmac.Equal([]byte(key[n:]), []byte(s.pressMAC(key[:n], who, do)))
}

// cardShow 是 GET /apps/cards/{id}：问同意的时候点了"算了"、收起来又放回来，换回平时的样子。
func (s *Server) cardShow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if c, _ := s.cardAt(w, r, id); c != nil {
		s.showCard(w, r, c)
	}
}

// ---- 收起来、它能做什么 ----

// appHide 是 POST /apps/{id}/hide：不想再看到这个应用的卡片。show=1 是放回来。
func (s *Server) appHide(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	show := r.PostForm.Get("show") == "1"
	if err := s.svc.HideApp(r.Context(), currentUser(r.Context()).ID, id, !show); err != nil {
		s.handleErr(w, r, err)
		return
	}
	card := atoi(r.PostForm.Get("card"), 0)
	if !isHTMX(r) || card == 0 {
		http.Redirect(w, r, "/settings/security?app="+map[bool]string{true: "shown", false: "hidden"}[show]+"#apps", http.StatusSeeOther)
		return
	}
	c, _ := s.cardAt(w, r, card)
	if c == nil {
		return
	}
	if !show {
		c.State = views.CardHidden
	}
	s.showCard(w, r, c)
}

// appAbout 是 GET /apps/{id}：这个应用是谁的、能做什么、你同意过什么。看得到它的卡片、同意过它的人才打得开。
func (s *Server) appAbout(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), currentUser(r.Context())
	a, err := s.svc.App(ctx, id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	d := views.AppAbout{App: a, Site: s.siteName(r)}
	if u != nil {
		if d.Grant, err = s.svc.Grant(ctx, u.ID, a.ID); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	apps, err := s.shownApps(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seen := slices.ContainsFunc(apps, func(x *ent.App) bool { return x.ID == id && forum.AppSeen(x, u) })
	if !seen && d.Grant == nil {
		s.notFound(w, r)
		return
	}
	p := s.page(r, a.Name)
	p.NoIndex = true
	s.render(w, r, http.StatusOK, views.AppAboutPage(p, d))
}

// grantShow 是在自己主页上露不露出一个应用的那一行 POST /settings/apps/{id}/card。
func (s *Server) grantShow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	show := r.PostForm.Get("show") == "1"
	if err := s.svc.ShowProfileCard(r.Context(), currentUser(r.Context()).ID, id, show); err != nil && !errors.Is(err, forum.ErrNotFound) {
		s.handleErr(w, r, err)
		return
	}
	http.Redirect(w, r, "/settings/security?app="+map[bool]string{true: "card_on", false: "card_off"}[show]+"#apps", http.StatusSeeOther)
}

// ---- 楼主放进帖子 ----

func (s *Server) placeData(w http.ResponseWriter, r *http.Request) (*views.PlaceData, bool) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return nil, false
	}
	ctx, u := r.Context(), currentUser(r.Context())
	t, err := s.svc.ThreadFor(ctx, id, u)
	if err != nil {
		s.handleErr(w, r, err)
		return nil, false
	}
	if !forum.CanPlaceCard(u, t) {
		s.errorPage(w, r, http.StatusForbidden)
		return nil, false
	}
	apps, err := s.shownApps(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	d := &views.PlaceData{Thread: t, Apps: threadApps(apps, u), Grants: map[int]*ent.AppGrant{}}
	for _, a := range d.Apps {
		g, err := s.svc.Grant(ctx, u.ID, a.ID)
		if err != nil {
			s.serverError(w, r, err)
			return nil, false
		}
		d.Grants[a.ID] = g
	}
	return d, true
}

func (s *Server) renderPlace(w http.ResponseWriter, r *http.Request, status int, d *views.PlaceData) {
	s.render(w, r, status, views.PlacePage(s.page(r, i18n.T(r.Context(), "card.place")+" · "+d.Thread.Title), *d))
}

func (s *Server) cardPlacePage(w http.ResponseWriter, r *http.Request) {
	if d, ok := s.placeData(w, r); ok {
		s.renderPlace(w, r, http.StatusOK, d)
	}
}

// cardPlace 是 POST /t/{id}/card。先放上，再告诉应用；应用没接住就拿掉，不留一张空的。
func (s *Server) cardPlace(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	d, ok := s.placeData(w, r)
	if !ok {
		return
	}
	ctx, u := r.Context(), currentUser(r.Context())
	i := slices.IndexFunc(d.Apps, func(a *ent.App) bool { return a.ID == atoi(r.PostForm.Get("app"), 0) })
	if i < 0 {
		s.renderPlace(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	a := d.Apps[i]
	d.At = a.ID
	if err := s.svc.CheckWrite(u); err != nil {
		s.handleErr(w, r, err)
		return
	}
	if !s.allowMe(s.cardLimit, r) {
		s.errorPage(w, r, http.StatusTooManyRequests)
		return
	}
	if !forum.GrantCovers(d.Grants[a.ID], a) { // 按钮上写着"同意"
		if err := s.svc.AllowApp(ctx, u, a); err != nil {
			s.handleErr(w, r, err)
			return
		}
	}
	row, err := s.svc.PlaceCard(ctx, u, a, d.Thread)
	if errors.Is(err, forum.ErrCardHas) {
		redirect(w, r, views.ThreadURL(d.Thread.ID))
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if a.CardURL != "" {
		bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*askWait)
		defer cancel()
		bad, err := s.placed(bg, r, a, row, d.Thread, u)
		if err != nil || bad != nil {
			if _, e := s.svc.TakeCard(bg, u, d.Thread, row.ID); e != nil && err == nil {
				err = e
			}
		}
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		s.answered(a, bad)
		if bad != nil {
			d.Failed = true
			s.renderPlace(w, r, http.StatusBadGateway, d)
			return
		}
	}
	s.log.Info("楼主把应用的卡片放进了帖子", "user", u.Username, "app", a.Name, "thread", d.Thread.ID)
	redirect(w, r, views.ThreadURL(d.Thread.ID))
}

// placed 告诉应用卡片放进去了，它回的内容先画上。
func (s *Server) placed(ctx context.Context, r *http.Request, a *ent.App, row *ent.AppCard, t *ent.Thread, u *ent.User) (*askErr, error) {
	m, err := s.memberFor(ctx, r, a, u)
	if err != nil {
		return nil, err
	}
	data := pressData{Card: s.pressCard(r, &forum.CardView{ID: row.ID, Place: forum.PlaceThread}, t), Member: m}
	raw, bad := s.askApp(ctx, a, cardEvPlace, "place_"+randomKey(), data)
	if bad != nil {
		return bad, nil
	}
	var re pressReply
	if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &re) != nil {
		return &askErr{why: "card.why_json", sent: true}, nil
	}
	if len(re.Card) == 0 || string(re.Card) == "null" {
		return nil, nil // 它过一会儿自己发
	}
	card, err := forum.ParseCard(a, re.Card)
	if err == nil {
		at := forum.CardAt{Place: forum.PlaceThread, Thread: t.ID}
		_, err = s.svc.SetCard(ctx, a, at, card, cardUntil(s.svc.Now(), at, re.Minutes))
	}
	if err != nil {
		return badCard(err)
	}
	return nil, nil
}

// cardTake 是 POST /apps/cards/{id}/remove：楼主、版主把帖子里的卡片拿掉，告诉应用一声。
func (s *Server) cardTake(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), currentUser(r.Context())
	t, err := s.svc.CardThread(ctx, id)
	if err == nil {
		t, err = s.svc.ThreadFor(ctx, t.ID, u)
	}
	var row *ent.AppCard
	if err == nil {
		row, err = s.svc.TakeCard(ctx, u, t, id)
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	a := row.Edges.App
	s.log.Info("帖子里的应用卡片拿掉了", "user", u.Username, "app", a.Name, "thread", t.ID)
	if a.CardURL != "" && !a.Disabled {
		data := struct {
			Card pressCard `json:"card"`
		}{s.pressCard(r, &forum.CardView{ID: row.ID, Place: forum.PlaceThread}, t)}
		go func() {
			_, _ = s.askApp(context.WithoutCancel(ctx), a, cardEvTake, "take_"+randomKey(), data) // 没听到也不要紧，它再更新时会知道
		}()
	}
	redirect(w, r, views.ThreadURL(t.ID))
}

// ---- 后台 ----

// appFace 存下"在论坛里露面"的设置 POST /admin/apps/{id}/face，do=away 是先收起来、放出来。
func (s *Server) appFace(w http.ResponseWriter, r *http.Request, a *ent.App) {
	if !s.parseForm(w, r) {
		return
	}
	ctx, u, f := r.Context(), currentUser(r.Context()), r.PostForm
	at := strconv.Itoa(a.ID)
	if f.Get("do") == "away" {
		if _, err := s.svc.SetAppAway(ctx, u, a.ID, !a.Away); err != nil {
			s.handleErr(w, r, err)
			return
		}
		s.forgetApps()
		c := forum.OnOff("apps.away", !a.Away, a.Away)
		c.Of = a.Name
		s.noted(r, "apps", c)
		redirect(w, r, "/admin/apps?done=toggle&app="+at+"#app-"+at)
		return
	}
	in := forum.FaceInput{Places: f["place"], Audience: f.Get("who"), Pos: atoi(f.Get("pos"), 1), URL: f.Get("card_url")}
	b, err := s.svc.SetAppFace(ctx, u, a.ID, in)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderApps(w, r, http.StatusUnprocessableEntity, func(d *views.AppsData) { d.FaceAt, d.Face, d.Errors = a.ID, in, fe })
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetApps()
	s.log.Info("管理员改了应用在哪里露面", "user", u.Username, "app", a.Name, "places", b.Places, "audience", b.Audience, "url", b.CardURL)
	s.noted(r, "apps", did("apps.face", a.Name))
	done := "save"
	if b.CardURL != "" && b.Places != "" && !b.Disabled {
		if s.pingApp(ctx, b) != nil {
			done = "face_down"
		} else {
			done = "face_ok"
		}
	}
	redirect(w, r, "/admin/apps?done="+done+"&app="+at+"#app-"+at)
}

// appFaces 是后台每个应用右边的预览和它最近有没有答好。
func (s *Server) appFaces(ctx context.Context, rows []forum.AppRow) (map[int]views.AppFace, error) {
	out := map[int]views.AppFace{}
	for _, x := range rows {
		if x.Places == "" {
			continue
		}
		v, err := s.svc.AppPreview(ctx, x.App)
		if err != nil {
			return nil, err
		}
		st := s.apps.of(x.ID)
		f := views.AppFace{Why: st.why, WhyAt: st.at}
		if f.Card = s.drawn(v, nil); f.Card != nil {
			f.Card.Preview = true
		}
		out[x.ID] = f
	}
	return out, nil
}
