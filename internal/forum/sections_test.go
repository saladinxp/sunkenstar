package forum_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

func boardSlugs(bs []*ent.Board) []string {
	var out []string
	for _, b := range bs {
		out = append(out, b.Slug)
	}
	return out
}

func TestSections(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		mk := func(slug string, pos, sec int) *ent.Board {
			t.Helper()
			b, err := s.CreateBoardIn(ctx, forum.BoardInput{Slug: slug, Name: slug, Position: pos, Section: sec})
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		_, err := s.CreateSection(ctx, "  ", 0)
		formErr(t, err, "name", "err.name_empty")
		_, err = s.CreateSection(ctx, strings.Repeat("长", 31), 0)
		formErr(t, err, "name", "err.section_name")
		media, err := s.CreateSection(ctx, " 影音  娱乐 ", 0)
		if err != nil {
			t.Fatal(err)
		}
		if media.Name != "影音 娱乐" || media.Position != 10 {
			t.Fatalf("%+v", media)
		}
		_, err = s.CreateSection(ctx, "影音 娱乐", 0)
		formErr(t, err, "name", "err.section_taken")
		site, err := s.CreateSection(ctx, "站务", 0)
		if err != nil || site.Position != 20 {
			t.Fatal(site, err)
		}
		mk("late", 1, site.ID)
		mk("m2", 20, media.ID)
		mk("m1", 10, media.ID)
		loose := mk("loose", 99, 0)
		_, err = s.CreateBoardIn(ctx, forum.BoardInput{Slug: "bad", Name: "bad", Section: 9999})
		formErr(t, err, "section", "err.section_missing")
		order := func(want ...string) {
			t.Helper()
			bs, err := s.Boards(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if got := boardSlugs(bs); !slices.Equal(got, want) {
				t.Errorf("顺序 %v，该是 %v", got, want)
			}
		}
		order("loose", "m1", "m2", "late")
		// 改顺序，两个分区换过来
		if _, err := s.UpdateSection(ctx, site.ID, "站务公告", 5); err != nil {
			t.Fatal(err)
		}
		order("loose", "late", "m1", "m2")
		_, err = s.UpdateSection(ctx, site.ID, "影音 娱乐", 5)
		formErr(t, err, "name", "err.section_taken")
		if _, err := s.UpdateSection(ctx, 9999, "没有", 5); !errors.Is(err, forum.ErrNotFound) {
			t.Error(err)
		}
		// 把版块放进分区、拿出来
		if _, err := s.UpdateBoard(ctx, loose.ID, forum.BoardInput{Name: "loose", Position: 15, Section: media.ID}); err != nil {
			t.Fatal(err)
		}
		order("late", "m1", "loose", "m2")
		// 删分区：版块都还在，变成没有分区
		if err := s.DeleteSection(ctx, media.ID); err != nil {
			t.Fatal(err)
		}
		order("m1", "loose", "m2", "late")
		bs, _ := s.Boards(ctx)
		if bs[0].SectionID != 0 || bs[3].SectionID != site.ID {
			t.Errorf("删分区以后：%v %v", bs[0].SectionID, bs[3].SectionID)
		}
		if err := s.DeleteSection(ctx, media.ID); !errors.Is(err, forum.ErrNotFound) {
			t.Error(err)
		}
	})
}
