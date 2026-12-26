package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/web/views"
)

// 草稿：写到一半的东西页面脚本存在浏览器里，发新帖、回帖、编辑的再存一份到这里，换台设备能接着写
// （见 forum 包 drafts.go，脚本在 app.js"草稿"）。私信的只在浏览器里。

// draftSave 是页面脚本来存一份草稿时发的 JSON。
type draftSave struct {
	Rev  string             `json:"rev"`  // 这一版的版本号
	Base []string           `json:"base"` // 接着哪一版写的
	F    []forum.DraftField `json:"f"`    // 改过的输入框，空着是删掉
}

// withDraft 把看的人名字是 key 的草稿放进请求里，渲染表单时带给页面脚本（见 views.WithDraft）。
// 查不出来时不带，脚本自己会来问。back 是提交出错重新显示的表单：输入框里是刚写的，比草稿新。
func (s *Server) withDraft(r *http.Request, key string, back bool) *http.Request {
	u := currentUser(r.Context())
	if u == nil {
		return r
	}
	st, err := s.svc.Draft(r.Context(), u.ID, key)
	if err != nil {
		s.log.Warn("读草稿失败", "err", err)
	}
	return r.WithContext(views.WithDraft(r.Context(), key, st, s.svc.Now(), back))
}

// getDraft 是 GET /drafts/{key}：页面开着的时候，脚本来问一声别处有没有存过。
func (s *Server) getDraft(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r.Context())
	key := r.PathValue("key")
	switch _, _, ok := forum.ParseDraftKey(key); {
	case u == nil:
		w.WriteHeader(http.StatusUnauthorized)
		return
	case !ok:
		w.WriteHeader(http.StatusNotFound)
		return
	case !s.allowMe(s.draftLimit, r):
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	st, err := s.svc.Draft(r.Context(), u.ID, key)
	if err != nil {
		s.log.Error("读草稿失败", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, views.DraftOf(st, s.svc.Now()))
}

// putDraft 是 POST /drafts/{key}：脚本来存一份。这里的不是它接着写的那一版时回 409 和这里的那份，由写的人来选。
// 没有人等着看结果，出错了只回状态码，脚本照样在浏览器里留着。
func (s *Server) putDraft(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentUser(ctx)
	switch {
	case u == nil:
		w.WriteHeader(http.StatusUnauthorized)
		return
	case !s.allowMe(s.draftLimit, r):
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	var in draftSave
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFormBytes)).Decode(&in); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	st, err := s.svc.SaveDraft(ctx, u, r.PathValue("key"), in.Rev, in.Base, in.F)
	switch {
	case err == nil:
		st.Fields = nil // 就是刚存的，不用再发回去
		writeJSON(w, http.StatusOK, views.DraftOf(st, s.svc.Now()))
	case errors.Is(err, forum.ErrDraftStale):
		writeJSON(w, http.StatusConflict, views.DraftOf(st, s.svc.Now()))
	case errors.Is(err, forum.ErrDraftBad):
		w.WriteHeader(http.StatusBadRequest)
	case errors.Is(err, db.ErrFrozen):
		w.WriteHeader(http.StatusServiceUnavailable)
	case errors.Is(err, forum.ErrNotFound):
		w.WriteHeader(http.StatusNotFound)
	default:
		if ctx.Err() == nil { // 页面关了、又存了一次，前一个就断开了，不算出错
			s.log.Error("存草稿失败", "err", err)
		}
		w.WriteHeader(http.StatusInternalServerError)
	}
}

// dropDraft 是 POST /drafts/{key}/drop：草稿箱里点了"删掉"。
func (s *Server) dropDraft(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r.Context())
	key := r.PathValue("key")
	if _, _, ok := forum.ParseDraftKey(key); !ok {
		s.notFound(w, r)
		return
	}
	if err := s.svc.DropDraft(r.Context(), u.ID, key); err != nil {
		s.handleErr(w, r, err)
		return
	}
	draftCookie(w, r, key) // 这台设备上的那份也删掉
	redirect(w, r, "/u/"+url.PathEscape(u.Username)+"?tab=drafts")
}

// draftDone 在发帖、回帖、编辑、发私信成功时调用：这份草稿已经发出去了，服务器上的删掉，再告诉页面脚本删掉这台设备上的。
// 出错重新显示表单时不调用，草稿留着。
//
// 表单带着 draft_keep 是说：页面上提示过别处有一份更新的草稿，还没选要哪份就发出去了。那一份留着，免得丢了。
func (s *Server) draftDone(w http.ResponseWriter, r *http.Request, key string) {
	ctx := r.Context()
	if _, _, ok := forum.ParseDraftKey(key); ok && r.PostFormValue("draft_keep") != "1" {
		if err := s.svc.DropDraft(ctx, currentUser(ctx).ID, key); err != nil {
			s.log.Warn("删草稿失败", "err", err) // 帖子已经发出去了，不能因为这个报错
		}
	}
	draftCookie(w, r, key)
}

// draftCookie 告诉页面脚本这份草稿可以从这台设备上删掉了：值是草稿的名字（见 views.DraftNew 那几个），不是内容，
// 一分钟就过期，脚本读到以后马上删掉它。
func draftCookie(w http.ResponseWriter, r *http.Request, key string) {
	http.SetCookie(w, &http.Cookie{
		Name: "draft_done", Value: key, Path: "/", MaxAge: 60,
		Secure: client(r.Context()).https, SameSite: http.SameSiteLaxMode,
	})
}
