package forum_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/userbadge"
	"sunkenstar/internal/forum"
	"sunkenstar/internal/i18n"
)

// 站长自己做的勋章：只有管理员能做、改、发、收回、删；发给好几个人时有一个名字不对就一个都不发；
// 改了以后拿到的人那里跟着变，排在自带的前面，银和金的在楼层头部；写进管理日志；删掉以后都没有了。
func TestSiteBadges(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin := register(t, s, "站长")
		cat := register(t, s, "阿猫")
		dog := register(t, s, "Dog_1")
		in := forum.SiteBadgeInput{Name: "  内测   功臣 ", About: "提过有用的意见", Tier: "bronze", Glyph: "rocket"}

		if _, err := s.SaveSiteBadge(ctx, cat, 0, in); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通人不能做勋章：%v", err)
		}
		b, err := s.SaveSiteBadge(ctx, admin, 0, in)
		if err != nil {
			t.Fatal(err)
		}
		if b.Name != "内测 功臣" || b.Tier != forum.TierBronze || b.Glyph != "rocket" || b.Group != forum.BadgeGroupSite {
			t.Fatalf("做出来的勋章：%+v", b)
		}
		for _, bad := range []struct {
			in         forum.SiteBadgeInput
			field, key string
		}{
			{forum.SiteBadgeInput{Name: " ", Tier: "gold"}, "name", "err.badge_name"},
			{forum.SiteBadgeInput{Name: strings.Repeat("长", forum.MaxSiteBadgeName+1), Tier: "gold"}, "name", i18n.With("err.badge_name_long", "12")},
			{forum.SiteBadgeInput{Name: "一", About: strings.Repeat("长", forum.MaxSiteBadgeAbout+1), Tier: "gold"}, "about", i18n.With("err.badge_about_long", "100")},
			{forum.SiteBadgeInput{Name: "一", Tier: "钻石"}, "tier", "err.badge_tier"},
			{forum.SiteBadgeInput{Name: "一", Tier: "gold", Image: "javascript:alert(1)"}, "image", "err.hero_image"},
		} {
			_, err := s.SaveSiteBadge(ctx, admin, 0, bad.in)
			formErr(t, err, bad.field, bad.key)
		}

		// 发
		_, err = s.GiveBadge(ctx, cat, b.Site, "阿猫")
		if !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通人不能发：%v", err)
		}
		_, err = s.GiveBadge(ctx, admin, b.Site, " ，\n")
		formErr(t, err, "to", "err.badge_to")
		_, err = s.GiveBadge(ctx, admin, b.Site, "阿猫 没这个人 也没有")
		formErr(t, err, "to", i18n.With("err.badge_no_user", "没这个人 · 也没有"))
		_, err = s.GiveBadge(ctx, admin, b.Site, "阿猫"+manyNames(forum.MaxBadgeNames))
		formErr(t, err, "to", i18n.With("err.badge_to_many", "100"))
		if got := badgeKeys(t, s, cat); !slices.Equal(got, []string{forum.BadgePioneer}) {
			t.Fatalf("有一个名字不对就一个都不发：%v", got)
		}
		if n, err := s.GiveBadge(ctx, admin, b.Site, "@阿猫，dog_1、阿猫\nDOG_1"); err != nil || n != 2 {
			t.Fatalf("发给两个人：%d %v", n, err)
		}
		if n, err := s.GiveBadge(ctx, admin, b.Site, "阿猫"); err != nil || n != 0 {
			t.Fatalf("已经有的跳过：%d %v", n, err)
		}
		if _, err := s.GiveBadge(ctx, admin, b.Site+99, "阿猫"); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("没有这枚勋章：%v", err)
		}
		if got := badgeKeys(t, s, cat); !slices.Equal(got, []string{b.Key, forum.BadgePioneer}) {
			t.Fatalf("本站的排在自带的前面：%v", got)
		}
		recent, err := s.RecentBadges(ctx, cat.ID, 10)
		if err != nil || !slices.ContainsFunc(recent, func(e forum.EarnedBadge) bool { return e.Name == "内测 功臣" && !e.Seen }) {
			t.Fatalf("算进新勋章：%+v %v", recent, err)
		}
		if h, err := s.SiteBadgeHolders(ctx, b.Site); err != nil || len(h) != 2 || h[0].User == nil {
			t.Fatalf("都有谁：%+v %v", h, err)
		}
		if n, err := s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionBadgeGive)).Count(ctx); err != nil || n != 2 {
			t.Fatalf("发给谁记进管理日志：%d %v", n, err)
		}

		// 铜的不放在楼层头部，改成金的就有了，拿到的人那里跟着变。
		icons, err := s.BadgeIcons(ctx, []int{cat.ID}, 3)
		if err != nil || len(icons[cat.ID]) != 1 || icons[cat.ID][0].Key != forum.BadgePioneer {
			t.Fatalf("楼层头部：%+v %v", icons, err)
		}
		in.Name, in.Tier, in.Glyph, in.Image = "大功臣", "gold", "没这个图案", "/uploads/2026/12/0123456789abcdef0123456789abcdef.png"
		if _, err := s.SaveSiteBadge(ctx, admin, b.Site, in); err != nil {
			t.Fatal(err)
		}
		icons, err = s.BadgeIcons(ctx, []int{cat.ID}, 3)
		if err != nil || len(icons[cat.ID]) != 2 || icons[cat.ID][0].Name != "大功臣" || icons[cat.ID][0].Image != in.Image || icons[cat.ID][0].Glyph != "star" {
			t.Fatalf("改了以后的楼层头部：%+v %v", icons, err)
		}
		if _, err := s.SaveSiteBadge(ctx, admin, b.Site+99, in); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("改一枚没有的：%v", err)
		}

		// 导出的个人数据里写名字，不写代号
		var buf bytes.Buffer
		if err := s.ExportData(ctx, reload(t, s, cat), &buf, nil); err != nil {
			t.Fatal(err)
		}
		if got := zipFile(t, buf.Bytes(), "badges.json"); !strings.Contains(got, "大功臣") || strings.Contains(got, b.Key) {
			t.Fatalf("导出的勋章：%s", got)
		}

		// 收回
		if err := s.TakeBadge(ctx, cat, b.Site, dog.ID); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通人不能收回：%v", err)
		}
		for range 2 { // 第二次他已经没有了，不再记日志
			if err := s.TakeBadge(ctx, admin, b.Site, dog.ID); err != nil {
				t.Fatal(err)
			}
		}
		if got := badgeKeys(t, s, dog); slices.Contains(got, b.Key) {
			t.Fatalf("收回了：%v", got)
		}
		l, err := s.DB().ModLog.Query().Where(modlog.ActionEQ(modlog.ActionBadgeTake)).All(ctx)
		if err != nil || len(l) != 1 || l[0].Detail != "大功臣" || l[0].Subject != "Dog_1" {
			t.Fatalf("收回记进管理日志：%+v %v", l, err)
		}

		// 删
		if _, err := s.DeleteSiteBadge(ctx, cat, b.Site); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("普通人不能删：%v", err)
		}
		if _, err := s.DeleteSiteBadge(ctx, admin, b.Site); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.DB().UserBadge.Query().Where(userbadge.Badge(b.Key)).Count(ctx); n != 0 {
			t.Fatalf("删掉以后还剩 %d 个人有", n)
		}
		if _, err := s.DeleteSiteBadge(ctx, admin, b.Site); !errors.Is(err, forum.ErrNotFound) {
			t.Fatalf("再删一次：%v", err)
		}
		// 新做的不会用回删掉的那个号，不然以前的记录会算到它头上。
		next, err := s.SaveSiteBadge(ctx, admin, 0, forum.SiteBadgeInput{Name: "新的", Tier: "silver", Glyph: "moon"})
		if err != nil || next.Site == b.Site {
			t.Fatalf("号用回去了：%+v %v", next, err)
		}

		// 最多这么多枚
		var add []*ent.SiteBadgeCreate
		for i := range forum.MaxSiteBadges - 1 {
			add = append(add, s.DB().SiteBadge.Create().SetName("第"+strconv.Itoa(i)))
		}
		if err := s.DB().SiteBadge.CreateBulk(add...).Exec(ctx); err != nil {
			t.Fatal(err)
		}
		_, err = s.SaveSiteBadge(ctx, admin, 0, forum.SiteBadgeInput{Name: "多了", Tier: "gold"})
		formErr(t, err, "name", i18n.With("err.badge_many", "50"))
	})
}

func manyNames(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString(" u" + strconv.Itoa(i))
	}
	return b.String()
}

func zipFile(t *testing.T, data []byte, name string) string {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := z.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
