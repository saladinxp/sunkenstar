package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 是不是同一个人（见 forum 包 same.go）：给浏览器发编号、记脚印，用户自己查，版主看证据下结论，帖子里标出来。

const (
	// browserCookie 是浏览器编号，随机的，只有登录过的浏览器才有；库里只存它的哈希。
	browserCookie = "browser"
	browserMaxAge = 400 * 24 * 3600 // 浏览器最多让留这么久
	browserIDLen  = 128             // 比这长的不是我们发的
)

// browserID 是这个浏览器的编号，没有时是空的。
func browserID(r *http.Request) string {
	c, err := r.Cookie(browserCookie)
	if err != nil || len(c.Value) > browserIDLen {
		return ""
	}
	return c.Value
}

// giveBrowserID 给浏览器发编号（已经有的续上），返回编号。
func (s *Server) giveBrowserID(w http.ResponseWriter, r *http.Request) string {
	id := browserID(r)
	if id == "" {
		var err error
		if id, err = auth.NewToken(); err != nil {
			s.log.Error("生成浏览器编号失败", "err", err)
			return ""
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name: browserCookie, Value: id, Path: "/", MaxAge: browserMaxAge,
		HttpOnly: true, Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
	return id
}

// step 记下 userID 在这个浏览器上登录了。
func (s *Server) step(w http.ResponseWriter, r *http.Request, userID int) {
	ctx := r.Context()
	if set, err := s.svc.SameSet(ctx); err != nil || !set.On {
		return
	}
	if err := s.svc.Step(ctx, userID, s.giveBrowserID(w, r), client(ctx).ip); err != nil && ctx.Err() == nil {
		s.log.Warn("记录浏览器失败", "err", err) // 不影响登录、打开页面
	}
}

// stepNow 在翻页时记一笔。x 是 TouchSession 看过以后的会话：离上次不到十分钟的不记，除非这个浏览器还没有编号（升级以前就登录着）。
// 只在打开网页时发编号：图片这些可能被缓存、转发给别人，带上 Cookie 会让好几个人用同一个编号。
func (s *Server) stepNow(w http.ResponseWriter, r *http.Request, x *ent.Session, touched bool) {
	if id := browserID(r); id == "" && strings.Contains(r.Header.Get("Accept"), "text/html") {
		s.step(w, r, x.UserID)
	} else if id != "" && touched {
		ctx := r.Context()
		if err := s.svc.Step(ctx, x.UserID, id, client(ctx).ip); err != nil && ctx.Err() == nil {
			s.log.Warn("记录浏览器失败", "err", err)
		}
	}
}

// sameErrors 把查不成的原因整理成页面上的几句话，不认识的错误原样返回。
func sameErrors(err error) (map[string]string, error) {
	var fe forum.FormError
	switch {
	case err == nil:
		return nil, nil
	case errors.As(err, &fe):
		return fe, nil
	case errors.Is(err, forum.ErrSameLimit):
		return map[string]string{"form": "err.same_limit"}, nil
	case errors.Is(err, forum.ErrSameOff):
		return map[string]string{"form": "err.same_off"}, nil
	}
	return nil, err
}

// same 是用户自己查：填两个名字，看是不是同一个人。
func (s *Server) same(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	set, err := s.svc.SameSet(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !set.Users {
		s.notFound(w, r)
		return
	}
	q := r.URL.Query()
	d := views.SameData{A: strings.TrimSpace(q.Get("a")), B: strings.TrimSpace(q.Get("b"))}
	status := http.StatusOK
	if d.A != "" && d.B != "" {
		ans, err := s.svc.AskSame(ctx, u, d.A, d.B)
		if d.Errors, err = sameErrors(err); err != nil {
			s.handleErr(w, r, err)
			return
		}
		if d.Answer = ans; ans == nil {
			status = http.StatusUnprocessableEntity
		} else {
			d.A, d.B = ans.A.Username, ans.B.Username
		}
	}
	if d.Left, err = s.svc.ChecksLeft(ctx, u.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := s.sameFaces(ctx, &d); err != nil {
		s.serverError(w, r, err)
		return
	}
	p := s.page(r, i18n.T(ctx, "same.title"))
	p.NoIndex = true
	s.render(w, r, status, views.SamePage(p, d))
}

// sameFaces 找到输入框里填的人，好在名字前面画上头像。没有这个人的不管。
func (s *Server) sameFaces(ctx context.Context, d *views.SameData) error {
	for _, x := range []struct {
		name string
		to   **ent.User
	}{{d.A, &d.UserA}, {d.B, &d.UserB}} {
		if x.name == "" {
			continue
		}
		u, err := s.svc.UserByName(ctx, x.name)
		if errors.Is(err, forum.ErrNotFound) || errors.Is(err, forum.ErrUserGone) {
			continue
		}
		if err != nil {
			return err
		}
		*x.to = u
	}
	return nil
}

// askShills 查帖子里有没有托，顺便把标记交给楼层。查满了、不能查时说一声，不算出错。
func (s *Server) askShills(ctx context.Context, t *ent.Thread, v *views.Viewer, ask bool) (*forum.ShillCheck, string, error) {
	if !ask || v.User == nil {
		return nil, "", nil
	}
	c, err := s.svc.AskShills(ctx, v.User, t)
	if errors.Is(err, forum.ErrSameOff) {
		return nil, "", nil // 不能查的本来就没有那个按钮
	}
	if fe, err := sameErrors(err); err != nil || fe != nil {
		return nil, fe["form"], err
	}
	v.Shills = map[int]forum.SameLevel{}
	for _, x := range c.List {
		v.Shills[x.User.ID] = x.Level
	}
	return c, "", nil
}

// sameAdmin 是版主查两个号：像不像，凭什么，下结论。
func (s *Server) sameAdmin(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.renderSameAdmin(w, r, views.SameData{A: strings.TrimSpace(q.Get("a")), B: strings.TrimSpace(q.Get("b")), Saved: q.Get("saved") == "1"})
}

func (s *Server) renderSameAdmin(w http.ResponseWriter, r *http.Request, d views.SameData) {
	ctx := r.Context()
	var err error
	if d.Set, err = s.svc.SameSet(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	status := http.StatusOK
	if d.A == "" { // 只填在第二个框里的，当成第一个
		d.A, d.B = d.B, ""
	}
	if d.A != "" && d.B != "" && d.Set.On {
		if d.Proof, err = s.svc.SameEvidence(ctx, currentUser(ctx), d.A, d.B); err != nil {
			if d.Errors, err = sameErrors(err); err != nil {
				s.handleErr(w, r, err)
				return
			}
			status = http.StatusUnprocessableEntity
		} else {
			d.A, d.B = d.Proof.A.Username, d.Proof.B.Username
		}
	}
	if err := s.sameFaces(ctx, &d); err != nil {
		s.serverError(w, r, err)
		return
	}
	switch {
	case d.A == "" || d.B != "" || !d.Set.On:
	case d.UserA == nil:
		d.Errors, status = map[string]string{"a": "err.same_missing"}, http.StatusUnprocessableEntity
	case !forum.CanCheckSame(currentUser(ctx), d.UserA):
		d.Errors, status = map[string]string{"a": "err.same_no_rank"}, http.StatusUnprocessableEntity
	default: // 只填了一个：列出很像他的号
		d.Alone, d.A = true, d.UserA.Username
		if d.Mates, err = s.svc.MatesOf(ctx, currentUser(ctx), d.UserA); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.render(w, r, status, views.SameAdminPage(s.page(r, i18n.T(ctx, "mod.tab.same")), d))
}

// sameDecide 是版主下结论：是、不是、收回。
func (s *Server) sameDecide(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	a, b := r.PostFormValue("a"), r.PostFormValue("b")
	err := s.svc.DecideSame(r.Context(), currentUser(r.Context()), a, b, forum.SameSay(r.PostFormValue("say")), r.PostFormValue("shown") == "1")
	var fe forum.FormError
	if err != nil && !errors.As(err, &fe) { // 名字填错的，回到查的那一页会说清楚
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, "/admin/same?"+url.Values{"a": {a}, "b": {b}}.Encode())
}

func (s *Server) sameSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	set := forum.SameSet{On: r.PostFormValue("on") == "1", Users: r.PostFormValue("users") == "1"}
	if err := s.svc.SetSameSet(r.Context(), currentUser(r.Context()), set); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("改了“是不是同一个人”的设置", "on", set.On, "users", set.Users)
	s.forgetGuest()
	redirect(w, r, "/admin/same?saved=1#same-set")
}
