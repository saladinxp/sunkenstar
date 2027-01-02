package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/shoporder"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/hook"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- Webhook：有新帖、有举报时通知别处 ----
//
// 业务层的事件（事务提交以后）放进 in，后台一个任务一件件看：有没有人要、内容是什么，再给每个地址排上（存进 hook_jobs 表）。
// 每个地址一个任务，按先后一条条发，发完了从表里删，一个地址慢或者挂了不耽误别的。
//
// 没送到、过一会儿可能就好了的（连不上、对方出错、发得太快），这个地址先停下来，隔一阵再试，越隔越久，最多隔半小时，
// 后面的都排着；过了一天还没送到的才丢。来了新的、站长改了地址、试发送到了，不等到点就试。
// 只有一条对方怎么都收不了、别的收得到的，不让它挡着后面的（hookPast）。
//
// 重启、升级时没发完的还在表里，起来以后接着发（hookResume）；关的时候刚发生、还没看的也先存进去（SaveHooks）。
//
// 只说游客看得到的：不是谁都能看的版块里的帖子不发；匿名帖写代号；剧透和回复可见的内容不带。

const (
	hookIn   = 1000 // 还没看的事件最多攒多少
	hookTake = 30   // 一次读几条出来并成一条群消息，放得下几条见 hook.Kind.Batch
	hookPoor = 3    // 连着几次没送到，就看看是不是只有这一条对方收不了
	hookText = 120  // 群消息里带正文开头的多少个字
	hookLong = 500  // JSON 里带多少个字
)

// hookRetries 是没送到时隔多久再试，后面一直按最后一个来，一天里试五十来次。
var hookRetries = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}

type hookHub struct {
	in      chan forum.Event
	client  *http.Client
	retries []time.Duration               // 见 hookRetries
	soon    time.Duration                 // 等着再试的时候来了新的，离上次试过了这么久就马上试
	gap     func(hook.Kind) time.Duration // 两条之间隔多久
	rest    time.Duration                 // 数据库读不了、正在切换服务器时，隔多久再看
	seen    chan struct{}                 // hookLoop 退出时关上
	runs    sync.WaitGroup                // 正在发的几个 hookRun
	mu      sync.Mutex
	base    context.Context // StartBackground 给的，程序退出时取消
	lines   map[string]*hookLine
}

// hookLine 是一个地址发到哪了和最近的情况，排着的在数据库里。
type hookLine struct {
	last    int  // 发完了的（或者正在发的）最后一条的编号，这次启动不再拿它和它前面的：万一删不掉，也不会一遍遍地发
	more    bool // 又排上了新的
	running bool
	fails   int           // 连着几次没送到了
	step    int           // 下次按 hookRetries 的第几个等
	soon    time.Time     // 等着再试的时候，过了这个时间来了新的就马上试；没在等是零值
	kick    chan struct{} // 别等了，马上试
	state   views.HookState
}

func newHookHub() *hookHub {
	return &hookHub{
		in: make(chan forum.Event, hookIn), client: hook.NewClient(), lines: map[string]*hookLine{}, seen: make(chan struct{}),
		retries: hookRetries, soon: time.Minute, gap: hook.Kind.Gap, rest: 5 * time.Second,
	}
}

// SetHookPace 换掉重试和两条之间隔多久（测试里不用真等）。
func (s *Server) SetHookPace(retries []time.Duration, gap time.Duration) {
	s.hooks.retries, s.hooks.gap, s.hooks.rest = retries, func(hook.Kind) time.Duration { return gap }, 5*time.Millisecond
}

// offer 收下一件事，不等。攒满了就丢掉：不能让发帖的人等着。
func (h *hookHub) offer(e forum.Event) {
	if hookEvent(e) == "" {
		return
	}
	select {
	case h.in <- e:
	default:
	}
}

func hookEvent(e forum.Event) string {
	switch e.Kind {
	case forum.EventHook:
		return e.Name
	case forum.EventThread:
		return forum.HookThread
	case forum.EventReply:
		return forum.HookPost
	case forum.EventUser:
		return forum.HookUser
	case forum.EventReport:
		return forum.HookReport
	case forum.EventHeld:
		return forum.HookHeld
	}
	return ""
}

// startHooks 打开后台任务：接着发上次没发完的，再一件件看新发生的。
func (s *Server) startHooks(ctx context.Context) {
	s.hooks.mu.Lock()
	s.hooks.base = ctx
	s.hooks.mu.Unlock()
	go s.hookLoop(ctx)
}

func (s *Server) hookLoop(ctx context.Context) {
	h := s.hooks
	defer close(h.seen)
	s.hookResume(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-h.in:
			s.hookSee(context.WithoutCancel(ctx), e) // 看到一半要退出了也看完，不然这一件就丢了
		}
	}
}

// hookResume 接着发上次没发完的。
func (s *Server) hookResume(ctx context.Context) {
	wait, err := s.svc.HookWaiting(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Error("Webhook：上次没发完的读不出来", "err", err)
		}
		return
	}
	n := 0
	for id, k := range wait {
		n += k
		s.hooks.wake(s, id)
	}
	if n > 0 {
		s.log.Info("Webhook：接着发上次没发完的", "count", n)
	}
}

// SaveHooks 在关掉网页服务以后、关数据库以前调用（后台任务的 ctx 已经取消了）：刚发生、还没看的先存进数据库，
// 正在往外发的那几条等它有个结果，免得下次又发一遍。
func (s *Server) SaveHooks(ctx context.Context) {
	h := s.hooks
	h.mu.Lock()
	on := h.base != nil
	h.mu.Unlock()
	if on && !waitDone(ctx, h.seen) {
		return
	}
	for {
		select {
		case e := <-h.in:
			s.hookSee(ctx, e)
			continue
		default:
		}
		break
	}
	idle := make(chan struct{})
	go func() {
		h.runs.Wait()
		close(idle)
	}()
	waitDone(ctx, idle)
}

func waitDone(ctx context.Context, ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *Server) hookSee(ctx context.Context, e forum.Event) {
	if err := s.hookOne(ctx, e); err != nil {
		s.log.Error("Webhook：这件事没排上", "event", hookEvent(e), "err", err)
	}
}

func (s *Server) hookOne(ctx context.Context, e forum.Event) error {
	event := hookEvent(e)
	ws, err := s.svc.Webhooks(ctx)
	if err != nil {
		return err
	}
	ws = slices.DeleteFunc(slices.Clone(ws), func(w forum.Webhook) bool { return !w.Wants(event) })
	if len(ws) == 0 {
		return nil
	}
	ctx = views.WithAnon(i18n.WithLang(ctx, s.ext().cfg.Lang), nil, s.svc.ThreadAliases)
	data, text, err := s.hookData(ctx, e)
	if err != nil || data == nil {
		return err
	}
	m, err := s.hookMessage(ctx, event, data, text)
	if err != nil {
		return err
	}
	h, to := s.hooks, make([]forum.HookTo, len(ws))
	h.mu.Lock()
	for i, w := range ws {
		to[i] = forum.HookTo{ID: w.ID, Last: h.line(w.ID).last, Max: forum.MaxHookJobs}
		if w.Kind().Chat() {
			to[i].Max = forum.MaxHookJobsChat
		}
	}
	h.mu.Unlock()
	dropped, err := s.svc.QueueHook(ctx, to, m)
	if err != nil {
		return err
	}
	h.mu.Lock()
	for id, n := range dropped {
		h.line(id).state.Dropped += n
	}
	h.mu.Unlock()
	for _, w := range to {
		h.wake(s, w.ID)
	}
	return nil
}

// 发出去的 JSON。字段定了就只加不改，别人的程序认着它们。
type (
	hookBody struct {
		Event string    `json:"event"`
		ID    string    `json:"id"`
		Time  time.Time `json:"time"`
		Site  hookSite  `json:"site"`
		Data  any       `json:"data"`
	}
	hookSite struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	hookThing struct {
		Thread *hookThreadData `json:"thread,omitempty"`
		Post   *hookPostData   `json:"post,omitempty"`
		User   *hookUserData   `json:"user,omitempty"`
		Report *hookReportData `json:"report,omitempty"`
		Held   *hookHeldData   `json:"held,omitempty"`
		Ping   string          `json:"ping,omitempty"`

		Comment  *hookCommentData `json:"comment,omitempty"`  // comment.created，挂在 post 那层楼下面
		By       *hookUserData    `json:"by,omitempty"`       // 谁做的（点表情、打赏、改帖、加精、采纳）；匿名主题里不写
		Deleted  *hookGoneData    `json:"deleted,omitempty"`  // post.deleted、comment.deleted
		Reaction string           `json:"reaction,omitempty"` // post.reacted：点的哪个表情
		Amount   int              `json:"amount,omitempty"`   // post.tipped：打赏了多少
		Streak   int              `json:"streak,omitempty"`   // user.checkin：连续签到几天
		Level    int              `json:"level,omitempty"`    // user.level：升到几级

		Order *hookOrderData `json:"order,omitempty"` // shop.ordered
	}
	// 用户填的话（收货地址）和兑换码不发出去，去后台看。
	hookOrderData struct {
		ID        int       `json:"id"`
		Name      string    `json:"name"`
		Kind      string    `json:"kind"` // badge、code、manual
		Price     int       `json:"price"`
		Status    string    `json:"status"` // wait 是等管理员处理
		URL       string    `json:"url"`
		CreatedAt time.Time `json:"created_at"`
	}
	// 删掉的只说编号，不说内容。
	hookGoneData struct {
		Thread  int `json:"thread_id"`
		Post    int `json:"post_id,omitempty"` // 删的是一层楼时才有，整个主题删掉时没有
		Floor   int `json:"floor,omitempty"`
		Comment int `json:"comment_id,omitempty"` // 删的是那层楼下面的一条楼中楼
	}
	hookThreadData struct {
		ID        int       `json:"id"`
		Title     string    `json:"title"`
		URL       string    `json:"url"`
		Board     hookBoard `json:"board"`
		Author    string    `json:"author"`
		AuthorID  int       `json:"author_id,omitempty"` // 匿名主题、注销了的人不写，和接口一样（见 authorOf）
		Anonymous bool      `json:"anonymous"`
		CreatedAt time.Time `json:"created_at"`
	}
	hookBoard struct {
		Slug string `json:"slug"`
		Name string `json:"name"`
	}
	hookPostData struct {
		ID        int       `json:"id"`
		Floor     int       `json:"floor"`
		URL       string    `json:"url"`
		Author    string    `json:"author"`
		AuthorID  int       `json:"author_id,omitempty"`
		Excerpt   string    `json:"excerpt"`
		CreatedAt time.Time `json:"created_at"`
	}
	hookCommentData struct {
		ID        int       `json:"id"`
		URL       string    `json:"url"`
		Author    string    `json:"author"`
		AuthorID  int       `json:"author_id,omitempty"`
		ReplyTo   string    `json:"reply_to_author,omitempty"` // 回复的是谁，直接评论那层楼时没有
		Excerpt   string    `json:"excerpt"`
		CreatedAt time.Time `json:"created_at"`
	}
	hookUserData struct {
		ID        int       `json:"id"`
		Name      string    `json:"name"`
		URL       string    `json:"url"`
		CreatedAt time.Time `json:"created_at"`
	}
	hookReportData struct {
		ID     int    `json:"id"`
		Reason string `json:"reason"` // spam、abuse、illegal、other、words、ai、image
		Note   string `json:"note"`
		URL    string `json:"url"`              // 后台处理举报的地方
		Hidden bool   `json:"hidden,omitempty"` // 帖子先藏起来了，等版主看
	}
	hookHeldData struct {
		ID   int    `json:"id"`
		Kind string `json:"kind"` // thread、reply、comment
		URL  string `json:"url"`  // 后台审核的地方
	}
)

// hookURL 是站内地址 path 的完整地址；没设置对外地址时是空的（这时候没有请求，不知道域名）。
func (s *Server) hookURL(path string) string {
	if s.baseURL() == "" {
		return ""
	}
	return strings.TrimRight(s.baseURL(), "/") + path
}

func (s *Server) hookSiteName(ctx context.Context) string {
	if n := s.site().Name; n != "" {
		return n
	}
	return i18n.T(ctx, "site.name")
}

func (s *Server) hookMessage(ctx context.Context, event string, data *hookThing, text string) (hook.Message, error) {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	m := hook.Message{ID: hex.EncodeToString(b), Event: event}
	site := s.hookSiteName(ctx)
	js, err := json.Marshal(hookBody{Event: event, ID: m.ID, Time: s.svc.Now().UTC(), Site: hookSite{Name: site, URL: s.hookURL("")}, Data: data})
	// 钉钉要求消息里有约定的词，每条都以站名开头，站长把站名填成关键词就行。
	m.JSON, m.Text = js, "【"+site+"】"+text
	return m, err
}

// hookGone 说明 err 是没有这个东西，或者游客看不到。
func hookGone(err error) bool {
	return errors.Is(err, forum.ErrNotFound) || errors.Is(err, forum.ErrLogin) || errors.Is(err, forum.ErrForbidden) || ent.IsNotFound(err)
}

// hookData 是一件事的内容和写给人看的一段话。游客看不到的、已经删掉的不说，返回 nil。
func (s *Server) hookData(ctx context.Context, e forum.Event) (*hookThing, string, error) {
	gone := hookGone
	userOf := func(id int) (*hookUserData, error) {
		u, err := s.svc.DB().User.Get(ctx, id)
		if gone(err) || err == nil && forum.IsDeleted(u) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &hookUserData{ID: u.ID, Name: u.Username, URL: s.hookURL(views.UserURL(u.Username)), CreatedAt: u.CreatedAt}, nil
	}
	if s.closed(ctx).On && (e.Kind == forum.EventThread || e.Kind == forum.EventReply || e.Kind == forum.EventHook) {
		return nil, "", nil // 关站维护时游客什么都看不到
	}
	if e.Kind == forum.EventHook && e.Name == forum.HookDelete {
		t, err := s.svc.DB().Thread.Query().Where(thread.ID(e.ThreadID)).WithBoard().Only(ctx)
		if gone(err) || err == nil && !forum.BoardPublic(t.Edges.Board) {
			return nil, "", nil
		}
		if err != nil {
			return nil, "", err
		}
		d := &hookThing{Deleted: &hookGoneData{Thread: t.ID, Post: e.ID, Floor: e.Floor}}
		if e.ID == 0 {
			return d, i18n.T(ctx, "hook.text.deleted_thread", t.ID), nil
		}
		return d, i18n.T(ctx, "hook.text.deleted_post", t.ID, e.Floor), nil
	}
	if e.Kind == forum.EventHook && e.Name == forum.HookComment {
		return s.hookComment(ctx, e.ID)
	}
	if e.Kind == forum.EventHook && e.Name == forum.HookUncomment {
		return s.hookUncomment(ctx, e.ID)
	}
	if e.Kind == forum.EventHook && e.Name == forum.HookOrder {
		o, err := s.svc.DB().ShopOrder.Get(ctx, e.ID)
		if gone(err) {
			return nil, "", nil
		}
		if err != nil {
			return nil, "", err
		}
		u, err := userOf(o.UserID)
		if err != nil || u == nil {
			return nil, "", err
		}
		d := &hookThing{User: u, Order: &hookOrderData{ID: o.ID, Name: o.Name, Kind: string(o.Kind), Price: o.Price, Status: string(o.Status), URL: s.hookURL("/admin/plugins/shop/orders"), CreatedAt: o.CreatedAt}}
		if o.Kind == shoporder.KindManual {
			return d, joinLines(i18n.T(ctx, "hook.text.order_wait", u.Name, o.Price, o.Name), d.Order.URL), nil
		}
		return d, i18n.T(ctx, "hook.text.order", u.Name, o.Price, o.Name), nil
	}
	if e.Kind == forum.EventHook && len(e.Users) > 0 {
		u, err := userOf(e.Users[0])
		if err != nil || u == nil {
			return nil, "", err
		}
		d, key := &hookThing{User: u, Streak: e.N}, "hook.text.checkin"
		if e.Name == forum.HookLevel {
			d, key = &hookThing{User: u, Level: e.N}, "hook.text.level"
		}
		return d, joinLines(i18n.T(ctx, key, u.Name, e.N), u.URL), nil
	}
	switch e.Kind {
	case forum.EventThread, forum.EventReply, forum.EventHook:
		t, err := s.svc.ThreadFor(ctx, e.ThreadID, nil)
		if gone(err) {
			return nil, "", nil
		}
		if err != nil {
			return nil, "", err
		}
		p, err := s.svc.PostAt(ctx, t.ID, max(e.Floor, 1))
		if gone(err) || err == nil && p.DeletedAt != nil {
			return nil, "", nil
		}
		if err != nil {
			return nil, "", err
		}
		d := &hookThing{Thread: s.hookThread(ctx, t), Post: s.hookPost(ctx, t, p)}
		line := i18n.T(ctx, "hook.text.thread", d.Thread.Title, d.Post.Author, d.Thread.Board.Name)
		if e.Kind == forum.EventReply {
			line = i18n.T(ctx, "hook.text.post", d.Post.Author, d.Thread.Title, p.Floor)
		}
		if e.Kind != forum.EventHook {
			return d, joinLines(line, views.Excerpt(p.BodyHTML, hookText), d.Post.URL), nil
		}
		who := d.Post.Author
		if !t.Anonymous {
			if d.By, err = userOf(e.ActorID); err != nil {
				return nil, "", err
			}
			if d.By != nil {
				who = d.By.Name
			}
		} else if e.Name != forum.HookEdit {
			who = i18n.T(ctx, "hook.text.someone")
		}
		switch e.Name {
		case forum.HookReact:
			d.Reaction = e.Text
			line = i18n.T(ctx, "hook.text.react", who, e.Text, t.Title, p.Floor)
		case forum.HookTip:
			d.Amount = e.N
			line = i18n.T(ctx, "hook.text.tip", who, e.N, t.Title, p.Floor)
		case forum.HookFeatured:
			line = i18n.T(ctx, "hook.text.featured", t.Title)
		case forum.HookAccept:
			line = i18n.T(ctx, "hook.text.accept", t.Title, d.Post.Author, p.Floor)
		default:
			line = i18n.T(ctx, "hook.text.edit", who, t.Title, p.Floor)
		}
		return d, joinLines(line, d.Post.URL), nil

	case forum.EventUser:
		u, err := userOf(e.Users[0])
		if err != nil || u == nil {
			return nil, "", err
		}
		return &hookThing{User: u}, joinLines(i18n.T(ctx, "hook.text.user", u.Name), u.URL), nil

	case forum.EventReport:
		r, err := s.svc.DB().Report.Get(ctx, e.ID)
		if gone(err) {
			return nil, "", nil
		}
		if err != nil {
			return nil, "", err
		}
		r.Note = reportNote(ctx, r)
		d := &hookThing{Report: &hookReportData{ID: r.ID, Reason: string(r.Reason), Note: r.Note, URL: s.hookURL("/admin/reports")}}
		line := i18n.T(ctx, "hook.text.report_hidden")
		// 不是谁都能看的版块里的、已经删掉的，只说有新举报，不说是哪个帖子。
		p, t, err := s.svc.PostFor(ctx, r.PostID, nil)
		if err != nil && !gone(err) {
			return nil, "", err
		}
		if err == nil && t.DeletedAt == nil && p.DeletedAt == nil {
			d.Thread, d.Post = s.hookThread(ctx, t), s.hookPost(ctx, t, p)
			line = i18n.T(ctx, "hook.text.report", t.Title, p.Floor)
		} else if d.Report.Hidden, err = s.svc.IsHidden(ctx, r.PostID); err != nil {
			return nil, "", err
		} else if d.Report.Hidden {
			line = i18n.T(ctx, "hook.text.report_held")
		}
		why := i18n.T(ctx, "report.reason."+string(r.Reason))
		if r.Reason == report.ReasonOther {
			why = r.Note
		} else if r.Note != "" {
			why = i18n.T(ctx, "hook.text.why", why, r.Note)
		}
		return d, joinLines(line, why, d.Report.URL), nil

	case forum.EventHeld:
		h, err := s.svc.DB().HeldPost.Get(ctx, e.ID)
		if gone(err) {
			return nil, "", nil
		}
		if err != nil {
			return nil, "", err
		}
		d := &hookThing{Held: &hookHeldData{ID: h.ID, Kind: string(h.Kind), URL: s.hookURL("/admin/review")}}
		// 内容还没人看过，不往外发：只说是新主题、回帖还是楼中楼，回的是哪个主题。
		if h.ThreadID != nil {
			t, err := s.svc.ThreadFor(ctx, *h.ThreadID, nil)
			if err != nil && !gone(err) {
				return nil, "", err
			}
			if err == nil {
				d.Thread = s.hookThread(ctx, t)
			}
		}
		line := i18n.T(ctx, "hook.text.held_"+string(h.Kind))
		if d.Thread != nil {
			line = i18n.T(ctx, "hook.text.held_in", line, d.Thread.Title)
		}
		return d, joinLines(line, d.Held.URL), nil
	}
	return nil, "", nil
}

func (s *Server) hookThread(ctx context.Context, t *ent.Thread) *hookThreadData {
	d := &hookThreadData{ID: t.ID, Title: t.Title, URL: s.hookURL(views.ThreadURL(t.ID)), Anonymous: t.Anonymous,
		Author: views.AuthorName(ctx, t, t.Edges.Author), CreatedAt: t.CreatedAt}
	if !t.Anonymous && !forum.IsDeleted(t.Edges.Author) {
		d.AuthorID = t.AuthorID
	}
	if b := t.Edges.Board; b != nil {
		d.Board = hookBoard{Slug: b.Slug, Name: b.Name}
	}
	return d
}

func (s *Server) hookPost(ctx context.Context, t *ent.Thread, p *ent.Post) *hookPostData {
	u := p.Edges.Author
	if u == nil {
		u, _ = s.svc.DB().User.Get(ctx, p.AuthorID)
	}
	d := &hookPostData{ID: p.ID, Floor: p.Floor, URL: s.hookURL(views.FloorURL(t.ID, p.Floor)),
		Author: views.AuthorName(ctx, t, u), Excerpt: views.Excerpt(p.BodyHTML, hookLong), CreatedAt: p.CreatedAt}
	if !t.Anonymous && !forum.IsDeleted(u) {
		d.AuthorID = p.AuthorID
	}
	return d
}

// reportNote 是举报里的那句话。图片审查的存的是哪一类，写成文字。
func reportNote(ctx context.Context, r *ent.Report) string {
	if r.Reason == report.ReasonImage && r.Note != "" {
		return i18n.T(ctx, "picreview.k."+r.Note)
	}
	return r.Note
}

// hookComment 是 comment.created 的内容：主题、那层楼、这条楼中楼。
func (s *Server) hookComment(ctx context.Context, id int) (*hookThing, string, error) {
	c, err := s.svc.Comment(ctx, id)
	if hookGone(err) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	p, t, err := s.svc.PostFor(ctx, c.PostID, nil)
	if hookGone(err) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	x := &hookCommentData{ID: c.ID, URL: s.hookURL(views.CommentURL(t.ID, p.Floor, c.ID)), Author: views.AuthorName(ctx, t, c.Edges.Author),
		Excerpt: views.Excerpt(c.BodyHTML, hookLong), CreatedAt: c.CreatedAt}
	if !t.Anonymous && !forum.IsDeleted(c.Edges.Author) {
		x.AuthorID = c.AuthorID
	}
	if u := c.Edges.ReplyToUser; u != nil {
		x.ReplyTo = views.AuthorName(ctx, t, u)
	}
	d := &hookThing{Thread: s.hookThread(ctx, t), Post: s.hookPost(ctx, t, p), Comment: x}
	return d, joinLines(i18n.T(ctx, "hook.text.comment", x.Author, t.Title, p.Floor), views.Excerpt(c.BodyHTML, hookText), x.URL), nil
}

// hookUncomment 是 comment.deleted 的内容，和删楼一样只说编号。
func (s *Server) hookUncomment(ctx context.Context, id int) (*hookThing, string, error) {
	p, err := s.svc.DB().Comment.Query().Where(comment.ID(id)).QueryPost().
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard() }).Only(ctx)
	if hookGone(err) || err == nil && !forum.BoardPublic(p.Edges.Thread.Edges.Board) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	d := &hookThing{Deleted: &hookGoneData{Thread: p.ThreadID, Post: p.ID, Floor: p.Floor, Comment: id}}
	return d, i18n.T(ctx, "hook.text.deleted_comment", p.ThreadID, p.Floor), nil
}

func joinLines(lines ...string) string {
	return strings.Join(slices.DeleteFunc(lines, func(l string) bool { return l == "" }), "\n")
}

// wake 在 id 这个地址排上了新的时候让它开始发；已经在发的，发完手上的会再看一遍。
func (h *hookHub) wake(s *Server, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.base == nil || h.base.Err() != nil {
		return // 要退出了，下次启动再发
	}
	l := h.line(id)
	l.more = true
	if l.running {
		if !l.soon.IsZero() && !time.Now().Before(l.soon) {
			l.soon = time.Time{}
			l.hurry()
		}
		return
	}
	l.running = true
	h.runs.Add(1)
	go s.hookRun(h.base, id, l)
}

func (h *hookHub) line(id string) *hookLine {
	l := h.lines[id]
	if l == nil {
		l = &hookLine{kick: make(chan struct{}, 1)}
		h.lines[id] = l
	}
	return l
}

func (l *hookLine) hurry() {
	select {
	case l.kick <- struct{}{}:
	default:
	}
}

// kick 让等着再试的马上试，还不行再从头慢慢等：站长改了地址、试发送到了。停用、删掉了的也靠它马上收工。
func (h *hookHub) kick(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if l := h.lines[id]; l != nil && l.running {
		l.step = 0
		l.hurry()
	}
}

// idle 在没有要发的时候收工。看的时候又排上了新的，返回 false，再看一遍。gone 是这个地址删掉了。
func (h *hookHub) idle(id string, l *hookLine, gone bool) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if l.more {
		return false
	}
	l.running = false
	if gone {
		delete(h.lines, id)
	}
	return true
}

// hookStep 是做完一步以后怎么办。
type hookStep struct {
	rest  time.Duration // 隔多久再来
	retry bool          // 没送到，等着再试（见 await），rest 是对方说的至少要等多久
	done  bool          // 都发完了
}

// hookRun 把一个地址排着的发完。要退出时没发完的留在数据库里。
func (s *Server) hookRun(ctx context.Context, id string, l *hookLine) {
	h := s.hooks
	defer h.runs.Done()
	for ctx.Err() == nil {
		step, err := s.hookNext(ctx, id, l)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				s.log.Error("Webhook：排着的读不出来", "err", err)
			}
			pause(ctx, h.rest)
		case step.done:
			return
		case step.retry:
			h.await(ctx, l, step.rest)
		default:
			pause(ctx, step.rest)
		}
	}
}

// await 等着再试，least 是对方说的至少要等多久。等到点的，下次隔得更久；提前试的不算。
func (h *hookHub) await(ctx context.Context, l *hookLine, least time.Duration) {
	h.mu.Lock()
	d, now := max(h.retries[min(l.step, len(h.retries)-1)], least), time.Now()
	l.soon, l.state.Next = now.Add(max(h.soon, least)), now.Add(d)
	h.mu.Unlock()
	t := time.NewTimer(d)
	defer t.Stop()
	up := 0
	select {
	case <-t.C:
		up = 1
	case <-l.kick:
	case <-ctx.Done():
	}
	h.mu.Lock()
	l.step += up
	l.soon, l.state.Next = time.Time{}, time.Time{}
	h.mu.Unlock()
}

// hookNext 发下一批。每次都读一遍现在的设置：发着的时候可能改了地址、停了、删了，停了和删了的不发，排着的也不留。
func (s *Server) hookNext(ctx context.Context, id string, l *hookLine) (hookStep, error) {
	h := s.hooks
	h.mu.Lock()
	l.more = false
	done := l.last
	h.mu.Unlock()
	if s.svc.Gate().Frozen() { // 正在切换服务器：等恢复了再发，切过去了的由新站发
		return hookStep{rest: h.rest}, nil
	}
	ws, err := s.svc.Webhooks(ctx)
	if err != nil {
		return hookStep{}, err
	}
	i := slices.IndexFunc(ws, func(w forum.Webhook) bool { return w.ID == id })
	if i < 0 || ws[i].Off {
		if err := s.svc.DropHookJobs(ctx, id, 0, 0); err != nil {
			return hookStep{}, err
		}
		return hookStep{done: h.idle(id, l, i < 0)}, nil
	}
	w := ws[i]
	ms, last, at, err := s.hookBatch(ctx, w, done)
	if err != nil {
		return hookStep{}, err
	}
	if len(ms) == 0 {
		return hookStep{done: h.idle(id, l, false)}, nil
	}
	if s.svc.Now().Sub(at) > forum.HookJobKeep {
		n, err := s.svc.ExpireHookJobs(ctx, id)
		if err != nil {
			return hookStep{}, err
		}
		h.mu.Lock()
		l.state.Old += n
		h.mu.Unlock()
		s.log.Warn("Webhook：过了一天还没送到的不发了", "name", w.Name, "count", n)
		return hookStep{}, nil
	}

	h.setLast(l, last)
	err = s.hookSend(ctx, w, ms)
	h.note(id, err, len(ms))
	var e *hook.Error
	if errors.As(err, &e) && e.Retry {
		if l.fails++; l.fails == 1 { // 只有这个任务动它；后面的几十次不用都写进日志
			s.log.Warn("Webhook 没送到，过一阵再试", "name", w.Name, "event", ms[0].Event, "err", err)
		}
		busy := e.Status == http.StatusTooManyRequests || e.Wait > 0
		if busy || l.fails < hookPoor || !s.hookPast(ctx, w, last) {
			h.setLast(l, done)
			return hookStep{retry: true, rest: e.Wait}, nil
		}
		// 后面的收得到：再试它最后一次，还不行就不等它了。
		if !pause(ctx, h.gap(w.Kind())) {
			return hookStep{}, nil
		}
		err = s.hookSend(ctx, w, ms)
		h.note(id, err, len(ms))
	}
	switch {
	case err != nil:
		s.log.Warn("Webhook 没送到，不再试了", "name", w.Name, "event", ms[0].Event, "err", err)
	case l.fails > 0:
		s.log.Info("Webhook 又送到了", "name", w.Name, "tries", l.fails+1)
	}
	h.mu.Lock()
	l.fails, l.step = 0, 0
	h.mu.Unlock()
	if err := s.svc.DropHookJobs(context.WithoutCancel(ctx), id, 0, last); err != nil { // 发下一批时会再删一遍
		s.log.Error("Webhook：发完的删不掉", "err", err)
	}
	return hookStep{rest: h.gap(w.Kind())}, nil
}

// hookPast 越过一直没送到的那一批，把后面的一批发出去试试，看是不是只有那一批对方收不了。
func (s *Server) hookPast(ctx context.Context, w forum.Webhook, after int) bool {
	ms, last, _, err := s.hookBatch(ctx, w, after)
	if err != nil || len(ms) == 0 || !pause(ctx, s.hooks.gap(w.Kind())) || s.hookSend(ctx, w, ms) != nil {
		return false
	}
	s.hooks.note(w.ID, nil, len(ms))
	if err := s.svc.DropHookJobs(context.WithoutCancel(ctx), w.ID, after, last); err != nil {
		s.log.Error("Webhook：发完的删不掉", "err", err)
	}
	return true
}

// hookBatch 是 w 排在 after 后面、该一起发的几条，last 是最后一条的编号，at 是第一条什么时候排上的。
func (s *Server) hookBatch(ctx context.Context, w forum.Webhook, after int) (ms []hook.Message, last int, at time.Time, err error) {
	take := 1
	if w.Kind().Chat() {
		take = hookTake
	}
	js, err := s.svc.HookJobs(ctx, w.ID, after, take)
	if err != nil || len(js) == 0 {
		return nil, 0, at, err
	}
	for _, j := range js {
		ms = append(ms, hook.Message{ID: j.Delivery, Event: j.Event, JSON: []byte(j.Payload), Text: j.Message})
	}
	n := w.Kind().Batch(ms)
	return ms[:n], js[n-1].ID, js[0].CreatedAt, nil
}

// hookSend 往外发。正在发的不因为要退出就断掉：断在半路不知道对方收到没有，下次又发一遍。
func (s *Server) hookSend(ctx context.Context, w forum.Webhook, ms []hook.Message) error {
	return hook.Send(context.WithoutCancel(ctx), s.hooks.client, userAgent, w.URL, w.Secret, ms)
}

func (h *hookHub) setLast(l *hookLine, id int) {
	h.mu.Lock()
	l.last = id
	h.mu.Unlock()
}

// note 记下最近一次送到没有，后台那页上看。
func (h *hookHub) note(id string, err error, n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	l := h.line(id)
	l.state.At, l.state.Err = time.Now(), ""
	if err != nil {
		l.state.Err = err.Error()
	} else {
		l.state.Sent += n
	}
}

// pause 等一会儿，程序要退出时马上返回 false。
func pause(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// ---- 后台的"群通知和 Webhook"页 ----

func (s *Server) hooksAdmin(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.renderHooks(w, r, http.StatusOK, func(d *views.HooksData) {
		d.At = q.Get("at")
		switch done := q.Get("done"); done {
		case "new", "save", "delete", "on", "off", "sent":
			d.Msg = i18n.T(r.Context(), "hook.done_"+done)
			d.Open = done == "new" || done == "sent" // 接着就要点"发一条试试"
		}
		if !slices.ContainsFunc(d.Items, func(x forum.Webhook) bool { return x.ID == d.At }) {
			d.At = ""
		}
	})
}

func (s *Server) renderHooks(w http.ResponseWriter, r *http.Request, status int, fill func(*views.HooksData)) {
	ctx := r.Context()
	ws, err := s.svc.Webhooks(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	wait, err := s.svc.HookWaiting(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.HooksData{Items: ws, NoURL: s.baseURL() == "", URL: strings.TrimSuffix(s.baseURL(), "/"), Site: s.siteName(r), State: map[string]views.HookState{}}
	s.hooks.mu.Lock()
	for _, x := range ws {
		st := views.HookState{}
		if l := s.hooks.lines[x.ID]; l != nil {
			st = l.state
		}
		st.Waiting = wait[x.ID]
		d.State[x.ID] = st
	}
	s.hooks.mu.Unlock()
	fill(&d)
	w.Header().Set("Cache-Control", "no-store") // 页面上有密钥
	s.render(w, r, status, views.HooksPage(s.page(r, i18n.T(ctx, "hook.heading")), d))
}

func hookDone(w http.ResponseWriter, r *http.Request, id, done string) {
	q := url.Values{"done": {done}}
	to := "/admin/webhooks?"
	if id != "" {
		q.Set("at", id)
		http.Redirect(w, r, to+q.Encode()+"#hook-"+id, http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, to+q.Encode(), http.StatusSeeOther)
}

// hookSave 新建 POST /admin/webhooks，或者修改 POST /admin/webhooks/{id}。
func (s *Server) hookSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	id := r.PathValue("id")
	in := forum.Webhook{ID: id, Name: r.PostForm.Get("name"), URL: r.PostForm.Get("url"), Events: r.PostForm["event"]}
	set, kind := r.PostForm.Get("set"), r.PostForm.Get("for")
	if es, ok := views.HookSet(set); ok { // 加的时候选了现成的一套
		in.Events = es
	}
	if id != "" {
		old, ok := s.hookByID(w, r, id)
		if !ok {
			return
		}
		in.Off = old.Off
	} else if strings.TrimSpace(in.Name) == "" { // 没起名字的，是哪一家就叫什么
		ws, err := s.svc.Webhooks(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		in.Name = views.HookName(ctx, hook.KindOf(strings.TrimSpace(in.URL)), ws)
	}
	x, err := s.svc.SaveWebhook(ctx, currentUser(ctx), in)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.renderHooks(w, r, http.StatusUnprocessableEntity, func(d *views.HooksData) { d.At, d.In, d.For, d.Set, d.Errors = id, in, kind, set, fe })
	case err != nil:
		s.handleErr(w, r, err)
	default:
		s.hooks.kick(x.ID)
		s.log.Info("管理员改了 Webhook", "user", currentUser(ctx).Username, "name", x.Name, "kind", x.Kind())
		switch {
		case id != "":
			hookDone(w, r, x.ID, "save")
		case r.PostForm.Get("try") != "": // 接上马上发一条
			s.hookTry(w, r, x, "hook.failed_new")
		default:
			hookDone(w, r, x.ID, "new")
		}
	}
}

func (s *Server) hookByID(w http.ResponseWriter, r *http.Request, id string) (forum.Webhook, bool) {
	ws, err := s.svc.Webhooks(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return forum.Webhook{}, false
	}
	i := slices.IndexFunc(ws, func(x forum.Webhook) bool { return x.ID == id })
	if i < 0 {
		s.notFound(w, r)
		return forum.Webhook{}, false
	}
	return ws[i], true
}

// hookToggle 停用、启用 POST /admin/webhooks/{id}/toggle。
func (s *Server) hookToggle(w http.ResponseWriter, r *http.Request) {
	x, ok := s.hookByID(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	ctx := r.Context()
	x.Off = !x.Off
	if _, err := s.svc.SaveWebhook(ctx, currentUser(ctx), x); err != nil {
		s.handleErr(w, r, err)
		return
	}
	done := "on"
	if x.Off {
		done = "off"
	}
	s.hooks.kick(x.ID)
	hookDone(w, r, x.ID, done)
}

// hookTest 马上发一条试试 POST /admin/webhooks/{id}/test，等它回了再说送到没有。
func (s *Server) hookTest(w http.ResponseWriter, r *http.Request) {
	if x, ok := s.hookByID(w, r, r.PathValue("id")); ok {
		s.hookTry(w, r, x, "hook.failed")
	}
}

// hookTry 发一条试试，没送到时用 failed 那句说为什么。
func (s *Server) hookTry(w http.ResponseWriter, r *http.Request, x forum.Webhook, failed string) {
	ctx := r.Context()
	text := i18n.T(i18n.WithLang(ctx, s.ext().cfg.Lang), "hook.text.ping")
	m, err := s.hookMessage(ctx, forum.HookPing, &hookThing{Ping: text}, text)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	err = hook.Send(ctx, s.hooks.client, userAgent, x.URL, x.Secret, []hook.Message{m})
	s.hooks.note(x.ID, err, 1)
	if err != nil {
		s.renderHooks(w, r, http.StatusOK, func(d *views.HooksData) {
			d.At, d.Fail = x.ID, i18n.T(ctx, failed, views.HookWhy(ctx, err.Error()))
		})
		return
	}
	s.hooks.kick(x.ID) // 通了，排着的也别等了
	hookDone(w, r, x.ID, "sent")
}

func (s *Server) hookDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	if err := s.svc.DeleteWebhook(ctx, currentUser(ctx), id); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.hooks.mu.Lock()
	if l := s.hooks.lines[id]; l != nil && !l.running {
		delete(s.hooks.lines, id)
	}
	s.hooks.mu.Unlock()
	s.hooks.kick(id)
	s.log.Info("管理员删了 Webhook", "user", currentUser(ctx).Username, "id", id)
	hookDone(w, r, "", "delete")
}
