package forum_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"sunkenstar/internal/ent/changelog"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func TestHeroArt(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "admin")
		mod := register(t, s, "mod")
		if _, err := s.SetRole(ctx, admin, mod.ID, user.RoleModerator); err != nil {
			t.Fatal(err)
		}
		mod, _ = s.DB().User.Get(ctx, mod.ID)

		// 没设置过：没有插画，布局和焦点是默认值。
		art, err := s.HeroArt(ctx)
		if err != nil || art.On() || art.Layout != forum.HeroSide || art.Focus != forum.FocusTop {
			t.Fatalf("默认值：%+v %v", art, err)
		}

		// 只有管理员能改，版主也不行。
		img := "/uploads/2026/12/0123456789abcdef0123456789abcdef.webp"
		_, err = s.SetHeroArt(ctx, mod, forum.HeroArt{Image: img})
		wantErr(t, err, forum.ErrForbidden)
		_, err = s.SetHeroArt(ctx, nil, forum.HeroArt{Image: img})
		wantErr(t, err, forum.ErrForbidden)

		got, err := s.SetHeroArt(ctx, admin, forum.HeroArt{
			Image: "  " + img + " ", Layout: forum.HeroCover, Focus: forum.FocusCenter,
			Credit: " 画师 · 星野 ", CreditURL: "https://example.com/@hoshino",
		})
		if err != nil {
			t.Fatal(err)
		}
		want := forum.HeroArt{Image: img, Layout: forum.HeroCover, Focus: forum.FocusCenter, Credit: "画师 · 星野", CreditURL: "https://example.com/@hoshino"}
		if got != want {
			t.Fatalf("整理后的设置：%+v", got)
		}
		// 刚改完马上能读到（缓存清掉了）。
		if art, err = s.HeroArt(ctx); err != nil || art != want {
			t.Fatalf("读回来：%+v %v", art, err)
		}
		// 改设置会写变更日志，备份和以后的同步都靠它。
		n, err := s.DB().ChangeLog.Query().Where(changelog.Entity("Setting")).Count(ctx)
		if err != nil || n != 1 {
			t.Fatalf("变更日志：%d %v", n, err)
		}

		// 外链只能是 https（页面的内容安全策略只允许 https 图片）。
		for _, ok := range []string{"https://img.example.com/a.png", "https://example.com/x?y=1#z"} {
			if _, err := s.SetHeroArt(ctx, admin, forum.HeroArt{Image: ok}); err != nil {
				t.Fatalf("%q 应该能用：%v", ok, err)
			}
		}
		bad := []forum.HeroArt{
			{Image: "http://example.com/a.png"},
			{Image: "javascript:alert(1)"},
			{Image: "//example.com/a.png"},
			{Image: "https://user:pw@example.com/a.png"},
			{Image: "https://example.com/a b.png"},
			{Image: "https://example.com/" + strings.Repeat("a", 1000)},
			{Image: "/uploads/../config.env"},
			{Image: "/uploads/2026/12/abc.png"},
			{Image: "/static/app.css"},
		}
		for _, a := range bad {
			_, err := s.SetHeroArt(ctx, admin, a)
			var fe forum.FormError
			if !errors.As(err, &fe) || fe["image"] != "err.hero_image" {
				t.Fatalf("%q 不该能用：%v", a.Image, err)
			}
		}
		for _, c := range []struct {
			art   forum.HeroArt
			field string
		}{
			{forum.HeroArt{Image: img, Layout: "left"}, "layout"},
			{forum.HeroArt{Image: img, Focus: "middle"}, "focus"},
			{forum.HeroArt{Image: img, Credit: strings.Repeat("名", 61)}, "credit"},
			{forum.HeroArt{Image: img, Credit: "第一行\n第二行"}, "credit"},
			{forum.HeroArt{Image: img, CreditURL: "javascript:alert(1)"}, "credit_url"},
			{forum.HeroArt{Image: img, CreditURL: "example.com"}, "credit_url"},
		} {
			_, err := s.SetHeroArt(ctx, admin, c.art)
			var fe forum.FormError
			if !errors.As(err, &fe) || fe[c.field] == "" {
				t.Fatalf("%+v 应该在 %s 报错：%v", c.art, c.field, err)
			}
		}
		// 署名可以是 60 个字，链接可以是 http。
		if _, err := s.SetHeroArt(ctx, admin, forum.HeroArt{Image: img, Credit: strings.Repeat("名", 60), CreditURL: "http://example.com/"}); err != nil {
			t.Fatal(err)
		}
		// 出错时什么都没改。
		if art, _ = s.HeroArt(ctx); art.Credit != strings.Repeat("名", 60) {
			t.Fatalf("出错时不该改设置：%+v", art)
		}

		// 去掉插画：署名一起清掉，布局和焦点留着；这一行也删掉了。
		got, err = s.SetHeroArt(ctx, admin, forum.HeroArt{Layout: forum.HeroCover, Focus: forum.FocusBottom, Credit: "留不住"})
		if err != nil || got.On() || got.Credit != "" {
			t.Fatalf("去掉插画：%+v %v", got, err)
		}
		if art, _ = s.HeroArt(ctx); art.On() {
			t.Fatalf("去掉以后还有插画：%+v", art)
		}
		if n, _ := s.DB().Setting.Query().Where(setting.Key("hero")).Count(ctx); n != 0 {
			t.Fatalf("去掉插画以后这一行应该删掉：%d", n)
		}

		// 存的值坏了：首页照常显示（没有插画），同时报告错误。
		if err := s.DB().Setting.Create().SetKey("hero").SetValue("{坏了").Exec(ctx); err != nil {
			t.Fatal(err)
		}
		fresh := forum.New(s.DB(), s.Dialect()) // 新的 Service 没有缓存
		if art, err = fresh.HeroArt(ctx); err == nil || art.On() || art.Layout != forum.HeroSide {
			t.Fatalf("坏掉的值：%+v %v", art, err)
		}
		// 不认识的布局和焦点按默认值显示。
		if err := s.DB().Setting.Update().Where(setting.Key("hero")).SetValue(`{"image":"` + img + `","layout":"x","focus":"y"}`).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		fresh = forum.New(s.DB(), s.Dialect())
		if art, err = fresh.HeroArt(ctx); err != nil || !art.On() || art.Layout != forum.HeroSide || art.Focus != forum.FocusTop {
			t.Fatalf("不认识的布局：%+v %v", art, err)
		}
	})
}
