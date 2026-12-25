package forum_test

import (
	"context"
	"errors"
	"testing"

	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/forum"
)

// TestCaptchaSettings 测人机验证的开关：默认注册和找回密码、只有管理员能改、存进去读出来一样、改回默认不占一行。
func TestCaptchaSettings(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, _ := setup(t, s)
		alice := register(t, s, "alice")
		c, err := s.CaptchaSettings(ctx)
		if err != nil || c != (forum.CaptchaSettings{Register: true, Forgot: true}) {
			t.Fatalf("默认设置 %+v %v", c, err)
		}
		if !c.On(forum.CaptchaRegister) || !c.On(forum.CaptchaForgot) || c.On(forum.CaptchaLogin) || c.On(forum.CaptchaThread) || c.On("reply") || !c.On(forum.CaptchaLoginLink) {
			t.Errorf("On：%+v", c)
		}
		// 发登录链接跟着找回密码那一项。
		if (forum.CaptchaSettings{Login: true}).On(forum.CaptchaLoginLink) || !(forum.CaptchaSettings{Forgot: true}).On(forum.CaptchaLoginLink) {
			t.Error("发登录链接要跟着找回密码那一项")
		}
		if err := s.SetCaptchaSettings(ctx, alice, forum.CaptchaSettings{}); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通成员改设置 %v", err)
		}
		for _, want := range []forum.CaptchaSettings{
			{},                          // 哪儿都不验证也要存下来，不能变回默认
			{Login: true, Thread: true}, // 只验证登录和发新主题
			{Register: true, Forgot: true, Login: true, Thread: true},
		} {
			if err := s.SetCaptchaSettings(ctx, admin, want); err != nil {
				t.Fatal(err)
			}
			if got, err := s.CaptchaSettings(ctx); err != nil || got != want {
				t.Errorf("存了 %+v 读出来 %+v %v", want, got, err)
			}
		}
		if err := s.SetCaptchaSettings(ctx, admin, forum.CaptchaSettings{Register: true, Forgot: true}); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.DB().Setting.Query().Where(setting.KeyNotIn("links.cards", "pics")).Count(ctx); n != 0 { // 链接卡片、星图这两行是新装的站自带的
			t.Errorf("改回默认还占着 %d 行", n)
		}
		if got := forum.CaptchaSettingsOf([]string{"login", "reply", "thread", "login"}); got != (forum.CaptchaSettings{Login: true, Thread: true}) {
			t.Errorf("CaptchaSettingsOf：%+v", got)
		}
	})
}
