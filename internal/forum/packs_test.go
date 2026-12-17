package forum_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"sunkenstar/internal/forum"
	"sunkenstar/internal/theme"
)

func TestPacks(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, cat := register(t, s, "站长"), register(t, s, "阿猫")
		pack := func(name, css string) string { return "/* 名字: " + name + "\n基于: tide */\n" + css }

		if _, _, err := s.InstallPack(ctx, cat, pack("深海", ".a{}")); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通人不能装：%v", err)
		}
		if _, _, err := s.InstallPack(ctx, admin, ".a{}"); !errors.Is(err, theme.ErrPackHead) {
			t.Errorf("不是风格包：%v", err)
		}
		a, old, err := s.InstallPack(ctx, admin, pack("深海", ".a{}"))
		if err != nil || old != nil {
			t.Fatal(err, old)
		}
		if css, err := s.PackCSS(ctx, a.ID); err != nil || !strings.HasSuffix(css, ".a{}") {
			t.Errorf("样式：%q %v", css, err)
		}
		if err := s.SetDefaultPack(ctx, cat, a.ID); !errors.Is(err, forum.ErrForbidden) {
			t.Errorf("普通人不能改默认的：%v", err)
		}
		if err := s.SetDefaultPack(ctx, admin, "x0000000000"); !errors.Is(err, forum.ErrNotFound) {
			t.Errorf("没有的不能当默认：%v", err)
		}
		if err := s.SetDefaultPack(ctx, admin, a.ID); err != nil {
			t.Fatal(err)
		}

		// 名字一样的是更新，还是默认的那个
		b, old, err := s.InstallPack(ctx, admin, pack("深海", ".b{}"))
		if err != nil || old == nil || old.Hash != a.Hash || b.ID != a.ID || b.Hash == a.Hash {
			t.Fatalf("更新：%+v %+v %v", b, old, err)
		}
		if ps, _ := s.Packs(ctx); len(ps.Items) != 1 || ps.Items[0].Hash != b.Hash || ps.Default != a.ID {
			t.Errorf("更新以后：%+v", ps)
		}
		for i := 1; i < forum.MaxPacks; i++ {
			if _, _, err := s.InstallPack(ctx, admin, pack(fmt.Sprint("第", i), "")); err != nil {
				t.Fatal(err)
			}
		}
		_, _, err = s.InstallPack(ctx, admin, pack("多的", ""))
		formErr(t, err, "pack", "err.pack_many")

		if _, err := s.DeletePack(ctx, cat, a.ID); !errors.Is(err, forum.ErrForbidden) {
			t.Errorf("普通人不能删：%v", err)
		}
		if gone, err := s.DeletePack(ctx, admin, a.ID); err != nil || gone.Name != "深海" {
			t.Fatal(gone, err)
		}
		if ps, _ := s.Packs(ctx); len(ps.Items) != forum.MaxPacks-1 || ps.Default != "" {
			t.Errorf("删掉以后：%+v", ps)
		}
		if css, _ := s.PackCSS(ctx, a.ID); css != "" {
			t.Errorf("删掉以后还有样式：%q", css)
		}
		if n, err := s.DB().Setting.Query().Count(ctx); err != nil || n < forum.MaxPacks { // 名单一行，每个包一行，删掉的那行没了
			t.Errorf("设置有 %d 行 %v", n, err)
		}
		if _, err := s.DeletePack(ctx, admin, a.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Errorf("删两次：%v", err)
		}
	})
}
