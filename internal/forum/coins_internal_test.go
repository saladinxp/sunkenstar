package forum

import (
	"context"
	"path/filepath"
	"testing"

	"sunkenstar/internal/db"
)

// 升级到有星砂的版本：按现在的等级补发升级奖励，只做一次；已经发过的级不重复发。
func TestBackfillCoins(t *testing.T) {
	ctx := context.Background()
	client, err := db.Open("sqlite", filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := db.Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	s := New(client, "sqlite")
	mk := func(name string, exp, coinLevel int) int {
		u, err := client.User.Create().SetUsername(name).SetUsernameKey(name).SetEmail(name + "@example.com").
			SetPasswordHash("x").SetExp(exp).SetCoinLevel(coinLevel).Save(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	old := mk("old", 300, 1)     // Lv5：20+30+40+50
	half := mk("half", 300, 3)   // 已经发到 Lv3：只补 40+50
	newbie := mk("newbie", 5, 1) // Lv1：没有

	n, err := s.BackfillCoins(ctx)
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	want := map[int][2]int{old: {140, 5}, half: {90, 5}, newbie: {0, 1}}
	for id, w := range want {
		u, _ := client.User.Get(ctx, id)
		if u.Coins != w[0] || u.CoinLevel != w[1] {
			t.Fatalf("%s coins=%d coin_level=%d，应该 %v", u.Username, u.Coins, u.CoinLevel, w)
		}
	}
	// 第二次启动不再做。
	if err := client.User.UpdateOneID(newbie).SetExp(300).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := s.BackfillCoins(ctx); err != nil || n != 0 {
		t.Fatalf("第二次 n=%d err=%v", n, err)
	}
	logs, _, _ := s.CoinLogs(ctx, old, 1)
	if len(logs) != 4 || logs[0].Note != "5" || logs[0].Balance != 140 {
		t.Fatalf("logs=%v", logs)
	}
}
