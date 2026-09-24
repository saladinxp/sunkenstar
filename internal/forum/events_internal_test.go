package forum

import (
	"context"
	"path/filepath"
	"testing"

	"sunkenstar/internal/db"
)

// 事件只在事务提交以后发出：回滚了就当没发生过。
func TestEmitAfterCommit(t *testing.T) {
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
	s.emit(nil, Event{}) // 没人订阅时什么都不做，也不碰事务

	var got []Event
	s.Events = func(e Event) { got = append(got, e) }

	tx, err := client.Tx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.emit(tx, Event{Kind: EventReply, ThreadID: 1, Floor: 2})
	if len(got) != 0 {
		t.Fatal("提交之前不应该发出事件")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatal("回滚的事务不应该发出事件")
	}

	tx, err = client.Tx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.emit(tx, Event{Kind: EventReply, ThreadID: 1, Floor: 3})
	s.emit(tx, Event{Kind: EventNotify, Users: []int{7}})
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Floor != 3 || got[1].Kind != EventNotify || got[1].Users[0] != 7 {
		t.Fatalf("提交以后应该按顺序发出两条事件：%+v", got)
	}
}
