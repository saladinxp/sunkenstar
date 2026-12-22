package forum

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/twofactor"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/say"
)

// 两步验证：打开以后，登录时除了密码还要输手机验证器上的 6 位数。
//
// 密码、用邮件登录、第三方账号、找回密码以后的自动登录都要过这一步，只有 Passkey 不用：
// 它本身就要"拿着那台设备"加"指纹或者解锁密码"，已经是两步了。
//
// 手机丢了用恢复码（打开时给 10 个，一个用一次）；恢复码也没了找管理员在个人主页的版务卡里关掉，
// 管理员自己进不去时在服务器上运行 sunkenstar reset-2fa。

// RecoveryCodes 是一次给几个恢复码。
const RecoveryCodes = 10

// TwoFactorInfo 是账号设置里显示的两步验证的状态。
type TwoFactorInfo struct {
	Since    time.Time // 什么时候打开的
	Recovery int       // 还剩几个恢复码
}

func splitCodes(v string) []string {
	if v == "" {
		return nil
	}
	return strings.Split(v, ",")
}

// TwoFactor 是这个人的两步验证，没打开时返回 nil。
func (s *Service) TwoFactor(ctx context.Context, userID int) (*TwoFactorInfo, error) {
	tf, err := s.db.TwoFactor.Query().Where(twofactor.UserID(userID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &TwoFactorInfo{Since: tf.CreatedAt, Recovery: len(splitCodes(tf.Recovery))}, nil
}

// TwoFactorURI 是给验证器扫的地址（otpauth://），二维码里就是它。issuer 是站名，手机上靠它认出是哪个站的。
func TwoFactorURI(issuer, username, secret string) string {
	// 冒号是站名和用户名之间的分隔，站名里不能有。空格要写成 %20：有的验证器会把加号原样显示出来。
	esc := func(v string) string { return strings.ReplaceAll(url.QueryEscape(v), "+", "%20") }
	issuer = esc(strings.TrimSpace(strings.ReplaceAll(issuer, ":", " ")))
	return "otpauth://totp/" + issuer + ":" + esc(username) + "?secret=" + secret + "&issuer=" + issuer + "&algorithm=SHA1&digits=6&period=30"
}

// cleanCode 去掉验证码、恢复码里的空格和横线，全角数字换成半角，字母换成小写：手机上常常显示成"123 456"。
func cleanCode(v string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '０' && r <= '９':
			return r - '０' + '0'
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z':
			return r
		case r == ' ', r == '-', r == '\t', r == '\u00a0', r == '\u3000', r == '\n', r == '\r':
			return -1
		}
		return '?'
	}, v)
}

func isTOTP(code string) bool {
	return len(code) == 6 && strings.Trim(code, "0123456789") == ""
}

// newRecovery 生成一组恢复码，返回原文和存库用的哈希。
func newRecovery() (codes []string, stored string, err error) {
	hashes := make([]string, RecoveryCodes)
	for i := range hashes {
		c, err := auth.NewRecoveryCode()
		if err != nil {
			return nil, "", err
		}
		codes = append(codes, c)
		hashes[i] = auth.HashToken(cleanCode(c))
	}
	return codes, strings.Join(hashes, ","), nil
}

// EnableTwoFactor 打开两步验证：secret 是页面上给他扫的密钥，code 是扫完以后手机上显示的数字，对得上才打开
// （没扫成的人打开了就再也进不来）。返回恢复码，只有这一次能看到。
func (s *Service) EnableTwoFactor(ctx context.Context, u *ent.User, secret, code string) ([]string, error) {
	code = cleanCode(code)
	if !isTOTP(code) {
		return nil, FormError{"code": "err.2fa_format"}
	}
	now := s.Now()
	step, err := auth.MatchTOTP(secret, code, now)
	if err != nil {
		return nil, err
	}
	if step == 0 {
		return nil, FormError{"code": "err.2fa_wrong"}
	}
	codes, stored, err := newRecovery()
	if err != nil {
		return nil, err
	}
	err = s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, u.ID); err != nil {
			return err
		}
		if on, err := tx.TwoFactor.Query().Where(twofactor.UserID(u.ID)).Exist(ctx); err != nil {
			return err
		} else if on {
			return FormError{"form": "err.2fa_on"}
		}
		return tx.TwoFactor.Create().SetUserID(u.ID).SetSecret(secret).SetLastStep(step).SetRecovery(stored).SetCreatedAt(now).Exec(ctx)
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// useCode 核对并用掉一个验证码或者恢复码（6 个数字的当验证码，别的当恢复码）。返回用的是不是恢复码、还剩几个。
// 两个请求同时拿同一个来用，只有一个能成：更新时带着原来的值，没改到就是别人先用了。
func (s *Service) useCode(ctx context.Context, tx *ent.Tx, tf *ent.TwoFactor, code string) (recovery bool, left int, err error) {
	code = cleanCode(code)
	hashes := splitCodes(tf.Recovery)
	if isTOTP(code) {
		step, err := auth.MatchTOTP(tf.Secret, code, s.Now())
		if err != nil {
			return false, 0, err
		}
		if step == 0 {
			return false, 0, FormError{"code": "err.2fa_wrong"}
		}
		n, err := tx.TwoFactor.Update().Where(twofactor.ID(tf.ID), twofactor.LastStepLT(step)).SetLastStep(step).Save(ctx)
		if err != nil {
			return false, 0, err
		}
		if n == 0 {
			return false, 0, FormError{"code": "err.2fa_used"}
		}
		return false, len(hashes), nil
	}
	if code == "" {
		return false, 0, FormError{"code": "err.2fa_format"}
	}
	i := slices.Index(hashes, auth.HashToken(code))
	if i < 0 {
		return false, 0, FormError{"code": "err.2fa_wrong"}
	}
	rest := slices.Delete(slices.Clone(hashes), i, i+1)
	n, err := tx.TwoFactor.Update().Where(twofactor.ID(tf.ID), twofactor.Recovery(tf.Recovery)).SetRecovery(strings.Join(rest, ",")).Save(ctx)
	if err != nil {
		return false, 0, err
	}
	if n == 0 {
		return false, 0, FormError{"code": "err.2fa_wrong"}
	}
	return true, len(rest), nil
}

// withTwoFactor 核对验证码，对了再在同一个事务里做 then。没打开两步验证时返回 form=err.2fa_off。
func (s *Service) withTwoFactor(ctx context.Context, userID int, code string, then func(tx *ent.Tx, tf *ent.TwoFactor) error) (recovery bool, left int, err error) {
	err = s.tx(ctx, func(tx *ent.Tx) error {
		tf, err := tx.TwoFactor.Query().Where(twofactor.UserID(userID)).Only(ctx)
		if ent.IsNotFound(err) {
			return FormError{"form": "err.2fa_off"}
		}
		if err != nil {
			return err
		}
		if recovery, left, err = s.useCode(ctx, tx, tf, code); err != nil || then == nil {
			return err
		}
		return then(tx, tf)
	})
	return recovery, left, err
}

// CheckTwoFactor 核对登录、添加 Passkey 时填的验证码或者恢复码，对了就用掉它。recovery 表示用的是恢复码，left 是还剩几个。
func (s *Service) CheckTwoFactor(ctx context.Context, userID int, code string) (recovery bool, left int, err error) {
	return s.withTwoFactor(ctx, userID, code, nil)
}

// DisableTwoFactor 本人关掉两步验证，要输一个验证码或者恢复码：光偷到登录着的浏览器关不掉。
func (s *Service) DisableTwoFactor(ctx context.Context, u *ent.User, code string) error {
	_, _, err := s.withTwoFactor(ctx, u.ID, code, func(tx *ent.Tx, tf *ent.TwoFactor) error {
		return tx.TwoFactor.DeleteOne(tf).Exec(ctx)
	})
	return err
}

// RenewRecovery 换一组恢复码，原来的都作废。同样要输一个验证码或者恢复码。
func (s *Service) RenewRecovery(ctx context.Context, u *ent.User, code string) ([]string, error) {
	codes, stored, err := newRecovery()
	if err != nil {
		return nil, err
	}
	_, _, err = s.withTwoFactor(ctx, u.ID, code, func(tx *ent.Tx, tf *ent.TwoFactor) error {
		return tx.TwoFactor.UpdateOneID(tf.ID).SetRecovery(stored).Exec(ctx)
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// AdminDisableTwoFactor 是管理员替手机和恢复码都丢了的人关掉两步验证，记进管理日志。
// 不能用来关自己的：偷到管理员登录的人不该绕过验证码，自己关要去账号设置里输。
func (s *Service) AdminDisableTwoFactor(ctx context.Context, actor *ent.User, userID int) (*ent.User, error) {
	if actor == nil || actor.Role != user.RoleAdmin || actor.ID == userID {
		return nil, ErrForbidden
	}
	u, err := s.db.User.Get(ctx, userID)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return u, s.dropTwoFactor(ctx, u, func(tx *ent.Tx) error {
		return s.writeLog(ctx, tx, actor, modLog{action: modlog.ActionUser2faOff, targetUser: u.ID, subject: u.Username})
	})
}

// ResetTwoFactor 关掉 login 对应账号的两步验证，给命令行用：能在服务器上运行命令的人本来就能动数据库。
func (s *Service) ResetTwoFactor(ctx context.Context, login string) (*ent.User, error) {
	u, err := s.userByLogin(ctx, login)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return u, s.dropTwoFactor(ctx, u, nil)
}

// ErrNoTwoFactor 表示这个人没打开两步验证，没有可关的。
var ErrNoTwoFactor = say.New("没有打开两步验证")

func (s *Service) dropTwoFactor(ctx context.Context, u *ent.User, also func(tx *ent.Tx) error) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		n, err := tx.TwoFactor.Delete().Where(twofactor.UserID(u.ID)).Exec(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNoTwoFactor
		}
		if also != nil {
			return also(tx)
		}
		return nil
	})
}
