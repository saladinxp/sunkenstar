package web

import (
	"errors"
	"io"
	"mime/multipart"
	"net/http"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 首屏插画表单里的文字字段，每个最多读这么多字节（图片地址最长 1000 字节，留点余量）。
const heroFieldMax = 2048

// heroSave 保存首屏插画。表单是 multipart：能上传时可以带一张图片（选了图片就用它，忽略图片地址），
// 也可以只填地址。为了不把大图先存成临时文件，这里按顺序一段一段读表单，读到图片就直接处理。
func (s *Server) heroSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	cur, err := s.svc.HeroArt(ctx)
	if err != nil {
		s.log.Error("读首屏插画设置失败", "err", err)
	}

	limit := int64(maxFormBytes)
	if s.uploadEnabled() {
		limit = s.uploadMax() + 1<<20
		slowBody(w, uploadTime)
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	vals := map[string]string{}
	var img *savedImage
	fileErr := ""
	readForm := func(next func() (*multipart.Part, error)) error {
		for range 32 {
			p, err := next()
			if err == io.EOF {
				return nil
			}
			if err != nil {
				return err
			}
			switch name := p.FormName(); name {
			case "image", "layout", "focus", "credit", "credit_url", "tone":
				b, err := io.ReadAll(io.LimitReader(p, heroFieldMax))
				if err != nil {
					return err
				}
				vals[name] = string(b)
			case "file":
				if p.FileName() == "" || img != nil || fileErr != "" {
					continue // 没选文件时浏览器也会发一段空的
				}
				if !s.uploadEnabled() {
					fileErr = i18n.T(ctx, "upload.disabled")
					continue
				}
				saved, uerr := s.saveImage(ctx, u, p)
				if uerr != nil {
					if uerr.status == 0 {
						return ctx.Err()
					}
					fileErr = i18n.T(ctx, uerr.key, uerr.args...)
					if uerr.key == "upload.too_large" {
						return nil // 图片没读完（可能请求体也超了上限），后面的内容不读了
					}
					continue
				}
				img = saved
			}
		}
		return nil
	}

	mr, err := r.MultipartReader()
	switch {
	case err == nil:
		err = readForm(mr.NextPart)
	case errors.Is(err, http.ErrNotMultipart):
		// 不能上传时表单也可能被改成普通的提交方式，照样能用。
		if err = r.ParseForm(); err == nil {
			for _, k := range []string{"image", "layout", "focus", "credit", "credit_url", "tone"} {
				vals[k] = r.PostForm.Get(k)
			}
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			fileErr = i18n.T(ctx, "upload.too_large", s.ext().cfg.UploadMaxMB)
		} else {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
	}

	// 没读到的字段（比如图片太大，后面的内容没读到）用现在的设置。
	get := func(k, def string) string {
		if v, ok := vals[k]; ok {
			return v
		}
		return def
	}
	art := forum.HeroArt{
		Image:     get("image", cur.Image),
		Layout:    get("layout", cur.Layout),
		Focus:     get("focus", cur.Focus),
		Credit:    get("credit", cur.Credit),
		CreditURL: get("credit_url", cur.CreditURL),
		Follow:    cur.Follow,
	}
	if v, ok := vals["tone"]; ok {
		art.Follow = v == "auto"
	}
	if img != nil {
		art.Image = img.URL
	}
	if fileErr != "" {
		s.heroFormError(w, r, cur, art, fileErr, nil)
		return
	}
	saved, err := s.svc.SetHeroArt(ctx, u, art)
	var fe forum.FormError
	if errors.As(err, &fe) {
		// 图片已经传好了的话，表单里填上它的地址，改好别的再保存时不用重新传。
		s.heroFormError(w, r, cur, saved, "", fe)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员改了首屏插画", "user", u.Username, "image", saved.Image, "layout", saved.Layout)
	http.Redirect(w, r, "/admin/front#hero", http.StatusSeeOther)
}

func (s *Server) heroFormError(w http.ResponseWriter, r *http.Request, cur, form forum.HeroArt, fileErr string, errs map[string]string) {
	s.renderFront(w, r, http.StatusUnprocessableEntity, func(d *views.FrontData) {
		d.Hero.Saved, d.Hero.Form, d.Hero.FileErr, d.Hero.Errors = cur, form, fileErr, errs
	})
}

// heroRemove 去掉首屏插画，布局、焦点和底色留着，下次换图时还是原来的选择。
func (s *Server) heroRemove(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	cur, err := s.svc.HeroArt(ctx)
	if err != nil {
		s.log.Error("读首屏插画设置失败", "err", err)
	}
	if _, err := s.svc.SetHeroArt(ctx, u, forum.HeroArt{Layout: cur.Layout, Focus: cur.Focus, Follow: cur.Follow}); err != nil {
		s.handleErr(w, r, err)
		return
	}
	if cur.On() {
		s.log.Info("管理员去掉了首屏插画", "user", u.Username)
	}
	http.Redirect(w, r, "/admin/front#hero", http.StatusSeeOther)
}
