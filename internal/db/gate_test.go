package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestGate(t *testing.T) {
	ctx := context.Background()
	client, err := Open("sqlite", filepath.Join(t.TempDir(), "gate.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := Migrate(ctx, client); err != nil {
		t.Fatal(err)
	}
	g := WriteGate(client)
	if g == nil {
		t.Fatal("Open 打开的客户端应该有写入闸门")
	}
	var none *Gate
	if none.Frozen() || none.Active() != 0 {
		t.Error("nil 闸门应该什么都不管")
	}

	u, err := client.User.Create().SetUsername("bob").SetUsernameKey("bob").SetEmail("bob@example.com").SetPasswordHash("x").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// 同一个事务写几次只占一个名额，提交以后放掉。
	tx, err := client.Tx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"a", "b", "c"} {
		if _, err := tx.Board.Create().SetSlug(slug).SetName(slug).Save(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := g.Active(); n != 1 {
		t.Errorf("事务写了三次，名额 = %d，想要 1", n)
	}

	// 冻结要等这个事务做完；冻结期间事务自己还能接着写。
	done := make(chan error, 1)
	go func() { done <- g.Freeze(ctx) }()
	time.Sleep(30 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("还有事务没提交，Freeze 就返回了：%v", err)
	default:
	}
	if !g.Frozen() {
		t.Fatal("Freeze 调用以后应该马上算冻结")
	}
	if _, err := tx.Board.Create().SetSlug("d").SetName("d").Save(ctx); err != nil {
		t.Fatalf("冻结前开始写的事务应该能写完：%v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := g.Active(); n != 0 {
		t.Errorf("提交以后名额 = %d", n)
	}

	// 冻结以后：单条写入、新事务都失败；会话这类不记变更日志的照样能写。
	if _, err := client.Board.Create().SetSlug("e").SetName("e").Save(ctx); !errors.Is(err, ErrFrozen) {
		t.Errorf("冻结时写版块：%v，想要 ErrFrozen", err)
	}
	tx2, err := client.Tx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx2.Board.Create().SetSlug("f").SetName("f").Save(ctx); !errors.Is(err, ErrFrozen) {
		t.Errorf("冻结后开始的事务：%v，想要 ErrFrozen", err)
	}
	if err := tx2.Rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Session.Create().SetTokenHash("tok").SetUserID(u.ID).SetExpiresAt(time.Now().Add(time.Hour)).Save(ctx); err != nil {
		t.Errorf("冻结时写会话应该照常：%v", err)
	}
	if n := client.Board.Query().CountX(ctx); n != 4 {
		t.Errorf("版块数 %d，想要 4（冻结后的写入不能留下）", n)
	}

	// 一直有人在写时，Freeze 到时间就返回错误，但仍然冻结着。
	g.Thaw()
	tx3, err := client.Tx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx3.Board.Create().SetSlug("g").SetName("g").Save(ctx); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if err := g.Freeze(short); err == nil {
		t.Error("有事务一直没提交，Freeze 应该超时报错")
	}
	if !g.Frozen() {
		t.Error("超时以后还应该是冻结的")
	}
	if err := tx3.Rollback(); err != nil {
		t.Fatal(err)
	}
	if n := g.Active(); n != 0 {
		t.Errorf("回滚以后名额 = %d", n)
	}
	g.Thaw()
	if _, err := client.Board.Create().SetSlug("h").SetName("h").Save(ctx); err != nil {
		t.Errorf("解冻以后应该能写：%v", err)
	}
}
