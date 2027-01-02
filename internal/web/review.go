package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 先审后发的网页部分：版务里的审核队列、后台的设置、作者的"我的待审核"、回帖被压下来时的占位卡。
// 业务规则见 forum/review.go。

// boardMap 是版块 ID → 版块。
func (s *Server) boardMap(ctx context.Context) (map[int]*ent.Board, error) {
	bs, err := s.svc.Boards(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[int]*ent.Board, len(bs))
	for _, b := range bs {
		m[b.ID] = b
	}
	return m, nil
}

// heldViews 把作者自己的待审核渲染好（正文、版块）。作者就是当前登录的人。
func (s *Server) heldViews(ctx context.Context, hs []*ent.HeldPost) ([]views.HeldView, error) {
	if len(hs) == 0 {
		return nil, nil
	}
	boards, err := s.boardMap(ctx)
	if err != nil {
		return nil, err
	}
	to, err := s.svc.HeldTargets(ctx, hs)
	if err != nil {
		return nil, err
	}
	out := make([]views.HeldView, len(hs))
	for i, h := range hs {
		html, err := s.svc.HeldHTML(ctx, h)
		if err != nil {
			return nil, err
		}
		out[i] = views.HeldView{Item: h, Board: boards[h.BoardID], HTML: html, Me: currentUser(ctx)}
		if t, ok := to[h.ID]; ok && t.To != nil && t.To.AuthorID != h.AuthorID {
			out[i].To = t.Author
		}
	}
	return out, nil
}

// heldIn 是当前登录的人在这个主题里等审核（或者被驳回了）的：回帖（withReplies 时才要），和按楼层的 ID 分好的楼中楼。
func (s *Server) heldIn(ctx context.Context, threadID int, withReplies bool) (replies []views.HeldView, comments map[int][]views.HeldView, err error) {
	hs, err := s.svc.HeldIn(ctx, currentUser(ctx), threadID)
	if err != nil {
		return nil, nil, err
	}
	if !withReplies {
		hs = slices.DeleteFunc(hs, func(h *ent.HeldPost) bool { return h.Kind == heldpost.KindReply })
	}
	vs, err := s.heldViews(ctx, hs)
	if err != nil {
		return nil, nil, err
	}
	for _, v := range vs {
		if v.Item.Kind != heldpost.KindComment {
			replies = append(replies, v)
			continue
		}
		if comments == nil {
			comments = map[int][]views.HeldView{}
		}
		id := forum.HeldPostID(v.Item)
		comments[id] = append(comments[id], v)
	}
	return replies, comments, nil
}

// replyHeld 是回帖被压下来以后：草稿清掉；HTMX 请求在最后一页时把占位卡追加到楼层后面，否则整页跳到最后一页的占位卡。
func (s *Server) replyHeld(w http.ResponseWriter, r *http.Request, threadID int, h *ent.HeldPost) {
	ctx := r.Context()
	s.draftDone(w, r, views.DraftReply(threadID))
	t, err := s.svc.ThreadFor(ctx, threadID, currentUser(ctx))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	last := forum.Pages(t)
	if isHTMX(r) && atoi(r.PostFormValue("page"), 0) == last {
		vs, err := s.heldViews(ctx, []*ent.HeldPost{h})
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		w.Header().Set("HX-Retarget", views.HeldListTarget)
		w.Header().Set("HX-Reswap", "beforeend")
		v := views.Viewer{User: currentUser(ctx)}
		if v.Pace, err = s.svc.PaceOf(ctx, v.User, t); err != nil {
			s.serverError(w, r, err)
			return
		}
		s.render(w, r, http.StatusOK, views.NewHeldReply(t, vs[0], views.ThreadPageURL(threadID, last), v))
		return
	}
	redirect(w, r, views.ThreadPageURL(threadID, last)+"#held-"+strconv.Itoa(h.ID))
}

// pending 是"我的待审核"：自己还在等的和被驳回的帖子。打开就算看过了驳回。
func (s *Server) pending(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	hs, err := s.svc.HeldBy(ctx, u)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	items, err := s.heldViews(ctx, hs)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	hidden, err := s.svc.HiddenBy(ctx, u)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := s.svc.MarkHeldSeen(ctx, u); err != nil {
		s.log.Warn("记下看过驳回失败", "err", err)
	}
	if err := s.svc.MarkHiddenSeen(ctx, u); err != nil {
		s.log.Warn("记下看过藏起来的帖子失败", "err", err)
	}
	p := s.page(r, i18n.T(ctx, "held.heading"))
	p.NoIndex = true
	p.HeldUnseen, p.HiddenNew = 0, 0
	d := views.PendingData{Items: items, Hidden: hidden, Sent: r.URL.Query().Get("sent") == "1"}
	s.render(w, r, http.StatusOK, views.PendingPage(p, d))
}

// withdrawHeld 是作者撤回还在等的、或者删掉被驳回的一条。HTMX 请求返回空（卡片去掉），否则回到 next。
func (s *Server) withdrawHeld(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	if err := s.svc.Withdraw(ctx, currentUser(ctx), id); err != nil {
		s.handleErr(w, r, err)
		return
	}
	if isHTMX(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		return
	}
	redirect(w, r, safeNext(r.PostFormValue("next")))
}

// ---- 版务：审核队列 ----

// heldCards 把队列里的待审核渲染成卡片（正文、版块、作者发过几篇）。
func (s *Server) heldCards(ctx context.Context, hs []*ent.HeldPost) ([]views.HeldCard, error) {
	if len(hs) == 0 {
		return nil, nil
	}
	boards, err := s.boardMap(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]int, 0, len(hs))
	for _, h := range hs {
		ids = append(ids, h.AuthorID)
	}
	posts, err := s.svc.AuthorPosts(ctx, ids)
	if err != nil {
		return nil, err
	}
	to, err := s.svc.HeldTargets(ctx, hs)
	if err != nil {
		return nil, err
	}
	out := make([]views.HeldCard, len(hs))
	for i, h := range hs {
		html, err := s.svc.HeldHTML(ctx, h)
		if err != nil {
			return nil, err
		}
		out[i] = views.HeldCard{Item: h, Board: boards[forum.HeldBoard(h)], HTML: html, Posts: posts[h.AuthorID], Now: s.svc.Now(), Viewer: currentUser(ctx)}
		if t, ok := to[h.ID]; ok {
			out[i].To = &t
		}
	}
	return out, nil
}

// reviewQueue 是审核队列，先来的在前。
func (s *Server) reviewQueue(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	page := pageNo(r.URL.Query())
	hs, more, err := s.svc.HeldQueue(ctx, u, page)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	d := views.ReviewData{Page: page, HasMore: more}
	if d.Items, err = s.heldCards(ctx, hs); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Settings, err = s.svc.ReviewSettings(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Done = r.URL.Query().Get("done")
	s.render(w, r, http.StatusOK, views.ReviewPage(s.page(r, i18n.T(ctx, "mod.tab.review")), d))
}

// reviewFailed 是通过、驳回不成：HTMX 请求把这张卡片换成带着错误的样子，否则整页重新显示（这张卡片上写着错误）。
func (s *Server) reviewFailed(w http.ResponseWriter, r *http.Request, id int, msg, reason string, status int) {
	ctx := r.Context()
	h, err := s.svc.HeldItem(ctx, currentUser(ctx), id)
	if err != nil {
		s.reviewGone(w, r, id)
		return
	}
	cards, err := s.heldCards(ctx, []*ent.HeldPost{h})
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	cards[0].Error, cards[0].Reason = msg, reason
	if isHTMX(r) {
		s.render(w, r, http.StatusOK, views.HeldCardItem(cards[0]))
		return
	}
	hs, more, err := s.svc.HeldQueue(ctx, currentUser(ctx), 1)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.ReviewData{Page: 1, HasMore: more}
	if d.Items, err = s.heldCards(ctx, hs); err != nil {
		s.serverError(w, r, err)
		return
	}
	for i := range d.Items {
		if d.Items[i].Item.ID == id {
			d.Items[i] = cards[0]
		}
	}
	if d.Settings, err = s.svc.ReviewSettings(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, views.ReviewPage(s.page(r, i18n.T(ctx, "mod.tab.review")), d))
}

// heldDone 是就地处理完一条：卡片换成一行字，导航和标签上还有几条跟着变。
func (s *Server) heldDone(w http.ResponseWriter, r *http.Request, c views.HeldCard) {
	p := views.Page{User: currentUser(r.Context())}
	s.countMod(r, &p)
	s.render(w, r, http.StatusOK, views.HeldDone(p, c))
}

// reviewGone 是这一条已经没有了（别人处理了、作者撤回了）：HTMX 请求把卡片换成一行字，否则回到队列。
func (s *Server) reviewGone(w http.ResponseWriter, r *http.Request, id int) {
	if isHTMX(r) {
		s.heldDone(w, r, views.HeldCard{Item: &ent.HeldPost{ID: id}, Done: views.HeldGone})
		return
	}
	redirect(w, r, "/admin/review?done=gone")
}

// approveError 把通过 h 时发帖失败的原因翻译成一句话。认不出来的返回空。
func approveError(ctx context.Context, h *ent.HeldPost, err error) string {
	var fe forum.FormError
	var denied *forum.BoardDenied
	switch {
	case errors.As(err, &fe):
		for _, k := range []string{"body", "title", "board", "poll_options", "poll_question", "wager_options", "wager_question", "wager_closes", "poll_max", "poll_days", "bounty"} {
			if v := fe[k]; v != "" {
				return i18n.T(ctx, "review.cannot", i18n.T(ctx, v))
			}
		}
		for _, v := range fe {
			return i18n.T(ctx, "review.cannot", i18n.T(ctx, v))
		}
	case errors.Is(err, forum.ErrLocked):
		return i18n.T(ctx, "review.err_locked")
	case errors.Is(err, forum.ErrMuted):
		return i18n.T(ctx, "review.err_muted")
	case errors.Is(err, forum.ErrUnverified):
		return i18n.T(ctx, "review.err_unverified")
	case errors.As(err, &denied):
		return i18n.T(ctx, "review.err_denied")
	case errors.Is(err, forum.ErrNotFound) && h.Kind == heldpost.KindComment:
		return i18n.T(ctx, "review.err_gone_floor")
	case errors.Is(err, forum.ErrNotFound):
		return i18n.T(ctx, "review.err_gone_thread")
	}
	return ""
}

func (s *Server) reviewApprove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	// 管不了、已经没有了的先认出来：Approve 的 ErrNotFound 也可能是主题被删了。
	h, err := s.svc.HeldItem(ctx, u, id)
	if errors.Is(err, forum.ErrNotFound) {
		s.reviewGone(w, r, id)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	res, err := s.svc.Approve(ctx, u, id)
	switch {
	case errors.Is(err, forum.ErrReviewDone):
		s.reviewGone(w, r, id)
		return
	case err != nil:
		msg := approveError(ctx, h, err)
		if msg == "" {
			s.handleErr(w, r, err)
			return
		}
		s.reviewFailed(w, r, id, msg, "", http.StatusConflict)
		return
	}
	if res.TopicDay != "" {
		s.forgetToday()
	}
	s.helped.forget() // 可能是求助帖，也可能是勾了"已经解决"的回帖
	s.log.Info("通过了待审核的帖子", "by", u.Username, "thread", res.ThreadID, "floor", res.Floor)
	if isHTMX(r) {
		at := views.FloorURL(res.ThreadID, res.Floor)
		if res.CommentID > 0 {
			at = views.CommentURL(res.ThreadID, res.Floor, res.CommentID)
		}
		s.heldDone(w, r, views.HeldCard{
			Item: &ent.HeldPost{ID: id}, Done: views.HeldApproved, URL: at,
			Note: views.BountyShort(ctx, "review", res.BountyWant, res.BountyGot),
		})
		return
	}
	redirect(w, r, "/admin/review?done=approved")
}

func (s *Server) reviewReject(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	reason := r.PostFormValue("reason")
	h, err := s.svc.Reject(ctx, currentUser(ctx), id, reason)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.reviewFailed(w, r, id, i18n.T(ctx, fe["reason"]), reason, http.StatusUnprocessableEntity)
		return
	case errors.Is(err, forum.ErrNotFound), errors.Is(err, forum.ErrReviewDone):
		s.reviewGone(w, r, id)
		return
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	if isHTMX(r) {
		s.heldDone(w, r, views.HeldCard{Item: h, Done: views.HeldRejected})
		return
	}
	redirect(w, r, "/admin/review?done=rejected")
}

// ---- 后台：设置 ----

func (s *Server) reviewSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rs, err := s.svc.ReviewSettings(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.ReviewSettingsData{
		Mode: rs.Mode, Posts: strconv.Itoa(rs.Posts), Days: strconv.Itoa(rs.Days), Flagged: rs.Flagged,
		Saved: r.URL.Query().Get("saved") == "1",
	}
	s.renderReviewSettings(w, r, d, http.StatusOK)
}

func (s *Server) reviewSettingsSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	d := views.ReviewSettingsData{
		Mode: r.PostFormValue("mode"), Posts: r.PostFormValue("posts"), Days: r.PostFormValue("days"),
		Flagged: r.PostFormValue("flagged") == "1",
	}
	in := forum.ReviewSettings{Mode: d.Mode, Posts: atoi(d.Posts, -1), Days: atoi(d.Days, -1), Flagged: d.Flagged}
	if d.Posts == "" {
		in.Posts = 0
	}
	if d.Days == "" {
		in.Days = 0
	}
	if _, err := s.svc.SetReviewSettings(ctx, currentUser(ctx), in); err != nil {
		var fe forum.FormError
		if !errors.As(err, &fe) {
			s.handleErr(w, r, err)
			return
		}
		d.Errors = fe
		s.renderReviewSettings(w, r, d, http.StatusUnprocessableEntity)
		return
	}
	s.log.Info("改了先审后发的设置", "mode", in.Mode, "posts", in.Posts, "days", in.Days, "flagged", in.Flagged)
	redirect(w, r, "/admin/review/settings?saved=1")
}

func (s *Server) renderReviewSettings(w http.ResponseWriter, r *http.Request, d views.ReviewSettingsData, status int) {
	ctx := r.Context()
	s.render(w, r, status, views.ReviewSettingsPage(s.page(r, i18n.T(ctx, "review.heading")), d))
}
