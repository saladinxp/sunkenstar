package forum

import (
	"context"
	"errors"
	"strings"
	"time"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/usertoken"
)

// 验证邮箱：站点配好了邮件以后，新注册的人会收到一封带链接的信，点了才能发帖、回帖、回应、举报和传图。
// 没验证的人照样能登录、浏览、收通知。链接 48 小时内有效，过期了可以在网页上重发。
const (
	VerifyTTL     = 48 * time.Hour
	VerifyPerHour = 3 // 同一个账号一小时内最多发几封验证邮件
)

var (
	// ErrUnverified 表示还没验证邮箱，不能发帖、回帖、编辑、回应、举报、传图。
	ErrUnverified = errors.New("forum: email not verified")
	// ErrVerifyInvalid 表示验证链接不存在、过期了、用过了，或者账号的邮箱已经改了。
	ErrVerifyInvalid = errors.New("forum: verify link invalid or expired")
)

// NeedsVerify 表示 u 要先验证邮箱才能发帖。站点没要求验证邮箱时总是 false。
func (s *Service) NeedsVerify(u *ent.User) bool {
	return s.VerifyEmail && u != nil && u.EmailVerified != nil && !*u.EmailVerified
}

// CheckWrite 检查 u 现在能不能发言（发帖、回帖、编辑、回应、举报、传图）：
// 被禁言或封禁时返回 ErrMuted，还没验证邮箱时返回 ErrUnverified。
func (s *Service) CheckWrite(u *ent.User) error {
	if s.Restriction(u) != nil {
		return ErrMuted
	}
	if s.NeedsVerify(u) {
		return ErrUnverified
	}
	return nil
}

// VerifyToken 给 u 生成验证邮箱的令牌（注册后和"重发验证邮件"时用）。
// 不需要验证时返回 "", nil；一小时内发得太多时返回 ErrMailLimit。
func (s *Service) VerifyToken(ctx context.Context, u *ent.User) (string, error) {
	if !s.NeedsVerify(u) {
		return "", nil
	}
	return s.newToken(ctx, u, usertoken.KindVerifyEmail, VerifyTTL, VerifyPerHour, nil)
}

// VerifyUser 返回验证令牌对应的账号（打开链接时显示"要验证的是哪个账号"）。
func (s *Service) VerifyUser(ctx context.Context, token string) (*ent.User, error) {
	t, err := s.findToken(ctx, s.db, usertoken.KindVerifyEmail, token, ErrVerifyInvalid)
	if err != nil {
		return nil, err
	}
	return t.Edges.User, nil
}

// ConfirmEmail 用令牌把账号的邮箱标成已验证，这个账号其他的验证链接一起作废。返回验证好的账号。
func (s *Service) ConfirmEmail(ctx context.Context, token string) (*ent.User, error) {
	var u *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		t, err := s.findToken(ctx, tx.Client(), usertoken.KindVerifyEmail, token, ErrVerifyInvalid)
		if err != nil {
			return err
		}
		if err := useToken(ctx, tx, t, ErrVerifyInvalid); err != nil {
			return err
		}
		u, err = tx.User.UpdateOneID(t.UserID).SetEmailVerified(true).SetUpdatedAt(s.Now()).Save(ctx)
		return err
	})
	return u, err
}

// ChangeEmail 让还没验证邮箱的人改邮箱（注册时填错了，验证邮件收不到）。要输入密码。
// 改好以后发到旧邮箱的验证链接自动作废（令牌里记着发给谁），调用方再给新邮箱发一封。
// 已经验证过的人不能在这里改。
func (s *Service) ChangeEmail(ctx context.Context, u *ent.User, email, password string) (*ent.User, error) {
	if !s.NeedsVerify(u) {
		return nil, ErrForbidden
	}
	email = strings.ToLower(strings.TrimSpace(email))
	fe := FormError{}
	if !validEmail(email) {
		fe["email"] = "err.email_invalid"
	} else if email == u.Email {
		fe["email"] = "err.email_same"
	}
	if len(fe) > 0 {
		return nil, fe
	}
	if ok, err := auth.VerifyPassword(password, u.PasswordHash); err != nil {
		return nil, err
	} else if !ok {
		return nil, FormError{"password": "err.password_wrong"}
	}
	var out *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if taken, err := tx.User.Query().Where(user.Email(email), user.IDNEQ(u.ID)).Exist(ctx); err != nil {
			return err
		} else if taken {
			return FormError{"email": "err.email_taken"}
		}
		// 旧邮箱上没用过的找回密码链接也一起作废。
		if _, err := tx.UserToken.Delete().Where(usertoken.UserID(u.ID)).Exec(ctx); err != nil {
			return err
		}
		var err error
		out, err = tx.User.UpdateOneID(u.ID).SetEmail(email).SetUpdatedAt(s.Now()).Save(ctx)
		if ent.IsConstraintError(err) {
			return FormError{"email": "err.email_taken"}
		}
		return err
	})
	return out, err
}

// AdminVerify 由管理员把别人的邮箱标成已验证（对方收不到信，又确认是真人时用）。记进管理日志。
func (s *Service) AdminVerify(ctx context.Context, actor *ent.User, userID int) (*ent.User, error) {
	if actor == nil || actor.Role != user.RoleAdmin {
		return nil, ErrForbidden
	}
	var u *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		target, err := tx.User.Get(ctx, userID)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if target.EmailVerified != nil && *target.EmailVerified {
			u = target
			return nil
		}
		if _, err := tx.UserToken.Delete().Where(usertoken.UserID(target.ID), usertoken.KindEQ(usertoken.KindVerifyEmail)).Exec(ctx); err != nil {
			return err
		}
		if u, err = tx.User.UpdateOneID(target.ID).SetEmailVerified(true).SetUpdatedAt(s.Now()).Save(ctx); err != nil {
			return err
		}
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionUserVerify, targetUser: target.ID, subject: target.Username})
	})
	return u, err
}
