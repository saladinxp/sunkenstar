package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/web/views"
)

// 求助帖：POST /p/{id}/accept 采纳一层楼，POST /t/{id}/help 是求助卡上的其他按钮。都是普通表单，做完回到帖子里，
// 整页重新显示（标题上的标记、每层楼的"采纳"都要变）。

// acceptAnswer 采纳一层楼，回到这层楼。
func (s *Server) acceptAnswer(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.allowMe(s.reactLimit, r) {
		s.errorPage(w, r, http.StatusTooManyRequests)
		return
	}
	ctx := r.Context()
	p, t, err := s.svc.AcceptAnswer(ctx, currentUser(ctx), id)
	if err != nil {
		s.helpFailed(w, r, err)
		return
	}
	s.helped.forget()
	redirect(w, r, views.FloorURL(t.ID, p.Floor))
}

// threadHelp 处理求助卡上的按钮：close 结束求助，open 标成求助或者重新打开，drop 改回普通帖子，bounty 加悬赏。
func (s *Server) threadHelp(w http.ResponseWriter, r *http.Request) {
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
	to := views.HelpURL(id)
	var err error
	switch r.PostFormValue("action") {
	case "close":
		err = s.svc.CloseHelp(ctx, me, id)
	case "open":
		err = s.svc.OpenHelp(ctx, me, id)
	case "drop":
		err = s.svc.DropHelp(ctx, me, id)
		to = views.FloorURL(id, 1) // 求助卡没有了
	case "bounty":
		err = s.svc.AddBounty(ctx, me, id, atoi(r.PostFormValue("amount"), 0))
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.helpFailed(w, r, err)
		return
	}
	s.helped.forget()
	redirect(w, r, to)
}

// helpTab 表示列表页（b 为空是首页）上要不要"求助"标签页：求助版一直有，别的地方有求助帖（等着解决的或者解决了的）才有，
// 不用求助功能的站看不到它。哪些版块有，大家共用一份：发求助帖、处理求助以后马上重算，删主题、移版块这些最多晚一分钟。
func (s *Server) helpTab(ctx context.Context, b *ent.Board, sort forum.Sort, viewer int) (bool, error) {
	if sort == forum.SortHelp || sort == forum.SortSolved || b != nil && b.Help {
		return true, nil
	}
	with, err := s.helped.get(ctx, struct{}{}, s.svc.HelpBoards)
	if err != nil {
		return false, err
	}
	id := 0
	if b != nil {
		id = b.ID
	}
	return s.svc.SeesHelp(ctx, with, id, viewer)
}

// helpFailed 说清楚为什么没做成。多半是页面开着的时候别人先处理了。
func (s *Server) helpFailed(w http.ResponseWriter, r *http.Request, err error) {
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.errorMsg(w, r, http.StatusUnprocessableEntity, fe["bounty"])
	case errors.Is(err, forum.ErrCoins):
		s.errorMsg(w, r, http.StatusUnprocessableEntity, "err.bounty_poor")
	case errors.Is(err, forum.ErrHelpDone):
		s.errorMsg(w, r, http.StatusConflict, "err.help_done")
	case errors.Is(err, forum.ErrBountyHeld):
		s.errorMsg(w, r, http.StatusConflict, "err.bounty_held")
	case errors.Is(err, forum.ErrAnswerGone):
		s.errorMsg(w, r, http.StatusConflict, "err.answer_gone")
	case errors.Is(err, forum.ErrHelpBoard):
		s.errorMsg(w, r, http.StatusForbidden, "err.help_board")
	case errors.Is(err, forum.ErrLocked):
		s.errorMsg(w, r, http.StatusForbidden, "err.locked_edit")
	default:
		s.handleErr(w, r, err)
	}
}

// helpInput 读发帖页的"求助"：勾了，或者选的是求助版，就是求助帖。没勾时填过的悬赏不算
// （勾掉以后那一格藏起来了，数还在里面，不能悄悄扣人的星砂）。
func (s *Server) helpInput(r *http.Request, boardID int) (*forum.HelpInput, error) {
	bounty := strings.TrimSpace(r.PostFormValue("bounty"))
	if r.PostFormValue("help") != "1" {
		if bounty == "" {
			return nil, nil // 是不是求助版由 forum.CreateThreadIn 看
		}
		b, err := s.svc.Board(r.Context(), boardID)
		if errors.Is(err, forum.ErrNotFound) || err == nil && !b.Help {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
	}
	in := &forum.HelpInput{}
	if bounty != "" {
		n, err := strconv.Atoi(bounty)
		if err != nil {
			n = -1 // 不是数字，检查时会说要填多少
		}
		in.Bounty = n
	}
	return in, nil
}
