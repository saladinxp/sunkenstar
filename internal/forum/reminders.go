package forum

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/bookmark"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/i18n"
	"sunkenstar/internal/say"
)

// ---- 收藏的提醒 ----
//
// 收藏了一个帖子，可以定个时间提醒自己回来看，顺手写一句备注。时间和备注记在收藏那一行上，只有本人看得到；
// 取消收藏，提醒也没了。到点以后给自己发一条通知（铃铛、推送、提醒邮件都跟着通知走），收藏留着，时间清空。

const (
	// MaxRemindNote 是备注最多几个字。
	MaxRemindNote = 100
	// remindList 是个人主页上最多列几个还没到点的提醒。
	remindList = 50
	// remindBatch 是一次查出来多少个到点的，发完接着查。
	remindBatch = 200
)

// BookmarkOf 是 userID 对这个主题的收藏，没有收藏（或者是游客，userID 为 0）时返回 nil。
func (s *Service) BookmarkOf(ctx context.Context, userID, threadID int) (*ent.Bookmark, error) {
	if userID == 0 {
		return nil, nil
	}
	b, err := s.db.Bookmark.Query().Where(bookmark.UserID(userID), bookmark.ThreadID(threadID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	return b, err
}

// SetReminder 定一个时间提醒 u 回来看这个主题，已经定了的换成新的。还没收藏的顺便收藏。
// note 是备注，nil 是不动原来写的。时间收成整分钟，要在现在以后、一年以内。
func (s *Service) SetReminder(ctx context.Context, u *ent.User, threadID int, at time.Time, note *string) error {
	if u == nil {
		return ErrForbidden
	}
	at, ok := s.lockTime(s.Now(), at)
	if !ok {
		return FormError{"remind_at": "err.lock_time"}
	}
	text := ""
	if note != nil {
		text = oneLine(*note)
		if utf8.RuneCountInString(text) > MaxRemindNote {
			return FormError{"remind_note": i18n.With("err.remind_note", strconv.Itoa(MaxRemindNote))}
		}
	}
	if _, err := s.SetBookmark(ctx, u, threadID, true); err != nil {
		return err
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		if _, err := s.threadTx(ctx, tx, threadID, u); err != nil { // 收藏算在主题这把锁里
			return err
		}
		up := tx.Bookmark.Update().Where(bookmark.UserID(u.ID), bookmark.ThreadID(threadID)).SetRemindAt(at)
		if note != nil {
			up.SetRemindNote(text)
		}
		n, err := up.Save(ctx)
		if err == nil && n == 0 {
			return ErrNotFound // 刚收藏好，另一个窗口又取消了
		}
		return err
	})
}

// ClearReminder 取消提醒，收藏留着。没定过也不算错。
func (s *Service) ClearReminder(ctx context.Context, u *ent.User, threadID int) error {
	if u == nil {
		return ErrForbidden
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		if _, err := s.threadTx(ctx, tx, threadID, u); err != nil {
			return err
		}
		return tx.Bookmark.Update().Where(bookmark.UserID(u.ID), bookmark.ThreadID(threadID)).
			ClearRemindAt().SetRemindNote("").Exec(ctx)
	})
}

// UserReminders 是一个人还没到点的提醒，先到的在前，带着主题。删掉的、自己看不到的主题不列。
func (s *Service) UserReminders(ctx context.Context, userID int) ([]*ent.Bookmark, error) {
	hidden, err := s.hiddenFrom(ctx, userID)
	if err != nil {
		return nil, err
	}
	return s.db.Bookmark.Query().
		Where(bookmark.UserID(userID), bookmark.RemindAtNotNil(), bookmark.HasThreadWith(append(outside(hidden), thread.DeletedAtIsNil())...)).
		WithThread().
		Order(bookmark.ByRemindAt(), bookmark.ByID()).
		Limit(remindList).
		All(ctx)
}

// SendReminders 给到了时间的提醒发通知，返回发了几个。主题删掉了、看不到了的也照样写，通知那边本来就不显示。
// 哪一个发不出去不耽误别的，下一分钟再试。
func (s *Service) SendReminders(ctx context.Context) (int, error) {
	now := s.Now()
	sent, last := 0, 0
	var errs []error
	for {
		due, err := s.db.Bookmark.Query().Where(bookmark.RemindAtNotNil(), bookmark.RemindAtLTE(now), bookmark.IDGT(last)).
			Order(bookmark.ByID()).Limit(remindBatch).All(ctx)
		if err != nil {
			return sent, err
		}
		for _, b := range due {
			last = b.ID
			ok, err := s.remind(ctx, b, now)
			switch {
			case ctx.Err() != nil:
				return sent, ctx.Err()
			case err != nil:
				errs = append(errs, say.Errorf("主题 %d：%w", b.ThreadID, err))
			case ok:
				sent++
			}
		}
		if len(due) < remindBatch {
			return sent, errors.Join(errs...)
		}
	}
}

func (s *Service) remind(ctx context.Context, b *ent.Bookmark, now time.Time) (sent bool, err error) {
	err = s.tx(ctx, func(tx *ent.Tx) error {
		sent = false
		if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, b.ThreadID); err != nil {
			return err
		}
		b, err := tx.Bookmark.Query().Where(bookmark.ID(b.ID), bookmark.RemindAtNotNil(), bookmark.RemindAtLTE(now)).Only(ctx)
		if ent.IsNotFound(err) {
			return nil // 刚刚改了时间，或者取消了
		}
		if err != nil {
			return err
		}
		if err := tx.Bookmark.UpdateOneID(b.ID).ClearRemindAt().SetRemindNote("").Exec(ctx); err != nil {
			return err
		}
		op, err := firstPostID(ctx, tx, b.ThreadID)
		if err != nil || op == 0 {
			return err
		}
		if gone, err := deletedUsers(ctx, tx, b.UserID); err != nil || gone[b.UserID] {
			return err
		}
		// 一层楼对一个人只有一条通知。删了重写，不是改原来那条：编号是新的，推送才认得出这是新的事。
		if _, err := tx.Notification.Delete().Where(notification.UserID(b.UserID), notification.PostID(op)).Exec(ctx); err != nil {
			return err
		}
		if err := tx.Notification.Create().SetUserID(b.UserID).SetActorID(b.UserID).SetPostID(op).
			SetKind(notification.KindRemind).SetNote(b.RemindNote).SetCreatedAt(now).Exec(ctx); err != nil {
			return err
		}
		sent = true
		s.emit(tx, Event{Kind: EventNotify, ActorID: b.UserID, Users: []int{b.UserID}})
		return nil
	})
	return sent, err
}

// oneLine 把一句话收成一行：换行、连着的空白都变成一个空格，看不见的控制字符去掉。
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	return strings.Join(strings.Fields(s), " ")
}
