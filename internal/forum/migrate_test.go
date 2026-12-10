package forum_test

import (
	"bytes"
	"context"
	"testing"

	"sunkenstar/internal/ent/migrate"
	"sunkenstar/internal/forum"
)

// 每次启动都会跑一遍迁移：表已经是最新的时候什么都不该做。索引的条件写得不对时，PostgreSQL 上会每次都删掉重建，
// 主题多了启动就要等。
func TestMigrateTwice(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		var b bytes.Buffer
		if err := s.DB().Schema.WriteTo(context.Background(), &b, migrate.WithForeignKeys(true)); err != nil {
			t.Fatal(err)
		}
		if b.Len() > 0 {
			t.Fatalf("表是最新的，还要改：\n%s", b.String())
		}
	})
}
