package forum

import (
	"context"
	"slices"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/oldname"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/predicate"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/markdown"
)

// 通知：有人回复你的主题、回复你的楼层、在帖子里 @ 你，你关注的主题有了新回复、关注的人发了新主题；
// 楼中楼的通知见 comments.go，关注和屏蔽见 follows.go。
//
// 规则：
//   - 不给自己发通知；
//   - 一层楼对同一个人只发一条，几种情况同时满足时按"回复楼层 > @ 提及 > 回复主题、关注的主题、关注的人"留一种；
//   - 屏蔽了对方的人收不到（匿名帖除外，见 follows.go）；
//   - 一层楼最多通知 MaxMentions 个被 @ 的人；
//   - 看不到这个版块的人收不到（见 access.go）；版块后来改成他看不到的，已有的通知也不显示；
//   - 作者自己编辑楼层时新加的 @ 会补发通知，已经通知过的人不再发；版主改别人的帖子不发通知；
//   - 楼层或主题被删掉后通知不显示（也不算未读），恢复后又会出现。
//
// 通知不写变更日志（见 internal/db/changelog.go），标记已读这种高频的小改动直接写，不开事务。

const (
	MaxMentions          = 10
	NotificationsPerPage = 30
	// NotificationKeep 是已读通知保留多久，过期的由后台定时清理。
	NotificationKeep = 90 * 24 * time.Hour
)

// rank 是同一层楼对同一个人有几种通知时的优先级，大的留下。
// 楼层的通知和楼中楼的通知不会出现在同一个 recipients 里。
func rank(k notification.Kind) int {
	switch k {
	case notification.KindReply, notification.KindCommentReply:
		return 3
	case notification.KindMention, notification.KindCommentMention:
		return 2
	}
	return 1
}

// recipients 是一层楼要通知的人：用户 ID → 通知类型。
type recipients map[int]notification.Kind

func (r recipients) add(userID int, k notification.Kind) {
	if old, ok := r[userID]; !ok || rank(k) > rank(old) {
		r[userID] = k
	}
}

// rendered 是渲染好的正文和里面 @ 到的用户。
type rendered struct {
	html     string
	mentions []int // 用户 ID，按出现顺序，最多 MaxMentions 个
}

// render 渲染正文：先找出 @ 候选，去数据库查哪些是真的用户名，再渲染成 HTML。
// c 是要用的客户端：在事务里调用时传事务的客户端，SQLite 下不会和事务抢连接。
// rolls 是这层楼的骰子结果，按顺序填进 /roll 那几行。
func render(ctx context.Context, c *ent.Client, body string, rolls []markdown.Roll) (rendered, error) {
	return renderWith(ctx, c, body, func(src string, o markdown.Options) (string, []string, error) {
		o.Rolls = rolls
		return markdown.RenderWith(src, o)
	})
}

// renderWith 是 render 和 renderInline 共用的部分：查出 @ 候选里真实存在的用户和写到的表情，交给 fn 渲染。
func renderWith(ctx context.Context, c *ent.Client, body string, fn func(string, markdown.Options) (string, []string, error)) (rendered, error) {
	var names map[string]string
	ids := map[string]int{}
	if cands := markdown.Mentions(body); len(cands) > 0 {
		us, err := c.User.Query().
			Where(user.UsernameKeyIn(markdown.Prefixes(cands)...), user.DeletedAtIsNil()).
			Select(user.FieldID, user.FieldUsername, user.FieldUsernameKey).
			All(ctx)
		if err != nil {
			return rendered{}, err
		}
		names = make(map[string]string, len(us))
		for _, u := range us {
			names[u.UsernameKey] = u.Username
			ids[u.UsernameKey] = u.ID
		}
		// @ 的是改名以前的名字：也算他，字照写的，点了到他现在的主页
		olds, err := c.OldName.Query().Where(oldname.NameKeyIn(markdown.Prefixes(cands)...)).WithUser().All(ctx)
		if err != nil {
			return rendered{}, err
		}
		for _, o := range olds {
			if _, ok := names[o.NameKey]; !ok {
				names[o.NameKey] = o.Edges.User.Username
				ids[o.NameKey] = o.UserID
			}
		}
	}
	em, err := emojiFor(ctx, c, body)
	if err != nil {
		return rendered{}, err
	}
	html, found, err := fn(body, markdown.Options{Names: names, Emoji: em})
	if err != nil {
		return rendered{}, err
	}
	r := rendered{html: html}
	for _, name := range found {
		if len(r.mentions) == MaxMentions {
			break
		}
		if id, ok := ids[strings.ToLower(name)]; ok {
			r.mentions = append(r.mentions, id)
		}
	}
	return r, nil
}

// notify 在发帖、回帖、编辑的事务里写通知。已经有通知的人不会重复收到（唯一索引兜底）。
// t 是楼层所在的主题：看不到这个版块的人不发；匿名帖里屏蔽不起作用（见 follows.go），其他时候去掉屏蔽了 actorID 的人。
func (s *Service) notify(ctx context.Context, tx *ent.Tx, actorID, postID int, t *ent.Thread, now time.Time, to recipients) error {
	uids, err := s.notifyList(ctx, tx, actorID, t, to)
	if err != nil || len(uids) == 0 {
		return err
	}
	for part := range slices.Chunk(uids, notifyChunk) {
		bulk := make([]*ent.NotificationCreate, len(part))
		for i, id := range part {
			bulk[i] = tx.Notification.Create().
				SetUserID(id).SetActorID(actorID).SetPostID(postID).
				SetKind(to[id]).SetCreatedAt(now)
		}
		err := tx.Notification.CreateBulk(bulk...).
			OnConflictColumns(notification.FieldUserID, notification.FieldPostID).
			DoNothing().
			Exec(ctx)
		if err != nil {
			return err
		}
	}
	return nil
}

// notifyComment 在发评论的事务里写通知。和 notify 不同，已经有通知的人会更新成这一条：
// 一层楼对一个人只留一条，换成最新的触发人和评论，重新算未读。
func (s *Service) notifyComment(ctx context.Context, tx *ent.Tx, actorID, postID, commentID int, t *ent.Thread, now time.Time, to recipients) error {
	uids, err := s.notifyList(ctx, tx, actorID, t, to)
	if err != nil || len(uids) == 0 {
		return err
	}
	for part := range slices.Chunk(uids, notifyChunk) {
		bulk := make([]*ent.NotificationCreate, len(part))
		for i, id := range part {
			bulk[i] = tx.Notification.Create().
				SetUserID(id).SetActorID(actorID).SetPostID(postID).SetCommentID(commentID).
				SetKind(to[id]).SetCreatedAt(now)
		}
		err := tx.Notification.CreateBulk(bulk...).
			OnConflictColumns(notification.FieldUserID, notification.FieldPostID).
			Update(func(u *ent.NotificationUpsert) {
				u.UpdateActorID().UpdateCommentID().UpdateKind().UpdateCreatedAt().ClearReadAt()
			}).
			Exec(ctx)
		if err != nil {
			return err
		}
	}
	return nil
}

// notifyList 去掉自己、看不到这个版块的人、注销了的人和（不是匿名帖时）屏蔽了 actorID 的人，
// 返回排好序的名单，并排好提交后的铃铛推送。
func (s *Service) notifyList(ctx context.Context, tx *ent.Tx, actorID int, t *ent.Thread, to recipients) ([]int, error) {
	delete(to, actorID)
	if err := s.dropHidden(ctx, tx, t.BoardID, to); err != nil {
		return nil, err
	}
	if !t.Anonymous {
		if err := dropBlocked(ctx, tx, actorID, to); err != nil {
			return nil, err
		}
	}
	if err := s.dropDeleted(ctx, tx, to); err != nil {
		return nil, err
	}
	if len(to) == 0 {
		return nil, nil
	}
	uids := make([]int, 0, len(to))
	for id := range to {
		uids = append(uids, id)
	}
	slices.Sort(uids)
	s.emit(tx, Event{Kind: EventNotify, ActorID: actorID, Users: uids})
	return uids, nil
}

// visible 是"楼层和主题都没被删"、楼中楼的通知还要"评论没被删"的通知，不要 hidden 这些版块里的（收通知的人看不到）。
func visible(hidden []int) predicate.Notification {
	return notification.And(
		notification.HasPostWith(post.DeletedAtIsNil(), post.HasThreadWith(append(outside(hidden), thread.DeletedAtIsNil())...)),
		notification.Or(notification.CommentIDIsNil(), notification.HasCommentWith(comment.DeletedAtIsNil())),
	)
}

// Notifications 返回 userID 的通知，最新的在前。每条带着触发的人、楼层和主题。
// 第二个返回值表示后面还有没有。
func (s *Service) Notifications(ctx context.Context, userID, page int) ([]*ent.Notification, bool, error) {
	return s.notificationList(ctx, userID, page, false)
}

// UnreadNotifications 和 Notifications 一样，只是只要未读的（通知页的"未读"筛选）。
func (s *Service) UnreadNotifications(ctx context.Context, userID, page int) ([]*ent.Notification, bool, error) {
	return s.notificationList(ctx, userID, page, true)
}

func (s *Service) notificationList(ctx context.Context, userID, page int, unread bool) ([]*ent.Notification, bool, error) {
	return s.notificationPage(ctx, userID, (max(page, 1)-1)*NotificationsPerPage, NotificationsPerPage, unread)
}

// notificationPage 从第 from 条开始取 n 条，后面还有的话第二个值是 true。
func (s *Service) notificationPage(ctx context.Context, userID, from, n int, unread bool) ([]*ent.Notification, bool, error) {
	hidden, err := s.hiddenFrom(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	q := s.db.Notification.Query().Where(notification.UserID(userID), visible(hidden))
	if unread {
		q = q.Where(notification.ReadAtIsNil())
	}
	ns, err := q.
		WithActor().
		WithPost(func(q *ent.PostQuery) { q.WithThread() }).
		WithComment().
		Order(notification.ByCreatedAt(entsql.OrderDesc()), notification.ByID(entsql.OrderDesc())).
		Offset(from).
		Limit(n + 1).
		All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(ns) > n
	if more {
		ns = ns[:n]
	}
	return ns, more, nil
}

// UnreadCount 是 userID 有几条未读通知（页头铃铛上的数字）。
func (s *Service) UnreadCount(ctx context.Context, userID int) (int, error) {
	hidden, err := s.hiddenFrom(ctx, userID)
	if err != nil {
		return 0, err
	}
	return s.db.Notification.Query().
		Where(notification.UserID(userID), notification.ReadAtIsNil(), visible(hidden)).
		Count(ctx)
}

// MarkAllRead 把 userID 的通知全部标为已读，返回标了几条。
func (s *Service) MarkAllRead(ctx context.Context, userID int) (int, error) {
	return s.db.Notification.Update().
		Where(notification.UserID(userID), notification.ReadAtIsNil()).
		SetReadAt(s.Now()).
		Save(ctx)
}

// MarkPostsRead 把 userID 在这些楼层上的通知标为已读（打开帖子看到了就算读过），返回标了几条。
func (s *Service) MarkPostsRead(ctx context.Context, userID int, postIDs []int) (int, error) {
	if userID == 0 || len(postIDs) == 0 {
		return 0, nil
	}
	return s.db.Notification.Update().
		Where(notification.UserID(userID), notification.ReadAtIsNil(), notification.PostIDIn(postIDs...)).
		SetReadAt(s.Now()).
		Save(ctx)
}

// CleanupNotifications 删掉读过超过 NotificationKeep 的通知。
func (s *Service) CleanupNotifications(ctx context.Context) (int, error) {
	return s.db.Notification.Delete().
		Where(notification.ReadAtLT(s.Now().Add(-NotificationKeep))).
		Exec(ctx)
}
