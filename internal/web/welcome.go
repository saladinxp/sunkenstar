package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 后台"欢迎私信"：有人注册好了，自动用一个人的名义发一条，见 forum 包 welcome.go。

// greet 给刚注册、刚验证了邮箱的人发欢迎私信，该不该发 Greet 自己看。没发成只记日志，不挡着他。
func (s *Server) greet(r *http.Request, ids ...int) {
	for _, id := range ids {
		if ok, err := s.svc.Greet(context.WithoutCancel(r.Context()), id, s.siteName(r)); err != nil {
			s.log.Error("欢迎私信没发出去", "user_id", id, "err", err)
		} else if ok {
			s.log.Info("发了欢迎私信", "user_id", id)
		}
	}
}

// welcomePage 是 GET /admin/welcome。
func (s *Server) welcomePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	d := views.WelcomeData{}
	switch q := r.URL.Query(); q.Get("done") {
	case "on":
		d.Notice = i18n.T(ctx, "welcome.turned_on")
	case "saved":
		d.Notice = i18n.T(ctx, "mail.saved")
	}
	set, err := s.svc.WelcomeSettings(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if set.Body == "" {
		if d.In, err = s.welcomeDefault(ctx); err != nil {
			s.serverError(w, r, err)
			return
		}
	} else {
		d.In = forum.WelcomeInput{When: set.When, Body: set.Body}
		us, err := s.svc.UsersByID(ctx, []int{set.From})
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if u := us[set.From]; u != nil && !forum.IsDeleted(u) {
			d.In.From = u.Username
		}
	}
	s.renderWelcome(w, r, http.StatusOK, d)
}

// welcomeDefault 是没存过时先写好的：用现在这个站长的名义，话里带上站里真有的版块。
func (s *Server) welcomeDefault(ctx context.Context) (forum.WelcomeInput, error) {
	in := forum.WelcomeInput{From: currentUser(ctx).Username, When: forum.WelcomeVerified}
	all, err := s.svc.Boards(ctx)
	if err != nil {
		return in, err
	}
	// 新来的人能看也能发的才写进去。
	bs := slices.DeleteFunc(slices.Clone(all), func(b *ent.Board) bool {
		return b.ViewAccess != board.ViewAccessAll || b.ThreadAccess != board.ThreadAccessAll
	})
	slices.SortStableFunc(bs, func(a, b *ent.Board) int { return cmp.Compare(b.ThreadCount, a.ThreadCount) })
	pick := func(icon string) *ent.Board {
		if i := slices.IndexFunc(bs, func(b *ent.Board) bool { return forum.BoardIcon(b) == icon }); i >= 0 {
			return bs[i]
		}
		return nil
	}
	chat, pics := pick("chat"), pick("camera")
	if chat == nil {
		if i := slices.IndexFunc(bs, func(b *ent.Board) bool { return b != pics }); i >= 0 {
			chat = bs[i]
		}
	}
	in.Body = views.WelcomeDraft(ctx, in.From, chat, pics)
	return in, nil
}

func (s *Server) renderWelcome(w http.ResponseWriter, r *http.Request, status int, d views.WelcomeData) {
	ctx := r.Context()
	set, err := s.svc.WelcomeSettings(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d.On = set.On
	d.Verify = s.svc.VerifyEmail.Load()
	if set.On {
		from, err := s.svc.WelcomeSender(ctx, set)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		d.Stuck = from == nil
	}
	if d.Sent, d.Replied, err = s.svc.WelcomeStats(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.See, err = s.welcomeSee(r, d.In); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.render(w, r, status, views.WelcomePage(s.page(r, i18n.T(ctx, "welcome.heading")), d))
}

// welcomeSee 是右边"新来的人会看到这样"。
func (s *Server) welcomeSee(r *http.Request, in forum.WelcomeInput) (views.WelcomeSee, error) {
	ctx := r.Context()
	see := views.WelcomeSee{At: s.svc.Now(), Loc: s.svc.Zone()}
	u, err := s.svc.UserByName(ctx, in.From)
	switch {
	case err == nil:
		see.From = u
	case !errors.Is(err, forum.ErrNotFound):
		return see, err
	}
	see.HTML, err = s.svc.WelcomePreview(ctx, in.Body, i18n.T(ctx, "welcome.sample"), s.siteName(r))
	var fe forum.FormError
	if errors.As(err, &fe) {
		see.Err, err = fe["body"], nil
	}
	return see, err
}

func welcomeForm(r *http.Request) forum.WelcomeInput {
	return forum.WelcomeInput{From: r.PostFormValue("from"), When: r.PostFormValue("when"), Body: r.PostFormValue("body")}
}

// welcomePreview 是 POST /admin/welcome/preview：边写边看。
func (s *Server) welcomePreview(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	see, err := s.welcomeSee(r, welcomeForm(r))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, views.WelcomePreview(see))
}

// welcomeSave 是 POST /admin/welcome。do：save 保存，on 保存并打开，off 关掉，test 先发给自己看看。
// 开关和"先发给我看看"不会把写了一半的弄丢。
func (s *Server) welcomeSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me, in := currentUser(ctx), welcomeForm(r)
	d := views.WelcomeData{In: in}
	var err error
	done := "saved"
	switch r.PostFormValue("do") {
	case "off":
		if err = s.svc.StopWelcome(ctx, me); err == nil {
			d.Notice = i18n.T(ctx, "welcome.turned_off")
		}
	case "test":
		if err = s.svc.TryWelcome(ctx, me, in, s.siteName(r)); err == nil {
			d.Notice, d.Tried = i18n.T(ctx, "welcome.tested"), me.Username
		}
	case "on":
		done = "on"
		err = s.svc.SetWelcome(ctx, me, in, true)
	default:
		var set forum.Welcome
		if set, err = s.svc.WelcomeSettings(ctx); err == nil {
			err = s.svc.SetWelcome(ctx, me, in, set.On)
		}
	}
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		d.Errors = fe
		s.renderWelcome(w, r, http.StatusUnprocessableEntity, d)
	case err != nil:
		s.handleErr(w, r, err)
	case d.Notice != "":
		s.renderWelcome(w, r, http.StatusOK, d)
	default:
		redirect(w, r, "/admin/welcome?done="+done)
	}
}
