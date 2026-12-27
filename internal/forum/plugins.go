package forum

import (
	"context"
	"slices"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
)

// 官方插件：论坛自带的、不是每个站都用得上的功能。都默认关闭，后台"插件"页一个一个打开；
// 关掉以后入口和页面都没有了，存着的东西留着，再打开还在。
//
// 别人写的不走这里，走外接应用（见 apps.go）：不在程序里跑别人的代码。
//
// 加一个新的：在 Plugins 里登记代号，配上 plugin.<代号> 和 plugin.<代号>_hint 两段文案；
// 它的页面自己看 PluginOn，没开就当没有这一页；要设置的，后台放在 /admin/plugins/<代号>。

const (
	PluginShop  = "shop"  // 星砂商城（见 shop.go）
	PluginTopup = "topup" // 星砂充值：星砂可以买（见 topup.go）
	PluginVIP   = "vip"   // 会员：会员版块和名字旁边的标志（见 vip.go）
)

// Plugins 是全部官方插件，后台按这个顺序列。
var Plugins = []string{PluginShop, PluginTopup, PluginVIP}

const pluginKey = "plugin." // 后面跟代号，值是 "1" 就是开着

// PluginOn 表示官方插件 key 开着。
func (s *Service) PluginOn(ctx context.Context, key string) (bool, error) {
	v, err := s.setting(ctx, pluginKey+key)
	return v == "1", err
}

// SetPlugin 打开或者关掉一个官方插件，只有管理员能动。
func (s *Service) SetPlugin(ctx context.Context, actor *ent.User, key string, on bool) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	if !slices.Contains(Plugins, key) {
		return ErrNotFound
	}
	v := ""
	if on {
		v = "1"
	}
	was, err := s.PluginOn(ctx, key)
	if err != nil {
		return err
	}
	var ch []SetChange
	if was != on {
		ch = []SetChange{OnOff("plugin."+key, was, on)}
	}
	return s.saveSettings(ctx, actor, "plugins", ch, pluginKey+key, v)
}
