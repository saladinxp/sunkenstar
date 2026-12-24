package forum_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"sunkenstar/internal/forum"
)

func TestLinkCards(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		r := newNoteRig(t, s)
		if on, err := s.LinkCardsOn(ctx); err != nil || !on {
			t.Fatalf("新装的站默认开着：%v %v", on, err)
		}
		if err := s.SetLinkCards(ctx, r.cat, false); !errors.Is(err, forum.ErrForbidden) {
			t.Fatalf("会员改了站长的开关：%v", err)
		}
		if err := s.SetLinkCards(ctx, r.boss, false); err != nil {
			t.Fatal(err)
		}
		if on, _ := s.LinkCardsOn(ctx); on {
			t.Fatal("没关掉")
		}

		const a, b = "https://example.com/a", "https://example.com/b"
		look := func(link string) (title string, again bool) {
			t.Helper()
			cs, err := s.LinkCards(ctx, []string{link, a, a})
			if err != nil {
				t.Fatal(err)
			}
			c := cs[forum.LinkHash(link)]
			if c != nil {
				title = c.Title
			}
			return title, s.LinkRefetch(c)
		}
		if _, again := look(a); !again {
			t.Fatal("没抓过的该去抓")
		}
		// 连不上：隔一阵再试，三次以后不试了
		for i, wait := range []time.Duration{10 * time.Minute, 3 * time.Hour, 3 * 24 * time.Hour} {
			if _, err := s.LinkCardLater(ctx, a); err != nil {
				t.Fatal(err)
			}
			r.pass(wait - time.Second)
			if _, again := look(a); again {
				t.Fatalf("第 %d 次：没到时间就要再试", i+1)
			}
			r.pass(time.Second)
			if _, again := look(a); !again {
				t.Fatalf("第 %d 次：到时间该再试", i+1)
			}
		}
		if _, err := s.LinkCardLater(ctx, a); err != nil {
			t.Fatal(err)
		}
		r.pass(1000 * time.Hour)
		if _, again := look(a); again {
			t.Fatal("试够了还要试")
		}
		// 抓到了
		if c, err := s.SaveLinkCard(ctx, b, "标题", "简介", "/uploads/x.jpg"); err != nil || c.About != "简介" || c.Image != "/uploads/x.jpg" || c.URL != b {
			t.Fatalf("%+v %v", c, err)
		}
		if title, again := look(b); title != "标题" || again {
			t.Fatalf("%q %v", title, again)
		}
		// 标题里有禁止词的不做卡片，也不再抓
		if _, err := s.SetWordRules(ctx, r.boss, forum.WordRules{Block: []string{"代开发票"}}); err != nil {
			t.Fatal(err)
		}
		if c, err := s.SaveLinkCard(ctx, "https://example.com/ad", "专业代开发票", "", ""); err != nil || c.Title != "" {
			t.Fatalf("%+v %v", c, err)
		}
		if _, again := look("https://example.com/ad"); again {
			t.Fatal("还要再抓")
		}
	})
}
