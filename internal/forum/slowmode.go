package forum

import (
	"context"
	"strconv"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/i18n"
)

// 慢速模式和定时锁定：版主对一个主题设的，吵起来的时候用。
//
// 慢速模式（threads.slow）：每个人隔几分钟才能在这个主题里再回一条，楼中楼也算一条。版主和机器人不受限制。
// 从他在这里最后一次回帖算起，删掉的、还在等审核的都算，不然发了删、删了发就绕过去了；1 楼不是回帖，不算。
// 可以定一个到什么时候（slow_until），过了就算关了，不用后台去改。
//
// 定时锁定（threads.turn_at）：到时间，开着的锁上，锁着的解开。后台每到整分钟看一眼（见 TurnLocks），
// 所以时间都是整分钟的。中间有人自己去锁、去解了，定好的时间就作废。

const (
	MaxSlow     = 24 * 60              // 慢速模式最多隔几分钟
	maxLockLead = 366 * 24 * time.Hour // 定时最远定到多久以后
	lockDay     = "2006-01-02 15:04"   // 管理日志里的时间，站点时区
)

// SlowGap 是主题现在每个人隔多久才能再回一条，没开慢速模式时是 0。
func SlowGap(t *ent.Thread, now time.Time) time.Duration {
	if t == nil || t.Slow <= 0 || t.SlowUntil != nil && !now.Before(*t.SlowUntil) {
		return 0
	}
	return time.Duration(t.Slow) * time.Minute
}

// slowLeft 是 u 在慢速模式的主题 t 里还要等多久才能再回，不用等时是 0。t 要带着版块。
func (s *Service) slowLeft(ctx context.Context, c *ent.Client, u *ent.User, t *ent.Thread) (time.Duration, error) {
	now := s.Now()
	gap := SlowGap(t, now)
	if gap == 0 || u == nil || u.Bot || CanModerateThread(u, t) {
		return 0, nil
	}
	since := now.Add(-gap)
	var last time.Time
	p, err := c.Post.Query().Where(post.AuthorID(u.ID), post.ThreadID(t.ID), post.CreatedAtGT(since), post.FloorGT(1), post.MovedToIsNil()).
		Order(post.ByCreatedAt(entsql.OrderDesc())).Select(post.FieldID, post.FieldCreatedAt).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return 0, err
	}
	if p != nil {
		last = p.CreatedAt
	}
	m, err := c.Comment.Query().Where(comment.AuthorID(u.ID), comment.CreatedAtGT(since), comment.HasPostWith(post.ThreadID(t.ID))).
		Order(comment.ByCreatedAt(entsql.OrderDesc())).Select(comment.FieldID, comment.FieldCreatedAt).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return 0, err
	}
	if m != nil && m.CreatedAt.After(last) {
		last = m.CreatedAt
	}
	h, err := c.HeldPost.Query().Where(heldpost.AuthorID(u.ID), heldpost.ThreadID(t.ID), heldpost.CreatedAtGT(since), heldpost.StatusEQ(heldpost.StatusPending)).
		Order(heldpost.ByCreatedAt(entsql.OrderDesc())).Select(heldpost.FieldID, heldpost.FieldCreatedAt).First(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return 0, err
	}
	if h != nil && h.CreatedAt.After(last) {
		last = h.CreatedAt
	}
	if last.IsZero() {
		return 0, nil
	}
	return max(last.Add(gap).Sub(now), 0), nil
}

// slowErr 在他还要等的时候返回写在正文那一栏的错误。回帖时在事务里、锁住主题以后调用，连着点两下也只过一条。
func (s *Service) slowErr(ctx context.Context, c *ent.Client, u *ent.User, t *ent.Thread) error {
	left, err := s.slowLeft(ctx, c, u, t)
	if err != nil || left <= 0 {
		return err
	}
	key, unit := "err.slow_sec", time.Second
	switch {
	case left > 2*time.Hour:
		key, unit = "err.slow_hour", time.Hour
	case left > 2*time.Minute:
		key, unit = "err.slow_min", time.Minute
	}
	return FormError{"body": i18n.With(key, strconv.Itoa(int((left+unit-1)/unit)))}
}

// SetSlow 开、改、关慢速模式（版主）：minutes 是隔几分钟，0 是关；until 是开到什么时候，零值是一直开着。
func (s *Service) SetSlow(ctx context.Context, actor *ent.User, threadID, minutes int, until time.Time) (*ent.Thread, error) {
	if minutes < 0 || minutes > MaxSlow {
		return nil, FormError{"slow": "err.slow_range"}
	}
	now := s.Now()
	var end *time.Time
	if minutes > 0 && !until.IsZero() {
		at, ok := s.lockTime(now, until)
		if !ok {
			return nil, FormError{"slow_until": "err.lock_time"}
		}
		end = &at
	}
	l := modLog{action: modlog.ActionThreadSlowOff}
	if minutes > 0 {
		l = modLog{action: modlog.ActionThreadSlow, detail: strconv.Itoa(minutes)}
		if end != nil {
			l.detail += " " + end.In(s.loc()).Format(lockDay)
		}
	}
	return s.modThread(ctx, actor, threadID, func(t *ent.Thread, u *ent.ThreadUpdateOne) (*modLog, error) {
		if minutes == 0 && SlowGap(t, now) == 0 || minutes == t.Slow && sameTime(t.SlowUntil, end) && SlowGap(t, now) > 0 {
			return nil, nil
		}
		if u.SetSlow(minutes); end != nil {
			u.SetSlowUntil(*end)
		} else {
			u.ClearSlowUntil()
		}
		return &l, nil
	})
}

// LockAt 定一个时间把主题锁上（版主）。已经锁着的不行。
func (s *Service) LockAt(ctx context.Context, actor *ent.User, threadID int, at time.Time) (*ent.Thread, error) {
	return s.setTurn(ctx, actor, threadID, at, true)
}

// LockUntil 现在就锁，到时间自动解开（版主）。已经锁着的只定解开的时间。
func (s *Service) LockUntil(ctx context.Context, actor *ent.User, threadID int, at time.Time) (*ent.Thread, error) {
	return s.setTurn(ctx, actor, threadID, at, false)
}

func (s *Service) setTurn(ctx context.Context, actor *ent.User, threadID int, at time.Time, lock bool) (*ent.Thread, error) {
	at, ok := s.lockTime(s.Now(), at)
	if !ok {
		return nil, FormError{"at": "err.lock_time"}
	}
	return s.modThread(ctx, actor, threadID, func(t *ent.Thread, u *ent.ThreadUpdateOne) (*modLog, error) {
		if lock && t.Locked {
			return nil, FormError{"at": "err.lock_already"}
		}
		if t.Locked != lock && t.TurnAt != nil && t.TurnAt.Equal(at) {
			return nil, nil
		}
		u.SetTurnAt(at).SetTurnBy(actor.ID).SetLocked(!lock)
		l := modLog{action: modlog.ActionThreadTimer, detail: "lock " + at.In(s.loc()).Format(lockDay)}
		if !lock {
			l.detail = "until " + at.In(s.loc()).Format(lockDay)
		}
		return &l, nil
	})
}

// ClearTurn 取消定好的时间（版主），现在锁着的还锁着，开着的还开着。
func (s *Service) ClearTurn(ctx context.Context, actor *ent.User, threadID int) (*ent.Thread, error) {
	return s.modThread(ctx, actor, threadID, func(t *ent.Thread, u *ent.ThreadUpdateOne) (*modLog, error) {
		if t.TurnAt == nil {
			return nil, nil
		}
		u.ClearTurnAt().ClearTurnBy()
		return &modLog{action: modlog.ActionThreadTimerOff}, nil
	})
}

// lockTime 把时间收成整分钟，要在现在以后、一年以内。
func (s *Service) lockTime(now, at time.Time) (time.Time, bool) {
	at = at.Truncate(time.Minute)
	return at, at.After(now) && !at.After(now.Add(maxLockLead))
}

func sameTime(a, b *time.Time) bool {
	return a == nil && b == nil || a != nil && b != nil && a.Equal(*b)
}

// turnBatch 是一次最多处理多少个到时间的主题，多的下一轮接着来。
const turnBatch = 200

// TurnLocks 把到了时间的主题锁上或者解开，返回动了几个。删掉的先不动，恢复以后再说。
func (s *Service) TurnLocks(ctx context.Context) (int, error) {
	now := s.Now()
	ids, err := s.db.Thread.Query().Where(thread.TurnAtNotNil(), thread.TurnAtLTE(now), thread.DeletedAtIsNil()).
		Order(thread.ByTurnAt()).Limit(turnBatch).IDs(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		done, err := s.turnLock(ctx, id, now)
		if err != nil {
			return n, err
		}
		if done {
			n++
		}
	}
	return n, nil
}

func (s *Service) turnLock(ctx context.Context, id int, now time.Time) (done bool, err error) {
	err = s.tx(ctx, func(tx *ent.Tx) error {
		done = false
		if err := s.lockRows(ctx, tx, thread.Table, forNoKeyUpdate, id); err != nil {
			return err
		}
		t, err := tx.Thread.Get(ctx, id)
		if ent.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if t.TurnAt == nil || t.TurnAt.After(now) || t.DeletedAt != nil {
			return nil // 等锁的时候版主改了
		}
		by := t.TurnBy
		if t, err = tx.Thread.UpdateOneID(id).SetLocked(!t.Locked).ClearTurnAt().ClearTurnBy().SetUpdatedAt(t.UpdatedAt).Save(ctx); err != nil {
			return err
		}
		done = true
		if by == nil {
			return nil
		}
		action := modlog.ActionThreadAutoUnlock
		if t.Locked {
			action = modlog.ActionThreadAutoLock
		}
		return s.writeLog(ctx, tx, &ent.User{ID: *by}, modLog{action: action, thread: t, targetUser: t.AuthorID})
	})
	return done, err
}

// Pace 是帖子页上说慢速模式、定时锁定要用的，时间都换成了站点时区。
type Pace struct {
	Gap   time.Duration // 每个人隔多久能再回，没开时是 0
	Left  time.Duration // 看的人还要等多久
	Until time.Time     // 慢速模式开到什么时候，零值是一直开着
	Turn  time.Time     // 什么时候自动锁上（开着的）或者解开（锁着的），零值是没定
	Now   time.Time
}

// PaceOf 是主题 t 的慢速模式和定时，u 是看的人。t 要带着版块。
func (s *Service) PaceOf(ctx context.Context, u *ent.User, t *ent.Thread) (p Pace, err error) {
	p.Now = s.LocalNow()
	if p.Gap = SlowGap(t, p.Now); p.Gap > 0 {
		if t.SlowUntil != nil {
			p.Until = t.SlowUntil.In(s.loc())
		}
		if p.Left, err = s.slowLeft(ctx, s.db, u, t); err != nil {
			return p, err
		}
	}
	if t.TurnAt != nil {
		p.Turn = t.TurnAt.In(s.loc())
	}
	return p, nil
}
