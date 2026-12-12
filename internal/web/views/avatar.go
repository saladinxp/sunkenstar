package views

import (
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// AvatarData 是换头像的页面。
type AvatarData struct {
	User   *ent.User // 换谁的：自己，或者机器人账号（管理员换）
	Self   bool
	Upload bool // 站里开着图片上传
	MaxMB  int
	Done   bool   // 刚换好
	Err    string // 没换成的原因（已经是写好的文案）
}

// back 是从这一页回去的地方：自己的回账号设置，机器人的回 API 令牌页。
func (d AvatarData) back() string {
	if d.Self {
		return "/settings"
	}
	return "/admin/api#list"
}

func avatarURL(name string) string { return userURL(name) + "/avatar" }

// AvatarURL 是给处理函数用的 avatarURL。
func AvatarURL(name string) string { return avatarURL(name) }

// canSetAvatar 表示看的人能给 u 换头像，换头像的入口才显示。关着图片上传时，只有传过的能进去去掉。
func canSetAvatar(p Page, u *ent.User) bool {
	return forum.CanSetAvatar(p.User, u) && (p.UploadMax > 0 || u.Avatar != "")
}
