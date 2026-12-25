package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 星砂：打赏、钱包、头像框 ----

// tipErrKey 是打赏没成功时给人看的原因；不是这几种的返回 ""（按普通错误处理）。
func tipErrKey(err error) string {
	var fe forum.FormError
	switch {
	case errors.Is(err, forum.ErrCoins):
		return "tip.poor"
	case errors.Is(err, forum.ErrTipCap):
		return "tip.cap"
	case errors.Is(err, forum.ErrTipSelf):
		return "tip.self"
	case errors.Is(err, forum.ErrMuted):
		return "tip.muted"
	case errors.Is(err, forum.ErrUnverified):
		return "err.unverified"
	case errors.As(err, &fe):
		return "err.forbidden"
	}
	return ""
}

// tip 给一层楼打赏 POST /p/{id}/tip。HTMX 请求换掉楼层上的打赏菜单（打开着，带上结果）；
// 没开 JS 时成功了回到那层楼，没成功显示原因。
func (s *Server) tip(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	if !s.allowMe(s.reactLimit, r) {
		s.errorPage(w, r, http.StatusTooManyRequests)
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	amount := atoi(r.PostFormValue("amount"), 0)
	_, err := s.svc.Tip(ctx, me, id, amount)
	key := tipErrKey(err)
	if err != nil && key == "" {
		s.handleErr(w, r, err)
		return
	}
	if !isHTMX(r) {
		if key != "" {
			s.errorPageWith(w, r, http.StatusUnprocessableEntity, "error.403.title", key)
			return
		}
		p, _, err := s.svc.PostFor(ctx, id, me)
		if err != nil {
			s.handleErr(w, r, err)
			return
		}
		redirect(w, r, views.FloorURL(p.ThreadID, p.Floor))
		return
	}
	p, t, err := s.svc.PostFor(ctx, id, me)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	tipped, err := s.svc.TippedToday(ctx, me.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	tp, err := s.svc.PostTippers(ctx, []int{id}, tipShowTippers)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	st := views.TipState{Balance: me.Coins, Left: max(s.svc.Points().TipCap-tipped, 0), Tippers: tp[id], Err: key != ""}
	if key != "" {
		st.Note = i18n.T(ctx, key)
	} else {
		st.Note = i18n.T(ctx, "tip.done", amount)
	}
	s.render(w, r, http.StatusOK, views.TipBox(t, p, st))
}

// walletData 装好钱包页要的东西：第 page 页流水、有的头像框和勋章、今天打赏了多少。
func (s *Server) walletData(r *http.Request, page int) (views.WalletData, error) {
	ctx := r.Context()
	me := currentUser(ctx)
	d := views.WalletData{User: me, Page: max(page, 1)}
	var err error
	if d.Logs, d.More, err = s.svc.CoinLogs(ctx, me.ID, d.Page); err != nil {
		return d, err
	}
	if d.Users, err = s.svc.CoinUsers(ctx, d.Logs); err != nil {
		return d, err
	}
	var postIDs []int
	for _, l := range d.Logs {
		if l.PostID != nil {
			postIDs = append(postIDs, *l.PostID)
		}
	}
	if d.Anon, err = s.svc.AnonPostThreads(ctx, postIDs); err != nil {
		return d, err
	}
	if d.Posts, err = s.svc.CoinPosts(ctx, me.ID, d.Logs); err != nil {
		return d, err
	}
	if d.Owned, err = s.svc.OwnedFrames(ctx, me.ID); err != nil {
		return d, err
	}
	earned, err := s.svc.UserBadges(ctx, me.ID)
	if err != nil {
		return d, err
	}
	d.Badges = make(map[string]bool, len(earned))
	for _, b := range earned {
		d.Badges[b.Key] = true
	}
	if d.Topup, err = s.topupBox(r); err != nil {
		return d, err
	}
	d.Tipped, err = s.svc.TippedToday(ctx, me.ID)
	return d, err
}

// wallet 是钱包页 GET /wallet：余额、怎么得星砂、头像框、流水。
// 买、戴、摘头像框以后跳回来，地址带着 ?ok=buy|wear|off&frame=代号，页面上说一声。
func (s *Server) wallet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	d, err := s.walletData(r, atoi(q.Get("page"), 1))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	f, known := forum.FrameOf(q.Get("frame"))
	switch ok := q.Get("ok"); {
	case ok == "topup":
		s.topupFlash(r, &d)
	case ok == "off":
		d.Notice = i18n.T(ctx, "frame.done_off")
	case (ok == "buy" || ok == "wear") && known:
		if ok == "buy" && f.Price == 0 {
			ok = "claim" // 免费的说"领到了"
		}
		d.Notice = i18n.T(ctx, "frame.done_"+ok, i18n.T(ctx, "frame."+f.Key+".name"))
	}
	s.render(w, r, http.StatusOK, views.WalletPage(s.page(r, i18n.T(ctx, "wallet.title")), d))
}

// walletFrame 买、戴上或摘下头像框 POST /wallet/frame（do=buy|wear|off，frame=代号）。
func (s *Server) walletFrame(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	do, key := r.PostFormValue("do"), r.PostFormValue("frame")
	var err error
	switch do {
	case "buy":
		err = s.svc.BuyFrame(ctx, me, key)
		if errors.Is(err, forum.ErrFrameOwned) {
			do, err = "wear", s.svc.WearFrame(ctx, me, key) // 已经有了（比如连点两下）：当作戴上
		}
	case "wear":
		err = s.svc.WearFrame(ctx, me, key)
	case "off":
		key, err = "", s.svc.WearFrame(ctx, me, "")
	default:
		http.Error(w, "bad action", http.StatusBadRequest)
		return
	}
	var msg string
	switch {
	case errors.Is(err, forum.ErrCoins):
		msg = i18n.T(ctx, "tip.poor")
	case errors.Is(err, forum.ErrFrameLocked):
		msg = i18n.T(ctx, "err.forbidden")
	case errors.Is(err, forum.ErrNoFrame):
		err = forum.ErrNotFound
	}
	if msg != "" {
		d, derr := s.walletData(r, 1)
		if derr != nil {
			s.serverError(w, r, derr)
			return
		}
		d.Err, d.ErrAt = msg, key
		s.render(w, r, http.StatusUnprocessableEntity, views.WalletPage(s.page(r, i18n.T(ctx, "wallet.title")), d))
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	to := "/wallet?ok=" + do
	if key != "" {
		to += "&frame=" + url.QueryEscape(key)
	}
	redirect(w, r, to+"#frames")
}

// adjustCoins 管理员给人加或减星砂 POST /u/{name}/coins。
func (s *Server) adjustCoins(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	raw, note := strings.TrimSpace(r.PostFormValue("amount")), r.PostFormValue("note")
	amount, perr := strconv.Atoi(raw)
	if perr == nil {
		_, err = s.svc.AdjustCoins(ctx, currentUser(ctx), u.ID, amount, note)
	} else {
		err = forum.FormError{"coins": "err.coins_amount"}
	}
	var fe forum.FormError
	if errors.As(err, &fe) {
		d, err := s.userData(r, u)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.CoinsErr = fe["coins"]
		if d.CoinsErr == "" {
			d.CoinsErr = fe["coins_note"]
		}
		d.CoinsAmount, d.CoinsNote = raw, note
		s.render(w, r, http.StatusUnprocessableEntity, views.UserPage(s.page(r, u.Username), d))
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, "/u/"+url.PathEscape(u.Username)+"#ban")
}
