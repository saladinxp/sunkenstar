package web

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/theme"
	"sunkenstar/internal/web/views"
)

// ---- 风格包：装在自带风格上面的一层样式（见 theme/pack.go） ----

// packs 是装上的风格包。读不出来时当作没有，不影响打开页面。
func (s *Server) packs(r *http.Request) forum.Packs {
	ps, err := s.svc.Packs(r.Context())
	if err != nil {
		s.log.Warn("读风格包失败", "err", err)
	}
	return ps
}

// styleOf 是访客用的风格：自带的，或者装上的风格包（这时风格是它基于的那一种）。没选过就用站点默认的。
// 默认风格用环境变量或命令行定下时，不管风格包：装的包写坏了，站长能这样救回来。
func (s *Server) styleOf(r *http.Request) (skin string, pack *theme.Pack) {
	ps := s.packs(r)
	if c, err := r.Cookie("skin"); err == nil {
		if theme.ValidSkin(c.Value) {
			return c.Value, nil
		}
		if p := theme.FindPack(ps.Items, c.Value); p != nil {
			return p.Base, p
		}
	}
	if s.cfg.SiteLocked()["skin"] == "" {
		if p := theme.FindPack(ps.Items, ps.Default); p != nil {
			return p.Base, p
		}
	}
	return s.site().Skin, nil
}

// skinOf 是访客用的自带风格，用着风格包时是它基于的那一种：页面的结构跟着它走。
func (s *Server) skinOf(r *http.Request) string {
	skin, _ := s.styleOf(r)
	return skin
}

// packCSS 是一个风格包的样式 GET /site/pack/{file}。版本号对得上才让人长期存着，同自定义样式。
func (s *Server) packCSS(w http.ResponseWriter, r *http.Request) {
	id, ok := strings.CutSuffix(r.PathValue("file"), ".css")
	p := theme.FindPack(s.packs(r).Items, id)
	if !ok || p == nil {
		http.NotFound(w, r)
		return
	}
	css, err := s.svc.PackCSS(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	sendCSS(w, css, r.URL.Query().Get("v") == p.Hash)
}

func (s *Server) packsAdmin(w http.ResponseWriter, r *http.Request) {
	s.renderPacks(w, r, http.StatusOK, func(d *views.PacksData) {
		switch done := r.URL.Query().Get("done"); done {
		case "new", "update", "delete", "again":
			d.Msg = i18n.T(r.Context(), "pack.done_"+done)
		}
	})
}

func (s *Server) renderPacks(w http.ResponseWriter, r *http.Request, status int, fill func(*views.PacksData)) {
	d := views.PacksData{Packs: s.packs(r)}
	fill(&d)
	p := s.page(r, i18n.T(r.Context(), "pack.heading"))
	p.NoStyle = true // 装的包写坏了，还能回到这一页删掉
	s.render(w, r, status, views.PacksPage(p, d))
}

// packInstall 装一个风格包，或者更新名字一样的 POST /admin/site/packs。
func (s *Server) packInstall(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	fail := func(status int, key string, args ...any) {
		s.renderPacks(w, r, status, func(d *views.PacksData) { d.Err = i18n.T(ctx, key, args...) })
	}
	r.Body = http.MaxBytesReader(w, r.Body, theme.MaxPackCSS+64<<10)
	f, _, err := r.FormFile("pack")
	var big *http.MaxBytesError
	switch {
	case errors.As(err, &big):
		fail(http.StatusRequestEntityTooLarge, "err.pack_long", theme.MaxPackCSS/1000)
		return
	case errors.Is(err, http.ErrNotMultipart): // 刚在确认页上输完密码：文件带不过去，回来再选一次
		redirect(w, r, "/admin/site/packs?done=again")
		return
	case err != nil:
		fail(http.StatusUnprocessableEntity, "err.pack_none")
		return
	}
	defer r.MultipartForm.RemoveAll()
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p, old, err := s.svc.InstallPack(ctx, currentUser(ctx), string(raw))
	var fe forum.FormError
	switch {
	case errors.Is(err, theme.ErrPackHead):
		fail(http.StatusUnprocessableEntity, "err.pack_head")
	case errors.Is(err, theme.ErrPackBase):
		fail(http.StatusUnprocessableEntity, "err.pack_base", strings.Join(theme.Skins, i18n.T(ctx, "hook.sep")))
	case errors.Is(err, theme.ErrPackLink):
		fail(http.StatusUnprocessableEntity, "err.pack_link")
	case errors.Is(err, theme.ErrPackText):
		fail(http.StatusUnprocessableEntity, "err.pack_text")
	case errors.Is(err, theme.ErrPackLong):
		fail(http.StatusRequestEntityTooLarge, "err.pack_long", theme.MaxPackCSS/1000)
	case errors.As(err, &fe):
		fail(http.StatusUnprocessableEntity, fe["pack"], forum.MaxPacks)
	case err != nil:
		s.handleErr(w, r, err)
	default:
		s.forgetGuest()
		s.log.Info("管理员装了风格包", "user", currentUser(ctx).Username, "name", p.Name, "version", p.Version, "base", p.Base)
		done := "new"
		if old != nil {
			done = "update"
		}
		redirect(w, r, "/admin/site/packs?done="+done)
	}
}

func (s *Server) packDelete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p, err := s.svc.DeletePack(ctx, currentUser(ctx), r.PathValue("id"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetGuest()
	s.log.Info("管理员删了风格包", "user", currentUser(ctx).Username, "name", p.Name)
	redirect(w, r, "/admin/site/packs?done=delete")
}

// packSample 是样板 GET /admin/site/packs/sample.css：能直接装，照着改也行。
func (s *Server) packSample(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="sunkenstar-style.css"`)
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = io.WriteString(w, theme.SamplePack)
}
