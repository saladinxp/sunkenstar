package web

import (
	"errors"
	"html"
	"net/http"
	"strconv"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 私信：/messages 是对话列表，/messages/{用户名} 是和这个人的对话。规则在 forum 包（messages.go）里。
// 打开对话页、实时收到新消息都算读过了；页头信封上的数字跟着推送刷新。

// inbox 是私信列表。带着 ?to=用户名 时是"写给谁"：找到人就去对话页，找不到留在列表上说一声。
func (s *Server) inbox(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	me := currentUser(ctx)
	q := r.URL.Query()
	d := views.InboxData{Me: me, Page: min(max(atoi(q.Get("page"), 1), 1), 10000)}
	status := http.StatusOK
	if to := q.Get("to"); to != "" {
		peer, err := s.svc.UserByName(ctx, to)
		switch {
		case err == nil && peer.ID != me.ID:
			redirect(w, r, views.DMURL(peer.Username))
			return
		case err == nil:
			d.Error, status = "dm.no_self", http.StatusUnprocessableEntity
		case errors.Is(err, forum.ErrNotFound):
			d.Error, status = "dm.no_user", http.StatusNotFound
		default:
			s.serverError(w, r, err)
			return
		}
		d.To = to
	}
	var err error
	if d.Items, d.Last, d.HasMore, err = s.svc.Inbox(ctx, me.ID, d.Page); err != nil {
		s.serverError(w, r, err)
		return
	}
	p := s.page(r, i18n.T(ctx, "dm.heading"))
	p.NoIndex = true
	w.Header().Set("Cache-Control", "no-store") // 私信的内容不留在浏览器和中间的缓存里
	s.render(w, r, status, views.InboxPage(p, d))
}

// dmPeer 找出地址里的对方。找不到时显示 404；是自己时回到列表（"先发给我看看"的欢迎私信除外）；大小写和用户名不一样时跳到正规的地址。
func (s *Server) dmPeer(w http.ResponseWriter, r *http.Request) (*ent.User, bool) {
	ctx := r.Context()
	name := r.PathValue("name")
	peer, err := s.svc.UserByNameAny(ctx, name) // 对方注销了也能看以前的对话，只是不能再发
	if err != nil {
		s.handleErr(w, r, err)
		return nil, false
	}
	if me := currentUser(ctx).ID; peer.ID == me {
		c, err := s.svc.ConversationWith(ctx, me, me)
		if err != nil {
			s.serverError(w, r, err)
			return nil, false
		}
		if c == nil {
			redirect(w, r, "/messages")
			return nil, false
		}
	}
	if name != peer.Username && r.Method == http.MethodGet {
		u := views.DMURL(peer.Username)
		if r.URL.RawQuery != "" {
			u += "?" + r.URL.RawQuery
		}
		redirect(w, r, u)
		return nil, false
	}
	return peer, true
}

// dmPage 是和一个人的对话页。看的是最新的消息时标记成读过了。
func (s *Server) dmPage(w http.ResponseWriter, r *http.Request) {
	peer, ok := s.dmPeer(w, r)
	if !ok {
		return
	}
	s.renderDM(w, r, peer, max(atoi(r.URL.Query().Get("before"), 0), 0), "", "", http.StatusOK)
}

func (s *Server) renderDM(w http.ResponseWriter, r *http.Request, peer *ent.User, before int, body, errMsg string, status int) {
	ctx := r.Context()
	me := currentUser(ctx)
	d := views.DMData{Me: me, Peer: peer, Before: before, Body: body, Error: errMsg, Loc: s.svc.Zone()}
	c, err := s.svc.ConversationWith(ctx, me.ID, peer.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Conv = c
	if c != nil {
		if d.Messages, d.More, err = s.svc.Messages(ctx, me.ID, c, before); err != nil {
			s.serverError(w, r, err)
			return
		}
		if before == 0 {
			if d.Conv, err = s.markDMRead(r, c, d.Messages); err != nil {
				s.serverError(w, r, err)
				return
			}
		}
	}
	rel, err := s.svc.DMRelation(ctx, c, me.ID, peer.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Send = s.svc.CanMessage(me, peer, c, rel)
	d.CanSame = s.svc.CanAskAbout(ctx, me, peer)
	p := s.page(r, i18n.T(ctx, "dm.title", views.UserName(ctx, peer)))
	p.NoIndex = true
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, status, views.DMPage(p, d))
}

// markDMRead 把对话标成读到 ms 的最后一条。正在切换服务器（写入冻结）时记不下，不影响看。
func (s *Server) markDMRead(r *http.Request, c *ent.Conversation, ms []*ent.Message) (*ent.Conversation, error) {
	if len(ms) == 0 {
		return c, nil
	}
	out, err := s.svc.MarkConversationRead(r.Context(), currentUser(r.Context()).ID, c, ms[len(ms)-1].ID)
	if errors.Is(err, db.ErrFrozen) {
		return c, nil
	}
	return out, err
}

// dmSend 发一条私信。HTMX 请求返回页面上最后一条（after）之后的所有消息（中间对方发的也一起带上），
// 追加到对话末尾；普通请求跳回对话页。
func (s *Server) dmSend(w http.ResponseWriter, r *http.Request) {
	peer, ok := s.dmPeer(w, r)
	if !ok {
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	if peer.ID == me.ID {
		redirect(w, r, "/messages")
		return
	}
	body := r.PostFormValue("body")
	if !s.allowMe(s.postLimit, r) {
		s.dmFailed(w, r, peer, body, "err.rate_limited", http.StatusTooManyRequests)
		return
	}
	m, c, err := s.svc.SendMessage(ctx, me, peer, body)
	if err != nil {
		key := views.DMErrKey(err)
		if key == "" {
			s.handleErr(w, r, err)
			return
		}
		status := http.StatusForbidden
		switch key {
		case "err.dm_fast", "err.dm_new_limit":
			status = http.StatusTooManyRequests
		case "err.body_empty", "err.dm_long", "err.dice_expr", "err.dice_many":
			status = http.StatusUnprocessableEntity
		}
		s.dmFailed(w, r, peer, body, key, status)
		return
	}
	s.draftDone(w, r, views.DraftDM(peer.ID))
	if !isHTMX(r) {
		redirect(w, r, views.DMURL(peer.Username)+"#m"+strconv.Itoa(m.ID))
		return
	}
	ms := []*ent.Message{m}
	if r.PostForm.Has("after") {
		if ms, err = s.svc.MessagesAfter(ctx, me.ID, c, atoi(r.PostFormValue("after"), 0)); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if _, err := s.markDMRead(r, c, ms); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.DMList(views.DMItems{Me: me, Peer: peer, Messages: ms, Loc: s.svc.Zone()}))
}

// dmFailed 显示发送失败：HTMX 请求只把错误放进输入框下面，普通请求重新渲染对话页并保留写的内容。
func (s *Server) dmFailed(w http.ResponseWriter, r *http.Request, peer *ent.User, body, key string, status int) {
	msg := i18n.T(r.Context(), key)
	if isHTMX(r) {
		w.Header().Set("HX-Retarget", "#dm-error")
		w.Header().Set("HX-Reswap", "innerHTML")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(html.EscapeString(msg)))
		return
	}
	s.renderDM(w, r, peer, 0, body, msg, status)
}

// dmNew 是 GET /messages/{name}/new?after=ID：收到私信推送以后来取 after 之后的新消息，取到了就算读过了。
// 没有新的返回 204（推送可能是别人发来的）。不是 HTMX 请求时回对话页。
func (s *Server) dmNew(w http.ResponseWriter, r *http.Request) {
	peer, ok := s.dmPeer(w, r)
	if !ok {
		return
	}
	if !isHTMX(r) {
		redirect(w, r, views.DMURL(peer.Username))
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	w.Header().Set("Cache-Control", "no-store")
	c, err := s.svc.ConversationWith(ctx, me.ID, peer.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if c == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ms, err := s.svc.MessagesAfter(ctx, me.ID, c, max(atoi(r.URL.Query().Get("after"), 0), 0))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if len(ms) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if _, err := s.markDMRead(r, c, ms); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.DMList(views.DMItems{Me: me, Peer: peer, Messages: ms, Loc: s.svc.Zone()}))
}

// dmOlder 是 GET /messages/{name}/older?before=ID："更早的消息"就地加载到上面。不是 HTMX 请求时翻到前一页。
func (s *Server) dmOlder(w http.ResponseWriter, r *http.Request) {
	peer, ok := s.dmPeer(w, r)
	if !ok {
		return
	}
	before := max(atoi(r.URL.Query().Get("before"), 0), 0)
	if !isHTMX(r) {
		redirect(w, r, views.DMURL(peer.Username)+"?before="+strconv.Itoa(before))
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	c, err := s.svc.ConversationWith(ctx, me.ID, peer.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.DMItems{Me: me, Peer: peer, Loc: s.svc.Zone()}
	if c != nil && before > 0 {
		var more bool
		if d.Messages, more, err = s.svc.Messages(ctx, me.ID, c, before); err != nil {
			s.serverError(w, r, err)
			return
		}
		if more && len(d.Messages) > 0 {
			d.Older = views.DMURL(peer.Username) + "/older?before=" + strconv.Itoa(d.Messages[0].ID)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, views.DMOlder(d))
}

// dmClear 是"删除对话"：只清掉自己这边，回到列表。
func (s *Server) dmClear(w http.ResponseWriter, r *http.Request) {
	peer, ok := s.dmPeer(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	c, err := s.svc.ConversationWith(ctx, me.ID, peer.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if c != nil {
		if err := s.svc.ClearConversation(ctx, me.ID, c); err != nil {
			s.handleErr(w, r, err)
			return
		}
	}
	redirect(w, r, "/messages")
}

// dmBadge 是页头信封的片段，htmx 收到推送或者定时来取。没登录时返回 204，页面上的信封不变。
func (s *Server) dmBadge(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	if u == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	n, err := s.svc.DMUnread(ctx, u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, views.DMBadge(n))
}

// setDMOpen 是设置页的"接收私信"开关。
func (s *Server) setDMOpen(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	if _, err := s.svc.SetDMOpen(ctx, currentUser(ctx), r.PostFormValue("dm_open") == "1"); err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, "/settings/privacy?dm=1#privacy")
}
