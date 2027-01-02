package web

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/web/views"
)

// 实时推送（SSE）：打开着的页面连一条 GET /live 的长连接，服务器在有新回复、有新通知时推一条事件。
//
//   - 帖子页订阅这个主题（t:主题 ID）：别人回帖时推 reply，页面底部出现"有 N 条新回复"，点一下就地加载。
//     每次连上（包括断线重连）先推一条 floor，带着现在的最新楼层号，断开期间漏掉的新回复也能补上提示。
//   - 登录的人订阅自己（u:用户 ID）：收到新通知时推 bell，页头的铃铛马上刷新（原来的两分钟轮询留着兜底）；
//     收到新私信、在别的标签页读了私信时推 dm，信封刷新，开着的对话页去取新消息。
//
// 事件只在本进程里转发（论坛是单个进程），不经过数据库。连接数有上限（SUNKENSTAR_LIVE_MAX），满了返回 429，页面就当没有实时推送。
// 标签页切到后台一会儿以后页面会主动断开（HTTP/1.1 下浏览器对一个站只开 6 条连接，不能都让推送占着），切回来再连。

const (
	liveMaxPerIP = 32               // 一个 IP 最多几条（一个人开好几个标签页，或者一个单位共用出口 IP）
	livePing     = 25 * time.Second // 心跳间隔：反向代理一般 60 秒没数据就断开
	liveRetryMin = 10000            // 断开以后浏览器隔多久重连（毫秒），每条连接在这两个数中间随便挑一个：
	liveRetryMax = 25000            // 重启以后几千个标签页不会在同一秒一起连回来
)

type liveMsg struct{ event, data string }

type liveSub struct {
	ch     chan liveMsg
	topics []string
	ip     string
}

// liveHub 按主题转发事件。发送不阻塞：哪个连接的缓冲满了（网络太慢）就丢掉这一条。
type liveHub struct {
	max int // 整个站最多多少条连接

	mu     sync.Mutex
	topics map[string]map[*liveSub]struct{}
	perIP  map[string]int
	n      int
	done   chan struct{}
	closed bool
}

func newLiveHub(max int) *liveHub {
	return &liveHub{max: max, topics: map[string]map[*liveSub]struct{}{}, perIP: map[string]int{}, done: make(chan struct{})}
}

// subscribe 订阅几个主题。订阅不了时返回 nil 和给浏览器的状态码：正在关闭 503，连接数满了 429。
func (h *liveHub) subscribe(ip string, topics ...string) (*liveSub, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, http.StatusServiceUnavailable
	}
	if h.n >= h.max || h.perIP[ip] >= liveMaxPerIP {
		return nil, http.StatusTooManyRequests
	}
	sub := &liveSub{ch: make(chan liveMsg, 16), topics: topics, ip: ip}
	for _, t := range topics {
		if h.topics[t] == nil {
			h.topics[t] = map[*liveSub]struct{}{}
		}
		h.topics[t][sub] = struct{}{}
	}
	h.n++
	h.perIP[ip]++
	return sub, 0
}

func (h *liveHub) unsubscribe(sub *liveSub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, t := range sub.topics {
		delete(h.topics[t], sub)
		if len(h.topics[t]) == 0 {
			delete(h.topics, t)
		}
	}
	h.n--
	if h.perIP[sub.ip]--; h.perIP[sub.ip] <= 0 {
		delete(h.perIP, sub.ip)
	}
}

func (h *liveHub) publish(topic string, m liveMsg) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.topics[topic] {
		select {
		case sub.ch <- m:
		default:
		}
	}
}

// has 说现在有没有人订阅着这个主题。
func (h *liveHub) has(topic string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.topics[topic]) > 0
}

// close 断开所有连接，不再接受新的（关闭服务器、在线升级重启前调用，免得长连接拖住关闭）。
func (h *liveHub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed {
		h.closed = true
		close(h.done)
	}
}

// liveAuthor 是推送里"这条回帖是谁发的"：不直接发用户 ID（匿名主题里会露出是谁），发一个只在这个主题里有效的记号，
// 页面上的 data-me 是看的人在这个主题里的记号，对上了就是自己发的、不提示。
func (s *Server) liveAuthor(threadID, userID int) string {
	m := hmac.New(sha256.New, s.liveKey)
	m.Write([]byte(strconv.Itoa(threadID) + ":" + strconv.Itoa(userID)))
	return hex.EncodeToString(m.Sum(nil)[:9])
}

func threadTopic(id int) string { return "t:" + strconv.Itoa(id) }
func userTopic(id int) string   { return "u:" + strconv.Itoa(id) }

// onEvent 收业务层的事件（事务提交以后），转成推送。
func (s *Server) onEvent(e forum.Event) {
	switch e.Kind {
	case forum.EventReply:
		data, _ := json.Marshal(map[string]any{"floor": e.Floor, "author": s.liveAuthor(e.ThreadID, e.ActorID)})
		s.live.publish(threadTopic(e.ThreadID), liveMsg{"reply", string(data)})
	case forum.EventNotify, forum.EventBadge:
		for _, id := range e.Users {
			s.live.publish(userTopic(id), liveMsg{"bell", "{}"})
		}
		if e.Kind == forum.EventNotify {
			s.push.offer(e.Users, time.Now())
		}
	case forum.EventDM:
		for _, id := range e.Users {
			s.live.publish(userTopic(id), liveMsg{"dm", "{}"})
		}
		s.push.offer(e.Users, time.Now())
	case forum.EventCover:
		s.queueCover(e.ThreadID)
	case forum.EventPics:
		s.queuePics(e.ID)
	case forum.EventPicsFree:
		s.settlePics(strings.Fields(e.Text))
	case forum.EventCheck:
		s.kickAI()
	case forum.EventPicCheck:
		s.kickPics()
	}
	s.hooks.offer(e)
}

// liveStream 是 GET /live?t=主题 ID。游客只能订阅主题；登录的人同时订阅自己的通知。
func (s *Server) liveStream(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	me := currentUser(ctx)
	var topics []string
	tid := atoi(r.URL.Query().Get("t"), 0)
	if tid > 0 {
		topics = append(topics, threadTopic(tid))
	}
	if me != nil {
		topics = append(topics, userTopic(me.ID))
	}
	if len(topics) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	sub, status := s.live.subscribe(ipKey(client(ctx).ip), topics...)
	if sub == nil {
		// 浏览器的 EventSource 收到不是 200 的响应就不再重连，页面当作没有实时推送。
		http.Error(w, http.StatusText(status), status)
		return
	}
	defer s.live.unsubscribe(sub)
	last := 0
	if tid > 0 {
		// 先订阅再读最新楼层：中间有人回帖也不会漏，顶多多推一次（页面会去重）。
		// 看不到的主题（删掉了、不是版主）不能订阅。
		t, err := s.svc.ThreadFor(ctx, tid, me)
		if gate := (*forum.VIPError)(nil); errors.Is(err, forum.ErrLogin) || errors.As(err, &gate) {
			http.Error(w, "forbidden", http.StatusForbidden) // 登录可见的、会员的版块；跳到登录页、给一整页对长连接没有用
			return
		}
		if err != nil {
			s.handleErr(w, r, err)
			return
		}
		last = t.ReplyCount + 1 // 楼层号连续，删掉的楼也占着号
	}

	rc := http.NewResponseController(w)
	// 服务器的 WriteTimeout 是给普通请求的，长连接不受它限制。
	_ = rc.SetWriteDeadline(time.Time{})
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("X-Accel-Buffering", "no") // 让 Nginx 别攒着
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprintf(w, "retry: %d\n\n", liveRetryMin+mrand.IntN(liveRetryMax-liveRetryMin)); err != nil {
		return
	}
	if last > 0 {
		if _, err := fmt.Fprintf(w, "event: floor\ndata: {\"last\":%d}\n\n", last); err != nil {
			return
		}
	}
	if rc.Flush() != nil {
		return
	}
	ping := time.NewTicker(livePing)
	defer ping.Stop()
	for {
		var err error
		select {
		case <-ctx.Done():
			return
		case <-s.live.done:
			return
		case m := <-sub.ch:
			_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", m.event, m.data)
		case <-ping.C:
			_, err = fmt.Fprint(w, ": ping\n\n")
		}
		if err != nil || rc.Flush() != nil {
			return
		}
	}
}

// newPosts 是 GET /t/{id}/new?after=楼层&page=页：实时提示"有新回复"以后点一下，就地加载这一页里 after 之后的楼层。
// 页面会先去掉自己已有的、楼层号大于 after 的楼（比如刚发的回帖），再把返回的楼按顺序追加上去。
// 不是 HTMX 请求时（在新标签页里打开）跳到 after 的下一楼。
func (s *Server) newPosts(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	t, err := s.svc.ThreadFor(ctx, id, me)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	q := r.URL.Query()
	after := max(atoi(q.Get("after"), 1), 1)
	only, err := s.onlyView(ctx, t, atoi(q.Get("by"), 0))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if only != nil && q.Get("floors") == "1" {
		s.newFloorsBy(w, r, t, only, after)
		return
	}
	if !isHTMX(r) {
		redirect(w, r, views.FloorURL(id, after+1))
		return
	}
	page := atoi(q.Get("page"), 0)
	if page < 1 && only == nil {
		page = forum.PageOfFloor(after + 1)
	}
	var all []*ent.Post
	if only != nil {
		all, err = s.svc.PostsByAfter(ctx, t, only.User.ID, after, only.Deleted)
	} else {
		all, err = s.svc.Posts(ctx, t, page)
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var posts []*ent.Post
	var ids, live []int
	for _, p := range all {
		if p.Floor > after {
			posts = append(posts, p)
			ids = append(ids, p.ID)
			if p.DeletedAt == nil {
				live = append(live, p.ID)
			}
		}
	}
	if len(posts) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	viewer := 0
	if me != nil {
		viewer = me.ID
	}
	d := views.ThreadData{Thread: t, Posts: posts, Page: page, Pages: forum.Pages(t), Only: only}
	if d.Reactions, err = s.svc.ReactionSummary(ctx, ids, viewer); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Viewer, err = s.viewerFor(r, t, posts); err != nil {
		s.serverError(w, r, err)
		return
	}
	if only != nil {
		d.Viewer.By = only.By
	}
	if d.Comments, err = s.commentBlocks(ctx, posts, threadOpts{}, nil); err != nil {
		s.serverError(w, r, err)
		return
	}
	if me != nil {
		// 和打开整页一样：看到的楼层对应的通知算读过了，让铃铛跟着刷新。
		if n, err := s.svc.MarkPostsRead(ctx, me.ID, live); err != nil {
			s.log.Warn("标记通知已读失败", "err", err)
		} else if n > 0 {
			w.Header().Set("HX-Trigger", "bell")
		}
	}
	side := s.sideNews(r, t, only, page, d.Viewer)
	if only != nil && side != nil {
		// 只看某人时新发言都接在这一页后面，不管满没满一页。
		side.Posts = append(slices.DeleteFunc(side.Posts, func(p *ent.Post) bool { return p.Floor > after }), posts...)
	}
	s.render(w, r, http.StatusOK, views.NewPosts(d, side))
}

// newFloorsBy 是 GET /t/{id}/new?by=楼层&after=楼层&floors=1：只看某人时，断线重连以后问一声断开期间他有没有新发言。
// 服务器推的"最新到几楼"不知道是谁写的，页面自己分不出来。返回楼层号的 JSON 数组。
func (s *Server) newFloorsBy(w http.ResponseWriter, r *http.Request, t *ent.Thread, only *views.OnlyView, after int) {
	ps, err := s.svc.PostsByAfter(r.Context(), t, only.User.ID, after, false)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	floors := make([]int, len(ps))
	for i, p := range ps {
		floors[i] = p.Floor
	}
	writeJSON(w, http.StatusOK, floors)
}
