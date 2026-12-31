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
