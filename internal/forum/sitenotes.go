package forum

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/oldname"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/sitenote"
	"sunkenstar/internal/ent/sitenoteto"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/i18n"
)

// 发通知：站长写一条，发到一群人的铃铛里。只亮铃铛，不发邮件、不推到手机。
//
// 一个人一行（site_note_tos），看过没有各记各的。人多时一批一批地写，中间隔开，别人发帖不用等；
// 写到一半重启了，下次启动接着写（见 DeliverSiteNotes）。收回就是把没看的那些删掉。

const (
	MaxNoteTitle  = 40
	MaxNoteBody   = 200
	MaxNoteNames  = 50 // 指定几个人时最多几个
	SiteNotesPage = 10

	noteBatch      = 500                   // 一批发给几个人
	noteDays       = 30                    // "来过的"是看最近多少天
	noteRest       = 20 * time.Millisecond // 两批中间歇多久
	noteNewsShown  = 10                    // 通知页顶上没看过的最多列几条
	noteKindRename = "name"
	noteKindTest   = "test"
)

// NoteAudiences 是能发给谁：所有人、会员、版主和管理员、30 天内来过的、指定几个人。
var NoteAudiences = []string{"all", "vip", "mods", "recent", "some"}

// SiteNoteInput 是后台"发通知"的表单。
type SiteNoteInput struct {
	Audience, Names   string
	Title, Body, Link string
}

// tidyNote 去掉多余的空白，检查能不能发，返回发给的是哪几个人（只有 some 才有）。
func (s *Service) tidyNote(ctx context.Context, in *SiteNoteInput) ([]string, error) {
	in.Title = strings.Join(strings.Fields(in.Title), " ")
	in.Body = strings.Join(strings.Fields(in.Body), " ")
	in.Link = strings.TrimSpace(in.Link)
	if !slices.Contains(NoteAudiences, in.Audience) {
		return nil, ErrForbidden
	}
	fe := FormError{}
	if n := utf8.RuneCountInString(in.Title); n == 0 {
		fe["title"] = "err.note_title"
	} else if n > MaxNoteTitle {
		fe["title"] = "err.note_title_long"
	}
	if utf8.RuneCountInString(in.Body) > MaxNoteBody {
		fe["body"] = "err.note_body_long"
	}
	if !noteLink(in.Link) {
		fe["link"] = "err.note_link"
	}
	var names []string
	if in.Audience == "some" {
		us, bad, err := s.noteNames(ctx, in.Names)
		switch {
		case err != nil:
			return nil, err
		case bad != "":
			fe["names"] = i18n.With("err.note_who", bad)
		case len(us) == 0:
			fe["names"] = "err.note_names"
		case len(us) > MaxNoteNames:
			fe["names"] = "err.note_names_many"
		}
		names = us
	}
	if len(fe) > 0 {
		return nil, fe
	}
	return names, nil
}

// noteNames 认出填的名字（空格、逗号、顿号、换行隔开都行），返回现在的用户名。bad 是第一个找不到的。
func (s *Service) noteNames(ctx context.Context, text string) (names []string, bad string, err error) {
	for _, n := range strings.FieldsFunc(text, noteSep) {
		if len(names) > MaxNoteNames {
			break
		}
		u, err := s.UserByName(ctx, strings.TrimPrefix(n, "@"))
		if errors.Is(err, ErrNotFound) || err == nil && u.Bot {
			return nil, n, nil
		}
		if err != nil {
			return nil, "", err
		}
		if !slices.Contains(names, u.Username) {
			names = append(names, u.Username)
		}
	}
	return names, "", nil
}

// noteSep 是名字中间能用来隔开的。
func noteSep(r rune) bool {
	switch r {
	case ' ', '\t', '\r', '\n', ',', '，', '、', ';', '；', '\u3000':
		return true
	}
	return false
}

// noteLink 检查点了去哪：站内的根路径，或者完整的网址。
func noteLink(link string) bool {
	if link == "" {
		return true
	}
	if len(link) > 1000 || strings.ContainsFunc(link, func(r rune) bool { return r <= ' ' || r == 0x7f || r == '\\' }) {
		return false
	}
	if strings.HasPrefix(link, "/") {
		return !strings.HasPrefix(link, "//")
	}
	u, err := url.Parse(link)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil
}

// noteWho 是收得到的人：注销了的、机器人、正在封禁的（登录不了）不算。at 是发的时间。
func noteWho(audience string, names []string, at time.Time) []predicate.User {
	ps := []predicate.User{
		user.DeletedAtIsNil(), user.Bot(false),
		user.Or(user.BanKindIsNil(), user.BanKindNEQ(user.BanKindBan), user.BanUntilLTE(at)),
	}
	switch audience {
	case "vip":
		ps = append(ps, user.VipUntilGT(at))
	case "mods":
		ps = append(ps, user.Or(user.RoleIn(user.RoleModerator, user.RoleAdmin), user.ModBoardsNEQ("")))
	case "recent":
		since := at.AddDate(0, 0, -noteDays)
		ps = append(ps, user.HasSessionsWith(session.Or(session.LastSeenAtGT(since), session.CreatedAtGT(since))))
	case "some":
		keys := make([]string, len(names))
		for i, n := range names {
			keys[i] = strings.ToLower(n)
		}
		ps = append(ps, user.Or(user.UsernameKeyIn(keys...), user.HasOldNamesWith(oldname.NameKeyIn(keys...)))) // 刚好这会儿改名了的也算
	}
	return ps
}

// CountNote 数一数会发给几个人。名字填错了的按能认出来的算。
func (s *Service) CountNote(ctx context.Context, audience, names string) (int, error) {
	if !slices.Contains(NoteAudiences, audience) {
		return 0, ErrForbidden
	}
	var who []string
	if audience == "some" {
		for _, n := range strings.FieldsFunc(names, noteSep) {
			got, _, err := s.noteNames(ctx, n)
			if err != nil {
				return 0, err
			}
			if who = append(who, got...); len(who) > MaxNoteNames {
				break
			}
		}
	}
	return s.db.User.Query().Where(noteWho(audience, who, s.Now())...).Count(ctx)
}

// SendSiteNote 记下一条通知，还没发出去：接着要调用 DeliverSiteNotes。test 是先发给自己看看，不记日志，也不列在"发过的"里。
func (s *Service) SendSiteNote(ctx context.Context, actor *ent.User, in SiteNoteInput, test bool) (*ent.SiteNote, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	if test {
		in.Audience, in.Names = "some", actor.Username
	}
	names, err := s.tidyNote(ctx, &in)
	if err != nil {
		return nil, err
	}
	kind := ""
	if test {
		kind = noteKindTest
	}
	var n *ent.SiteNote
	err = s.tx(ctx, func(tx *ent.Tx) error {
		now := s.Now()
		// 按钮连点了两下：一分钟里一模一样的只发一次
		n, err = tx.SiteNote.Query().Where(
			sitenote.Kind(kind), sitenote.ActorID(actor.ID), sitenote.Title(in.Title), sitenote.Body(in.Body), sitenote.Link(in.Link),
			sitenote.Audience(in.Audience), sitenote.Names(strings.Join(names, "\n")), sitenote.RecalledAtIsNil(), sitenote.CreatedAtGT(now.Add(-time.Minute)),
		).First(ctx)
		if err == nil && !test {
			return nil
		}
		if err != nil && !ent.IsNotFound(err) {
			return err
		}
		n, err = tx.SiteNote.Create().SetActorID(actor.ID).SetKind(kind).SetTitle(in.Title).SetBody(in.Body).SetLink(in.Link).
			SetAudience(in.Audience).SetNames(strings.Join(names, "\n")).SetCreatedAt(now).Save(ctx)
		if err != nil || test {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionNoticeSend, subject: in.Title, detail: noteLogDetail(in.Audience, names)})
	})
	return n, err
}

// noteLogDetail 是日志里记的"发给谁"：代号，指定几个人时后面接着名字。
func noteLogDetail(audience string, names []string) string {
	if audience != "some" {
		return audience
	}
	return audience + " " + strings.Join(names, " ")
}

// DeliverSiteNotes 把还没发完的接着发。most 大于 0 时最多发这么多批，返回还有没有剩的。
// 两处一起发也不要紧：一批一批轮着来，不会发重。
func (s *Service) DeliverSiteNotes(ctx context.Context, most int) (more bool, err error) {
	for i := 0; ; i++ {
		id, err := s.db.SiteNote.Query().Where(sitenote.DoneAtIsNil(), sitenote.RecalledAtIsNil()).Order(ent.Asc(sitenote.FieldID)).FirstID(ctx)
		if ent.IsNotFound(err) {
			return false, nil
		}
		if err != nil || most > 0 && i == most {
			return true, err
		}
		if i > 0 { // 歇一下，别人要写数据库
			select {
			case <-ctx.Done():
				return true, ctx.Err()
			case <-time.After(noteRest):
			}
		}
		if err := s.deliverNote(ctx, id); err != nil {
			return true, err
		}
	}
}

// deliverNote 发一批。
func (s *Service) deliverNote(ctx context.Context, id int) error {
	s.noteMu.Lock()
	defer s.noteMu.Unlock()
	return s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockRows(ctx, tx, sitenote.Table, forNoKeyUpdate, id); err != nil {
			return err
		}
		n, err := tx.SiteNote.Get(ctx, id)
		if err != nil {
			return err
		}
		if n.DoneAt != nil || n.RecalledAt != nil {
			return nil
		}
		who := append(noteWho(n.Audience, strings.Split(n.Names, "\n"), n.CreatedAt), user.IDGT(n.Upto), user.CreatedAtLTE(n.CreatedAt))
		ids, err := tx.User.Query().Where(who...).Order(ent.Asc(user.FieldID)).Limit(noteBatch).IDs(ctx)
		if err != nil {
			return err
		}
		now := s.Now()
		up := tx.SiteNote.UpdateOneID(id).AddTotal(len(ids))
		if len(ids) < noteBatch {
			up.SetDoneAt(now)
		}
		if len(ids) > 0 {
			up.SetUpto(ids[len(ids)-1])
			bulk := make([]*ent.SiteNoteToCreate, len(ids))
			for i, uid := range ids {
				bulk[i] = tx.SiteNoteTo.Create().SetNoteID(id).SetUserID(uid).SetCreatedAt(now)
			}
			if err := tx.SiteNoteTo.CreateBulk(bulk...).Exec(ctx); err != nil {
				return err
			}
			s.emit(tx, Event{Kind: EventNotify, Users: ids})
		}
		return up.Exec(ctx)
	})
}

// RecallSiteNote 收回一条：没看的都看不到了，看过的留着。返回收回了几份。
func (s *Service) RecallSiteNote(ctx context.Context, actor *ent.User, id int) (int, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return 0, ErrForbidden
	}
	s.noteMu.Lock() // 等正在发的那一批发完
	defer s.noteMu.Unlock()
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockRows(ctx, tx, sitenote.Table, forNoKeyUpdate, id); err != nil {
			return err
		}
		n, err := tx.SiteNote.Query().Where(sitenote.ID(id), sitenote.Kind("")).Only(ctx)
		if ent.IsNotFound(err) || err == nil && n.RecalledAt != nil {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := tx.SiteNote.UpdateOneID(id).SetRecalledAt(s.Now()).Exec(ctx); err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionNoticeRecall, subject: n.Title})
	})
	if err != nil {
		return 0, err
	}
	return s.dropNotes(ctx, sitenoteto.NoteID(id), sitenoteto.ReadAtIsNil())
}

// dropNotes 一批一批地删，返回删了几份。
func (s *Service) dropNotes(ctx context.Context, where ...predicate.SiteNoteTo) (int, error) {
	total := 0
	for {
		n := 0
		err := s.tx(ctx, func(tx *ent.Tx) error {
			ids, err := tx.SiteNoteTo.Query().Where(where...).Limit(noteBatch).IDs(ctx)
			if err != nil || len(ids) == 0 {
				return err
			}
			// 查出来以后他正好看了的不删，数字要对得上
			n, err = tx.SiteNoteTo.Delete().Where(append([]predicate.SiteNoteTo{sitenoteto.IDIn(ids...)}, where...)...).Exec(ctx)
			return err
		})
		if total += n; err != nil || n == 0 {
			return total, err
		}
	}
}

// NoteFace 是最新来的一个人，预览里拿他摆样子；一个能收的都没有时是空的。
func (s *Service) NoteFace(ctx context.Context) (*ent.User, error) {
	u, err := s.db.User.Query().Where(noteWho("all", nil, s.Now())...).Order(ent.Desc(user.FieldID)).First(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return u, err
}

// SiteNotes 是"发过的"，新的在前，第二个值是后面还有没有。
func (s *Service) SiteNotes(ctx context.Context, page int) ([]*ent.SiteNote, bool, error) {
	ns, err := s.db.SiteNote.Query().Where(sitenote.Kind("")).Order(ent.Desc(sitenote.FieldCreatedAt, sitenote.FieldID)).
		Offset((max(page, 1) - 1) * SiteNotesPage).Limit(SiteNotesPage + 1).All(ctx)
	if err != nil {
		return nil, false, err
	}
	if len(ns) > SiteNotesPage {
		return ns[:SiteNotesPage], true, nil
	}
	return ns, false, nil
}

// NoteStats 是发过几条、一共发给了多少人次、看过的有多少。
type NoteStats struct{ Notes, Total, Seen int }

func (s *Service) NoteStats(ctx context.Context) (NoteStats, error) {
	var v []struct {
		N     int `json:"n"`
		Total int `json:"total"`
		Seen  int `json:"seen"`
	}
	sum := func(field, as string) ent.AggregateFunc {
		return func(sel *entsql.Selector) string { return "COALESCE(SUM(" + sel.C(field) + "), 0) AS " + as }
	}
	err := s.db.SiteNote.Query().Where(sitenote.Kind("")).
		Aggregate(ent.As(ent.Count(), "n"), sum(sitenote.FieldTotal, "total"), sum(sitenote.FieldSeen, "seen")).Scan(ctx, &v)
	if err != nil || len(v) == 0 {
		return NoteStats{}, err
	}
	return NoteStats{Notes: v[0].N, Total: v[0].Total, Seen: v[0].Seen}, nil
}

// ---- 收到的人 ----

// freshNotes 是 userID 没看过、也没收回的。
func freshNotes(userID int) []predicate.SiteNoteTo {
	return []predicate.SiteNoteTo{sitenoteto.UserID(userID), sitenoteto.ReadAtIsNil(), sitenoteto.HasNoteWith(sitenote.RecalledAtIsNil())}
}

// FreshSiteNotes 是站长发来的、还没看过的，新的在前。通知页第一页顶上列着，看过一次就按时间排到下面去。
func (s *Service) FreshSiteNotes(ctx context.Context, userID int) ([]*ent.SiteNoteTo, error) {
	return s.db.SiteNoteTo.Query().Where(freshNotes(userID)...).WithNote().Order(ent.Desc(sitenoteto.FieldID)).Limit(noteNewsShown).All(ctx)
}

// SeenSiteNotes 是看过的里面该排在通知页第 page 页的：ns 是这一页的别的通知，more 是后面还有没有。
func (s *Service) SeenSiteNotes(ctx context.Context, userID, page int, ns []*ent.Notification, more bool) ([]*ent.SiteNoteTo, error) {
	q := s.db.SiteNoteTo.Query().Where(sitenoteto.UserID(userID), sitenoteto.ReadAtNotNil())
	if more && len(ns) > 0 {
		q = q.Where(sitenoteto.CreatedAtGTE(ns[len(ns)-1].CreatedAt))
	}
	if page > 1 { // 从上一页最后一条的下面开始
		up, _, err := s.notificationPage(ctx, userID, (page-1)*NotificationsPerPage-1, 1, false)
		if err != nil || len(up) == 0 {
			return nil, err
		}
		q = q.Where(sitenoteto.CreatedAtLT(up[0].CreatedAt))
	}
	return q.WithNote().Order(ent.Desc(sitenoteto.FieldCreatedAt, sitenoteto.FieldID)).Limit(NotificationsPerPage).All(ctx)
}

// UnreadSiteNotes 是站长发来的、没看过的有几条，算进铃铛。
func (s *Service) UnreadSiteNotes(ctx context.Context, userID int) (int, error) {
	return s.db.SiteNoteTo.Query().Where(freshNotes(userID)...).Count(ctx)
}

// MarkSiteNotesRead 把站长发来的都标成看过了，"看过几人"跟着加。
func (s *Service) MarkSiteNotesRead(ctx context.Context, userID int) error {
	ids, err := s.db.SiteNoteTo.Query().Where(freshNotes(userID)...).Order(ent.Asc(sitenoteto.FieldNoteID)).Select(sitenoteto.FieldNoteID).Ints(ctx)
	if err != nil || len(ids) == 0 { // 每次打开通知页都会来，没有新的时不用开事务
		return err
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		for _, id := range ids {
			// 开着两个标签页时只算一次
			n, err := tx.SiteNoteTo.Update().Where(sitenoteto.NoteID(id), sitenoteto.UserID(userID), sitenoteto.ReadAtIsNil()).SetReadAt(s.Now()).Save(ctx)
			if err != nil {
				return err
			}
			if n > 0 {
				if err := tx.SiteNote.UpdateOneID(id).AddSeen(1).Exec(ctx); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// tellRenamed 告诉一个人站长替他改了用户名。
func (s *Service) tellRenamed(ctx context.Context, tx *ent.Tx, actorID, userID int, name, old string, now time.Time) error {
	n, err := tx.SiteNote.Create().SetActorID(actorID).SetKind(noteKindRename).SetTitle(name).SetBody(old).SetTotal(1).SetDoneAt(now).SetCreatedAt(now).Save(ctx)
	if err != nil {
		return err
	}
	if err := tx.SiteNoteTo.Create().SetNoteID(n.ID).SetUserID(userID).SetCreatedAt(now).Exec(ctx); err != nil {
		return err
	}
	s.emit(tx, Event{Kind: EventNotify, Users: []int{userID}})
	return nil
}

// IsRenameNote 表示这一条是"站长替你改了用户名"，标题是新名字，内容是老名字。
func IsRenameNote(n *ent.SiteNote) bool { return n.Kind == noteKindRename }

// CleanupSiteNotes 删掉发出去很久的，不管看没看过；"发过的"和看过几人留着。
func (s *Service) CleanupSiteNotes(ctx context.Context) (int, error) {
	old := s.Now().Add(-NotificationKeep)
	n, err := s.dropNotes(ctx, sitenoteto.CreatedAtLT(old))
	if err != nil {
		return n, err
	}
	return n, s.tx(ctx, func(tx *ent.Tx) error {
		_, err := tx.SiteNote.Delete().Where(sitenote.KindNEQ(""), sitenote.CreatedAtLT(old)).Exec(ctx)
		return err
	})
}
