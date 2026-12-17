package forum

import (
	"context"
	"errors"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/bookmark"
	"sunkenstar/internal/ent/thread"
)

// BookmarksPerPage 是个人主页"收藏"标签每页的条数。
const BookmarksPerPage = 20

var errBookmarkRace = errors.New("bookmark race")

// SetBookmark 收藏（on 为 true）或取消收藏一个主题，返回主题现在的收藏数。
// 传的是想要的状态而不是"切换"，连点两下、没有 JS 时重复提交都不会来回翻。
// 已删除的主题不能再收藏，但能取消；收藏只要登录，禁言中也能收藏（只影响自己）。
func (s *Service) SetBookmark(ctx context.Context, u *ent.User, threadID int, on bool) (int, error) {
	if u == nil {
		return 0, ErrForbidden
	}
	count := 0
	err := s.tx(ctx, func(tx *ent.Tx) error {
		t, err := s.threadTx(ctx, tx, threadID, u)
		if err != nil {
			return err
		}
		count = t.BookmarkCount
		mine := bookmark.And(bookmark.UserID(u.ID), bookmark.ThreadID(threadID))
		has, err := tx.Bookmark.Query().Where(mine).Exist(ctx)
		if err != nil {
			return err
		}
		delta := 0
		switch {
		case on && !has:
			if t.DeletedAt != nil {
				return ErrNotFound
			}
			err := tx.Bookmark.Create().SetUserID(u.ID).SetThreadID(threadID).SetCreatedAt(s.Now()).Exec(ctx)
			if ent.IsConstraintError(err) {
				return errBookmarkRace // 两个请求同时收藏：另一个已经收好了
			}
			if err != nil {
				return err
			}
			delta = 1
		case !on && has:
			n, err := tx.Bookmark.Delete().Where(mine).Exec(ctx)
			if err != nil {
				return err
			}
			delta = -n
		}
		if delta == 0 {
			return nil
		}
		count = max(0, count+delta)
		return tx.Thread.UpdateOneID(threadID).SetBookmarkCount(count).Exec(ctx)
	})
	if errors.Is(err, errBookmarkRace) {
		t, err := s.db.Thread.Get(ctx, threadID)
		if err != nil {
			return 0, err
		}
		return t.BookmarkCount, nil
	}
	return count, err
}

// Bookmarked 表示 userID 收藏了这个主题没有。游客（userID 为 0）总是没有。
func (s *Service) Bookmarked(ctx context.Context, userID, threadID int) (bool, error) {
	if userID == 0 {
		return false, nil
	}
	return s.db.Bookmark.Query().Where(bookmark.UserID(userID), bookmark.ThreadID(threadID)).Exist(ctx)
}

// UserBookmarks 返回一个人收藏的主题，最近收藏的在前，带版块、作者和最后回复的人。
// 收藏以后被删掉的主题不显示（恢复以后又会出现），自己看不到的版块里的也不显示。第二个值表示后面还有没有。
func (s *Service) UserBookmarks(ctx context.Context, userID, page int) ([]*ent.Bookmark, bool, error) {
	page = max(page, 1)
	hidden, err := s.hiddenFrom(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	bs, err := s.db.Bookmark.Query().
		Where(bookmark.UserID(userID), bookmark.HasThreadWith(append(outside(hidden), thread.DeletedAtIsNil())...)).
		WithThread(func(q *ent.ThreadQuery) { q.WithBoard().WithAuthor().WithLastPoster().WithView() }).
		Order(bookmark.ByCreatedAt(entsql.OrderDesc()), bookmark.ByID(entsql.OrderDesc())).
		Offset((page - 1) * BookmarksPerPage).
		Limit(BookmarksPerPage + 1).
		All(ctx)
	if err != nil {
		return nil, false, err
	}
	more := len(bs) > BookmarksPerPage
	if more {
		bs = bs[:BookmarksPerPage]
	}
	return bs, more, nil
}

// BookmarkCountOf 是一个人收藏着的主题数（不算已删除的），个人主页标签上的数字。
func (s *Service) BookmarkCountOf(ctx context.Context, userID int) (int, error) {
	hidden, err := s.hiddenFrom(ctx, userID)
	if err != nil {
		return 0, err
	}
	return s.db.Bookmark.Query().
		Where(bookmark.UserID(userID), bookmark.HasThreadWith(append(outside(hidden), thread.DeletedAtIsNil())...)).
		Count(ctx)
}
