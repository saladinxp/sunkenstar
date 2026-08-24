package forum

import (
	"context"
	"errors"
	"strings"
	"time"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/usertoken"
)

// 找回密码：往注册邮箱发一个一次性链接，1 小时内有效，用过一次就作废。
const (
	ResetTTL     = time.Hour
	ResetPerHour = 3 // 同一个账号一小时内最多发几封，免得被人拿来轰炸别人的邮箱
)

var (
	// ErrResetInvalid 表示链接不存在、过期了、用过了，或者账号的邮箱已经改了。
	ErrResetInvalid = errors.New("forum: reset link invalid or expired")
	// ErrResetLimit 表示这个账号一小时内发得太多了。
	ErrResetLimit = errors.New("forum: too many reset mails")
)

// RequestReset 给 login（用户名或邮箱）对应的账号生成找回密码的令牌，返回账号和令牌原文。
// 账号不存在或者被封禁时返回 nil, "", nil；发得太多时返回账号和 ErrResetLimit。
// 这几种情况调用方对外都要显示一样的结果，不让人用这个页面试出谁注册过。
func (s *Service) RequestReset(ctx context.Context, login string) (*ent.User, string, error) {
	if strings.TrimSpace(login) == "" {
		return nil, "", nil
	}
	u, err := s.userByLogin(ctx, login)
	if ent.IsNotFound(err) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	// 被封禁的人改了密码也登录不了，不给他发。
	if s.Restriction(u).Ban() {
		return nil, "", nil
	}
	token, err := s.newResetToken(ctx, u, true, nil)
	if errors.Is(err, ErrResetLimit) {
		return u, "", err // 带上账号，方便记日志
	}
	if err != nil {
		return nil, "", err
	}
	return u, token, nil
}

// AdminResetToken 由管理员给别人生成找回密码的令牌：没配邮件的站，管理员私下把链接发给对方。
// 不限次数，记进管理日志。
func (s *Service) AdminResetToken(ctx context.Context, actor *ent.User, userID int) (*ent.User, string, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, "", ErrForbidden
	}
	u, err := s.db.User.Get(ctx, userID)
	if ent.IsNotFound(err) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	token, err := s.newResetToken(ctx, u, false, func(tx *ent.Tx) error {
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionUserResetLink, targetUser: u.ID, subject: u.Username})
	})
	return u, token, err
}

// ResetToken 给 login 对应的账号生成找回密码的令牌，不限次数、不记日志。
// 给命令行用：能在服务器上运行命令的人本来就能动数据库。
func (s *Service) ResetToken(ctx context.Context, login string) (*ent.User, string, error) {
	u, err := s.userByLogin(ctx, login)
	if ent.IsNotFound(err) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", err
	}
	token, err := s.newResetToken(ctx, u, false, nil)
	return u, token, err
}

func (s *Service) newResetToken(ctx context.Context, u *ent.User, limit bool, also func(tx *ent.Tx) error) (string, error) {
	token, err := auth.NewToken()
	if err != nil {
		return "", err
	}
	now := s.Now()
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if limit {
			n, err := tx.UserToken.Query().
				Where(usertoken.UserID(u.ID), usertoken.KindEQ(usertoken.KindResetPassword), usertoken.CreatedAtGT(now.Add(-time.Hour))).
				Count(ctx)
			if err != nil {
				return err
			}
			if n >= ResetPerHour {
				return ErrResetLimit
			}
		}
		if err := tx.UserToken.Create().
			SetTokenHash(auth.HashToken(token)).
			SetUserID(u.ID).
			SetKind(usertoken.KindResetPassword).
			SetEmail(u.Email).
			SetExpiresAt(now.Add(ResetTTL)).
			SetCreatedAt(now).
			Exec(ctx); err != nil {
			return err
		}
		if also != nil {
			return also(tx)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return token, nil
}

// ResetUser 返回令牌对应的账号（打开链接时显示"给谁设新密码"）。
func (s *Service) ResetUser(ctx context.Context, token string) (*ent.User, error) {
	t, err := s.resetToken(ctx, s.db, token)
	if err != nil {
		return nil, err
	}
	return t.Edges.User, nil
}

func (s *Service) resetToken(ctx context.Context, c *ent.Client, token string) (*ent.UserToken, error) {
	if token == "" || len(token) > 128 {
		return nil, ErrResetInvalid
	}
	t, err := c.UserToken.Query().
		Where(
			usertoken.TokenHash(auth.HashToken(token)),
			usertoken.KindEQ(usertoken.KindResetPassword),
			usertoken.ExpiresAtGT(s.Now()),
		).
		WithUser().
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrResetInvalid
	}
	if err != nil {
		return nil, err
	}
	if t.Edges.User == nil || t.Edges.User.Email != t.Email {
		return nil, ErrResetInvalid
	}
	return t, nil
}

// ResetPassword 用令牌设置新密码。成功后这个账号所有的找回密码链接都作废，
// 所有设备上的登录也都退出（密码可能是被人偷了才来找回的）。返回改好密码的账号。
func (s *Service) ResetPassword(ctx context.Context, token, password string) (*ent.User, error) {
	fe := FormError{}
	checkPassword(fe, "password", password)
	if len(fe) > 0 {
		return nil, fe
	}
	// 先看链接有效再算哈希：argon2 比较费 CPU，无效的链接不用算。
	if _, err := s.resetToken(ctx, s.db, token); err != nil {
		return nil, err
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return nil, err
	}
	var u *ent.User
	err = s.tx(ctx, func(tx *ent.Tx) error {
		t, err := s.resetToken(ctx, tx.Client(), token)
		if err != nil {
			return err
		}
		// 同一个链接同时提交两次时，只有一次删得掉，另一次当作链接已经用过。
		n, err := tx.UserToken.Delete().Where(usertoken.ID(t.ID)).Exec(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrResetInvalid
		}
		if _, err := tx.UserToken.Delete().
			Where(usertoken.UserID(t.UserID), usertoken.KindEQ(usertoken.KindResetPassword)).
			Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.Session.Delete().Where(session.UserID(t.UserID)).Exec(ctx); err != nil {
			return err
		}
		u, err = tx.User.UpdateOneID(t.UserID).SetPasswordHash(hash).SetUpdatedAt(s.Now()).Save(ctx)
		return err
	})
	return u, err
}

// CleanupTokens 删除过期的邮件令牌，返回删除的数量。
func (s *Service) CleanupTokens(ctx context.Context) (int, error) {
	return s.db.UserToken.Delete().Where(usertoken.ExpiresAtLT(s.Now())).Exec(ctx)
}
