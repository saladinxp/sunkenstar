package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/web/views"
)

// slowly 存着一样要数一会儿的东西。数得快的每次都重新数，页面上总是准的；数得慢的（图有几十万张的站）先用上次的，
// 在后台重数，页面不用等。
type slowly[T any] struct {
	mu   sync.Mutex
	val  T
	at   time.Time     // 什么时候数的，零值是还没数过
	cost time.Duration // 上次数了多久
	busy bool          // 后台正在数
}

const slowEnough = 30 * time.Millisecond

func (c *slowly[T]) get(ctx context.Context, s *Server, count func(context.Context) (T, error)) (T, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at.IsZero() || c.cost < slowEnough {
		start := time.Now()
		v, err := count(ctx)
		if err == nil {
			c.val, c.at, c.cost = v, time.Now(), time.Since(start)
		}
		return v, err
	}
	if !c.busy && time.Since(c.at) > 60*c.cost {
		c.busy = true
		s.wall.wg.Go(func() {
			ctx, stop := context.WithTimeout(s.background(), 5*time.Minute)
			defer stop()
			start := time.Now()
			v, err := count(ctx)
			c.mu.Lock()
			if err == nil {
				c.val, c.cost = v, time.Since(start)
			}
			c.at, c.busy = time.Now(), false // 没数成也过一阵再试
			c.mu.Unlock()
		})
	}
	return c.val, nil
}

// background 是后台任务用的 context，程序要退出时取消。
func (s *Server) background() context.Context {
	s.covers.mu.Lock()
	defer s.covers.mu.Unlock()
	return s.covers.base
}

// picsBoards 是星图上面那一排版块，图多的在前。slug 是要看哪个版块，空的看全部；那个版块不开放时 ok 是 false。
func (s *Server) picsBoards(ctx context.Context, slug string) (bs []views.PicBoard, on *ent.Board, ok bool, err error) {
	open, err := s.picBoards(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	set, err := s.svc.PicSettings(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	n, err := s.wall.boards.get(ctx, s, s.svc.BoardPics)
	if err != nil {
		return nil, nil, false, err
	}
	for _, b := range open {
		if set.Skips(b.ID) {
			continue
		}
		if b.Slug == slug {
			on = b
		}
		if n[b.ID] > 0 {
			bs = append(bs, views.PicBoard{Board: b, N: n[b.ID]})
		}
	}
	slices.SortStableFunc(bs, func(a, b views.PicBoard) int { return b.N - a.N })
	return bs, on, slug == "" || on != nil, nil
}

// picPeople 是最多记着几个图特别多的人。
const picPeople = 200

// userPics 是 u 的星图上有哪些图，own 是他自己在看。星图关着、他不给别人看时是空的。
// 主页的每一栏都要写有几张，所以数得慢的（发了几千张图的人）也先用上次的。
func (s *Server) userPics(ctx context.Context, u *ent.User, own bool) ([]forum.UserPic, error) {
	if !s.picsOn(ctx) || u.PicsHidden && !own {
		return nil, nil
	}
	count := func(ctx context.Context) ([]forum.UserPic, error) { return s.svc.UserPics(ctx, u.ID) }
	h := &s.wall
	h.mu.Lock()
	c := h.people[u.ID]
	h.mu.Unlock()
	if c != nil {
		return c.get(ctx, s, count)
	}
	c = &slowly[[]forum.UserPic]{}
	ps, err := c.get(ctx, s, count)
	if err == nil && c.cost >= slowEnough {
		h.mu.Lock()
		if h.people == nil || len(h.people) >= picPeople {
			h.people = map[int]*slowly[[]forum.UserPic]{}
		}
		h.people[u.ID] = c
		h.mu.Unlock()
	}
	return ps, err
}

// userWall 准备个人主页上的星图。?after= 是接着哪层楼往下，?m=2026-03 是从哪个月看起。
func (s *Server) userWall(r *http.Request, u *ent.User, pics []forum.UserPic) (views.UserWall, error) {
	q := r.URL.Query()
	w, show := views.NewUserWall(u.Username, pics, views.WallAt{After: q.Get("after"), Month: q.Get("m")}, s.svc.LocalNow())
	items, err := s.svc.PicsOf(r.Context(), show)
	w.Fill(items)
	return w, err
}

// userWallPart 是往下滑时脚本来取的下一批，只有图块。
func (s *Server) userWallPart(w http.ResponseWriter, r *http.Request, u *ent.User) {
	me := currentUser(r.Context())
	pics, err := s.userPics(r.Context(), u, me != nil && me.ID == u.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d, err := s.userWall(r, u, pics)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.Part = true
	s.render(w, r, http.StatusOK, views.UserWallPart(d))
}

// setPicsHidden 是个人星图上的"别人看得到"开关。
func (s *Server) setPicsHidden(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me, hidden := currentUser(ctx), r.PostFormValue("show") != "1"
	if err := s.svc.SetPicsHidden(ctx, me, hidden); err != nil {
		s.handleErr(w, r, err)
		return
	}
	if isHTMX(r) {
		s.render(w, r, http.StatusOK, views.WallSwitch(hidden))
		return
	}
	redirect(w, r, views.UserWallURL(me.Username))
}

// picSide 是 GET /p/{id}/pics：看大图时旁边那一栏，脚本来取。每次都重新看能不能看。
func (s *Server) picSide(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	ctx := r.Context()
	if !ok || !s.picsOn(ctx) {
		s.notFound(w, r)
		return
	}
	p, pics, err := s.svc.PostPics(ctx, id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	viewer := 0
	if me := currentUser(ctx); me != nil {
		viewer = me.ID
	}
	rs, err := s.svc.ReactionSummary(ctx, []int{id}, viewer)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, views.PicSide(views.PicSideData{Post: p, Pics: pics, Reactions: rs[id]}))
}

// settlePics 在后台看看哈希是 hashes 的图要不要换别处一样的顶上，见 forum/picsof.go。
func (s *Server) settlePics(hashes []string) {
	if len(hashes) == 0 || s.svc.Gate().Frozen() {
		return // 冻结解除后，每小时那一轮会理
	}
	s.wall.wg.Go(func() {
		ctx, cancel := context.WithTimeout(s.background(), 5*time.Minute)
		defer cancel()
		if err := s.svc.SettlePics(ctx, hashes...); err != nil && ctx.Err() == nil && !errors.Is(err, db.ErrFrozen) {
			s.log.Error("理星图上一样的图失败", "err", err)
		}
	})
}
