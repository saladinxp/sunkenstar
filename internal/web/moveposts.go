package web

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 拆帖：GET /t/{id}/move 挑楼层、填去处，POST 挪，拆错了的整个放回去。要挪到已有的帖子时先把那个帖子的标题给版主认一下，
// 点了才动（表单里的 ok 是认过的那个）。做法见 forum/moveposts.go。

// postLink 是 GET /p/{id}：一层楼不变的地址，转到它现在在的那一页。
func (s *Server) postLink(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	p, t, err := s.svc.PostFor(ctx, id, currentUser(ctx))
	if err == nil && t.DeletedAt != nil && !forum.CanModerateThread(currentUser(ctx), t) {
		err = forum.ErrNotFound
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	http.Redirect(w, r, views.FloorURL(t.ID, p.Floor), http.StatusFound)
}

// mergedAway 看主题 id 是不是放回原来的帖子、并到别的帖子（v0.9.4）去了，是的话转过去。看的人看不到那边时当作没有这回事。
func (s *Server) mergedAway(w http.ResponseWriter, r *http.Request, id int) bool {
	ctx := r.Context()
	to, err := s.svc.MergedInto(ctx, id)
	if err != nil || to == 0 {
		return false
	}
	p, t, err := s.svc.PostFor(ctx, to, currentUser(ctx))
	if err != nil || t.DeletedAt != nil {
		return false
	}
	http.Redirect(w, r, views.FloorURL(t.ID, p.Floor), http.StatusMovedPermanently)
	return true
}

func (s *Server) moveThreadFor(w http.ResponseWriter, r *http.Request) (*ent.Thread, bool) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return nil, false
	}
	u := currentUser(r.Context())
	t, err := s.svc.ThreadFor(r.Context(), id, u)
	if err != nil {
		s.handleErr(w, r, err)
		return nil, false
	}
	switch {
	case t.DeletedAt != nil:
		s.notFound(w, r)
		return nil, false
	case !forum.CanModerateThread(u, t):
		s.errorPage(w, r, http.StatusForbidden)
		return nil, false
	}
	return t, true
}

func (s *Server) renderMove(w http.ResponseWriter, r *http.Request, status int, d views.MoveData) {
	ctx := r.Context()
	u := currentUser(ctx)
	d.Viewer = views.Viewer{User: u}
	if d.Target == nil {
		var err error
		if d.Posts, d.Pages, err = s.svc.MoveList(ctx, d.Thread, d.Page); err != nil {
			s.serverError(w, r, err)
			return
		}
		if d.Boards, err = s.svc.ViewableBoards(ctx, u); err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Boards = slices.DeleteFunc(d.Boards, func(b *ent.Board) bool { return !s.svc.CanMoveTo(u, b) })
		if d.Sections, err = s.svc.SectionsOf(ctx, d.Boards); err != nil {
			s.serverError(w, r, err)
			return
		}
		if d.From, d.Grown, err = s.svc.SplitFrom(ctx, u, d.Thread); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.render(w, r, status, views.MovePage(s.page(r, i18n.T(ctx, "split.heading")+" · "+d.Thread.Title), d))
}

func (s *Server) movePage(w http.ResponseWriter, r *http.Request) {
	t, ok := s.moveThreadFor(w, r)
	if !ok {
		return
	}
	d := views.MoveData{Thread: t, BoardID: t.BoardID, Page: max(atoi(r.URL.Query().Get("page"), 1), 1)}
	if f := atoi(r.URL.Query().Get("floors"), 0); f > 1 && f <= t.ReplyCount+1 {
		d.Floors, d.Picked = strconv.Itoa(f), map[int]bool{f: true}
		d.Page = s.svc.MovePageOf(f)
	}
	s.renderMove(w, r, http.StatusOK, d)
}

var threadRefRe = regexp.MustCompile(`(?:^|/)t/(\d{1,10})(?:[/?#]|$)`)

// threadRef 从版主填的东西里认出是哪个主题：编号、#编号，或者整个地址。
func threadRef(v string) int {
	v = strings.TrimSpace(v)
	if n, err := strconv.Atoi(strings.TrimPrefix(v, "#")); err == nil && n > 0 {
		return n
	}
	if m := threadRefRe.FindStringSubmatch(v); m != nil {
		return atoi(m[1], 0)
	}
	return 0
}

func (s *Server) movePosts(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	t, ok := s.moveThreadFor(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	f := r.PostForm
	d := views.MoveData{
		Thread: t, Page: 1, Old: f.Get("act") == "old",
		Floors: strings.TrimSpace(f.Get("floors")), Picked: map[int]bool{},
		Title: f.Get("title"), BoardID: atoi(f.Get("board"), t.BoardID), To: strings.TrimSpace(f.Get("to")),
	}
	fail := func(err error) {
		var fe forum.FormError
		if !errors.As(err, &fe) {
			s.handleErr(w, r, err)
			return
		}
		d.Errors, d.Target = fe, nil
		s.renderMove(w, r, http.StatusUnprocessableEntity, d)
	}
	done := func(to *ent.Thread, first *ent.Post, err error) {
		if err != nil {
			fail(err)
			return
		}
		s.forgetShared() // 热帖、今日看点里可能有它们，马上重算
		http.Redirect(w, r, views.FloorURL(to.ID, first.Floor), http.StatusSeeOther)
	}
	if f.Get("act") == "back" {
		done(s.svc.PutBack(ctx, me, t.ID))
		return
	}
	floors, good := forum.ParseFloors(d.Floors, t.ReplyCount+1)
	for _, v := range f["f"] {
		if n := atoi(v, 0); n > 0 {
			d.Picked[n] = true
			floors = append(floors, n)
		}
	}
	if !good {
		fail(forum.FormError{"floors": "err.move_floors"})
		return
	}
	slices.Sort(floors)
	floors = slices.Compact(floors)
	in := forum.MoveInput{Floors: floors, Title: d.Title, BoardID: d.BoardID}
	if d.Old {
		if in.To = threadRef(d.To); in.To == 0 {
			fail(forum.FormError{"to": "err.move_ref"})
			return
		}
		if atoi(f.Get("ok"), 0) != in.To {
			var err error
			if d.Target, err = s.svc.CheckMove(ctx, me, t.ID, in); err != nil {
				fail(err)
				return
			}
			d.Count, d.Floors = len(floors), strings.ReplaceAll(forum.FloorsText(floors), " ", ", ")
			s.renderMove(w, r, http.StatusOK, d)
			return
		}
	}
	done(s.svc.MovePosts(ctx, me, t.ID, in))
}

// markMoved 查这一页里挪走、挪来的楼层要写什么。
func (s *Server) markMoved(r *http.Request, posts []*ent.Post) (views.MovedMarks, error) {
	var to, from []int
	for _, p := range posts {
		if forum.Vacant(p) {
			to = append(to, *p.MovedTo)
		} else if p.MovedFrom != nil {
			from = append(from, *p.MovedFrom)
		}
	}
	if len(to)+len(from) == 0 {
		return views.MovedMarks{}, nil
	}
	ctx := r.Context()
	me := currentUser(ctx)
	dest, err := s.svc.MovedTo(ctx, me, to)
	if err != nil {
		return views.MovedMarks{}, err
	}
	src, err := s.svc.MovedFrom(ctx, me, from)
	if err != nil {
		return views.MovedMarks{}, err
	}
	return views.MarkMoved(posts, dest, src), nil
}
