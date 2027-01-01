package web

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/mail"
	"sunkenstar/internal/web/views"
)

// ---- 提醒邮件和热帖邮件 ----
//
// 该给谁发、多久发一封见 forum 包 mailnotes.go、digest.go。这里每 noteEvery 看一遍，一封一封地发，提醒的先发。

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

// SendNotes 把现在该发的提醒邮件、热帖邮件都发出去。没配邮件、没打开、今天的发完了时什么都不做。
func (s *Server) SendNotes(ctx context.Context) error {
	to := s.mailer()
	if to == nil || s.baseURL() == "" || s.svc.Gate().Frozen() || s.closed(ctx).On { // 关站维护时叫人回来也进不去
		return nil
	}
	set, err := s.svc.MailNotes(ctx)
	if err != nil || set.Used >= set.Limit {
		return err
	}
	// 收信的人用什么语言没有记，用站点默认的
	ctx = i18n.WithLang(ctx, s.ext().cfg.Lang)
	if set.On {
		if err := s.sendNotes(ctx, to, set.Limit); err != nil {
			return err
		}
	}
	return s.sendDigests(ctx, to)
}

func (s *Server) sendNotes(ctx context.Context, to mail.Sender, limit int) error {
	ids, err := s.svc.DueMailNotes(ctx)
	if err != nil {
		return err
	}
	sent, err := s.sendEach(ctx, to, "note", ids, func(id int) (*outMail, error) {
		n, err := s.svc.TakeMailNote(ctx, id)
		if errors.Is(err, forum.ErrMailNoteLimit) {
			s.log.Warn("今天的提醒邮件发完了", "limit", limit)
		}
		if n == nil || err != nil {
			return nil, err
		}
		m, err := s.noteMail(ctx, n)
		return &outMail{m, err, n.User.Username, func(ctx context.Context, ok bool) error {
			if ok {
				return s.svc.MailNoteSent(ctx, n)
			}
			return s.svc.MailNoteFailed(ctx, n)
		}}, nil
	})
	if sent > 0 {
		s.log.Info("发了提醒邮件", "count", sent)
	}
	return err
}

func (s *Server) sendDigests(ctx context.Context, to mail.Sender) error {
	run, err := s.svc.Digests(ctx)
	if err != nil || run == nil {
		return err
	}
	sent, err := s.sendEach(ctx, to, "digest", run.IDs, func(id int) (*outMail, error) {
		d, err := run.Take(ctx, id)
		if d == nil || err != nil {
			return nil, err
		}
		m, err := s.digestMail(ctx, d)
		return &outMail{m, err, d.User.Username, func(ctx context.Context, ok bool) error {
			if ok {
				return nil
			}
			return s.svc.DigestFailed(ctx, d)
		}}, nil
	})
	if sent > 0 {
		s.log.Info("发了热帖邮件", "count", sent)
	}
	return err
}

// outMail 是写好了要发的一封。err 是没写成；发完了（或者没发成）调用 done 记下来。
type outMail struct {
	msg  mail.Message
	err  error
	name string
	done func(ctx context.Context, ok bool) error
}

// sendEach 给 ids 一封一封地发，take 返回 nil 的不用发，返回 ErrMailNoteLimit 时今天的发完了。sent 是发出去几封。
func (s *Server) sendEach(ctx context.Context, to mail.Sender, kind string, ids []int, take func(id int) (*outMail, error)) (sent int, err error) {
	fails := 0
	for _, id := range ids {
		m, err := take(id)
		if errors.Is(err, forum.ErrMailNoteLimit) {
			break
		}
		if err != nil {
			return sent, err
		}
		if m == nil {
			continue
		}
		if m.err == nil {
			one, cancel := context.WithTimeout(ctx, time.Minute)
			m.err = to.Send(one, m.msg)
			cancel()
		}
		if m.err != nil {
			s.log.Error("发邮件失败", "kind", kind, "user", m.name, "err", m.err)
		}
		if err := m.done(context.WithoutCancel(ctx), m.err == nil); err != nil {
			return sent, err
		}
		if m.err == nil {
			fails = 0
			sent++
		} else if fails++; fails >= noteFails || ctx.Err() != nil {
			break
		}
	}
	return sent, nil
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
	b.Link = s.baseURL() + "/notifications"
	if len(n.Items) == 0 {
		b.Link = s.baseURL() + "/messages"
	}
	return s.offMail(ctx, b, n.User, forum.UnsubNote)
}

// digestMail 是热帖邮件：他不在的时候大家聊得多的几个帖子。只写标题、版块和有几条回复。
func (s *Server) digestMail(ctx context.Context, d *forum.Digest) (mail.Message, error) {
	b := s.newMail(ctx, d.User.Username, "mail.digest.subj")
	b.Paras = []string{i18n.T(ctx, "mail.digest.body", d.Days)}
	for _, t := range d.Threads {
		x := mailLink{Text: t.Title, URL: s.baseURL() + "/t/" + strconv.Itoa(t.ID), Note: i18n.T(ctx, "mail.digest.replies", t.ReplyCount)}
		if t.Edges.Board != nil {
			x.Note = t.Edges.Board.Name + " · " + x.Note
		}
		b.Links = append(b.Links, x)
	}
	b.Button, b.Link = i18n.T(ctx, "mail.digest.btn"), s.baseURL()+"/"
	if d.Last {
		b.After = []string{i18n.T(ctx, "mail.digest.last", forum.DigestMax)}
	}
	return s.offMail(ctx, b, d.User, forum.UnsubDigest)
}

// offMail 写好一封能退订的信。
func (s *Server) offMail(ctx context.Context, b mailBody, u *ent.User, kind string) (mail.Message, error) {
	token, err := s.svc.UnsubToken(ctx, u, kind)
	if err != nil {
		return mail.Message{}, err
	}
	b.OffText, b.OffLink = i18n.T(ctx, "mail.note.off"), s.baseURL()+"/mail/off/"+token
	m, err := b.message(u.Email)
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
	u, kind, err := s.svc.UserByUnsub(ctx, r.PathValue("token"))
	if errors.Is(err, forum.ErrNotFound) {
		s.errorMsg(w, r, http.StatusNotFound, "note.off_invalid")
		return
	}
	digest := kind == forum.UnsubDigest
	on := err == nil && (digest && forum.WantsDigest(u) || !digest && u.NoticeMail)
	if on && do {
		set, what := s.svc.SetNoticeMail, "退订了提醒邮件"
		if digest {
			set, what = s.svc.SetDigestMail, "退订了热帖邮件"
		}
		if err = set(ctx, u.ID, false); err == nil {
			on = false
			s.log.Info(what, "user", u.Username)
		}
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	key := "note"
	if digest {
		key = "digest"
	}
	p := s.page(r, i18n.T(ctx, key+".off_heading"))
	p.NoIndex = true
	s.render(w, r, http.StatusOK, views.UnsubPage(p, key, u.Username, r.URL.Path, !on))
}

// setNoticeMail 是账号设置里的"提醒邮件"一节。站长打开了哪几种，表单里就有哪几项；没有的不动。
func (s *Server) setNoticeMail(w http.ResponseWriter, r *http.Request) {
	if !s.parseForm(w, r) {
		return
	}
	ctx := r.Context()
	id := currentUser(ctx).ID
	var err error
	if r.PostForm.Has("notice_mail") {
		err = s.svc.SetNoticeMail(ctx, id, r.PostFormValue("notice_mail") == "1")
	}
	if err == nil && r.PostForm.Has("digest_mail") {
		err = s.svc.SetDigestMail(ctx, id, r.PostFormValue("digest_mail") == "1")
	}
	if err != nil {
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
	on, limit, days := r.PostFormValue("on") == "1", atoi(r.PostFormValue("limit"), 0), 0
	if r.PostFormValue("digest") == "1" {
		days = atoi(r.PostFormValue("days"), forum.DigestDaysDefault)
	}
	was, err := s.svc.MailNotes(ctx)
	if err == nil {
		err = s.svc.SetMailNotes(ctx, u, on, limit)
	}
	if err == nil {
		err = s.svc.SetDigest(ctx, u, days)
	}
	var fe forum.FormError
	switch {
	case errors.As(err, &fe):
		s.renderMailAdmin(w, r, http.StatusUnprocessableEntity, func(d *views.MailData) {
			d.Notes.On, d.Notes.Limit, d.Notes.Text, d.NotesErr = on, limit, r.PostFormValue("limit"), fe["limit"]
			d.Notes.Digest = days
		})
		return
	case err != nil:
		s.serverError(w, r, err)
		return
	}
	s.log.Info("管理员改了提醒邮件", "user", u.Username, "on", on, "limit", limit, "digest_days", days)
	if was.On != on { // 拨的是最上面图里的开关，回到图那里
		redirect(w, r, "/admin/mail?done=saved#mail-top")
		return
	}
	redirect(w, r, "/admin/mail?done=notes#notes")
}
