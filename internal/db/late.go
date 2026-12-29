package db

import (
	"context"
	"database/sql"
	"regexp"

	atlas "ariga.io/atlas/sql/migrate"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql/schema"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/migrate"
)

// 大表的索引留到论坛打开以后再建（只有 PostgreSQL）。
//
// 迁移在论坛打开以前跑，建索引要把整张表读一遍，表越大、硬盘越慢等得越久，这段时间谁都进不来。所以迁移碰到大表时
// 先不建，论坛照常打开，再在后台用 CREATE INDEX CONCURRENTLY 慢慢建（forum.EnsureIndexes），不挡发帖。
// 建好以前要用它的那几个查询慢一些，和升级以前一样能用。
//
// 只留不唯一的：唯一索引是用来防重复的，少了它数据会错。所以已经有的大表不能再加唯一索引、外键，也不能改列的类型，
// shape_test.go 拦着。SQLite 没有边用边建的办法，照旧在迁移里建；大到这一步的站该换 PostgreSQL 了。

// LateSize 是多大的表算大（字节，不算索引）。256 MB 大约是几十万层楼，再小的几秒就建好了，不用留。测试里改小。
var LateSize int64 = 256 << 20

// Index 是要在后台建的一个索引。
type Index struct {
	Name, Table string
	Create      string // CREATE INDEX CONCURRENTLY …
}

// 迁移计划里的写法：CREATE INDEX "post_author_id" ON "posts" ("author_id")；唯一的是 CREATE UNIQUE INDEX，对不上。
var (
	createIndex = regexp.MustCompile(`^CREATE INDEX (?:IF NOT EXISTS )?"?(\w+)"? (ON (?:"?\w+"?\.)?"?(\w+)"? .+)$`)
	dropIndex   = regexp.MustCompile(`^DROP INDEX (?:"?\w+"?\.)?"?(\w+)"?$`)
)

// plainIndex 看一条 SQL 是不是在建不唯一的索引，是的话给出边用边建的写法。
func plainIndex(cmd string) (Index, bool) {
	m := createIndex.FindStringSubmatch(cmd)
	if m == nil {
		return Index{}, false
	}
	return Index{Name: m[1], Table: m[3], Create: "CREATE INDEX CONCURRENTLY " + m[1] + " " + m[2]}, true
}

// splitLate 把迁移计划分成现在就做的和留到后台的。先删再建的（改了一个索引的列）不留：删掉的那个在建好以前就没有了，
// 用它的页面会突然变慢。要改就另起一个名字，shape_test.go 也拦着。
func splitLate(changes []*atlas.Change, big map[string]bool) (now []*atlas.Change, late []Index) {
	dropped := map[string]bool{}
	for _, c := range changes {
		if m := dropIndex.FindStringSubmatch(c.Cmd); m != nil {
			dropped[m[1]] = true
		}
	}
	for _, c := range changes {
		if ix, ok := plainIndex(c.Cmd); ok && big[ix.Table] && !dropped[ix.Name] {
			late = append(late, ix)
			continue
		}
		now = append(now, c)
	}
	return now, late
}

// bigTables 是现在有哪些大表。SQLite 不留，返回空的。
func bigTables(ctx context.Context, c *ent.Client) (map[string]bool, error) {
	d := driverOf(c)
	if d == nil || d.Dialect() != dialect.Postgres {
		return nil, nil
	}
	names, err := column(ctx, d.DB(), `SELECT relname FROM pg_class WHERE relnamespace = current_schema()::regnamespace AND relkind = 'r' AND pg_table_size(oid) > $1`, LateSize)
	big := map[string]bool{}
	for _, n := range names {
		big[n] = true
	}
	return big, err
}

func column(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// withLate 是迁移时的钩子：大表的索引先不建。
func withLate(big map[string]bool) schema.MigrateOption {
	return schema.WithApplyHook(func(next schema.Applier) schema.Applier {
		return schema.ApplyFunc(func(ctx context.Context, conn dialect.ExecQuerier, plan *atlas.Plan) error {
			p := *plan
			p.Changes, _ = splitLate(plan.Changes, big)
			return next.Apply(ctx, conn, &p)
		})
	})
}

// MissingIndexes 是迁移时留下的、还没建好的索引，论坛打开以后在后台建。建到一半断掉的（留下一个不能用的）也算。
// 不另外记账：拿表结构和数据库再对一遍，缺哪个就是哪个，建到一半关掉、换过程序都不会漏。
func MissingIndexes(ctx context.Context, c *ent.Client) ([]Index, error) {
	d := driverOf(c)
	if d == nil || d.Dialect() != dialect.Postgres {
		return nil, nil
	}
	var out []Index
	seen := map[string]bool{}
	add := func(cmd string) {
		if ix, ok := plainIndex(cmd); ok && !seen[ix.Name] {
			seen[ix.Name] = true
			out = append(out, ix)
		}
	}
	// 只看计划，什么都不做。
	look := schema.WithApplyHook(func(schema.Applier) schema.Applier {
		return schema.ApplyFunc(func(_ context.Context, _ dialect.ExecQuerier, plan *atlas.Plan) error {
			for _, ch := range plan.Changes {
				add(ch.Cmd)
			}
			return nil
		})
	})
	if err := c.Schema.Create(ctx, migrate.WithForeignKeys(true), look); err != nil {
		return nil, err
	}
	for _, q := range exprIndexes {
		ix, _ := plainIndex(q)
		if has, err := column(ctx, d.DB(), `SELECT relname FROM pg_class WHERE oid = to_regclass($1)`, ix.Name); err != nil {
			return nil, err
		} else if len(has) == 0 {
			add(q)
		}
	}
	// 建到一半断掉的，Ent 看着像是已经有了。只管我们自己的，站长自己加的不动。
	ours := map[string]bool{}
	for _, t := range migrate.Tables {
		for _, ix := range t.Indexes {
			ours[ix.Name] = !ix.Unique
		}
	}
	for _, q := range exprIndexes {
		ix, _ := plainIndex(q)
		ours[ix.Name] = true
	}
	broken, err := column(ctx, d.DB(), `SELECT pg_get_indexdef(i.indexrelid) FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
		WHERE NOT i.indisvalid AND NOT i.indisunique AND c.relnamespace = current_schema()::regnamespace`)
	if err != nil {
		return nil, err
	}
	for _, def := range broken {
		if ix, ok := plainIndex(def); ok && ours[ix.Name] {
			add(def)
		}
	}
	return out, nil
}
