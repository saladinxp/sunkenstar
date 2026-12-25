package web

import (
	"errors"
	"net/http"
	"strconv"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 竞猜帖的竞猜卡：POST 下注，POST …/close 提前封盘，…/settle 开奖，…/void 作废。
// HTMX 请求只换掉竞猜卡（带着结果或者出错的原因）；没开 JS 时成功了回到帖子的竞猜卡，没成功显示原因。

// wagerThread 取路径里的主题（看不到的主题当作不存在；不是竞猜帖也是 404）。
func (s *Server) wagerThread(w http.ResponseWriter, r *http.Request) (*ent.Thread, bool) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return nil, false
	}
	t, err := s.svc.ThreadFor(r.Context(), id, currentUser(r.Context()))
	if err != nil {
		s.handleErr(w, r, err)
		return nil, false
	}
	if !t.IsWager {
		s.notFound(w, r)
		return nil, false
	}
	return t, true
}

// wagerErrKey 是竞猜操作没成功时给人看的原因；不是这几种的返回 ""（按普通错误处理）。
func wagerErrKey(err error) string {
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		for _, k := range []string{"wager", "wager_win"} {
			if fe[k] != "" {
				return fe[k]
			}
		}
		return "err.forbidden"
	case errors.Is(err, forum.ErrCoins):
		return "wager.poor"
	case errors.Is(err, forum.ErrWagerSide):
		return "wager.side"
	case errors.Is(err, forum.ErrWagerClosed):
		return "wager.closed_err"
	case errors.Is(err, forum.ErrWagerOwner):
		return "wager.owner_note"
	case errors.Is(err, forum.ErrWagerBettor):
		return "wager.bettor_note"
	case errors.Is(err, forum.ErrWagerOpen):
		return "wager.open_err"
	case errors.Is(err, forum.ErrWagerOff):
		return "wager.off"
	case errors.Is(err, forum.ErrWagerDone):
		return "wager.ended"
	case errors.Is(err, forum.ErrMuted):
		return "wager.muted"
	case errors.Is(err, forum.ErrUnverified):
		return "err.unverified"
	}
	return ""
}

// wagerDone 是竞猜操作做完以后的回应：出错的按原因显示，HTMX 换掉竞猜卡，没开 JS 回到竞猜卡。
func (s *Server) wagerDone(w http.ResponseWriter, r *http.Request, t *ent.Thread, err error, okMsg string) {
	key := wagerErrKey(err)
	if err != nil && key == "" {
		s.handleErr(w, r, err)
		return
	}
	if !isHTMX(r) {
		if key != "" {
			s.errorMsg(w, r, http.StatusUnprocessableEntity, key)
			return
		}
		http.Redirect(w, r, "/t/"+strconv.Itoa(t.ID)+"#wager", http.StatusSeeOther)
		return
	}
	ctx := r.Context()
	msg := okMsg
	if key != "" {
		msg = i18n.T(ctx, key)
	}
	s.renderWager(w, r, t, msg, key != "")
}

// renderWager 重新读竞猜，渲染竞猜卡（HTMX 用）。
func (s *Server) renderWager(w http.ResponseWriter, r *http.Request, t *ent.Thread, msg string, isErr bool) {
	ctx := r.Context()
	u := currentUser(ctx)
	wv, err := s.svc.Wager(ctx, t, u)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if wv == nil {
		s.notFound(w, r)
		return
	}
	v := views.Viewer{User: u}
	if u != nil {
		v.Muted = s.svc.CheckWrite(u) != nil
	}
	s.render(w, r, http.StatusOK, views.WagerCard(t, wv, v, msg, isErr))
}

func (s *Server) bet(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	t, ok := s.wagerThread(w, r)
	if !ok {
		return
	}
	if !s.allowMe(s.reactLimit, r) {
		s.errorPage(w, r, http.StatusTooManyRequests)
		return
	}
	ctx := r.Context()
	opt, amount := atoi(r.PostFormValue("o"), 0), atoi(r.PostFormValue("amount"), 0)
	var err error
	var msg string
	if opt == 0 {
		err = forum.FormError{"wager": "err.wager_pick"}
	} else {
		var b *ent.WagerBet
		if b, err = s.svc.Bet(ctx, currentUser(ctx), t.ID, opt, amount); err == nil {
			msg = i18n.T(ctx, "wager.done_bet", s.wagerOptionText(r, b.OptionID), amount)
		}
	}
	s.wagerDone(w, r, t, err, msg)
}

// wagerOptionText 是选项的文字（下注以后的提示用），找不到时为空。
func (s *Server) wagerOptionText(r *http.Request, optionID int) string {
	o, err := s.svc.DB().WagerOption.Get(r.Context(), optionID)
	if err != nil {
		return ""
	}
	return o.Text
}

func (s *Server) closeWager(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	t, ok := s.wagerThread(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	s.wagerDone(w, r, t, s.svc.CloseWager(ctx, currentUser(ctx), t.ID), "")
}

func (s *Server) settleWager(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	t, ok := s.wagerThread(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	opt := atoi(r.PostFormValue("o"), 0)
	var err error
	if opt == 0 {
		err = forum.FormError{"wager_win": "err.wager_pick"}
	} else {
		err = s.svc.SettleWager(ctx, currentUser(ctx), t.ID, opt)
	}
	s.wagerDone(w, r, t, err, "")
}

func (s *Server) voidWager(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	t, ok := s.wagerThread(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	s.wagerDone(w, r, t, s.svc.VoidWager(ctx, currentUser(ctx), t.ID), "")
}
