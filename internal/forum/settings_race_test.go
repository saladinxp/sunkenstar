package forum_test

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"

	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/forum"
)

// 一个设置第一次存的时候好几个人同时存，都要存得上；同时算的数一个也不能少。
func TestSettingsTogether(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		u, err := s.Register(ctx, "站长", "boss@example.com", "password123", "")
		if err != nil {
			t.Fatal(err)
		}
		together := func(what string, do func(i int) error) {
			t.Helper()
			var wg sync.WaitGroup
			errs := make([]error, 8)
			for i := range errs {
				wg.Go(func() { errs[i] = do(i) })
			}
			wg.Wait()
			if err := errors.Join(errs...); err != nil {
				t.Errorf("%s：%v", what, err)
			}
		}
		for round := range 5 {
			together("同时存去哪买", func(i int) error {
				return s.SetTopupShop(ctx, u, forum.TopupShop{URL: "https://example.com/" + strconv.Itoa(i), Note: strconv.Itoa(i)})
			})
			got, err := s.TopupShop(ctx)
			if err != nil || got.URL != "https://example.com/"+got.Note {
				t.Errorf("存成了两个人各一半：%+v %v", got, err)
			}
			together("同时清掉", func(int) error { return s.SetTopupShop(ctx, u, forum.TopupShop{}) })
			if n := s.DB().Setting.Query().Where(setting.KeyHasPrefix("topup.")).CountX(ctx); n != 0 {
				t.Fatalf("第 %d 回：清掉以后还有 %d 行", round, n)
			}
		}
	})
}

// 同名的分区、同一个代号的版块好几个人同时建（或者一个人连点了几下）：只成一个，其余的说"已经有了"，不能是没料到的错。
func TestCreateTogether(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		for round := range 5 {
			n := strconv.Itoa(round)
			for _, c := range []struct {
				what, field string
				do          func() error
			}{
				{"分区", "name", func() error { _, err := s.CreateSection(ctx, "分区"+n, 1); return err }},
				{"版块", "slug", func() error { _, err := s.CreateBoard(ctx, "b"+n, "版块"+n, "", "teal", 1); return err }},
			} {
				var wg sync.WaitGroup
				errs := make([]error, 8)
				for i := range errs {
					wg.Go(func() { errs[i] = c.do() })
				}
				wg.Wait()
				made := 0
				for _, err := range errs {
					var fe forum.FormError
					if err == nil {
						made++
					} else if !errors.As(err, &fe) || fe[c.field] == "" {
						t.Errorf("同时建%s：%v", c.what, err)
					}
				}
				if made != 1 {
					t.Errorf("同时建%s：建成了 %d 个", c.what, made)
				}
			}
		}
	})
}
