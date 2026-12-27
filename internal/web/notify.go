package web

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strconv"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 后台"发通知"：发到一群人的铃铛里，见 forum 包 sitenotes.go。

// notifyNow 是点"发出去"的当时最多发几批，剩下的在后台接着发。
const notifyNow = 4

// notifyPage 是 GET /admin/notify。
func (s *Server) notifyPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	d := views.NotifyData{In: forum.SiteNoteInput{Audience: "all"}, Page: min(max(atoi(q.Get("page"), 1), 1), 10000)}
	switch {
	case q.Get("sent") == "1":
		d.Notice = i18n.T(r.Context(), "note.done")
	case q.Get("sent") == "2":
		d.Notice = i18n.T(r.Context(), "note.going")
	case q.Has("recalled"):
		d.Notice = i18n.T(r.Context(), "note.recalled_n", max(atoi(q.Get("recalled"), 0), 0))
	}
	s.renderNotify(w, r, http.StatusOK, d)
}

func (s *Server) renderNotify(w http.ResponseWriter, r *http.Request, status int, d views.NotifyData) {
	ctx := r.Context()
	d.Page, d.Now = max(d.Page, 1), s.svc.Now()
	var err error
	if d.Notes, d.More, err = s.svc.SiteNotes(ctx, d.Page); err != nil {
		s.serverError(w, r, err)
		return
	}
	ids := make([]int, 0, len(d.Notes))
	for _, n := range d.Notes {
		ids = append(ids, n.ActorID)
	}
	if d.Actors, err = s.svc.UsersByID(ctx, ids); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Stats, err = s.svc.NoteStats(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Faces, err = s.svc.NoteFaces(ctx); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.Count, err = s.svc.CountNote(ctx, d.In.Audience, d.In.Names); err != nil {
		s.handleErr(w, r, err)
		return
	}
	s.render(w, r, status, views.NotifyPage(s.page(r, i18n.T(ctx, "note.heading")), d))
}

// notifyCount 是 GET /admin/notify/count："会发给几个人"，换了发给谁就来问。
func (s *Server) notifyCount(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n, err := s.svc.CountNote(r.Context(), cmp.Or(q.Get("to"), "all"), q.Get("names"))
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, views.NotifyCount(n))
}

// notifySend 是 POST /admin/notify。do=test 是先发给自己看看，填的都还在。
func (s *Server) notifySend(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	f := r.PostForm
	in := forum.SiteNoteInput{Audience: f.Get("to"), Names: f.Get("names"), Title: f.Get("title"), Body: f.Get("body"), Link: f.Get("link")}
	test := f.Get("do") == "test"
	_, err := s.svc.SendSiteNote(ctx, currentUser(ctx), in, test)
	var fe forum.FormError
	if errors.As(err, &fe) {
		s.renderNotify(w, r, http.StatusUnprocessableEntity, views.NotifyData{In: in, Errors: fe})
		return
	}
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	more, err := s.svc.DeliverSiteNotes(ctx, notifyNow)
	if err != nil { // 已经记下了，每分钟会接着发
		s.log.Error("站长的通知没发完", "err", err)
	}
	if more {
		go func() {
			if _, err := s.svc.DeliverSiteNotes(context.WithoutCancel(ctx), 0); err != nil {
				s.log.Error("站长的通知没发完", "err", err)
			}
		}()
	}
	if test {
		s.renderNotify(w, r, http.StatusOK, views.NotifyData{In: in, Notice: i18n.T(ctx, "note.tested")})
		return
	}
	sent := "1"
	if more {
		sent = "2"
	}
	redirect(w, r, "/admin/notify?sent="+sent)
}

// notifyRecall 是 POST /admin/notify/{id}/recall。
func (s *Server) notifyRecall(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.errorPage(w, r, http.StatusNotFound)
		return
	}
	n, err := s.svc.RecallSiteNote(r.Context(), currentUser(r.Context()), id)
	if err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, "/admin/notify?recalled="+strconv.Itoa(n))
}
