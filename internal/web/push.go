package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/netguard"
	"sunkenstar/internal/web/views"
	"sunkenstar/internal/webpush"
)

// ---- 推送 ----
//
// 有新通知、新私信时推到用户开了推送的设备上（开着哪些见 forum 包 push.go，加密和签名见 webpush 包）。
//
// 事件来了先记下是谁，过 pushWait 再看：几件事挤在一起的合成一条；这段时间里在网页上看过了的就不推。
// 正开着网页的人，铃铛已经红了，多等一会儿（pushOnline）还没看才推，免得人在电脑前，手机跟着一直响。
// 都在内存里，重启时还没推的就不推了：铃铛上都有。

const (
	pushWait    = 10 * time.Second
	pushOnline  = 2 * time.Minute
	pushEvery   = 2 * time.Second
	pushSlack   = 10 * time.Second // 通知的时间是事务开始时记的，比事件早一点
	pushUsers   = 20000            // 最多攒多少人的，满了就不记
	pushWorkers = 8                // 同时往外发几条
	pushTTL     = 24 * time.Hour   // 手机关着机时，推送服务最多替我们留多久
)

type pushHub struct {
	client       *http.Client
	wait, online time.Duration
	every        time.Duration

	mu   sync.Mutex
	due  map[int]time.Time // 谁有新的，从什么时候起
	last map[int]pushLast  // 刚推过的人推到了哪
}

type pushLast struct {
	mark forum.PushMark
	at   time.Time
}

func newPushHub() *pushHub {
	return &pushHub{client: newPushClient(netguard.Public()), wait: pushWait, online: pushOnline, every: pushEvery, due: map[int]time.Time{}, last: map[int]pushLast{}}
}

func newPushClient(rt http.RoundTripper) *http.Client {
	return &http.Client{Transport: rt, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// offer 记下这些人有新的。
func (h *pushHub) offer(users []int, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, id := range users {
		if _, ok := h.due[id]; !ok && len(h.due) < pushUsers {
			h.due[id] = now
		}
	}
}

// take 取出到时间了的人。online 说这个人现在是不是开着网页。
func (h *pushHub) take(now time.Time, online func(int) bool) map[int]time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[int]time.Time{}
	for id, at := range h.due {
		if age := now.Sub(at); age >= h.online || age >= h.wait && !online(id) {
			out[id] = at
			delete(h.due, id)
		}
	}
	for id, x := range h.last {
		if now.Sub(x.at) > h.online+pushSlack+time.Minute {
			delete(h.last, id) // 再有新的也是这以后的，用不着记了
		}
	}
	return out
}

func (h *pushHub) mark(id int) forum.PushMark {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.last[id].mark
}

func (h *pushHub) setMark(id int, m forum.PushMark) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last[id] = pushLast{m, time.Now()}
}

func (s *Server) pushLoop(ctx context.Context) {
	t := time.NewTicker(s.push.every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			due := s.push.take(time.Now(), func(id int) bool { return s.live.has(userTopic(id)) })
			if len(due) == 0 {
				continue
			}
			if err := s.pushAll(ctx, due); err != nil && ctx.Err() == nil && !errors.Is(err, db.ErrFrozen) {
				s.log.Error("推送失败", "err", err)
			}
		}
	}
}

type pushJob struct {
	sub  *ent.PushSub
	body []byte
}

func (s *Server) pushAll(ctx context.Context, due map[int]time.Time) error {
	if on, err := s.svc.PushOn(ctx); err != nil || !on || s.closed(ctx).On {
		return err
	}
	users := make([]int, 0, len(due))
	for id := range due {
		users = append(users, id)
	}
	slices.Sort(users)
	var jobs []pushJob
	for part := range slices.Chunk(users, 500) {
		subs, err := s.svc.PushSubs(ctx, part)
		if err != nil {
			return err
		}
		for id, ps := range subs {
			// 事件是按真的钟记的，和业务层的 Now 是同一个
			n, err := s.svc.PushNews(ctx, id, due[id].Add(-pushSlack), s.push.mark(id))
			if err != nil {
				return err
			}
			if n == nil {
				continue
			}
			s.push.setMark(id, n.Mark)
			for _, p := range ps {
				jobs = append(jobs, pushJob{p, s.pushBody(ctx, p.Lang, n)})
			}
		}
	}
	if len(jobs) == 0 {
		return nil
	}
	keys, err := s.svc.PushKeys(ctx)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, pushWorkers)
	for _, j := range jobs {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			// 哪台设备收不到只记一行，不影响别的
			if err := s.pushOne(ctx, keys, j.sub, j.body); err != nil && !errors.Is(err, webpush.ErrGone) && ctx.Err() == nil {
				s.log.Warn("有一台设备没推到", "user", j.sub.UserID, "err", err)
			}
		})
	}
	wg.Wait()
	return nil
}

// pushOne 推一条到一台设备。那边已经关掉了的，这一行也删掉。
func (s *Server) pushOne(ctx context.Context, keys *webpush.Keys, p *ent.PushSub, body []byte) error {
	from := s.baseURL()
	if !strings.HasPrefix(from, "https://") { // 没填对外网址，或者在本机试
		from = "mailto:push@localhost.invalid"
	}
	err := keys.Send(ctx, s.push.client, forum.PushSubOf(p), from, body, pushTTL)
	if errors.Is(err, webpush.ErrGone) {
		if err := s.svc.DropPush(context.WithoutCancel(ctx), p.ID); err != nil {
			return err
		}
	}
	return err
}

// pushMsg 是推过去的内容，sw.js 收到以后照着显示。地址是站内的根路径写法，sw.js 自己加子路径。
type pushMsg struct {
	Title string `json:"t"`
	Body  string `json:"b,omitempty"`
	URL   string `json:"u"`
	Tag   string `json:"g,omitempty"` // 同一件事后来的顶掉前面的，不摞成一堆
	Icon  string `json:"i,omitempty"`
	Count int    `json:"n"` // 桌面图标上的数字
}

func (s *Server) pushBody(ctx context.Context, lang string, n *forum.PushNews) []byte {
	if !i18n.Valid(lang) {
		lang = s.ext().cfg.Lang
	}
	// 匿名帖里写代号；不带看的人，版主收到的也不写代号后面是谁，和提醒邮件一样。
	ctx = views.WithAnon(i18n.WithLang(ctx, lang), nil, s.svc.ThreadAliases)
	x := views.PushText(ctx, n, s.hookSiteName(ctx))
	return s.pushJSON(ctx, pushMsg{Title: x.Title, Body: x.Body, URL: x.URL, Tag: x.Tag, Count: n.Unread})
}

func (s *Server) pushJSON(ctx context.Context, m pushMsg) []byte {
	m.Icon = s.appIcon(ctx)
	b, _ := json.Marshal(m)
	for len(b) > webpush.MaxPayload && m.Body != "" { // 截过了，正常到不了这里
		r := []rune(m.Body)
		m.Body = string(r[:len(r)/2])
		b, _ = json.Marshal(m)
	}
	return b
}

// ---- 开和关 ----

// pushReq 是页面脚本发来的：浏览器给的 PushSubscription 原样转成的 JSON。
type pushReq struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

func readPush(w http.ResponseWriter, r *http.Request) (webpush.Sub, bool) {
	var q pushReq
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
	if err != nil || json.Unmarshal(b, &q) != nil || q.Endpoint == "" {
		return webpush.Sub{}, false
	}
	dec := func(v string) []byte {
		b, _ := base64.RawURLEncoding.DecodeString(strings.TrimRight(v, "="))
		return b
	}
	return webpush.Sub{Endpoint: q.Endpoint, Key: dec(q.Keys.P256dh), Auth: dec(q.Keys.Auth)}, true
}

// pushDo 是 POST /push/{do}：on 开、off 关、check 看这台设备开着没有、test 发一条试试。都是页面脚本来要的，回 JSON。
func (s *Server) pushDo(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	noStore(w)
	fail := func(status int, key string, args ...any) {
		apiJSON(w, status, map[string]any{"ok": false, "error": i18n.T(ctx, key, args...)})
	}
	me, sess := currentUser(ctx), currentSession(ctx)
	if me == nil || sess == nil {
		fail(http.StatusUnauthorized, "err.push_login")
		return
	}
	if !s.pushLimit.allow(strconv.Itoa(me.ID)) {
		fail(http.StatusTooManyRequests, "err.push_fast")
		return
	}
	sub, ok := readPush(w, r)
	if !ok {
		fail(http.StatusBadRequest, "err.push_bad")
		return
	}
	do := r.PathValue("do")
	on, err := s.svc.PushOn(ctx)
	if err != nil {
		s.pushErr(w, r, err)
		return
	}
	if !on && (do == "on" || do == "test") {
		fail(http.StatusForbidden, "err.push_off")
		return
	}
	switch do {
	case "on":
		err = s.svc.AddPush(ctx, sess, sub, i18n.Lang(ctx))
		if errors.Is(err, webpush.ErrEndpoint) {
			fail(http.StatusUnprocessableEntity, "err.push_bad")
			return
		}
	case "off":
		err = s.svc.RemovePush(ctx, me.ID, sub.Endpoint)
	case "check":
		p, err := s.svc.HasPush(ctx, me.ID, sub.Endpoint)
		if err != nil {
			s.pushErr(w, r, err)
			return
		}
		apiJSON(w, http.StatusOK, map[string]any{"ok": true, "on": p != nil && p.SessionID == sess.ID})
		return
	case "test":
		p, err := s.svc.HasPush(ctx, me.ID, sub.Endpoint)
		if err != nil {
			s.pushErr(w, r, err)
			return
		}
		if p == nil {
			fail(http.StatusConflict, "err.push_gone")
			return
		}
		keys, err := s.svc.PushKeys(ctx)
		if err != nil {
			s.pushErr(w, r, err)
			return
		}
		m := pushMsg{Title: i18n.T(ctx, "push.test_title"), Body: i18n.T(ctx, "push.test_body", s.siteName(r)), URL: "/notifications", Tag: "test", Count: s.unread(r)}
		if err := s.pushOne(ctx, keys, p, s.pushJSON(ctx, m)); err != nil {
			if errors.Is(err, webpush.ErrGone) {
				fail(http.StatusConflict, "err.push_gone")
				return
			}
			s.log.Warn("试发的推送没发出去", "user", me.Username, "err", err)
			fail(http.StatusBadGateway, "err.push_send")
			return
		}
	default:
		fail(http.StatusNotFound, "err.push_bad")
		return
	}
	if err != nil {
		s.pushErr(w, r, err)
		return
	}
	apiJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) pushErr(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("推送：处理失败", "err", err)
	apiJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": i18n.T(r.Context(), "err.push_fail")})
}

// pushAdmin 是后台"邮件"页下面的推送开关。
func (s *Server) pushAdmin(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	on := r.PostFormValue("on") == "1"
	if err := s.svc.SetPushOn(r.Context(), currentUser(r.Context()), on); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员改了推送", "user", currentUser(r.Context()).Username, "on", on)
	redirect(w, r, "/admin/mail?done=push#push")
}
