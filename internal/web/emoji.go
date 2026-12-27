package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 后台一次传表情时整个请求最多这么大（一张一张边读边处理，不会全放进内存）。
const emojiUploadMax = 64 << 20

// emojiUploadTime 是收这么多最多等多久：一张一张边收边处理、存到图床上，都算在里面。
const emojiUploadTime = 15 * time.Minute

// emojiPicker 是发帖框里的表情面板，点开"表情"时取一次。
func (s *Server) emojiPicker(w http.ResponseWriter, r *http.Request) {
	packs, err := s.svc.EmojiPacks(r.Context(), false)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	s.render(w, r, http.StatusOK, views.EmojiPicker(packs))
}

// emojiAdmin 是后台的"表情包"页。传完图跳回来时地址里带着 pack 和 added，显示"传好了几张"。
func (s *Server) emojiAdmin(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.renderEmojiAdmin(w, r, http.StatusOK, func(d *views.EmojiAdminData) {
		if n, _ := strconv.Atoi(q.Get("added")); n > 0 {
			d.At, _ = strconv.Atoi(q.Get("pack"))
			d.Msg = i18n.T(r.Context(), "emoji.admin.added", n)
		}
	})
}

func (s *Server) renderEmojiAdmin(w http.ResponseWriter, r *http.Request, status int, fill func(*views.EmojiAdminData)) {
	ctx := r.Context()
	packs, err := s.svc.EmojiPacks(ctx, true)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := views.EmojiAdminData{Packs: packs, Upload: s.uploadEnabled(), MaxMB: s.ext().cfg.UploadMaxMB}
	if fill != nil {
		fill(&d)
	}
	s.render(w, r, status, views.EmojiAdminPage(s.page(r, i18n.T(ctx, "emoji.admin.heading")), d))
}

// emojiPackForm 读新建、修改表情包的表单。
func emojiPackForm(r *http.Request) forum.EmojiPackInput {
	pos, _ := strconv.Atoi(strings.TrimSpace(r.PostForm.Get("position")))
	return forum.EmojiPackInput{
		Name:     r.PostForm.Get("name"),
		Sticker:  r.PostForm.Get("kind") == "sticker",
		Position: pos,
	}
}

func packTo(id int) string { return "/admin/emoji#pack-" + strconv.Itoa(id) }

func (s *Server) emojiPackCreate(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	in := emojiPackForm(r)
	p, err := s.svc.CreateEmojiPack(ctx, currentUser(ctx), in)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderEmojiAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.EmojiAdminData) {
			d.New, d.Errors = in, fe
		})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员新建了表情包", "user", currentUser(ctx).Username, "pack", p.Name)
	s.noted(r, "emoji", did("emoji.add", p.Name))
	http.Redirect(w, r, packTo(p.ID), http.StatusSeeOther)
}

func (s *Server) emojiPackUpdate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	err := s.svc.UpdateEmojiPack(ctx, currentUser(ctx), id, emojiPackForm(r))
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderEmojiAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.EmojiAdminData) {
			d.At, d.Errors = id, fe
		})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	http.Redirect(w, r, packTo(id), http.StatusSeeOther)
}

func (s *Server) emojiPackToggle(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	p, err := s.svc.DB().EmojiPack.Get(ctx, id)
	if err != nil {
		s.notFound(w, r)
		return
	}
	on := r.PostForm.Get("enabled") == "1"
	if err := s.svc.SetEmojiPackEnabled(ctx, currentUser(ctx), id, on); err != nil {
		s.handleErr(w, r, err)
		return
	}
	if p.Enabled != on {
		c := forum.OnOff("emoji.on", p.Enabled, on)
		c.Of = p.Name
		s.noted(r, "emoji", c)
	}
	http.Redirect(w, r, packTo(id), http.StatusSeeOther)
}

func (s *Server) emojiPackDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	p, err := s.svc.DB().EmojiPack.Get(ctx, id)
	if err != nil {
		s.notFound(w, r)
		return
	}
	if err := s.svc.DeleteEmojiPack(ctx, currentUser(ctx), id); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.log.Info("管理员删了表情包", "user", currentUser(ctx).Username, "pack", id)
	s.noted(r, "emoji", undid("emoji.delete", p.Name))
	http.Redirect(w, r, "/admin/emoji", http.StatusSeeOther)
}

// emojiUpload 往表情包里传图，一次可以选好几张。文件名（去掉扩展名）就是代码，用不了时自动起一个，重了在后面加 _2。
// 和首屏插画一样一段一段读表单，读到一张图就处理一张，不先存成临时文件。
func (s *Server) emojiUpload(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	pack, err := s.svc.EmojiPack(ctx, id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	if pack.Builtin != "" {
		s.handleErr(w, r, forum.ErrForbidden)
		return
	}
	fail := func(msg string) {
		s.renderEmojiAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.EmojiAdminData) { d.At, d.Fail = id, msg })
	}
	if !s.uploadEnabled() {
		fail(i18n.T(ctx, "upload.disabled"))
		return
	}

	slowBody(w, emojiUploadTime)
	r.Body = http.MaxBytesReader(w, r.Body, emojiUploadMax)
	mr, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var added []string
	var failed []string
	full := false
	seen := 0
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				failed = append(failed, i18n.T(ctx, "emoji.admin.rest_too_large", emojiUploadMax>>20))
				break
			}
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if part.FormName() != "files" || part.FileName() == "" {
			continue
		}
		name := uploadName(part.FileName())
		seen++
		switch {
		case full:
			continue
		case seen > forum.MaxEmojiUpload:
			if seen == forum.MaxEmojiUpload+1 {
				failed = append(failed, i18n.T(ctx, "emoji.admin.too_many", forum.MaxEmojiUpload))
			}
			continue
		}
		img, uerr := s.saveImage(ctx, u, part)
		if uerr != nil {
			if uerr.status == 0 {
				return // 用户取消了
			}
			failed = append(failed, i18n.T(ctx, "emoji.admin.file_fail", name, i18n.T(ctx, uerr.key, uerr.args...)))
			continue // 只是这一张太大的话，后面的照收；整个请求超了上限时，读下一个会出错（见上面）
		}
		e, err := s.svc.AddEmoji(ctx, u, id, forum.EmojiInput{
			Code: strings.TrimSuffix(name, path.Ext(name)), Image: img.URL, Width: img.Width, Height: img.Height,
		})
		var fe forum.FormError
		if errors.As(err, &fe) {
			if fe["files"] == "err.emoji_pack_full" {
				full = true
				failed = append(failed, i18n.T(ctx, "err.emoji_pack_full", forum.MaxEmojiPerPack))
				continue
			}
			failed = append(failed, i18n.T(ctx, "emoji.admin.file_fail", name, i18n.T(ctx, firstErr(fe))))
			continue
		}
		if err != nil {
			s.handleErr(w, r, err)
			return
		}
		added = append(added, ":"+e.Code+":")
	}
	if len(added) > 0 {
		s.log.Info("管理员传了表情", "user", u.Username, "pack", id, "count", len(added))
		s.noted(r, "emoji", did("emoji.upload", strings.Join(added, " ")))
	}
	if len(failed) == 0 {
		if len(added) == 0 {
			fail(i18n.T(ctx, "emoji.admin.no_files"))
			return
		}
		http.Redirect(w, r, fmt.Sprintf("/admin/emoji?pack=%d&added=%d#pack-%d", id, len(added), id), http.StatusSeeOther)
		return
	}
	s.renderEmojiAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.EmojiAdminData) {
		d.At = id
		if len(added) > 0 {
			d.Msg = i18n.T(ctx, "emoji.admin.added_codes", len(added), strings.Join(added, " "))
		}
		d.Fail = i18n.T(ctx, "emoji.admin.failed", strings.Join(failed, i18n.T(ctx, "emoji.admin.sep")))
	})
}

// uploadName 是传上来的文件名（有的浏览器会带上路径），太长的截短，给提示用。
func uploadName(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	if utf8.RuneCountInString(name) > 40 {
		name = string([]rune(name)[:40]) + "…"
	}
	return name
}

// firstErr 是表单错误里的第一条文案的键（FormError 里只会有一条）。
func firstErr(fe forum.FormError) string {
	for _, v := range fe {
		return v
	}
	return "upload.failed"
}

func (s *Server) emojiRename(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	code := r.PostForm.Get("code")
	err := s.svc.RenameEmoji(ctx, currentUser(ctx), id, code)
	var fe forum.FormError
	if errors.As(err, &fe) {
		pack, _ := s.svc.EmojiOf(ctx, id)
		s.renderEmojiAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.EmojiAdminData) {
			d.At = pack
			d.Fail = i18n.T(ctx, "emoji.admin.rename_failed", strings.Trim(strings.TrimSpace(code), ":"), i18n.T(ctx, firstErr(fe)))
		})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	http.Redirect(w, r, "/admin/emoji#emoji-"+strconv.Itoa(id), http.StatusSeeOther)
}

func (s *Server) emojiDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx := r.Context()
	pack, _ := s.svc.EmojiOf(ctx, id)
	if err := s.svc.DeleteEmoji(ctx, currentUser(ctx), id); err != nil {
		s.handleErr(w, r, err)
		return
	}
	http.Redirect(w, r, packTo(pack), http.StatusSeeOther)
}
