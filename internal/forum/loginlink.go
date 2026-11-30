package forum

import (
	"context"
	"errors"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/usertoken"
)

// 邮件登录：在登录页填用户名或邮箱，往注册邮箱发一个一次性的登录链接，点开、确认一下就登录了，不用输密码。
// 能收到这个邮箱的信的人本来就能用"忘记密码"拿到账号，所以它不比找回密码多给出什么；
// 链接只有 15 分钟，用过一次或者账号改了邮箱就作废。站点配好了邮件才有这个功能（网页层判断）。
const (
	LoginLinkTTL     = 15 * time.Minute
	LoginLinkPerHour = 3 // 同一个账号一小时内最多发几封，和找回密码分开算
)

// ErrLoginLinkInvalid 表示登录链接不存在、过期了、用过了，或者账号的邮箱已经改了。
var ErrLoginLinkInvalid = errors.New("forum: login link invalid or expired")

// RequestLoginLink 给 login（用户名或邮箱）对应的账号生成登录令牌，返回账号和令牌原文。
// 账号不存在、注销了、被封禁时返回 nil, "", nil；发得太多时返回账号和 ErrMailLimit。
// 和找回密码一样，这几种情况调用方对外都要显示一样的结果，不让人用这个页面试出谁注册过。
func (s *Service) RequestLoginLink(ctx context.Context, login string) (*ent.User, string, error) {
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
	if u.DeletedAt != nil || s.Restriction(u).Ban() {
		return nil, "", nil
	}
	token, err := s.newToken(ctx, u, usertoken.KindLoginLink, LoginLinkTTL, LoginLinkPerHour, nil)
	if errors.Is(err, ErrMailLimit) {
		return u, "", err // 带上账号，方便记日志
	}
	if err != nil {
		return nil, "", err
	}
	return u, token, nil
}

func (s *Service) loginLinkToken(ctx context.Context, c *ent.Client, token string) (*ent.UserToken, error) {
	t, err := s.findToken(ctx, c, usertoken.KindLoginLink, token, ErrLoginLinkInvalid)
	if err != nil {
		return nil, err
	}
	if t.Edges.User.DeletedAt != nil {
		return nil, ErrLoginLinkInvalid
	}
	return t, nil
}

// LoginLinkUser 返回登录令牌对应的账号，不用掉令牌（打开链接时先显示"要登录的是哪个账号"，
// 按了按钮才登录：邮箱的安全扫描会先把链接打开一遍，打开不能就算用掉了）。
func (s *Service) LoginLinkUser(ctx context.Context, token string) (*ent.User, error) {
	t, err := s.loginLinkToken(ctx, s.db, token)
	if err != nil {
		return nil, err
	}
	return t.Edges.User, nil
}

// UseLoginLink 用掉登录令牌，返回要登录的账号；这个账号别的登录链接一起作废。
// 被封禁时返回 *BannedError，令牌留着（反正登录不了，15 分钟后自己过期）。
// 链接发到了账号现在的邮箱，点了说明邮箱是他的：还没验证邮箱的顺便算验证过了。
func (s *Service) UseLoginLink(ctx context.Context, token string) (*ent.User, error) {
	var u *ent.User
	err := s.tx(ctx, func(tx *ent.Tx) error {
		t, err := s.loginLinkToken(ctx, tx.Client(), token)
		if err != nil {
			return err
		}
		u = t.Edges.User
		if r := s.Restriction(u); r.Ban() {
			return &BannedError{Until: r.Until, Reason: r.Reason}
		}
		if err := useToken(ctx, tx, t, ErrLoginLinkInvalid); err != nil {
			return err
		}
		if u.EmailVerified != nil && !*u.EmailVerified {
			if _, err := tx.UserToken.Delete().Where(usertoken.UserID(u.ID), usertoken.KindEQ(usertoken.KindVerifyEmail)).Exec(ctx); err != nil {
				return err
			}
			u, err = tx.User.UpdateOneID(u.ID).SetEmailVerified(true).SetUpdatedAt(s.Now()).Save(ctx)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}
