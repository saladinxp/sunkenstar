package forum_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/forum"
)

func appIn(scopes ...string) forum.AppInput {
	return forum.AppInput{Name: "小卖部", HomeURL: "https://shop.example", Callbacks: "https://shop.example/cb", Scopes: scopes}
}

func newApp(t *testing.T, s *forum.Service, boss *ent.User, in forum.AppInput) (string, *ent.App) {
	t.Helper()
	key, a, err := s.CreateApp(context.Background(), boss, in)
	if err != nil {
		t.Fatal(err)
	}
	return key, a
}

func TestApps(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		boss, _ := setup(t, s)
		bob := register(t, s, "bob")

		if _, _, err := s.CreateApp(ctx, bob, appIn()); !errors.Is(err, forum.ErrForbidden) {
			t.Fatal("普通会员也能接应用", err)
		}
		for field, in := range map[string]forum.AppInput{
			"name":      {HomeURL: "https://a.example"},
			"home":      {Name: "x", HomeURL: "http://a.example"},
			"callbacks": {Name: "x", HomeURL: "https://a.example", Callbacks: "javascript:alert(1)"},
			"cap":       {Name: "x", HomeURL: "https://a.example", CoinCap: -1},
		} {
			_, _, err := s.CreateApp(ctx, boss, in)
			var fe forum.FormError
			if !errors.As(err, &fe) || fe[field] == "" {
				t.Errorf("%s 填错了也接上了：%v", field, err)
			}
		}

		in := appIn(forum.ScopePost, "nope", forum.ScopeCoins)
		key, a := newApp(t, s, boss, in)
		if !strings.HasPrefix(key, forum.AppKeyPrefix) || !strings.HasSuffix(key, a.Tail) || strings.Contains(a.KeyHash, key) {
			t.Fatalf("%q %+v", key, a)
		}
		if got := forum.AppScopesOf(a); !slices.Equal(got, []string{forum.ScopeCoins, forum.ScopePost}) {
			t.Fatal("权限不对：", got)
		}
		if a.Edges.Poster == nil || !a.Edges.Poster.Bot || a.Edges.Poster.Username != "小卖部" {
			t.Fatal("勾了发帖没有机器人账号：", a.Edges.Poster)
		}
		works := func(key string) bool {
			t.Helper()
			x, err := s.AppOfKey(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			return x != nil && x.ID == a.ID
		}
		if !works(key) || works(key+"x") || works("") || works(a.KeyHash) {
			t.Fatal("密钥认得不对")
		}
		// 应用的密钥和 API 令牌各认各的。
		if x, _ := s.APITokenOf(ctx, key); x != nil {
			t.Fatal("应用的密钥当成了 API 令牌")
		}
		if tok, _, err := s.CreateAPIToken(ctx, boss, forum.APITokenInput{Name: "x", Scopes: []string{forum.ScopeCoins, forum.ScopeMembers, forum.ScopePost}}); err != nil || works(tok) {
			t.Fatal(err)
		} else if x, _ := s.APITokenOf(ctx, tok); !slices.Equal(forum.TokenScopes(x), []string{forum.ScopePost}) {
			t.Fatal("API 令牌勾到了应用的权限：", forum.TokenScopes(x))
		}

		if _, err := s.SetAppOff(ctx, boss, a.ID, true); err != nil || works(key) {
			t.Fatal("停用了还能用", err)
		}
		if x, _ := s.AppByClient(ctx, a.ClientID); x != nil {
			t.Fatal("停用了还能登录")
		}
		if _, err := s.SetAppOff(ctx, boss, a.ID, false); err != nil || !works(key) {
			t.Fatal(err)
		}
		key2, _, err := s.RotateApp(ctx, boss, a.ID)
		if err != nil || works(key) || !works(key2) {
			t.Fatal("换密钥不对", err)
		}

		// 生成密钥的人不再是管理员：密钥作废，应用和会员的同意还在，别的管理员换一把接着用。
		if err := s.AllowApp(ctx, bob, a); err != nil {
			t.Fatal(err)
		}
		alice := register(t, s, "alice2")
		if alice, err = s.SetRole(ctx, boss, alice.ID, user.RoleAdmin); err != nil {
			t.Fatal(err)
		}
		key3, _, err := s.RotateApp(ctx, alice, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.SetRole(ctx, boss, alice.ID, user.RoleMember); err != nil {
			t.Fatal(err)
		}
		if a, err = s.App(ctx, a.ID); err != nil || a.Tail != "" || !s.AppKeyLost(a) || works(key3) {
			t.Fatalf("不是管理员了密钥还能用：%+v %v", a, err)
		}
		key4, _, err := s.RotateApp(ctx, boss, a.ID)
		if err != nil || !works(key4) {
			t.Fatal(err)
		}
		if g, _ := s.Grant(ctx, bob.ID, a.ID); !forum.GrantHas(g, forum.ScopeCoins) {
			t.Fatal("会员的同意没了")
		}

		if _, err := s.DeleteApp(ctx, boss, a.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := s.App(ctx, a.ID); !errors.Is(err, forum.ErrNotFound) || works(key4) {
			t.Fatal("删了还在", err)
		}
	})
}

func TestAppCoins(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Now().Truncate(time.Second)
		s.Now = func() time.Time { return now }
		boss, _ := setup(t, s)
		bob := register(t, s, "bob")
		if _, err := s.AdjustCoins(ctx, boss, bob.ID, 100, ""); err != nil {
			t.Fatal(err)
		}
		in := appIn(forum.ScopeCoins)
		in.CoinCap = 50
		_, a := newApp(t, s, boss, in)
		do := func(amount int, key string) (int, bool, error) {
			t.Helper()
			x, again, err := s.AppCoins(ctx, a, bob.ID, amount, key, "买 东西")
			if err != nil {
				return 0, again, err
			}
			return x.Balance, again, nil
		}

		if _, _, err := do(-10, "k1"); !errors.Is(err, forum.ErrAppGrant) {
			t.Fatal("没同意过也能扣", err)
		}
		if err := s.AllowApp(ctx, bob, a); err != nil {
			t.Fatal(err)
		}
		if bal, again, err := do(-10, "k1"); err != nil || again || bal != 90 {
			t.Fatal(bal, again, err)
		}
		if bal, again, err := do(-10, "k1"); err != nil || !again || bal != 90 {
			t.Fatal("同一个 key 又扣了一次", bal, again, err)
		}
		if _, _, err := do(-11, "k1"); !errors.Is(err, forum.ErrAppKey) {
			t.Fatal("同一个 key 换了数额也行", err)
		}
		if _, _, err := do(-91, "k2"); !errors.Is(err, forum.ErrCoins) {
			t.Fatal("余额不够也扣了", err)
		}
		// 没扣成的 key 可以再用。
		if bal, _, err := do(-90, "k2"); err != nil || bal != 0 {
			t.Fatal(bal, err)
		}
		if bal, _, err := do(40, "k3"); err != nil || bal != 40 {
			t.Fatal(bal, err)
		}
		if _, _, err := do(11, "k4"); !errors.Is(err, forum.ErrAppCap) {
			t.Fatal("超过每天的上限", err)
		}
		// 退款不算在上限里，只退一次，退的是扣掉的那么多。
		x, again, err := s.AppRefund(ctx, a, bob.ID, "k2", "没货了")
		if err != nil || again || x.Amount != 90 || x.Balance != 130 {
			t.Fatal(x, again, err)
		}
		if x, again, err = s.AppRefund(ctx, a, bob.ID, "k2", "没货了"); err != nil || !again || x.Balance != 130 {
			t.Fatal("退了两次", x, again, err)
		}
		for _, k := range []string{"k3", "nope"} { // 加的、没有的都不能退
			if _, _, err := s.AppRefund(ctx, a, bob.ID, k, "x"); !errors.Is(err, forum.ErrAppRefund) {
				t.Errorf("%s 也能退：%v", k, err)
			}
		}
		if _, _, err := s.AppRefund(ctx, a, boss.ID, "k1", "x"); !errors.Is(err, forum.ErrAppRefund) {
			t.Error("退给了别人", err)
		}
		if bal, _, err := do(10, "k5"); err != nil || bal != 140 {
			t.Fatal("退款占了上限", bal, err)
		}
		now = now.AddDate(0, 0, 1)
		if bal, _, err := do(50, "k6"); err != nil || bal != 190 {
			t.Fatal("第二天还不能加", bal, err)
		}
		for _, bad := range []string{"", "a b", "中文", "refund:k1", strings.Repeat("x", 65)} {
			_, _, err := do(-1, bad)
			formErr(t, err, "key", "err.app_key")
		}

		// 流水和余额对得上，写着是哪个应用。
		logs, _, err := s.CoinLogs(ctx, bob.ID, 1)
		if err != nil || logs[0].Balance != 190 || logs[0].Reason != coinlog.ReasonApp || logs[0].Note != "小卖部：买 东西" {
			t.Fatalf("%+v %v", logs[0], err)
		}

		if err := s.DropGrant(ctx, bob.ID, a.ID); err != nil {
			t.Fatal(err)
		}
		if _, _, err := do(-1, "k7"); !errors.Is(err, forum.ErrAppGrant) {
			t.Fatal("取消了还能扣", err)
		}
	})
}

// 一起来的几笔：同一个 key 只扣一次；加的加起来不超过上限。
func TestAppCoinsTogether(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		boss, _ := setup(t, s)
		bob := register(t, s, "bob")
		if _, err := s.AdjustCoins(ctx, boss, bob.ID, 100, ""); err != nil {
			t.Fatal(err)
		}
		in := appIn(forum.ScopeCoins)
		in.CoinCap = 30
		_, a := newApp(t, s, boss, in)
		if err := s.AllowApp(ctx, bob, a); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		capped := 0
		for i := range 8 {
			wg.Go(func() {
				if _, _, err := s.AppCoins(ctx, a, bob.ID, -7, "same", "x"); err != nil {
					t.Errorf("扣：%v", err)
				}
				_, _, err := s.AppCoins(ctx, a, bob.ID, 10, "add"+string(rune('a'+i)), "x")
				if errors.Is(err, forum.ErrAppCap) {
					mu.Lock()
					capped++
					mu.Unlock()
				} else if err != nil {
					t.Errorf("加：%v", err)
				}
			})
		}
		wg.Wait()
		u, err := s.Member(ctx, bob.ID)
		if err != nil || u.Coins != 100-7+30 || capped != 5 {
			t.Fatalf("余额 %d，挡下 %d，%v", u.Coins, capped, err)
		}
	})
}

func TestAppNotes(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		now := time.Now().Truncate(time.Second)
		s.Now = func() time.Time { return now }
		boss, _ := setup(t, s)
		bob := register(t, s, "bob")
		base, _ := s.BellCount(ctx, bob.ID) // 注册时得的勋章
		_, a := newApp(t, s, boss, appIn(forum.ScopeNotify))
		if _, err := s.AppNotify(ctx, a, bob.ID, "你好", "", ""); !errors.Is(err, forum.ErrAppGrant) {
			t.Fatal("没同意过也能发", err)
		}
		if err := s.AllowApp(ctx, bob, a); err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"https://evil.example/", "//evil.example", "/\\evil.example", "http://shop.example/", "javascript:alert(1)", "https://shop.example@evil.example/"} {
			_, err := s.AppNotify(ctx, a, bob.ID, "你好", bad, "")
			formErr(t, err, "link", "err.app_link")
		}
		for i := range 2 {
			if again, err := s.AppNotify(ctx, a, bob.ID, "发货了", "https://shop.example/o/1", "o1"); err != nil || again != (i == 1) {
				t.Fatal(again, err)
			}
		}
		for range forum.AppNotesPerDay - 1 {
			if _, err := s.AppNotify(ctx, a, bob.ID, "你好", "/wallet", ""); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.AppNotify(ctx, a, bob.ID, "你好", "", ""); !errors.Is(err, forum.ErrAppNotes) {
			t.Fatal("一天发多少条都行", err)
		}
		if n, err := s.BellCount(ctx, bob.ID); err != nil || n != base+forum.AppNotesPerDay {
			t.Fatal("铃铛上的数字不对：", n, err)
		}
		if err := s.MarkAppNotesRead(ctx, bob.ID); err != nil {
			t.Fatal(err)
		}
		if n, _ := s.BellCount(ctx, bob.ID); n != base {
			t.Fatal("看过了还在数：", n)
		}
		if ns, err := s.AppNotesOf(ctx, bob.ID, true); err != nil || len(ns) != 0 {
			t.Fatal(ns, err)
		}
		if ns, err := s.AppNotesOf(ctx, bob.ID, false); err != nil || len(ns) != forum.AppNotesShown || ns[0].Edges.App.Name != "小卖部" {
			t.Fatal(ns, err)
		}
		now = now.AddDate(0, 0, 40)
		if ns, err := s.AppNotesOf(ctx, bob.ID, false); err != nil || len(ns) != 0 {
			t.Fatal("一个多月前看过的还列着", ns, err)
		}
	})
}

// 应用后来多要了一样，会员登录时要重新问；少要了的不用。
func TestAppGrantCovers(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		boss, _ := setup(t, s)
		bob := register(t, s, "bob")
		_, a := newApp(t, s, boss, appIn(forum.ScopeCoins, forum.ScopeNotify))
		if err := s.AllowApp(ctx, bob, a); err != nil {
			t.Fatal(err)
		}
		covers := func(scopes ...string) bool {
			t.Helper()
			x, err := s.UpdateApp(ctx, boss, a.ID, appIn(scopes...))
			if err != nil {
				t.Fatal(err)
			}
			g, err := s.Grant(ctx, bob.ID, a.ID)
			if err != nil {
				t.Fatal(err)
			}
			return forum.GrantCovers(g, x)
		}
		if !covers(forum.ScopeCoins) || !covers(forum.ScopeCoins, forum.ScopeNotify, forum.ScopeMembers) || covers(forum.ScopeCoins, forum.ScopeEmail) {
			t.Fatal("要不要重新问，判断得不对")
		}
		if gs, err := s.Grants(ctx, bob.ID); err != nil || len(gs) != 1 || gs[0].Edges.App == nil {
			t.Fatal(gs, err)
		}
	})
}
