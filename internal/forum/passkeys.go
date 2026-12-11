package forum

import (
	"context"
	"encoding/base64"

	"sunkenstar/internal/auth"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/passkey"
	"sunkenstar/internal/ent/user"
)

// Passkey 的存取。WebAuthn 协议本身（出题、验签）在网页层用 go-webauthn 做，这里只管存：
// 凭据 ID（base64url）、序列化好的凭据 JSON、名字和用的时间。

const (
	MaxPasskeys         = 20 // 一个人最多登记几个 Passkey
	PasskeyNameMaxWidth = 40 // 名字的显示宽度上限（20 个汉字）
)

// PasskeyHandle 返回用户的 Passkey 句柄（WebAuthn 的 user.id，随机 32 字节），还没有时生成一个。
// 两个标签页同时生成时以先写进去的为准。
func (s *Service) PasskeyHandle(ctx context.Context, u *ent.User) ([]byte, error) {
	if u.WebauthnID == nil {
		tok, err := auth.NewToken()
		if err != nil {
			return nil, err
		}
		if err := s.tx(ctx, func(tx *ent.Tx) error {
			return tx.User.Update().Where(user.ID(u.ID), user.WebauthnIDIsNil()).SetWebauthnID(tok).Exec(ctx)
		}); err != nil {
			return nil, err
		}
		fresh, err := s.db.User.Get(ctx, u.ID)
		if err != nil {
			return nil, err
		}
		u.WebauthnID = fresh.WebauthnID
	}
	return base64.RawURLEncoding.DecodeString(*u.WebauthnID)
}

// Passkeys 是用户登记的 Passkey，先加的在前。
func (s *Service) Passkeys(ctx context.Context, userID int) ([]*ent.Passkey, error) {
	return s.db.Passkey.Query().Where(passkey.UserID(userID)).Order(passkey.ByCreatedAt(), passkey.ByID()).All(ctx)
}

// CheckPassword 在敏感操作（添加 Passkey）前确认是本人。没有密码的账号不检查。
func (s *Service) CheckPassword(u *ent.User, password string) error {
	if u.PasswordHash == "" {
		return nil
	}
	ok, err := auth.VerifyPassword(password, u.PasswordHash)
	if err != nil {
		return err
	}
	if !ok {
		return FormError{"password": "err.password_wrong"}
	}
	return nil
}

// CleanPasskeyName 整理 Passkey 的名字（和头衔一样去掉控制字符、压缩空白），太长时返回错误键。空名字用 "Passkey"。
func CleanPasskeyName(v string) (string, string) {
	v, _ = CleanTitle(v)
	if TextWidth(v) > PasskeyNameMaxWidth {
		return v, "err.passkey_name_long"
	}
	if v == "" {
		v = "Passkey"
	}
	return v, ""
}

// CanAddPasskey 检查名字和数量，在开始添加（让浏览器生成凭据）之前调用，免得用户按完指纹才知道不行。
func (s *Service) CanAddPasskey(ctx context.Context, u *ent.User, name string) (string, error) {
	name, bad := CleanPasskeyName(name)
	if bad != "" {
		return name, FormError{"name": bad}
	}
	return name, passkeyRoom(ctx, s.db, u.ID)
}

// passkeyRoom 看这个人还能不能再加 Passkey。
func passkeyRoom(ctx context.Context, c *ent.Client, userID int) error {
	n, err := c.Passkey.Query().Where(passkey.UserID(userID)).Count(ctx)
	if err != nil {
		return err
	}
	if n >= MaxPasskeys {
		return FormError{"form": "err.passkey_limit"}
	}
	return nil
}

// AddPasskey 保存验证过的新凭据。credID 是凭据 ID 的 base64url，data 是凭据的 JSON。
func (s *Service) AddPasskey(ctx context.Context, u *ent.User, credID, name string, data []byte) (*ent.Passkey, error) {
	name, bad := CleanPasskeyName(name)
	if bad != "" {
		return nil, FormError{"name": bad}
	}
	var pk *ent.Passkey
	err := s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, u.ID); err != nil {
			return err
		}
		if err := passkeyRoom(ctx, tx.Client(), u.ID); err != nil {
			return err
		}
		var err error
		pk, err = tx.Passkey.Create().
			SetUserID(u.ID).
			SetCredentialID(credID).
			SetName(name).
			SetData(string(data)).
			SetCreatedAt(s.Now()).
			Save(ctx)
		if ent.IsConstraintError(err) {
			return FormError{"form": "err.passkey_exists"}
		}
		return err
	})
	return pk, err
}

// DeletePasskey 删掉自己的一个 Passkey。这是最后一种登录方式时（没有密码、没绑第三方账号）返回 form=err.passkey_last。
func (s *Service) DeletePasskey(ctx context.Context, u *ent.User, id int) error {
	return s.tx(ctx, func(tx *ent.Tx) error {
		if err := s.lockUser(ctx, tx, u.ID); err != nil {
			return err
		}
		if ok, err := tx.Passkey.Query().Where(passkey.ID(id), passkey.UserID(u.ID)).Exist(ctx); err != nil {
			return err
		} else if !ok {
			return ErrNotFound
		}
		if n, err := loginMethods(ctx, tx, u.ID); err != nil {
			return err
		} else if n <= 1 {
			return FormError{"form": "err.passkey_last"}
		}
		return tx.Passkey.DeleteOneID(id).Exec(ctx)
	})
}

// PasskeyLogin 找到用 Passkey 登录的人：凭据要登记过，浏览器发回的用户句柄要和凭据的主人对得上。
func (s *Service) PasskeyLogin(ctx context.Context, credID string, handle []byte) (*ent.Passkey, error) {
	pk, err := s.db.Passkey.Query().Where(passkey.CredentialID(credID)).WithUser().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u := pk.Edges.User
	if u == nil || u.WebauthnID == nil || *u.WebauthnID != base64.RawURLEncoding.EncodeToString(handle) {
		return nil, ErrNotFound
	}
	return pk, nil
}

// TouchPasskey 登录成功以后更新凭据（签名计数、备份状态）和最近使用时间。
func (s *Service) TouchPasskey(ctx context.Context, id int, data []byte) error {
	err := s.tx(ctx, func(tx *ent.Tx) error {
		return tx.Passkey.UpdateOneID(id).SetData(string(data)).SetLastUsedAt(s.Now()).Exec(ctx)
	})
	if ent.IsNotFound(err) {
		return nil // 登录的同时在别处删掉了
	}
	return err
}
