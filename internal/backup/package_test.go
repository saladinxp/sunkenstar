package backup

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"sunkenstar/internal/db"
)

func TestPackageWriter(t *testing.T) {
	ctx := context.Background()
	var buf bytes.Buffer
	// 故意倒着声明：写入器按外键排好（版块和用户在前）。
	p, err := NewPackageWriter(&buf, "discuz", "v0.1.0", []Table{
		{Name: "threads", Columns: []string{"id", "title", "board_id", "author_id", "created_at", "updated_at", "last_post_at"}},
		{Name: "users", Columns: []string{"id", "username", "username_key", "email", "password_hash", "role", "created_at", "updated_at"}},
		{Name: "boards", Columns: []string{"id", "slug", "name", "position"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Tables(); len(got) != 3 || got[2] != "threads" {
		t.Fatalf("表的顺序 %v", got)
	}
	if err := p.Begin("threads"); err != nil {
		t.Fatal(err)
	}
	if err := p.Begin("users"); err == nil {
		t.Fatal("倒回去写前面的表应该报错")
	}
	if _, err := NewPackageWriter(&bytes.Buffer{}, "x", "v", []Table{{Name: "users", Columns: []string{"nope"}}}); err == nil {
		t.Fatal("不认识的列应该报错")
	}

	buf.Reset()
	p, _ = NewPackageWriter(&buf, "discuz", "v0.1.0", []Table{
		{Name: "users", Columns: []string{"id", "username", "username_key", "email", "password_hash", "role", "created_at", "updated_at"}},
		{Name: "boards", Columns: []string{"id", "slug", "name", "position"}},
		{Name: "threads", Columns: []string{"id", "title", "board_id", "author_id", "created_at", "updated_at", "last_post_at"}},
	})
	at := time.Date(2012, 5, 1, 8, 30, 0, 123456789, time.FixedZone("CST", 8*3600))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range p.Tables() { // 按它排好的顺序写
		switch table {
		case "boards":
			must(p.Begin("boards"))
			must(p.Row(3, "f3", "灌水区", 1))
			if err := p.Row(1, 2); err == nil {
				t.Fatal("值的个数不对应该报错")
			}
		case "users":
			must(p.Begin("users"))
			must(p.Row(7, "老站长", "老站长", "old@example.com", "$dz$a1B2c3$4dd419ae72eaeb121cd03c4160d714bf", "admin", at, at))
			must(p.Row(int64(9), "Bob <&>", "bob <&>", "bob@example.com", "", "member", at, at))
		}
	}
	// threads 声明了但一行没写：算空表。
	m, err := p.Close()
	must(err)
	if m.Driver != "discuz" || m.TotalRows() != 3 {
		t.Fatalf("%+v", m)
	}

	dsn := filepath.Join(t.TempDir(), "t.db")
	if _, err := Restore(ctx, "sqlite", dsn, &buf, RestoreOptions{}); err != nil {
		t.Fatal(err)
	}
	client, err := db.Open("sqlite", dsn)
	must(err)
	defer client.Close()
	u := client.User.GetX(ctx, 9)
	if u.Username != "Bob <&>" || u.Exp != 0 || u.Coins != 0 {
		t.Fatalf("%+v", u)
	}
	if b := client.Board.GetX(ctx, 3); b.Name != "灌水区" || b.Color != "ink" {
		t.Fatalf("没写的列应该是默认值：%+v", b)
	}
	if got := client.User.GetX(ctx, 7).CreatedAt; !got.Equal(at.Truncate(time.Microsecond)) {
		t.Fatalf("时间 %v", got)
	}
}
