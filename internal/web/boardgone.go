package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 删版块（见 forum/boardgone.go）：空的在列表上点垃圾桶直接删，有东西的先到确认页挑一个版块挪过去。

// boardDelete 是确认页，?to= 是挑的版块。
func (s *Server) boardDelete(w http.ResponseWriter, r *http.Request) {
	s.renderBoardDelete(w, r, http.StatusOK, atoi(r.URL.Query().Get("to"), 0), "")
}

func (s *Server) renderBoardDelete(w http.ResponseWriter, r *http.Request, status, to int, errKey string) {
	ctx := r.Context()
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	bs, err := s.svc.Boards(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	i := slices.IndexFunc(bs, func(b *ent.Board) bool { return b.ID == id })
	if i < 0 {
		s.notFound(w, r)
		return
	}
	d := views.BoardDeleteData{Board: bs[i]}
	d.Boards = slices.Delete(bs, i, i+1)
	if errKey != "" {
		d.Err = i18n.T(ctx, errKey)
	}
	if len(d.Boards) > 0 {
		target := defaultTarget(d.Board, d.Boards)
		if i := slices.IndexFunc(d.Boards, func(b *ent.Board) bool { return b.ID == to }); i >= 0 {
			target = d.Boards[i]
		}
		if d.Move, err = s.svc.PlanBoardMove(ctx, d.Board, target); err != nil {
			s.serverError(w, r, err)
			return
		}
		if d.Move.Stock.Empty() {
			d.Move.To = nil // 没有要挪的，直接删
		}
	}
	s.render(w, r, status, views.BoardDeletePage(s.page(r, i18n.T(ctx, "bdel.h1", d.Board.Name)), d))
}

// defaultTarget 是先替站长选上的版块：谁能看和要删的一样的里面，同一个分区的优先。都不一样时选第一个。
func defaultTarget(b *ent.Board, bs []*ent.Board) *ent.Board {
	best, score := bs[0], -1
	for _, x := range bs {
		n := 0
		if x.ViewAccess == b.ViewAccess {
			n += 4
		}
		if x.Anonymous == b.Anonymous {
			n += 2
		}
		if x.SectionID == b.SectionID {
			n++
		}
		if n > score {
			best, score = x, n
		}
	}
	return best
}

// boardDeletePost 删掉版块。seen 是确认页上的说明写的是哪个版块：没有脚本时换了一个，说明还是老的，先给他看一遍新的。
func (s *Server) boardDeletePost(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	to := atoi(r.PostFormValue("to"), 0)
	if to != 0 && atoi(r.PostFormValue("seen"), 0) != to {
		s.renderBoardDelete(w, r, http.StatusOK, to, "")
		return
	}
	// 主题多的要挪一会儿，浏览器等不及断开了也接着挪完。
	ctx := context.WithoutCancel(r.Context())
	me := currentUser(ctx)
	moved, err := s.svc.DeleteBoard(ctx, me, id, to)
	if moved > 0 || err == nil {
		s.forgetShared()
	}
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderBoardDelete(w, r, http.StatusUnprocessableEntity, to, fe["to"])
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员删了版块", "user", me.Username, "board", id, "to", to, "threads", moved)
	q := url.Values{"gone": {strconv.Itoa(moved)}}
	if to != 0 {
		q.Set("to", strconv.Itoa(to))
	}
	redirect(w, r, "/admin/boards?"+q.Encode())
}

// boardGone 是列表上面那句"版块删掉了"。
func boardGone(q url.Values, bs []*ent.Board) views.BoardGone {
	if !q.Has("gone") {
		return views.BoardGone{}
	}
	g := views.BoardGone{On: true, Moved: max(atoi(q.Get("gone"), 0), 0)}
	if i := slices.IndexFunc(bs, func(b *ent.Board) bool { return b.ID == atoi(q.Get("to"), 0) }); i >= 0 {
		g.To = bs[i]
	}
	return g
}

// goneBoard 把删掉的版块的老网址转到挪去的版块，suffix 是 /b/slug 后面的部分。不是删掉的版块返回 false。
// 转去哪里以后还可能变（那边也删了、又建了一个同名的），所以只让浏览器记一个小时。
func (s *Server) goneBoard(w http.ResponseWriter, r *http.Request, suffix string) bool {
	b, err := s.svc.GoneBoard(r.Context(), r.PathValue("slug"), currentUser(r.Context()))
	if err != nil || b == nil {
		return false
	}
	q := r.URL.Query()
	q.Del("tag") // 标签是那个版块自己的
	to := "/b/" + b.Slug + suffix
	if e := q.Encode(); e != "" {
		to += "?" + e
	}
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.Redirect(w, r, to, http.StatusMovedPermanently)
	return true
}
