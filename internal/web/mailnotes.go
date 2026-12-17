package web

import (
	"context"
	"errors"
	"net/http"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/mail"
	"sunkenstar/internal/web/views"
)

// ---- 提醒邮件 ----
//
// 该给谁发、多久发一封见 forum 包 mailnotes.go。这里每 noteEvery 看一遍，一封一封地发。

const (
	noteEvery = 5 * time.Minute
	noteFails = 3 // 连着几封没发出去，多半是邮件服务器出了问题，这一遍就不发了
)

func (s *Server) sendNotesLoop(ctx context.Context) {
	t := time.NewTicker(noteEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.SendNotes(ctx); err != nil && !errors.Is(err, db.ErrFrozen) && ctx.Err() == nil {
				s.log.Error("发提醒邮件失败", "err", err)
			}
		}
	}
}

// SendNotes 把现在该发的提醒邮件都发出去。没配邮件、没打开、今天的发完了时什么都不做。
func (s *Server) SendNotes(ctx context.Context) error {
	to := s.mailer()
	if to == nil || s.cfg.BaseURL == "" || s.svc.Gate().Frozen() || s.closed(ctx).On { // 关站维护时叫人回来也进不去
		return nil
	}
	set, err := s.svc.MailNotes(ctx)
	if err != nil || !set.On || set.Used >= set.Limit {
		return err
	}
	ids, err := s.svc.DueMailNotes(ctx)
	if err != nil {
		return err
	}
	// 收信的人用什么语言没有记，用站点默认的
	ctx = i18n.WithLang(ctx, s.ext().cfg.Lang)
	sent, fails := 0, 0
	for _, id := range ids {
		n, err := s.svc.TakeMailNote(ctx, id)
		if errors.Is(err, forum.ErrMailNoteLimit) {
			s.log.Warn("今天的提醒邮件发完了", "limit", set.Limit)
			break
		}
		if err != nil {
			return err
		}
		if n == nil {
			continue
		}
		m, err := s.noteMail(ctx, n)
		if err == nil {
			one, cancel := context.WithTimeout(ctx, time.Minute)
			err = to.Send(one, m)
			cancel()
		}
		if err != nil {
			s.log.Error("发邮件失败", "kind", "note", "user", n.User.Username, "err", err)
			if err := s.svc.MailNoteFailed(context.WithoutCancel(ctx), n); err != nil {
				return err
			}
			if fails++; fails >= noteFails || ctx.Err() != nil {
				break
			}
			continue
		}
		fails = 0
		sent++
		if err := s.svc.MailNoteSent(context.WithoutCancel(ctx), n); err != nil {
			return err
		}
	}
	if sent > 0 {
		s.log.Info("发了提醒邮件", "count", sent)
	}
	return nil
}

// noteMail 是提醒邮件：谁回了他、在哪个帖子。只写标题，不写内容：私信和帖子的内容不经过邮件服务商。
func (s *Server) noteMail(ctx context.Context, n *forum.MailNote) (mail.Message, error) {
	b := s.newMail(ctx, n.User.Username, "mail.note.subj")
	// 匿名帖里只写代号。不带看的人，版主收到的信里也不写代号后面是谁。
	lines := views.NoteLines(views.WithAnon(ctx, nil, s.svc.ThreadAliases), n)
	b.Items = lines
	if len(lines) == 1 && n.More == 0 {
		b.Subject = views.NoteSubject(lines[0], b.Site)
	} else {
		b.Subject = i18n.T(ctx, "mail.note.subj_n", b.Site, len(lines)+n.More)
	}
	b.Paras = []string{i18n.T(ctx, "mail.note.body", b.Site)}
	if n.More > 0 {
		b.Items = append(b.Items, i18n.T(ctx, "mail.note.more", n.More))
	}
	b.Button = i18n.T(ctx, "mail.note.btn")
	b.Link = s.cfg.BaseURL + "/notifications"
	if len(n.Items) == 0 {
		b.Link = s.cfg.BaseURL + "/messages"
	}
	token, err := s.svc.UnsubToken(ctx, n.User)
	if err != nil {
		return mail.Message{}, err
	}
	b.OffText, b.OffLink = i18n.T(ctx, "mail.note.off"), s.cfg.BaseURL+"/mail/off/"+token
	m, err := b.message(n.User.Email)
	m.Unsubscribe = b.OffLink
	return m, err
}

// unsubPage 是信里"退订"打开的页面。先问一下再退：有的邮箱会自己把信里的链接都打开看一遍。
func (s *Server) unsubPage(w http.ResponseWriter, r *http.Request) { s.unsub(w, r, false) }

// unsubDo 退订。邮箱自己的"退订"按钮也是 POST 到这里。不用登录：链接只在发给他的信里有。
func (s *Server) unsubDo(w http.ResponseWriter, r *http.Request) { s.unsub(w, r, true) }

func (s *Server) unsub(w http.ResponseWriter, r *http.Request, do bool) {
	noTrace(w)
	ctx := r.Context()
	u, err := s.svc.UserByUnsub(ctx, r.PathValue("token"))
	if errors.Is(err, forum.ErrNotFound) {
		s.errorMsg(w, r, http.StatusNotFound, "note.off_invalid")
		return
	}
	if err == nil && do && u.NoticeMail {
		if err = s.svc.SetNoticeMail(ctx, u.ID, false); err == nil {
			u.NoticeMail = false
			s.log.Info("退订了提醒邮件", "user", u.Username)
		}
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	p := s.page(r, i18n.T(ctx, "note.off_heading"))
	p.NoIndex = true
	s.render(w, r, http.StatusOK, views.UnsubPage(p, u.Username, r.URL.Path, !u.NoticeMail))
}

// setNoticeMail 是账号设置里的"提醒邮件"开关。
func (s *Server) setNoticeMail(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	if err := s.svc.SetNoticeMail(ctx, currentUser(ctx).ID, r.PostFormValue("notice_mail") == "1"); err != nil {
		s.handleErr(w, r, err)
		return
	}
	redirect(w, r, "/settings/privacy?notice=1#notice")
}

// mailNotes 保存后台的提醒邮件设置。
func (s *Server) mailNotes(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	u := currentUser(ctx)
	on, limit := r.PostFormValue("on") == "1", atoi(r.PostFormValue("limit"), 0)
	err := s.svc.SetMailNotes(ctx, u, on, limit)
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.renderMailAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.MailData) {
			d.Notes.On, d.Notes.Limit, d.Notes.Text, d.NotesErr = on, limit, r.PostFormValue("limit"), fe["limit"]
		})
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.log.Info("管理员改了提醒邮件", "user", u.Username, "on", on, "limit", limit)
	redirect(w, r, "/admin/mail?done=notes#notes")
}
