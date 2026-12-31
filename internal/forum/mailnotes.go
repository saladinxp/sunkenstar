package forum

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/conversation"
	"sunkenstar/internal/ent/mailnote"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/user"
)

// ---- 提醒邮件 ----
//
// 有人回他、@ 他、给他发私信，他一直没来看，就发一封邮件叫他回来。站长在后台打开才有（默认关着：免费的邮箱
// 一天只能发几百封），每个人都能自己关，信里也有退订。
//
// 怎样不烦人：
//   - 事情过了 noteDelay 还没读、人也一直没来，才发；攒着的写在一封里；
//   - 发过一封以后，他回来过，至少隔 noteGap 才发下一封；一直没回来，隔 noteFar；
//   - 说过的事不再说；noteWindow 以前的事不提（刚打开这个功能时，不会把陈年的通知翻出来）。
//
// 发信的活在网页层（internal/web/mailnotes.go），这里只管该给谁发、发什么。

const (
	noteDelay  = 15 * time.Minute
	noteAway   = 20 * time.Minute // 这么久没打开过页面才算不在（登录设备的"上次使用"最多十分钟记一次）
	noteGap    = 3 * time.Hour
	noteRetry  = 12 * time.Hour // 上一封没发出去，隔这么久再试
	noteFar    = 72 * time.Hour
	noteWindow = 72 * time.Hour

	noteItems = 8 // 一封信里最多列几条

	noteOnKey     = "mail_notes.on"     // 什么时候打开的，空的是关着
	noteLimitKey  = "mail_notes.limit"  // 一天最多几封
	noteUsedKey   = "mail_notes.used"   // 哪天发了几封："2026-12-22 17"，按站点的时区算
	noteSecretKey = "mail_notes.secret" // 算退订链接用的，第一次用到时生成

	// MailNoteLimitDefault 是没改过时一天最多发几封提醒邮件，MailNoteLimitMax 是后台最多能填多少。
	MailNoteLimitDefault = 200
	MailNoteLimitMax     = 100000
)

// ErrMailNoteLimit 表示今天的提醒邮件发完了。
var ErrMailNoteLimit = errors.New("forum: daily reminder mail limit reached")

// noteKinds 是值得发邮件的通知：有人找他，他在等的结果，或者他自己定的提醒。加精、打赏、竞猜这些等他来了再看。
var noteKinds = []notification.Kind{
	notification.KindReply, notification.KindThreadReply, notification.KindMention,
	notification.KindComment, notification.KindCommentReply, notification.KindCommentMention,
	notification.KindWatch, notification.KindAccepted, notification.KindApproved, notification.KindRemind,
}

// MailNoteSettings 是后台的提醒邮件设置，和今天发了几封。
type MailNoteSettings struct {
	On          bool
	Since       time.Time // 什么时候打开的
	Used, Limit int
}

// MailNotes 返回提醒邮件的设置。
func (s *Service) MailNotes(ctx context.Context) (MailNoteSettings, error) {
	var out MailNoteSettings
	on, err := s.setting(ctx, noteOnKey)
	if err != nil {
		return out, err
	}
	used, err := s.setting(ctx, noteUsedKey)
	if err != nil {
		return out, err
	}
	limit, err := s.setting(ctx, noteLimitKey)
	if err != nil {
		return out, err
	}
	out.Since, err = time.Parse(time.RFC3339, on)
	out.On = err == nil
	out.Used, out.Limit = dayUsed(used, s.day(s.Now())), noteLimit(limit)
	return out, nil
}

func noteLimit(v string) int {
	if n, err := strconv.Atoi(v); err == nil && n > 0 {
		return n
	}
	return MailNoteLimitDefault
}

// SetMailNotes 打开、关掉提醒邮件，改一天最多发几封。只有管理员能改。
func (s *Service) SetMailNotes(ctx context.Context, actor *ent.User, on bool, limit int) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	if limit < 1 || limit > MailNoteLimitMax {
		return FormError{"limit": "err.note_limit"}
	}
	now, err := s.MailNotes(ctx)
	if err != nil {
		return err
	}
	value := ""
	if on {
		since := now.Since // 本来就开着的，只改数量
		if !now.On {
			since = s.Now()
		}
		value = since.UTC().Format(time.RFC3339)
	}
	var ch []SetChange
	if now.On != on {
		ch = append(ch, OnOff("mail_notes.on", now.On, on))
	}
	if now.Limit != limit {
		ch = append(ch, SetChange{Key: "mail_notes.limit", Old: strconv.Itoa(now.Limit), New: strconv.Itoa(limit)})
	}
	return s.saveSettings(ctx, actor, "mail", ch, noteOnKey, value, noteLimitKey, strconv.Itoa(limit))
}

// SetNoticeMail 改一个人要不要提醒邮件。
func (s *Service) SetNoticeMail(ctx context.Context, userID int, on bool) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.User.UpdateOneID(userID).SetNoticeMail(on).SetUpdatedAt(s.Now()).Exec(ctx)
	})
}

// canMail 看能不能给这个人发提醒和热帖邮件：邮箱不是还等着验证的、没有被封、邮箱不是导入时编的。他要不要收另外看。
func (s *Service) canMail(u *ent.User) bool {
	banned := u.BanKind != nil && *u.BanKind == user.BanKindBan && (u.BanUntil == nil || u.BanUntil.After(s.Now()))
	return !u.Bot && !IsDeleted(u) && !banned && (u.EmailVerified == nil || *u.EmailVerified) && !strings.HasSuffix(u.Email, ".invalid")
}

// DueMailNotes 返回现在可能要发提醒的人，顺序是打乱的：一天的数量不够分时，不会总是同样几个人先收到。
// 还要用 TakeMailNote 仔细看一遍才知道发不发。
func (s *Service) DueMailNotes(ctx context.Context) ([]int, error) {
	now := s.Now()
	lo, hi := now.Add(-noteWindow), now.Add(-noteDelay)
	unread := func(read, cleared string) predicate.Conversation {
		return predicate.Conversation(func(q *entsql.Selector) {
			last := q.C(conversation.FieldLastMessageID)
			q.Where(entsql.And(entsql.ColumnsGT(last, q.C(read)), entsql.ColumnsGT(last, q.C(cleared))))
		})
	}
	when := conversation.And(conversation.LastMessageAtGT(lo), conversation.LastMessageAtLTE(hi), someoneWrote())
	ids, err := s.db.User.Query().Where(
		user.NoticeMail(true), user.Bot(false), user.DeletedAtIsNil(),
		user.Or(user.EmailVerifiedIsNil(), user.EmailVerified(true)),
		user.Not(user.HasSessionsWith(session.LastSeenAtGT(now.Add(-noteAway)))),
		user.Not(user.HasMailNoteWith(mailnote.SentAtGT(now.Add(-noteGap)))),
		user.Or(
			user.HasNotificationsWith(notification.ReadAtIsNil(), notification.KindIn(noteKinds...),
				notification.CreatedAtGT(lo), notification.CreatedAtLTE(hi)),
			user.HasConversationsAWith(when, unread(conversation.FieldARead, conversation.FieldACleared)),
			user.HasConversationsBWith(when, unread(conversation.FieldBRead, conversation.FieldBCleared)),
		),
	).IDs(ctx)
	if err != nil {
		return nil, err
	}
	rand.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	return ids, nil
}

// MailNote 是要发给一个人的提醒。
type MailNote struct {
	User  *ent.User
	Items []*ent.Notification // 新的在前，最多 noteItems 条，带着触发的人、楼层和主题
	Chats []*ent.User         // 给他发了私信的人
	More  int                 // 还有几条没列出来
	until time.Time
}

// TakeMailNote 看现在该不该给他发，该发就记下来（算进今天的数量）并返回要写的事；不该发返回 nil。
// 发出去以后要调用 MailNoteSent，没发出去调用 MailNoteFailed。今天的发完了返回 ErrMailNoteLimit。
func (s *Service) TakeMailNote(ctx context.Context, userID int) (*MailNote, error) {
	set, err := s.MailNotes(ctx)
	if err != nil || !set.On {
		return nil, err
	}
	u, err := s.db.User.Query().Where(user.ID(userID)).WithMailNote().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil || !u.NoticeMail || !s.canMail(u) {
		return nil, err
	}
	now := s.Now()
	var seen time.Time // 上次来是什么时候，登录设备都退出了的不知道
	last, err := s.db.Session.Query().Where(session.UserID(userID), session.LastSeenAtNotNil()).
		Order(session.ByLastSeenAt(entsql.OrderDesc())).First(ctx)
	switch {
	case err == nil:
		seen = *last.LastSeenAt
	case !ent.IsNotFound(err):
		return nil, err
	}
	if now.Sub(seen) < noteAway {
		return nil, nil
	}
	lo, hi := now.Add(-noteWindow), now.Add(-noteDelay)
	for _, t := range []time.Time{set.Since, seen} { // 他来过以后的才说：来的时候铃铛上都看得到
		if t.After(lo) {
			lo = t
		}
	}
	if n := u.Edges.MailNote; n != nil {
		gap := noteFar
		switch {
		case seen.After(n.SentAt):
			gap = noteGap
		case n.Failed:
			gap = noteRetry
		}
		if now.Sub(n.SentAt) < gap {
			return nil, nil
		}
		if n.ToldUntil != nil && n.ToldUntil.After(lo) {
			lo = *n.ToldUntil
		}
	}
	out := &MailNote{User: u, until: hi}
	hidden, err := s.hiddenFrom(ctx, userID)
	if err != nil {
		return nil, err
	}
	q := s.db.Notification.Query().Where(notification.UserID(userID), visible(hidden), notification.ReadAtIsNil(),
		notification.KindIn(noteKinds...), notification.CreatedAtGT(lo), notification.CreatedAtLTE(hi))
	total, err := q.Clone().Count(ctx)
	if err != nil {
		return nil, err
	}
	if out.Items, err = q.WithActor().WithPost(func(q *ent.PostQuery) { q.WithThread() }).WithComment().
		Order(notification.ByCreatedAt(entsql.OrderDesc()), notification.ByID(entsql.OrderDesc())).
		Limit(noteItems).All(ctx); err != nil {
		return nil, err
	}
	out.More = total - len(out.Items)
	cs, err := s.db.Conversation.Query().Where(mine(userID), unreadBy(userID), conversation.LastMessageAtGT(lo), conversation.LastMessageAtLTE(hi), someoneWrote()).
		WithPeerA().WithPeerB().
		Order(conversation.ByLastMessageAt(entsql.OrderDesc()), conversation.ByID(entsql.OrderDesc())).All(ctx)
	if err != nil {
		return nil, err
	}
	for i, c := range cs {
		if i == noteItems {
			out.More += len(cs) - i
			break
		}
		peer := c.Edges.PeerA
		if c.UserA == userID {
			peer = c.Edges.PeerB
		}
		out.Chats = append(out.Chats, peer)
	}
	if len(out.Items) == 0 && len(out.Chats) == 0 {
		return nil, nil
	}
	if err := s.claimMailNote(ctx, userID, set.Limit); err != nil {
		return nil, err
	}
	return out, nil
}

// claimMailNote 在发信以前记下来：万一发到一半程序停了，重启以后不会马上又发一封。
func (s *Service) claimMailNote(ctx context.Context, userID, limit int) error {
	return s.claimMail(ctx, limit, func(tx *ent.Tx) error {
		k, err := tx.MailNote.Update().Where(mailnote.UserID(userID)).SetSentAt(s.Now()).Save(ctx)
		if err != nil || k > 0 {
			return err
		}
		return tx.MailNote.Create().SetUserID(userID).SetSentAt(s.Now()).Exec(ctx)
	})
}

// claimMail 给今天发的数量加一，在同一个事务里做 mark。已经有 limit 封了返回 ErrMailNoteLimit。提醒和热帖邮件一起算。
func (s *Service) claimMail(ctx context.Context, limit int, mark func(tx *ent.Tx) error) error {
	day := s.day(s.Now())
	if err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockSettings(ctx, tx, noteUsedKey); err != nil {
			return err
		}
		used, err := tx.Setting.Query().Where(setting.Key(noteUsedKey)).All(ctx)
		if err != nil {
			return err
		}
		n := 0
		if len(used) > 0 {
			n = dayUsed(used[0].Value, day)
		}
		if n >= limit {
			return ErrMailNoteLimit
		}
		if err := s.putSetting(ctx, tx, noteUsedKey, day+" "+strconv.Itoa(n+1)); err != nil {
			return err
		}
		return mark(tx)
	}); err != nil {
		return err
	}
	s.forgetSetting(noteUsedKey)
	return nil
}

// MailNoteSent 记下信发出去了：里面说过的事不再说。
func (s *Service) MailNoteSent(ctx context.Context, n *MailNote) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.MailNote.Update().Where(mailnote.UserID(n.User.ID)).SetToldUntil(n.until).SetFailed(false).Exec(ctx)
	})
}

// MailNoteFailed 记下信没发出去，过半天再试。
func (s *Service) MailNoteFailed(ctx context.Context, n *MailNote) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		return tx.MailNote.Update().Where(mailnote.UserID(n.User.ID)).SetFailed(true).Exec(ctx)
	})
}

// ---- 退订链接 ----

// 退订链接能退的两种信。
const (
	UnsubNote   = "unsub"  // 提醒邮件
	UnsubDigest = "digest" // 热帖邮件
)

const digestMark = "d" // 热帖邮件的退订链接在用户 ID 前面多这个字母

// UnsubToken 是退订链接里的那一段："用户 ID.签名"。签名里带着邮箱：换了邮箱以后，发到旧邮箱的链接就不能用了。
// 不过期，同一个人同一种信里的都一样。
func (s *Service) UnsubToken(ctx context.Context, u *ent.User, kind string) (string, error) {
	mac, err := s.unsubMAC(ctx, u, kind)
	head := strconv.Itoa(u.ID) + "." + mac
	if kind == UnsubDigest {
		head = digestMark + head
	}
	return head, err
}

// UserByUnsub 找到退订链接是谁的、退哪一种，链接不对返回 ErrNotFound。
func (s *Service) UserByUnsub(ctx context.Context, token string) (*ent.User, string, error) {
	kind := UnsubNote
	if rest, ok := strings.CutPrefix(token, digestMark); ok {
		kind, token = UnsubDigest, rest
	}
	head, mac, _ := strings.Cut(token, ".")
	id, err := strconv.Atoi(head)
	if err != nil || strconv.Itoa(id) != head {
		return nil, "", ErrNotFound
	}
	u, err := s.db.User.Get(ctx, id)
	if ent.IsNotFound(err) || err == nil && IsDeleted(u) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	want, err := s.unsubMAC(ctx, u, kind)
	if err != nil {
		return nil, "", err
	}
	if !hmac.Equal([]byte(mac), []byte(want)) {
		return nil, "", ErrNotFound
	}
	return u, kind, nil
}

func (s *Service) unsubMAC(ctx context.Context, u *ent.User, kind string) (string, error) {
	key, err := s.setting(ctx, noteSecretKey)
	if err != nil {
		return "", err
	}
	if key == "" {
		if err := s.tx(ctx, func(tx *ent.Tx) error {
			if err := s.lockSettings(ctx, tx, noteSecretKey); err != nil {
				return err
			}
			rows, err := tx.Setting.Query().Where(setting.Key(noteSecretKey)).All(ctx)
			if err != nil {
				return err
			}
			if len(rows) > 0 && rows[0].Value != "" {
				key = rows[0].Value // 刚好别处生成好了
				return nil
			}
			if key, err = auth.NewToken(); err != nil {
				return err
			}
			return s.putSetting(ctx, tx, noteSecretKey, key)
		}); err != nil {
			return "", err
		}
		s.forgetSetting(noteSecretKey)
	}
	h := hmac.New(sha256.New, []byte(key))
	fmt.Fprintf(h, "%s\n%d\n%s", kind, u.ID, strings.ToLower(u.Email))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:16]), nil
}
