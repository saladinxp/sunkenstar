package forum

import (
	"context"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
)

// 精华帖：版主（全站的或者这个版块的）把好帖子加入精华。列表里标"精华"，版块页和首页多一个"精华"标签，
// 按加精的时间从新到旧排。楼主收到通知；主题第一次被别人加精时楼主得 CoinFeatured 星砂和"妙笔"勋章。
// 取消精华不收回星砂和勋章（勋章发了就不收回），再加精也不再发，所以来回加精刷不出星砂。
// 自己加精自己的主题不发星砂、勋章，也不通知（版主不能给自己发奖励）。

// CoinFeatured 是主题第一次被别人加精时给楼主的星砂。
const CoinFeatured = 30

// SetFeatured 加入精华（on 为 true）或取消精华。传的是想要的状态，重复提交什么都不做。
// 删掉的主题不能加精，但能取消。加精、取消都不算内容更新，updated_at 不变；都记进管理日志。
func (s *Service) SetFeatured(ctx context.Context, actor *ent.User, threadID int, on bool) (*ent.Thread, error) {
	if !IsModerator(actor) {
		return nil, ErrForbidden
	}
	var t *ent.Thread
	err := s.tx(ctx, func(tx *ent.Tx) error {
		var err error
		if t, err = s.threadTx(ctx, tx, threadID, actor); err != nil {
			return err
		}
		if !CanModerateThread(actor, t) {
			return ErrForbidden
		}
		if (t.FeaturedAt != nil) == on {
			return nil
		}
		if !on {
			if t, err = tx.Thread.UpdateOneID(t.ID).ClearFeaturedAt().ClearFeaturedBy().SetUpdatedAt(t.UpdatedAt).Save(ctx); err != nil {
				return err
			}
			return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionThreadUnfeature, thread: t, targetUser: t.AuthorID})
		}
		if t.DeletedAt != nil {
			return ErrNotFound
		}
		now := s.Now()
		if t, err = tx.Thread.UpdateOneID(t.ID).SetFeaturedAt(now).SetFeaturedBy(actor.ID).SetUpdatedAt(t.UpdatedAt).Save(ctx); err != nil {
			return err
		}
		if err := s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionThreadFeature, thread: t, targetUser: t.AuthorID}); err != nil {
			return err
		}
		s.tell(tx, HookFeatured, Event{ThreadID: t.ID, Floor: 1, ActorID: actor.ID})
		if actor.ID == t.AuthorID {
			return nil
		}
		return s.featuredReward(ctx, tx, actor, t)
	})
	return t, err
}

// featuredReward 在加精的事务里通知楼主（通知挂在 1 楼上），主题第一次被加精时再发星砂和勋章。
// "第一次"看星砂流水里有没有这个 1 楼的 featured 记录，不用另外记。匿名主题不发勋章：
// 勋章墙上写着哪天拿到的，和精华列表里的加精时间一对就知道楼主是谁。星砂照发（流水只有自己看得到）。
func (s *Service) featuredReward(ctx context.Context, tx *ent.Tx, actor *ent.User, t *ent.Thread) error {
	op, err := firstPostID(ctx, tx, t.ID)
	if err != nil || op == 0 {
		return err
	}
	if err := s.lockUser(ctx, tx, t.AuthorID); err != nil {
		return err
	}
	if gone, err := deletedUsers(ctx, tx, t.AuthorID); err != nil || gone[t.AuthorID] {
		return err // 楼主注销了：帖子照样能加精，奖励和通知就不发了
	}
	now := s.Now()
	paid, err := tx.CoinLog.Query().
		Where(coinlog.UserID(t.AuthorID), coinlog.ReasonEQ(coinlog.ReasonFeatured), coinlog.PostID(op)).
		Exist(ctx)
	if err != nil {
		return err
	}
	if !paid {
		if _, err := s.changeCoins(ctx, tx, t.AuthorID, s.Points().CoinFeatured, coinlog.ReasonFeatured, coinEntry{postID: op, otherID: actor.ID}, now); err != nil {
			return err
		}
		if !t.Anonymous {
			if err := s.award(ctx, tx, t.AuthorID, BadgeFeatured, op, now); err != nil {
				return err
			}
		}
	}
	err = tx.Notification.Create().
		SetUserID(t.AuthorID).SetActorID(actor.ID).SetPostID(op).
		SetKind(notification.KindFeatured).SetCreatedAt(now).
		OnConflictColumns(notification.FieldUserID, notification.FieldPostID).
		Update(func(u *ent.NotificationUpsert) {
			u.UpdateActorID().UpdateKind().UpdateCreatedAt().ClearCommentID().ClearReadAt()
		}).
		Exec(ctx)
	if err != nil {
		return err
	}
	s.emit(tx, Event{Kind: EventNotify, ActorID: actor.ID, Users: []int{t.AuthorID}})
	return nil
}
