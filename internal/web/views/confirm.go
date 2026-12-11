package views

import (
	"time"

	"sunkenstar/internal/ent"
)

// ConfirmTTL 是证明一次是本人管多久。
const ConfirmTTL = 15 * time.Minute

// 确认页上两个输入框的名字。和原来那个请求的字段放在同一个表单里，所以起得不会重名。
const (
	ConfirmPassword = "confirm_password"
	ConfirmCode     = "confirm_code"
)

// ConfirmData 是要紧的操作之前确认是本人的页面（见 web 包 confirm.go）。
type ConfirmData struct {
	User   *ent.User
	What   string      // 要做的事
	Action string      // 原来那个请求的地址，输完密码接着提交给它
	Fields [][2]string // 原来填的东西，放在隐藏字段里
	Back   string      // 不做了回哪
	Code   bool        // 打开了两步验证，还要填验证码
	Errors map[string]string
}
