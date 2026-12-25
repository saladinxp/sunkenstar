package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/web/views"
)

// 收藏的提醒：帖子页"已收藏"旁边的"提醒我"，做法见 forum/reminders.go。

// markOf 是 viewer 对主题的收藏和提醒，画收藏按钮用。
func (s *Server) markOf(ctx context.Context, viewer, threadID int) (views.SavedMark, error) {
	m := views.SavedMark{Now: s.svc.LocalNow()}
	b, err := s.svc.BookmarkOf(ctx, viewer, threadID)
	if err != nil || b == nil {
		return m, err
	}
	m.On, m.Note = true, b.RemindNote
	if b.RemindAt != nil {
		m.Remind = b.RemindAt.In(m.Now.Location())
	}
	return m, nil
}

// remind 是 POST /t/{id}/remind：定一个时间提醒自己回来看，或者取消。
// 开了 JS 时只换掉收藏那一小块；没开时回到原来那一页（从个人主页的清单上取消的回到清单）。
func (s *Server) remind(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if !s.parseForm(w, r) {
		return
	}
	if !s.allowMe(s.reactLimit, r) {
		s.errorPage(w, r, http.StatusTooManyRequests)
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	f := r.PostForm
	own := !f.Has("pick")
	var err error
	if f.Get("act") == "clear" {
		err = s.svc.ClearReminder(ctx, me, id)
	} else {
		v := f.Get("pick")
		var note *string // 挑现成的时间时不动原来写的备注
		if own {
			v = strings.TrimSpace(f.Get("at"))
			n := f.Get("note")
			note = &n
		}
		// 认不出来的是零值，下面会说时间不对
		at, _ := time.ParseInLocation(views.LockTimeForm, trimSeconds(v), s.svc.LocalNow().Location())
		err = s.svc.SetReminder(ctx, me, id, at, note)
	}
	var fe forum.FormError
	if err != nil && !errors.As(err, &fe) {
		s.handleErr(w, r, err)
		return
	}
	msg := fe["remind_at"] + fe["remind_note"] // 一次只有一个
	page := min(max(atoi(f.Get("page"), 1), 1), 1000)
	switch {
	case isHTMX(r):
		t, err := s.svc.ThreadFor(ctx, id, me)
		if err != nil {
			s.handleErr(w, r, err)
			return
		}
		m, err := s.markOf(ctx, me.ID, id)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		m.Err, m.FormAt, m.FormNote = msg, f.Get("at"), f.Get("note")
		if msg != "" && !own { // 页面开了很久，挑的那个时间已经过去了：框里换成新的
			m.FormAt, m.FormNote = m.Now.AddDate(0, 0, 1).Format(views.LockTimeForm), m.Note
		}
		s.render(w, r, http.StatusOK, views.BookmarkButton(t, m, true, page))
	case msg != "":
		s.errorPageWith(w, r, http.StatusUnprocessableEntity, "remind.failed", msg)
	case f.Get("from") == "list":
		redirect(w, r, views.UserURL(me.Username)+"?tab=bookmarks")
	default:
		redirect(w, r, views.ThreadPageURL(id, page))
	}
}
