package forum

import (
	"context"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/user"
)

// 头像：没传过的是名字的第一个字；传了图片的存图片地址（users.avatar）。图片由 web 包处理、存好，这里只管谁能换。

// CanSetAvatar 表示 actor 能不能给 target 换头像：自己换自己的；机器人账号没人能登录，由管理员换。
func CanSetAvatar(actor, target *ent.User) bool {
	if actor == nil || target == nil || IsDeleted(target) {
		return false
	}
	if target.Bot {
		return actor.Role == user.RoleAdmin
	}
	return actor.ID == target.ID
}

// CanClearAvatar 表示 actor 能不能去掉 target 的头像：能换的就能去掉；别人的头像违规时，能处罚他的版主、管理员能去掉。
func CanClearAvatar(actor, target *ent.User) bool {
	return CanSetAvatar(actor, target) || CanRestrict(actor, target)
}

// SetAvatar 把 userID 的头像换成 image（存好的图片地址），为空是去掉。动别人的头像写管理日志。
func (s *Service) SetAvatar(ctx context.Context, actor *ent.User, userID int, image string) error {
	watch, err := s.watchPics(ctx, actor, false)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(tx *ent.Tx) error {
		cur, err := tx.User.Get(ctx, userID)
		if ent.IsNotFound(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if image != "" && !CanSetAvatar(actor, cur) || !CanClearAvatar(actor, cur) {
			return ErrForbidden
		}
		if cur.Avatar == image {
			return nil
		}
		if err := tx.User.UpdateOneID(userID).SetAvatar(image).Exec(ctx); err != nil {
			return err
		}
		if actor.ID == userID {
			return s.queueAvatar(ctx, tx, watch, cur, image)
		}
		action := modlog.ActionUserAvatar
		if image == "" {
			action = modlog.ActionUserAvatarOff
		}
		return s.writeLog(ctx, tx, actor, modLog{action: action, targetUser: userID, subject: cur.Username})
	})
}
