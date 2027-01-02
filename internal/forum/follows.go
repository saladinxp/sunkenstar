package forum

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/block"
	"sunkenstar/internal/ent/follow"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/threadwatch"
)

// 关注主题、关注用户、屏蔽用户。
//
// 关注主题：有新回复时收到 watch 通知，挂在第一条没看的新回复上。一个主题同时只有一条没读的，
// 看过以后再有新回复才发下一条，热闹的帖子也不会刷屏。只有本人知道自己关注了什么。
//
// 关注用户：对方发新主题时收到 follow_thread 通知（匿名主题不发），首页"关注"里看得到对方的主题。
// 关注和粉丝的名单是公开的。
//
// 屏蔽用户：
//   - 收不到对方的私信（对方那边只写"现在没法给对方发私信"），自己也不能给对方发，要先取消屏蔽；
//   - 收不到对方引起的通知（回复、@、楼中楼、打赏、关注的主题和人发的新主题），屏蔽时已经有的也删掉；
//   - 首页和版块列表里看不到对方的主题，帖子里对方的楼层和楼中楼折起来，点开还能看；
//   - 互相取消关注，对方也不能再关注你；
//   - 不能屏蔽版主和管理员（处理事情的通知要收得到），最多屏蔽 MaxBlocks 个人；
//   - 匿名帖里都不起作用：不然从哪层楼被折起来、哪条回复没来通知，就能认出是谁。
//
// 只有本人知道自己屏蔽了谁。三张表都写变更日志，跟着备份和迁移走。

const (
	WatchesPerPage = 20
	FollowsPerPage = 40
	MaxBlocks      = 500
	// notifyChunk 是一条 INSERT 最多写几条通知：粉丝很多的人发帖时分几次写，不碰数据库的参数个数上限。
	notifyChunk = 500
)

var (
	ErrFollowSelf = errors.New("forum: cannot follow yourself")
	ErrBlockSelf  = errors.New("forum: cannot block yourself")
	ErrBlockStaff = errors.New("forum: cannot block moderators or admins")
	ErrBlockLimit = errors.New("forum: too many blocked users")
	ErrBlocked    = errors.New("forum: you blocked this user") // 自己屏蔽了对方，要先取消
	ErrBlockedBy  = errors.New("forum: this user blocked you") // 对方屏蔽了自己（页面上不明说）
)

// blockable 是屏蔽以后不再收的通知：对方主动引起的那些。抽楼、沉星、竞猜开奖这些照常收。
var blockable = []notification.Kind{
	notification.KindReply, notification.KindThreadReply, notification.KindMention,
	notification.KindComment, notification.KindCommentReply, notification.KindCommentMention,
	notification.KindTip, notification.KindWatch, notification.KindFollowThread,
}

// ---- 关注主题 ----

// SetWatch 关注（on 为 true）或取消关注一个主题。传的是想要的状态，重复提交不会来回翻。
// 删掉的主题不能关注，但能取消；只要登录就行，禁言中也能关注（只影响自己）。
func (s *Service) SetWatch(ctx context.Context, u *ent.User, threadID int, on bool) error {
	if u == nil {
		return ErrForbidden
	}
	t, err := s.db.Thread.Get(ctx, threadID)
	if ent.IsNotFound(err) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	mine := threadwatch.And(threadwatch.UserID(u.ID), threadwatch.ThreadID(threadID))
	if !on {
		return s.tx(ctx, func(tx *ent.Tx) error {
			_, err := tx.ThreadWatch.Delete().Where(mine).Exec(ctx)
			return err
		})
	}
	if err := s.seeThread(ctx, s.db, u, t); err != nil {
		return err
	}
	if t.DeletedAt != nil {
		return ErrNotFound
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		return ignoreConflict(tx.ThreadWatch.Create().SetUserID(u.ID).SetThreadID(threadID).SetCreatedAt(s.Now()).
			OnConflictColumns(threadwatch.FieldUserID, threadwatch.FieldThreadID).DoNothing().
			Exec(ctx))
	})
}

// Watching 表示 userID 关注了这个主题没有。游客（0）总是没有。
func (s *Service) Watching(ctx context.Context, userID, threadID int) (bool, error) {
	if userID == 0 {
		return false, nil
	}
	return s.db.ThreadWatch.Query().Where(threadwatch.UserID(userID), threadwatch.ThreadID(threadID)).Exist(ctx)
}

// watchedReply 按关注的主题真正最后一次有人发言的时间排，新的在前（见 byLastReply）。
func watchedReply(s *entsql.Selector) {
	s.OrderExpr(entsql.Expr("(SELECT COALESCE(t.replied_at, t.last_post_at) FROM threads t WHERE t.id = " + s.C(threadwatch.FieldThreadID) + ") DESC"))
}

// UserWatches 返回一个人关注的主题，最近有回复的在前，带版块、作者和最后回复的人。
// 关注以后被删掉的、自己看不到的版块里的主题不显示。第二个值表示后面还有没有。
func (s *Service) UserWatches(ctx context.Context, userID, page int) ([]*ent.ThreadWatch, bool, error) {
	page = max(page, 1)
	hidden, err := s.hiddenFrom(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	ws, err := s.db.ThreadWatch.Query().
		Where(threadwatch.UserID(userID), threadwatch.HasThreadWith(append(outside(hidden), thread.DeletedAtIsNil())...)).
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard().WithAuthor().WithLastPoster().WithView() }).
		Order(watchedReply, threadwatch.ByID(entsql.OrderDesc())).
		Offset((page - 1) * WatchesPerPage).
		Limit(WatchesPerPage + 1).
		All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(ws) > WatchesPerPage
	if more {
		ws = ws[:WatchesPerPage]
	}
	return ws, more, nil
}

// WatchCountOf 是一个人关注着的主题数（不算删掉的），个人主页标签上的数字。
func (s *Service) WatchCountOf(ctx context.Context, userID int) (int, error) {
	hidden, err := s.hiddenFrom(ctx, userID)
	if err != nil {
		return 0, err
	}
	return s.db.ThreadWatch.Query().
		Where(threadwatch.UserID(userID), threadwatch.HasThreadWith(append(outside(hidden), thread.DeletedAtIsNil())...)).
		Count(ctx)
}

// addWatchers 把关注这个主题、还没有一条没读的新回复通知的人加进回帖的通知名单。
// 已经在名单里的（楼主、被回复的、被 @ 的）留着原来那种，见 recipients.add。
func addWatchers(ctx context.Context, tx *ent.Tx, threadID int, to recipients) error {
	ids, err := tx.ThreadWatch.Query().Where(threadwatch.ThreadID(threadID)).
		Select(threadwatch.FieldUserID).Ints(ctx)
	if err != nil || len(ids) == 0 {
		return err
	}
	waiting := map[int]bool{}
	for part := range slices.Chunk(ids, notifyChunk) {
		has, err := tx.Notification.Query().
			Where(
				notification.UserIDIn(part...), notification.KindEQ(notification.KindWatch), notification.ReadAtIsNil(),
				notification.HasPostWith(post.ThreadID(threadID), post.DeletedAtIsNil()),
			).
			Select(notification.FieldUserID).Ints(ctx)
		if err != nil {
			return err
		}
		for _, id := range has {
			waiting[id] = true
		}
	}
	for _, id := range ids {
		if !waiting[id] {
			to.add(id, notification.KindWatch)
		}
	}
	return nil
}

// ---- 关注用户 ----

// SetFollow 关注（on 为 true）或取消关注一个人。有一方屏蔽了另一方时不能关注。
func (s *Service) SetFollow(ctx context.Context, u, target *ent.User, on bool) error {
	switch {
	case u == nil:
		return ErrForbidden
	case u.ID == target.ID:
		return ErrFollowSelf
	}
	mine := follow.And(follow.FollowerID(u.ID), follow.FolloweeID(target.ID))
	if !on {
		return s.tx(ctx, func(tx *ent.Tx) error {
			_, err := tx.Follow.Delete().Where(mine).Exec(ctx)
			return err
		})
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		// 两个人都锁住再查：不然对方正好在屏蔽他，屏蔽时清掉的关注又会被加回来（见 SetBlock）。
		if err := s.lockPair(ctx, tx, u, target); err != nil {
			return err
		}
		blocking, blockedBy, err := blockPair(ctx, tx.Client(), u.ID, target.ID)
		switch {
		case err != nil:
			return err
		case blocking:
			return ErrBlocked
		case blockedBy:
			return ErrBlockedBy
		}
		return ignoreConflict(tx.Follow.Create().SetFollowerID(u.ID).SetFolloweeID(target.ID).SetCreatedAt(s.Now()).
			OnConflictColumns(follow.FieldFollowerID, follow.FieldFolloweeID).DoNothing().
			Exec(ctx))
	})
}

// lockPair 锁住 u 和 target 两个人，看看都还在不在（见 lockSelf）。
func (s *Service) lockPair(ctx context.Context, tx *ent.Tx, u, target *ent.User) error {
	if err := s.lockUser(ctx, tx, u.ID, target.ID); err != nil {
		return err
	}
	gone, err := deletedUsers(ctx, tx, u.ID, target.ID)
	switch {
	case err != nil:
		return err
	case gone[u.ID]:
		return ErrLogin
	case gone[target.ID]:
		return ErrUserGone
	}
	return nil
}

// IsFollowing 表示 userID 关注了 target 没有。游客总是没有。
func (s *Service) IsFollowing(ctx context.Context, userID, target int) (bool, error) {
	if userID == 0 {
		return false, nil
	}
	return s.db.Follow.Query().Where(follow.FollowerID(userID), follow.FolloweeID(target)).Exist(ctx)
}

// FollowCounts 是一个人关注了几个人、有几个粉丝。
func (s *Service) FollowCounts(ctx context.Context, userID int) (following, followers int, err error) {
	if following, err = s.db.Follow.Query().Where(follow.FollowerID(userID)).Count(ctx); err != nil {
		return 0, 0, err
	}
	followers, err = s.db.Follow.Query().Where(follow.FolloweeID(userID)).Count(ctx)
	return following, followers, err
}

// FollowList 是一个人的粉丝（followers 为 true）或者他关注的人，最近关注的在前。第二个值表示后面还有没有。
func (s *Service) FollowList(ctx context.Context, userID int, followers bool, page int) ([]*ent.User, bool, error) {
	page = max(page, 1)
	q := s.db.Follow.Query()
	if followers {
		q = q.Where(follow.FolloweeID(userID)).WithFollower()
	} else {
		q = q.Where(follow.FollowerID(userID)).WithFollowee()
	}
	fs, err := q.Order(follow.ByCreatedAt(entsql.OrderDesc()), follow.ByID(entsql.OrderDesc())).
		Offset((page - 1) * FollowsPerPage).
		Limit(FollowsPerPage + 1).
		All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(fs) > FollowsPerPage
	if more {
		fs = fs[:FollowsPerPage]
	}
	us := make([]*ent.User, 0, len(fs))
	for _, f := range fs {
		if followers {
			us = append(us, f.Edges.Follower)
		} else {
			us = append(us, f.Edges.Followee)
		}
	}
	return us, more, nil
}

// addFollowers 把作者的粉丝加进新主题的通知名单。
func addFollowers(ctx context.Context, tx *ent.Tx, authorID int, to recipients) error {
	ids, err := tx.Follow.Query().Where(follow.FolloweeID(authorID)).Select(follow.FieldFollowerID).Ints(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		to.add(id, notification.KindFollowThread)
	}
	return nil
}

// ---- 屏蔽 ----

// SetBlock 屏蔽（on 为 true）或取消屏蔽一个人。屏蔽时互相取消关注，删掉对方引起的通知（匿名帖里的留着）。
func (s *Service) SetBlock(ctx context.Context, u, target *ent.User, on bool) error {
	switch {
	case u == nil:
		return ErrForbidden
	case u.ID == target.ID:
		return ErrBlockSelf
	}
	mine := block.And(block.UserID(u.ID), block.BlockedID(target.ID))
	if !on {
		return s.tx(ctx, func(tx *ent.Tx) error {
			_, err := tx.Block.Delete().Where(mine).Exec(ctx)
			return err
		})
	}
	if CanModerate(target) {
		return ErrBlockStaff
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockPair(ctx, tx, u, target); err != nil {
			return err
		}
		has, err := tx.Block.Query().Where(mine).Exist(ctx)
		if err != nil || has {
			return err
		}
		n, err := tx.Block.Query().Where(block.UserID(u.ID)).Count(ctx)
		if err != nil {
			return err
		}
		if n >= MaxBlocks {
			return ErrBlockLimit
		}
		err = ignoreConflict(tx.Block.Create().SetUserID(u.ID).SetBlockedID(target.ID).SetCreatedAt(s.Now()).
			OnConflictColumns(block.FieldUserID, block.FieldBlockedID).DoNothing().
			Exec(ctx))
		if err != nil {
			return err
		}
		_, err = tx.Follow.Delete().Where(follow.Or(
			follow.And(follow.FollowerID(u.ID), follow.FolloweeID(target.ID)),
			follow.And(follow.FollowerID(target.ID), follow.FolloweeID(u.ID)),
		)).Exec(ctx)
		if err != nil {
			return err
		}
		n, err = tx.Notification.Delete().Where(
			notification.UserID(u.ID), notification.ActorID(target.ID), notification.KindIn(blockable...),
			notification.HasPostWith(post.HasThreadWith(thread.Anonymous(false))),
		).Exec(ctx)
		if err != nil {
			return err
		}
		if n > 0 {
			s.emit(tx, Event{Kind: EventNotify, Users: []int{u.ID}}) // 铃铛上的数字可能变了
		}
		return nil
	})
}

// ignoreConflict 把"已经有了"当成成功：ent 的单条 ON CONFLICT DO NOTHING 什么都没插时会返回 sql.ErrNoRows。
func ignoreConflict(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// IsBlocking 表示 userID 屏蔽了 target 没有。
func (s *Service) IsBlocking(ctx context.Context, userID, target int) (bool, error) {
	if userID == 0 {
		return false, nil
	}
	return s.db.Block.Query().Where(block.UserID(userID), block.BlockedID(target)).Exist(ctx)
}

// blockPair 返回 a 有没有屏蔽 b、b 有没有屏蔽 a。
func blockPair(ctx context.Context, db *ent.Client, a, b int) (aBlocksB, bBlocksA bool, err error) {
	bs, err := db.Block.Query().Where(block.Or(
		block.And(block.UserID(a), block.BlockedID(b)),
		block.And(block.UserID(b), block.BlockedID(a)),
	)).All(ctx)
	if err != nil {
		return false, false, err
	}
	for _, x := range bs {
		if x.UserID == a {
			aBlocksB = true
		} else {
			bBlocksA = true
		}
	}
	return aBlocksB, bBlocksA, nil
}

// BlockedIDs 是 userID 屏蔽的人（最多 MaxBlocks 个）。游客是空的。
func (s *Service) BlockedIDs(ctx context.Context, userID int) ([]int, error) {
	if userID == 0 {
		return nil, nil
	}
	return s.db.Block.Query().Where(block.UserID(userID)).Select(block.FieldBlockedID).Ints(ctx)
}

// BlockList 是 userID 屏蔽的人，最近屏蔽的在前，带着被屏蔽的人。
func (s *Service) BlockList(ctx context.Context, userID int) ([]*ent.Block, error) {
	return s.db.Block.Query().Where(block.UserID(userID)).WithBlocked().
		Order(block.ByCreatedAt(entsql.OrderDesc()), block.ByID(entsql.OrderDesc())).
		All(ctx)
}

// dropBlocked 从通知名单里去掉屏蔽了 actorID 的人。匿名帖里不调用它。
func dropBlocked(ctx context.Context, tx *ent.Tx, actorID int, to recipients) error {
	if len(to) == 0 {
		return nil
	}
	ids := make([]int, 0, len(to))
	for id := range to {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for part := range slices.Chunk(ids, notifyChunk) {
		blockers, err := tx.Block.Query().Where(block.UserIDIn(part...), block.BlockedID(actorID)).
			Select(block.FieldUserID).Ints(ctx)
		if err != nil {
			return err
		}
		for _, id := range blockers {
			delete(to, id)
		}
	}
	return nil
}

// hasBlocked 表示 userID 屏蔽了 actorID。
func hasBlocked(ctx context.Context, tx *ent.Tx, userID, actorID int) (bool, error) {
	return tx.Block.Query().Where(block.UserID(userID), block.BlockedID(actorID)).Exist(ctx)
}
