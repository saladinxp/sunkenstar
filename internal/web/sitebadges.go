package web

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/upload"
	"sunkenstar/internal/web/views"
)

// siteBadgesAdmin 是后台的"勋章"页 GET /admin/badges。?open=ID 选中那一枚（加 &edit=1 是改它），
// ?new=1 做一枚新的；?to=用户名 是从他的主页过来的，发给谁先填上。
// 做完一件事跳回来时地址里带着 at（哪一枚）和 done（什么事），页面上说一声。
func (s *Server) siteBadgesAdmin(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.renderSiteBadges(w, r, http.StatusOK, func(d *views.SiteBadgesData) {
		d.Open, _ = strconv.Atoi(q.Get("open"))
		d.New, d.Edit = q.Get("new") == "1", q.Get("edit") == "1"
		d.To = q.Get("to")
		d.At, _ = strconv.Atoi(q.Get("at"))
		ctx := r.Context()
		switch q.Get("done") {
		case "new":
			d.Msg = i18n.T(ctx, "sitebadge.done_new")
		case "save":
			d.Msg = i18n.T(ctx, "sitebadge.done_save")
		case "take":
			d.Msg = i18n.T(ctx, "sitebadge.done_take")
		case "delete":
			d.Msg = i18n.T(ctx, "sitebadge.done_delete")
		case "give":
			if n, _ := strconv.Atoi(q.Get("n")); n > 0 {
				d.Msg = i18n.T(ctx, "sitebadge.done_give", n)
			} else {
				d.Msg = i18n.T(ctx, "sitebadge.done_give_none")
			}
		}
	})
}

func (s *Server) renderSiteBadges(w http.ResponseWriter, r *http.Request, status int, fill func(*views.SiteBadgesData)) {
	ctx := r.Context()
	d := views.SiteBadgesData{Upload: s.uploadEnabled(), MaxMB: s.ext().cfg.UploadMaxMB}
	var err error
	if d.Items, err = s.svc.SiteBadges(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Holders, err = s.svc.BadgeHolders(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	fill(&d)
	if d.Pick(); d.Open > 0 {
		if d.People, err = s.svc.SiteBadgeHolders(ctx, d.Open); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.render(w, r, status, views.SiteBadgesPage(s.page(r, i18n.T(ctx, "sitebadge.heading")), d))
}

// siteBadgeDone 跳回那一枚勋章，说一声做完了什么。不带 #：那句话在最上面，宝箱紧跟着。
func siteBadgeDone(w http.ResponseWriter, r *http.Request, id int, q url.Values) {
	if id > 0 {
		q.Set("at", strconv.Itoa(id))
	}
	http.Redirect(w, r, "/admin/badges?"+q.Encode(), http.StatusSeeOther)
}

// siteBadgeSave 做一枚新勋章 POST /admin/badges，或者改一枚 POST /admin/badges/{id}。
// 表单按顺序一段一段读，图片不存成临时文件，和换 logo 一样。
func (s *Server) siteBadgeSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	id := 0
	var old forum.Badge
	if r.PathValue("id") != "" {
		var ok bool
		if id, ok = pathID(r); !ok {
			s.notFound(w, r)
			return
		}
		all, err := s.svc.SiteBadges(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		for _, b := range all {
			if b.Site == id {
				old = b
			}
		}
		if old.Site == 0 {
			s.notFound(w, r)
			return
		}
	}

	limit := int64(maxFormBytes)
	if s.uploadEnabled() {
		limit = s.uploadMax() + 1<<20
		slowBody(w, uploadTime)
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	in := forum.SiteBadgeInput{Image: old.Image}
	fail := func(status int, errs map[string]string, pic string) {
		s.renderSiteBadges(w, r, status, func(d *views.SiteBadgesData) {
			// 刚传的图没存进勋章，重新选一次；原来的图还在。
			in.Image = old.Image
			d.At, d.In, d.Errors, d.PicErr = id, in, errs, pic
			d.Open, d.New, d.Edit = id, id == 0, id > 0
		})
	}
	image, vals := "", map[string]string{}
	for range 16 {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		var big *http.MaxBytesError
		switch {
		case errors.As(err, &big):
			fail(http.StatusRequestEntityTooLarge, nil, i18n.T(ctx, "upload.too_large", s.ext().cfg.UploadMaxMB))
			return
		case err != nil:
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if p.FormName() != "image" {
			b, err := io.ReadAll(io.LimitReader(p, heroFieldMax))
			if err != nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			vals[p.FormName()] = strings.TrimSpace(string(b))
			in.Name, in.About, in.Tier, in.Glyph = vals["name"], vals["about"], vals["tier"], vals["glyph"]
			continue
		}
		if p.FileName() == "" { // 没选图
			continue
		}
		if !s.uploadEnabled() {
			fail(http.StatusNotFound, nil, i18n.T(ctx, "upload.disabled"))
			return
		}
		saved, uerr := s.saveImageAs(ctx, u, p, upload.Avatar)
		if uerr != nil {
			if uerr.status != 0 {
				fail(uerr.status, nil, i18n.T(ctx, uerr.key, uerr.args...))
			}
			return
		}
		image = saved.URL
	}
	if image != "" || vals["image_off"] == "1" {
		in.Image = image
	}
	b, err := s.svc.SaveSiteBadge(ctx, u, id, in)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		fail(http.StatusUnprocessableEntity, fe, "")
	case err != nil:
		s.handleErr(w, r, err)
	default:
		done := "save"
		if id == 0 {
			done = "new"
		}
		s.log.Info("管理员做了或改了勋章", "user", u.Username, "badge", b.Site, "name", b.Name)
		key := "badges.edit"
		if id == 0 {
			key = "badges.add"
		}
		s.noted(r, "badges", did(key, b.Name))
		siteBadgeDone(w, r, b.Site, url.Values{"done": {done}})
	}
}

// siteBadgeGive 把一枚勋章发给几个人 POST /admin/badges/{id}/give。
func (s *Server) siteBadgeGive(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	to := r.PostForm.Get("to")
	n, err := s.svc.GiveBadge(ctx, currentUser(ctx), id, to)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.renderSiteBadges(w, r, http.StatusUnprocessableEntity, func(d *views.SiteBadgesData) {
			d.At, d.Open, d.Give, d.Errors = id, id, to, fe
		})
	case err != nil:
		s.handleErr(w, r, err)
	default:
		siteBadgeDone(w, r, id, url.Values{"done": {"give"}, "n": {strconv.Itoa(n)}})
	}
}

// siteBadgeTake 收回一个人的勋章 POST /admin/badges/{id}/take。
func (s *Server) siteBadgeTake(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	uid, _ := strconv.Atoi(r.PostForm.Get("user"))
	if err := s.svc.TakeBadge(ctx, currentUser(ctx), id, uid); err != nil {
		s.handleErr(w, r, err)
		return
	}
	siteBadgeDone(w, r, id, url.Values{"done": {"take"}})
}

// siteBadgeDelete 删掉一枚勋章 POST /admin/badges/{id}/delete，发出去的也没有了。
func (s *Server) siteBadgeDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	b, err := s.svc.DeleteSiteBadge(ctx, currentUser(ctx), id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员删了勋章", "user", currentUser(ctx).Username, "badge", id, "name", b.Name)
	s.noted(r, "badges", undid("badges.delete", b.Name))
	siteBadgeDone(w, r, 0, url.Values{"done": {"delete"}})
}
