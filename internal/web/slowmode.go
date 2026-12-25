package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/web/views"
)

// 慢速模式和定时锁定：版主在 /t/{id}/slow 设，做法见 forum/slowmode.go。

func (s *Server) renderSlow(w http.ResponseWriter, r *http.Request, status int, d views.SlowData) {
	var err error
	if d.Pace, err = s.svc.PaceOf(r.Context(), currentUser(r.Context()), d.Thread); err != nil {
		s.serverError(w, r, err)
		return
	}
	if d.When == "" {
		d.When = strconv.Itoa(24 * 60)
	}
	if d.At == "" {
		d.At = d.Pace.Now.AddDate(0, 0, 1).Format(views.LockTimeForm)
	}
	s.render(w, r, status, views.SlowPage(s.page(r, i18n.T(r.Context(), "slow.heading")+" · "+d.Thread.Title), d))
}

// slowForm 是表单一开始的样子：慢速模式现在是怎么设的。
func (s *Server) slowForm(t *ent.Thread) views.SlowData {
	d := views.SlowData{Thread: t, Slow: int(forum.SlowGap(t, s.svc.Now()) / time.Minute)}
	if d.Slow > 0 && t.SlowUntil != nil {
		d.For = "keep"
	}
	return d
}

func (s *Server) slowPage(w http.ResponseWriter, r *http.Request) {
	t, ok := s.moveThreadFor(w, r)
	if !ok {
		return
	}
	s.renderSlow(w, r, http.StatusOK, s.slowForm(t))
}

func (s *Server) slowSave(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	t, ok := s.moveThreadFor(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	me := currentUser(ctx)
	f := r.PostForm
	d := s.slowForm(t)
	var err error
	switch act := f["act"]; {
	case len(act) == 0:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	case act[len(act)-1] == "clear": // "取消"和表单一起交上来，后面那个是按的按钮
		_, err = s.svc.ClearTurn(ctx, me, t.ID)
	case act[0] == "slow":
		d.Slow, d.For = atoi(f.Get("slow"), -1), f.Get("for")
		var until time.Time
		switch {
		case d.For == "keep" && t.SlowUntil != nil:
			until = *t.SlowUntil
		case d.For != "":
			if until = s.after(d.For); until.IsZero() {
				until = time.Unix(0, 0) // 认不出来：下面会说时间不对
			}
		}
		_, err = s.svc.SetSlow(ctx, me, t.ID, d.Slow, until)
	case act[0] == "lock":
		d.Until, d.When, d.At = f.Get("do") == "until", f.Get("when"), strings.TrimSpace(f.Get("at"))
		at := s.after(d.When)
		if d.When == "at" {
			at, _ = time.ParseInLocation(views.LockTimeForm, trimSeconds(d.At), s.svc.LocalNow().Location()) // 认不出来的是零值，下面会说
		}
		if d.Until {
			_, err = s.svc.LockUntil(ctx, me, t.ID, at)
		} else {
			_, err = s.svc.LockAt(ctx, me, t.ID, at)
		}
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		d.Errors = fe
		s.renderSlow(w, r, http.StatusUnprocessableEntity, d)
		return
	case err != nil:
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, "/t/"+strconv.Itoa(t.ID)+"#reply") // 设好的都写在回复框上面
}

// after 是 v 分钟以后，认不出来时是零值。
func (s *Server) after(v string) time.Time {
	n := atoi(v, 0)
	if n <= 0 || n > 366*24*60 {
		return time.Time{}
	}
	return s.svc.Now().Add(time.Duration(n) * time.Minute)
}

// trimSeconds 去掉有的浏览器在 datetime-local 后面带的秒。
func trimSeconds(v string) string {
	if len(v) > len(views.LockTimeForm) {
		return v[:len(views.LockTimeForm)]
	}
	return v
}

// lockLoop 每到整分钟把定好时间的帖子锁上、解开；刚启动时先看一遍，停机时到点的补上。
func (s *Server) lockLoop(ctx context.Context) {
	for {
		if !s.svc.Gate().Frozen() { // 正在切换服务器：先不动，等冻结解除（或者交给新站）
			if n, err := s.svc.TurnLocks(ctx); err != nil && ctx.Err() == nil {
				s.log.Error("定时锁定失败", "err", err)
			} else if n > 0 {
				s.log.Info("定时锁定、解锁的主题", "count", n)
			}
		}
		now := time.Now()
		select {
		case <-ctx.Done():
			return
		case <-time.After(now.Truncate(time.Minute).Add(time.Minute + 50*time.Millisecond).Sub(now)):
		}
	}
}
