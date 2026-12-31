package forum

import (
	"context"
	"errors"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/appnote"
	"sunkenstar/internal/ent/conversation"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/pushsub"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/webpush"
)

// ---- 推送 ----
//
// 用户在自己的手机、电脑上开了推送，有新通知、新私信时推一条到那台设备上，网页关着也收得到。
// 每台设备单独开，跟着那次登录走（push_subs 指着会话）：退出登录就不再推。
// 什么时候推、写什么在网页层（internal/web/push.go），这里管哪些设备开着、有什么新的可说。

const (
	pushKeyKey = "push.key" // 本站的私钥，第一次用到时生成
	pushOffKey = "push.off" // 站长关掉了推送就是 "1"

	// MaxPushSubs 是一个人最多几台设备开着推送，再开就把最早的挤掉。
	MaxPushSubs = 10

	pushItems = 3 // 有好几件新的时，列出最近的几件
)

// PushOn 说明站长有没有关掉推送，默认开着：不用设置什么，也不花钱。
func (s *Service) PushOn(ctx context.Context) (bool, error) {
	v, err := s.setting(ctx, pushOffKey)
	return v != "1", err
}

// SetPushOn 开、关推送，只有管理员能改。关掉时，各人开着的设备还留着，再打开就接着推。
func (s *Service) SetPushOn(ctx context.Context, actor *ent.User, on bool) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	v := "1"
	if on {
		v = ""
	}
	was, err := s.PushOn(ctx)
	if err != nil {
		return err
	}
	var ch []SetChange
	if was != on {
		ch = []SetChange{OnOff("push.on", was, on)}
	}
	return s.saveSettings(ctx, actor, "mail", ch, pushOffKey, v)
}

// PushKeys 是本站推送用的密钥。换了的话大家都要重新开，所以只在第一次生成。
func (s *Service) PushKeys(ctx context.Context) (*webpush.Keys, error) {
	key, err := s.setting(ctx, pushKeyKey)
	if err != nil {
		return nil, err
	}
	if key != "" {
		return webpush.ParseKeys(key)
	}
	if err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockSettings(ctx, tx, pushKeyKey); err != nil {
			return err
		}
		rows, err := tx.Setting.Query().Where(setting.Key(pushKeyKey)).All(ctx)
		if err != nil {
			return err
		}
		if len(rows) > 0 && rows[0].Value != "" {
			key = rows[0].Value // 刚好别处生成好了
			return nil
		}
		k, err := webpush.NewKeys()
		if err != nil {
			return err
		}
		if key, err = k.Secret(); err != nil {
			return err
		}
		return s.putSetting(ctx, tx, pushKeyKey, key)
	}); err != nil {
		return nil, err
	}
	s.forgetSetting(pushKeyKey)
	return webpush.ParseKeys(key)
}

// AddPush 记下一台开了推送的设备。同一个地址已经有了就改成这个人、这次登录的（同一台电脑换了人登录）。
func (s *Service) AddPush(ctx context.Context, sess *ent.Session, sub webpush.Sub, lang string) error {
	if sess == nil {
		return ErrLogin
	}
	if err := sub.Check(); err != nil {
		return err
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockRows(ctx, tx, user.Table, forNoKeyUpdate, sess.UserID); err != nil {
			return err
		}
		if ok, err := tx.Session.Query().Where(session.ID(sess.ID)).Exist(ctx); err != nil || !ok {
			return errors.Join(err, notIf(ok))
		}
		n, err := tx.PushSub.Update().Where(pushsub.Endpoint(sub.Endpoint)).
			SetUserID(sess.UserID).SetSessionID(sess.ID).SetKey(sub.Key).SetAuth(sub.Auth).SetLang(lang).Save(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			if err := tx.PushSub.Create().SetUserID(sess.UserID).SetSessionID(sess.ID).
				SetEndpoint(sub.Endpoint).SetKey(sub.Key).SetAuth(sub.Auth).SetLang(lang).SetCreatedAt(s.Now()).Exec(ctx); err != nil {
				return err
			}
		}
		ids, err := tx.PushSub.Query().Where(pushsub.UserID(sess.UserID)).Order(pushsub.ByID(entsql.OrderDesc())).IDs(ctx)
		if err != nil || len(ids) <= MaxPushSubs {
			return err
		}
		_, err = tx.PushSub.Delete().Where(pushsub.IDIn(ids[MaxPushSubs:]...)).Exec(ctx)
		return err
	})
}

// notIf 是 ok 为 false 时的 ErrLogin：刚好在别处把这台设备退出了。
func notIf(ok bool) error {
	if ok {
		return nil
	}
	return ErrLogin
}

// RemovePush 关掉这个人的一台设备。
func (s *Service) RemovePush(ctx context.Context, userID int, endpoint string) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		_, err := tx.PushSub.Delete().Where(pushsub.UserID(userID), pushsub.Endpoint(endpoint)).Exec(ctx)
		return err
	})
}

// DropPush 去掉已经没用的设备（那边关掉了、清了数据）。
func (s *Service) DropPush(ctx context.Context, id int) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		_, err := tx.PushSub.Delete().Where(pushsub.ID(id)).Exec(ctx)
		return err
	})
}

// HasPush 说明这个地址是不是这个人开着的，返回那一行；没有返回 nil。
func (s *Service) HasPush(ctx context.Context, userID int, endpoint string) (*ent.PushSub, error) {
	p, err := s.db.PushSub.Query().Where(pushsub.UserID(userID), pushsub.Endpoint(endpoint)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return p, err
}

// CountPush 是这个人（0 是全站）有几台设备开着。
func (s *Service) CountPush(ctx context.Context, userID int) (int, error) {
	q := s.db.PushSub.Query()
	if userID != 0 {
		q.Where(pushsub.UserID(userID))
	}
	return q.Count(ctx)
}

// PushSubs 返回这些人开着的设备，按人分好。登录过期了的不算。
func (s *Service) PushSubs(ctx context.Context, users []int) (map[int][]*ent.PushSub, error) {
	out := map[int][]*ent.PushSub{}
	if len(users) == 0 {
		return out, nil
	}
	ps, err := s.db.PushSub.Query().Where(pushsub.UserIDIn(users...), pushsub.HasSessionWith(session.ExpiresAtGT(s.Now()))).
		Order(pushsub.ByID()).All(ctx)
	for _, p := range ps {
		out[p.UserID] = append(out[p.UserID], p)
	}
	return out, err
}

// PushNews 是要推给一个人的新事。
type PushNews struct {
	Items  []*ent.Notification // 新的在前，最多 pushItems 条，带着触发的人、楼层和主题
	Chats  []*ent.User         // 新发来私信的人，最多 pushItems 个
	Apps   []*ent.AppNote      // 应用发来的，新的在前，最多 pushItems 条，带着是哪个应用
	Total  int                 // 一共几件新的
	Unread int                 // 铃铛和信封上一共有多少没看的
	Mark   PushMark            // 推到哪了，下次从这以后算
}

// PushMark 记着上次推到了哪条通知、哪个时间的私信，免得接着又来一条时把刚推过的再说一遍。
// 通知要记两样：新写的看编号（事务有先后，时间早一点的可能后到）；一层楼对一个人只有一条，楼中楼接着说、打赏、开奖是改写原来那条，
// 编号不变，只有时间是新的，所以时间也要看。
type PushMark struct {
	Note int
	At   time.Time
	Chat time.Time
	App  int
}

// PushNews 看 userID 从 since 起、last 以后有什么还没看的，没有返回 nil。封禁、注销了的人没有。
func (s *Service) PushNews(ctx context.Context, userID int, since time.Time, last PushMark) (*PushNews, error) {
	u, err := s.db.User.Get(ctx, userID)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	banned := u.BanKind != nil && *u.BanKind == user.BanKindBan && (u.BanUntil == nil || u.BanUntil.After(s.Now()))
	if banned || IsDeleted(u) {
		return nil, nil
	}
	hidden, err := s.hiddenFrom(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := &PushNews{Mark: last}
	q := s.db.Notification.Query().Where(notification.UserID(userID), visible(hidden), notification.ReadAtIsNil(), notification.CreatedAtGTE(since),
		notification.Or(notification.IDGT(last.Note), notification.CreatedAtGT(last.At)))
	if out.Total, err = q.Clone().Count(ctx); err != nil {
		return nil, err
	}
	if out.Total > 0 {
		if out.Items, err = q.WithActor().WithPost(func(q *ent.PostQuery) { q.WithThread() }).WithComment().
			Order(notification.ByCreatedAt(entsql.OrderDesc()), notification.ByID(entsql.OrderDesc())).Limit(pushItems).All(ctx); err != nil {
			return nil, err
		}
		for _, x := range out.Items {
			if out.Mark.Note = max(out.Mark.Note, x.ID); x.CreatedAt.After(out.Mark.At) {
				out.Mark.At = x.CreatedAt
			}
		}
	}
	cs, err := s.db.Conversation.Query().Where(mine(userID), unreadBy(userID), conversation.LastMessageAtGTE(since), conversation.LastMessageAtGT(last.Chat)).
		WithPeerA().WithPeerB().Order(conversation.ByLastMessageAt(entsql.OrderDesc()), conversation.ByID(entsql.OrderDesc())).Limit(20).All(ctx)
	if err != nil {
		return nil, err
	}
	out.Total += len(cs)
	if len(cs) > 0 {
		out.Mark.Chat = cs[0].LastMessageAt
	}
	for _, c := range cs[:min(len(cs), pushItems)] {
		peer := c.Edges.PeerA
		if c.UserA == userID {
			peer = c.Edges.PeerB
		}
		out.Chats = append(out.Chats, peer)
	}
	apps := s.db.AppNote.Query().Where(appnote.UserID(userID), appnote.ReadAtIsNil(), appnote.CreatedAtGTE(since), appnote.IDGT(last.App))
	n, err := apps.Clone().Count(ctx)
	if err != nil {
		return nil, err
	}
	if n > 0 {
		out.Total += n
		if out.Apps, err = apps.WithApp().Order(appnote.ByID(entsql.OrderDesc())).Limit(pushItems).All(ctx); err != nil {
			return nil, err
		}
		out.Mark.App = out.Apps[0].ID
	}
	if out.Total == 0 {
		return nil, nil
	}
	if out.Unread, err = s.BellCount(ctx, userID); err != nil {
		return nil, err
	}
	dms, err := s.DMUnread(ctx, userID)
	out.Unread += dms
	return out, err
}

// PushSubOf 是那一行里的地址和密钥。
func PushSubOf(p *ent.PushSub) webpush.Sub {
	return webpush.Sub{Endpoint: strings.TrimSpace(p.Endpoint), Key: p.Key, Auth: p.Auth}
}
