package forum_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/forum"
)

// 几百个人抢一个帖子的楼时，等着的不能把数据库连接占光：别人照常看帖，也能在别的帖子里回帖。
// 有人占着锁不放时最看得出来，所以这里另开一个事务锁住那个帖子。只有 PostgreSQL 有这回事，SQLite 见 TestWritersQueue。
func TestHotThreadQueue(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		if s.Dialect() != "postgres" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, b := setup(t, s)
		var us []*ent.User
		for i := range 60 {
			us = append(us, register(t, s, fmt.Sprintf("抢楼的%d", i)))
		}
		thread := func(title string) *ent.Thread {
			t.Helper()
			th, err := s.CreateThread(ctx, us[0], b.ID, title, "一楼")
			if err != nil {
				t.Fatal(err)
			}
			return th
		}
		hot, calm := thread("抢楼"), thread("没人抢")
		pool := db.Pool(s.DB())
		// hold 锁住一行，返回放开的函数。
		hold := func(q string, id int) func() {
			t.Helper()
			tx, err := pool.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.ExecContext(ctx, q, id); err != nil {
				t.Fatal(err)
			}
			return func() { _ = tx.Rollback() }
		}
		// all 让每个人都去做一件事，等他们都在等了，看占了几条连接。
		all := func(fn func(i int, u *ent.User) error) (inUse int, wait func()) {
			done := make(chan error, len(us))
			for i, u := range us {
				go func() { done <- fn(i, u) }()
			}
			time.Sleep(500 * time.Millisecond)
			return pool.Stats().InUse, func() {
				t.Helper()
				for range us {
					if err := <-done; err != nil {
						t.Error(err)
					}
				}
			}
		}
		quick, stop := context.WithTimeout(ctx, 20*time.Second)
		defer stop()

		free := hold(`SELECT id FROM threads WHERE id = $1 FOR UPDATE`, hot.ID)
		n, wait := all(func(_ int, u *ent.User) error { _, err := s.Reply(ctx, u, hot.ID, "抢", 0); return err })
		if n > 2 {
			t.Errorf("抢楼的占了 %d 条连接，应该只有一个在等锁", n-1)
		}
		if _, err := s.Reply(quick, us[0], calm.ID, "这边没人抢", 0); err != nil {
			t.Errorf("别的帖子应该照常能回：%v", err)
		}
		if _, _, err := s.ListThreads(quick, forum.ListOptions{}); err != nil {
			t.Errorf("看帖的应该照常：%v", err)
		}
		free()
		wait()
		th, err := s.Thread(ctx, hot.ID)
		if err != nil || th.ReplyCount != len(us) {
			t.Fatalf("放开以后每个人都该回上：%+v %v", th, err)
		}

		// 没有单独排队的（这里是一起在一个版块里发帖，都要改版块的主题数）也最多占一半。
		free = hold(`SELECT id FROM boards WHERE id = $1 FOR UPDATE`, b.ID)
		n, wait = all(func(i int, u *ent.User) error {
			_, err := s.CreateThread(ctx, u, b.ID, fmt.Sprintf("一起发的 %d", i), "一楼")
			return err
		})
		if n > db.PostgresConns/2+1 {
			t.Errorf("写的人占了 %d 条连接，最多该占一半", n-1)
		}
		if _, _, err := s.ListThreads(quick, forum.ListOptions{}); err != nil {
			t.Errorf("看帖的应该照常：%v", err)
		}
		free()
		wait()
	})
}
