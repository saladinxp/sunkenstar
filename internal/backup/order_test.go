package backup

import (
	"os"
	"strings"
	"testing"

	"sunkenstar/internal/db"
)

// 按主键读整张表时不能先排序：一亿条帖子要写十几 GB 临时文件，每晚的备份会把硬盘写满。
func TestReadInOrder(t *testing.T) {
	dsn := os.Getenv("SUNKENSTAR_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("没有设置 SUNKENSTAR_TEST_PG_DSN")
	}
	sdb, err := db.OpenSQL("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer sdb.Close()
	sdb.SetMaxOpenConns(1) // 临时表只有这条连接看得到
	// 先后全乱，又当成内存里放不下：不管它，数据库会挑先排序的办法
	if _, err := sdb.Exec(`SET effective_cache_size = '1MB'; CREATE TEMP TABLE shuffled AS SELECT i::bigint AS id, repeat('x', 900) AS body FROM generate_series(1, 30000) i ORDER BY md5(i::text);
		ALTER TABLE shuffled ADD PRIMARY KEY (id); ANALYZE shuffled`); err != nil {
		t.Fatal(err)
	}
	plan := func(q queryer) string {
		rows, err := q.QueryContext(t.Context(), `EXPLAIN SELECT * FROM shuffled ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var b strings.Builder
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			b.WriteString(s + "\n")
		}
		return b.String()
	}
	if p := plan(sdb); !strings.Contains(p, "Sort") {
		t.Fatalf("这张表不够乱，测不出来：\n%s", p)
	}
	tx, err := readTx(t.Context(), sdb, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck // 只读事务
	if p := plan(tx); strings.Contains(p, "Sort") {
		t.Errorf("还是先排序：\n%s", p)
	}
}
