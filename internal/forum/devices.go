package forum

import (
	"cmp"
	"context"
	"slices"
	"time"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/session"
)

// 登录设备：账号设置里列出这个人还没过期的登录，可以退出其中一个，或者除了这台以外全部退出。

const (
	// seenEvery 是"上次活动"最多多久更新一次：每次打开页面都写数据库太浪费。
	seenEvery = 10 * time.Minute
	// MaxDevices 是最多列几个。退出"其他设备"时不受它限制，没列出来的也退。
	MaxDevices = 50
)

// LastSeen 是这个登录最近一次用的时间（有这个功能以前登录的，用登录时间）。
func LastSeen(x *ent.Session) time.Time {
	if x.LastSeenAt != nil {
		return *x.LastSeenAt
	}
	return x.CreatedAt
}

// SessionOf 根据令牌找到登录，带着用户。令牌无效、过期、用户被封禁或者注销了时返回 nil, nil。
func (s *Service) SessionOf(ctx context.Context, token string) (*ent.Session, error) {
	if token == "" {
		return nil, nil
	}
	sess, err := s.db.Session.Query().
		Where(session.TokenHash(auth.HashToken(token)), session.ExpiresAtGT(s.Now())).
		WithUser().
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// 封禁和注销时会删掉对方的会话，这里再挡一次（比如数据库里直接改的封禁）。
	if s.Restriction(sess.Edges.User).Ban() || IsDeleted(sess.Edges.User) {
		return nil, nil
	}
	return sess, nil
}

// TouchSession 记下这个登录刚刚用过，顺便更新 IP 和浏览器。离上次记不到十分钟的不写；写了的返回 true。
func (s *Service) TouchSession(ctx context.Context, x *ent.Session, ip, userAgent string) (bool, error) {
	now := s.Now()
	if x.LastSeenAt != nil && now.Sub(*x.LastSeenAt) < seenEvery {
		return false, nil
	}
	// 一个页面会同时发好几个请求：带上条件，只有第一个真的写。
	n, err := s.db.Session.Update().
		Where(session.ID(x.ID), session.Or(session.LastSeenAtIsNil(), session.LastSeenAtLTE(now.Add(-seenEvery)))).
		SetLastSeenAt(now).
		SetIP(truncate(ip, 64)).
		SetUserAgent(truncate(userAgent, 512)).
		Save(ctx)
	if err != nil {
		return false, err
	}
	return n > 0, s.digestVisit(ctx, x.UserID)
}

// Devices 是这个人还没过期的登录，最近用过的在前，最多 MaxDevices 个；more 是没列出来的有几个。
func (s *Service) Devices(ctx context.Context, userID int) (list []*ent.Session, more int, err error) {
	list, err = s.db.Session.Query().Where(session.UserID(userID), session.ExpiresAtGT(s.Now())).All(ctx)
	if err != nil {
		return nil, 0, err
	}
	slices.SortFunc(list, func(a, b *ent.Session) int {
		return cmp.Or(LastSeen(b).Compare(LastSeen(a)), cmp.Compare(b.ID, a.ID))
	})
	if len(list) > MaxDevices {
		more = len(list) - MaxDevices
		list = list[:MaxDevices]
	}
	return list, more, nil
}

// DeleteDevice 退出自己的一个登录。不是自己的、已经退出了的返回 ErrNotFound。
func (s *Service) DeleteDevice(ctx context.Context, userID, id int) error {
	n, err := s.db.Session.Delete().Where(session.ID(id), session.UserID(userID)).Exec(ctx)
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// DeleteOtherDevices 退出除了 keep 以外的所有登录，返回退了几个。
func (s *Service) DeleteOtherDevices(ctx context.Context, userID, keep int) (int, error) {
	return s.db.Session.Delete().Where(session.UserID(userID), session.IDNEQ(keep)).Exec(ctx)
}
