package web

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/web/views"
)

// withReads 查看的人把这些主题各读到了哪里，放进请求里，渲染列表时用（见 views/reads.go）。
// 查不出来时照常显示列表，只是不标。
func (s *Server) withReads(r *http.Request, ts ...*ent.Thread) *http.Request {
	st, err := s.svc.ReadsOf(r.Context(), currentUser(r.Context()), ts...)
	if err != nil {
		s.log.Warn("查读到哪了失败", "err", err)
		return r
	}
	return r.WithContext(views.WithReads(r.Context(), st))
}

// readTo 是 POST /t/{id}/read：页面告诉我们看到了第几层（to）。在页面关掉时也会发，没有人等着看结果，出错了也不用说。
func (s *Server) readTo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	id, ok := pathID(r)
	u := currentUser(r.Context())
	switch {
	case !ok:
		w.WriteHeader(http.StatusNotFound)
		return
	case u == nil:
		w.WriteHeader(http.StatusUnauthorized)
		return
	case !s.allowMe(s.readLimit, r):
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	t, err := s.svc.ThreadFor(r.Context(), id, u)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	s.svc.MarkRead(u.ID, t, atoi(r.PostFormValue("to"), 0))
	w.WriteHeader(http.StatusNoContent)
}

// blankGIF 是一张 1×1 的透明图。
const blankGIF = "GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;"

// readPixel 是 GET /t/{id}/read.gif：没开 JS 时放在帖子页的 <noscript> 里，正在看的那一页就算都看过了。
// 是哪一页看 Referer，不从参数里拿：不然谁都能在帖子里贴一张这样的图，把别人的记录改掉。
func (s *Server) readPixel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "image/gif")
	defer io.WriteString(w, blankGIF)
	id, ok := pathID(r)
	u := currentUser(r.Context())
	from, err := url.Parse(r.Referer())
	if !ok || u == nil || err != nil || from.Host != r.Host || !strings.HasSuffix(from.Path, "/t/"+strconv.Itoa(id)) || from.Query().Has("by") || !s.allowMe(s.readLimit, r) {
		return
	}
	if t, err := s.svc.ThreadFor(r.Context(), id, u); err == nil {
		page := min(max(atoi(from.Query().Get("page"), 1), 1), forum.Pages(t))
		s.svc.MarkRead(u.ID, t, page*forum.PostsPerPage)
	}
}

// opened 查看的人上次读到了哪里，再记下他打开了这一页：至少看到了这一页的第一层，后面的等页面来说。
// 浏览器预读的不算。查不出来时当作没看过。
func (s *Server) opened(r *http.Request, t *ent.Thread, page int) int {
	u := currentUser(r.Context())
	if u == nil || t.DeletedAt != nil {
		return 0
	}
	st, err := s.svc.ReadsOf(r.Context(), u, t)
	if err != nil {
		s.log.Warn("查读到哪了失败", "err", err)
		return 0
	}
	if r.Method == http.MethodGet && !strings.Contains(r.Header.Get("Sec-Purpose"), "prefetch") {
		s.svc.MarkRead(u.ID, t, (page-1)*forum.PostsPerPage+1)
	}
	return st.At(t)
}

// moreThreads 是帖子底下的"接着看"。候选大家共用一份，一分钟挑一次。
func (s *Server) moreThreads(ctx context.Context, t *ent.Thread) ([]*ent.Thread, *forum.ReadState, error) {
	from := func(board int) ([]*ent.Thread, error) {
		return s.more.get(ctx, board, func(ctx context.Context) ([]*ent.Thread, error) { return s.svc.MoreFrom(ctx, board) })
	}
	here, err := from(t.BoardID)
	if err != nil {
		return nil, nil, err
	}
	all, err := from(0)
	if err != nil {
		return nil, nil, err
	}
	return s.svc.More(ctx, currentUser(ctx), t, here, all)
}

// similar 是 GET /similar?title=：发帖时边写标题边找相似的帖子（见 forum 包 similar.go），返回一小块 HTML。
// 找不到、问得太勤、出错时都不出声：这只是顺手提醒，不能挡着发帖。写到一半登录过期了也一样，不能把人带去登录页。
func (s *Server) similar(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	u := currentUser(ctx)
	if u == nil || !s.allowMe(s.similarLimit, r) {
		w.WriteHeader(http.StatusNoContent) // 原来列着的留着
		return
	}
	ix, err := s.titles.get(ctx, struct{}{}, s.svc.TitleIndex)
	if err != nil {
		s.log.Warn("读最近的标题失败", "err", err)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	title := r.URL.Query().Get("title")
	if rs := []rune(title); len(rs) > 120 {
		title = string(rs[:120])
	}
	ts, err := s.svc.Similar(ctx, ix, title, u.ID)
	if err != nil {
		s.log.Warn("找相似的帖子失败", "err", err)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.render(w, r, http.StatusOK, views.SimilarThreads(ts))
}
