package web

import (
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// ---- 图片审查盖住的图 ----
//
// 页面上怎么换掉在 views/veil.go。这里管直接打开图片地址的：地址早就发出去了（别的帖子里的链接、私信、收藏夹），
// 换成一张模糊的图；还有版主的两个按钮。

// picVeiled 回一张模糊的图，上面写着为什么。状态码只能是 200，理由同 picGone。
func (s *Server) picVeiled(w http.ResponseWriter, r *http.Request, v *forum.Veil) {
	h := w.Header()
	h.Set("Content-Type", "image/svg+xml; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src data:; style-src 'unsafe-inline'")
	h.Set("X-Robots-Tag", "noindex")
	noStore(w)
	_, _ = io.WriteString(w, veilSVG(i18n.T(r.Context(), views.VeilText(v)), v))
}

// hidePic 把 Markdown 原文里地址是 src 的图换成 [why]，给开放接口用：别人不该拿到盖着的图的地址。
func hidePic(body, src, why string) string {
	re, err := regexp.Compile(`!\[[^\[\]]*\]\(\s*<?` + regexp.QuoteMeta(src) + `>?[^()]*\)`)
	if err == nil {
		body = re.ReplaceAllLiteralString(body, "["+why+"]")
	}
	return strings.ReplaceAll(body, src, "") // 写法特别的（引用式的）只拿掉地址
}

func veilSVG(text string, v *forum.Veil) string {
	wide, high := 480, 320
	if v.Width > 0 && v.Height > 0 {
		high = min(max(wide*v.Height/v.Width, 200), 720)
	}
	pic := ""
	if v.Blur != "" {
		pic = fmt.Sprintf(`<image href="%s" x="-30" y="-30" width="%d" height="%d" preserveAspectRatio="xMidYMid slice" filter="url(#b)"/>`, html.EscapeString(v.Blur), wide+60, high+60)
	}
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%[1]d" height="%[2]d" viewBox="0 0 %[1]d %[2]d" role="img" aria-label="%[3]s">`+
		`<defs><filter id="b" x="-10%%" y="-10%%" width="120%%" height="120%%"><feGaussianBlur stdDeviation="14"/></filter></defs>`+
		`<rect width="%[1]d" height="%[2]d" fill="#57506a"/>%[4]s<rect width="%[1]d" height="%[2]d" fill="#141220" fill-opacity=".34"/>`+
		`<text x="%[5]d" y="%[6]d" fill="#fff" font-family="system-ui,-apple-system,'PingFang SC','Microsoft YaHei','Noto Sans CJK SC',sans-serif" font-size="18" font-weight="600" text-anchor="middle">%[3]s</text></svg>`,
		wide, high, html.EscapeString(text), pic, wide/2, high/2+6)
}

// judgePics 是版主看过一层楼里盖着的图 POST /p/{id}/images：do 是 clear（没问题，放回来）或者 remove（移除，帖子留着）。
// key 是哪一张，不给就是这层楼里等着看的全部。从举报队列来的回队列，从帖子里来的回那层楼。
func (s *Server) judgePics(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	do := r.PostForm.Get("do")
	if do != "clear" && do != "remove" {
		s.errorPage(w, r, http.StatusBadRequest)
		return
	}
	if err := s.svc.JudgePics(ctx, me, id, do == "clear", r.PostForm.Get("key")); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetGuest()
	s.log.Info("版主处理了盖着的图片", "user", me.Username, "post", id, "do", do)
	if r.PostForm.Get("from") == "post" {
		if p, t, err := s.svc.PostFor(ctx, id, me); err == nil {
			redirect(w, r, views.FloorURL(t.ID, p.Floor))
			return
		}
	}
	redirect(w, r, string(views.ReportsURL(atoi(r.PostForm.Get("page"), 1))))
}

// judgeAvatar 是版主看过一个盖着的头像 POST /u/{name}/avatar/review。
func (s *Server) judgeAvatar(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	do := r.PostForm.Get("do")
	if do != "clear" && do != "remove" {
		s.errorPage(w, r, http.StatusBadRequest)
		return
	}
	u, err := s.svc.UserByName(ctx, r.PathValue("name"))
	if err == nil {
		err = s.svc.JudgeAvatar(ctx, me, u.ID, do == "clear")
	}
	if errors.Is(err, forum.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.forgetGuest()
	s.log.Info("版主处理了盖着的头像", "user", me.Username, "target", u.Username, "do", do)
	redirect(w, r, "/admin/reports")
}
