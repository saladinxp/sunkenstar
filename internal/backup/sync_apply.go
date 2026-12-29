package backup

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"time"

	"entgo.io/ent/dialect/sql/schema"

	"sunkenstar/internal/ent/changelog"
	"sunkenstar/internal/ent/migrate"
	"sunkenstar/internal/say"
)

// Applier 把旧站发来的行写进新站的数据库（同步转移用）。
//
// 一批数据在一个事务里写：先按"被引用的在前"的顺序写入或更新（按 ID，已经有就整行覆盖），
// 再按反过来的顺序删除，最后把前面没写进去的行再试几遍（比如用户名被一个这批才删掉的旧行占着）。
// 一批一起写失败时退回到一行一行写（每行一个保存点），写不进去的行记下来，下次再要。
type Applier struct {
	DB      *sql.DB
	Dialect string
	tables  []*schema.Table
	cols    map[string][]string
	types   map[string][]*schema.Column
}

// NewApplier 用程序的表结构创建 Applier。数据库要已经建好表（恢复过快照）。
func NewApplier(ctx context.Context, sdb *sql.DB, dialect string) (*Applier, error) {
	return newApplier(ctx, sdb, dialect, migrate.Tables)
}

func newApplier(ctx context.Context, sdb *sql.DB, dialect string, tables []*schema.Table) (*Applier, error) {
	a := &Applier{DB: sdb, Dialect: dialect, tables: syncTables(tables), types: map[string][]*schema.Column{}}
	var err error
	if a.cols, err = syncColumns(ctx, sdb, dialect, a.tables); err != nil {
		return nil, err
	}
	for _, t := range a.tables {
		for _, c := range a.cols[t.Name] {
			a.types[t.Name] = append(a.types[t.Name], findColumn(t, c))
		}
	}
	return a, nil
}

// Schema 返回本地每张表的列。
func (a *Applier) Schema() []Table { return schemaOf(a.tables, a.cols) }

// Sums 算本地这些表（为空时是所有表）每段的校验值，写法和旧站的 Sums 一样。
func (a *Applier) Sums(ctx context.Context, names []string, size int64) ([]TableSums, error) {
	if err := checkBucket(size); err != nil {
		return nil, err
	}
	tables, err := pick(a.tables, names)
	if err != nil {
		return nil, err
	}
	tx, err := readTx(ctx, a.DB, a.Dialect)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // 只读事务
	out := make([]TableSums, 0, len(tables))
	for _, t := range tables {
		b, err := tableSums(ctx, tx, t, a.cols[t.Name], size)
		if err != nil {
			return nil, err
		}
		out = append(out, TableSums{Table: t.Name, Buckets: b})
	}
	return out, nil
}

// RowError 是一行没写进去（或者没删掉）。
type RowError struct {
	Table string
	ID    int64
	Err   string
}

func (e RowError) String() string { return say.F("%s #%d：%s", e.Table, e.ID, e.Err) }

// ApplyResult 是写一批数据的结果。
type ApplyResult struct {
	Header  *ChangesHeader // Changes 返回的第一行
	Upserts int            // 写入或更新的行数
	Deletes int            // 删掉的行数
	Failed  []RowError     // 没写进去的行：已经写进去的照样提交了
}

// ApplyChanges 写入旧站 Changes 的返回流。
func (a *Applier) ApplyChanges(ctx context.Context, r io.Reader) (*ApplyResult, error) {
	return a.apply(ctx, r, nil)
}

// ApplyRows 写入旧站 Rows 的返回流：这些段整段换成旧站的样子，本地有、旧站没有的行删掉。
func (a *Applier) ApplyRows(ctx context.Context, r io.Reader, req RowsRequest) (*ApplyResult, error) {
	if err := checkRows(a.tables, req); err != nil {
		return nil, err
	}
	replace := map[string][]idRange{}
	for name, buckets := range req.Tables {
		if len(buckets) > 0 {
			replace[name] = bucketRanges(buckets, req.Bucket)
		}
	}
	return a.apply(ctx, r, replace)
}

type pendingRow struct {
	table *schema.Table
	id    int64
	vals  []any
	err   string
}

func (a *Applier) apply(ctx context.Context, r io.Reader, replace map[string][]idRange) (*ApplyResult, error) {
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // 提交以后再回滚没有影响

	res := &ApplyResult{}
	var batch, retry []pendingRow
	seen := map[string]map[int64]bool{}
	deletes := map[string][]int64{}
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		failed, err := a.upsert(ctx, tx, batch)
		if err != nil {
			return err
		}
		res.Upserts += len(batch) - len(failed)
		retry = append(retry, failed...)
		batch = batch[:0]
		return nil
	}
	err = readLines(r, func(l *syncLine) error {
		if l.H != nil {
			res.Header = l.H
			return nil
		}
		t := findTable(a.tables, l.T)
		if t == nil {
			return say.Errorf("旧站发来了不认识的表 %q", l.T)
		}
		if l.R != nil {
			row, err := a.decode(t, l.R)
			if err != nil {
				return err
			}
			if len(batch) > 0 && (batch[0].table != t || len(batch) >= a.batchSize(t)) {
				if err := flush(); err != nil {
					return err
				}
			}
			batch = append(batch, row)
			if replace[t.Name] != nil {
				if seen[t.Name] == nil {
					seen[t.Name] = map[int64]bool{}
				}
				seen[t.Name][row.id] = true
			}
		}
		deletes[t.Name] = append(deletes[t.Name], l.D...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := flush(); err != nil {
		return nil, err
	}

	// 整段替换：本地这些段里有、旧站没发来的行删掉。
	for name, ranges := range replace {
		t := findTable(a.tables, name)
		for _, rg := range ranges {
			ids, err := a.localIDs(ctx, tx, t, rg)
			if err != nil {
				return nil, err
			}
			for _, id := range ids {
				if !seen[name][id] {
					deletes[name] = append(deletes[name], id)
				}
			}
		}
	}
	// 删除从引用别人的表开始，被引用的最后删。
	for i := len(a.tables) - 1; i >= 0; i-- {
		t := a.tables[i]
		if len(deletes[t.Name]) == 0 {
			continue
		}
		n, failed, err := a.delete(ctx, tx, t, deletes[t.Name])
		if err != nil {
			return nil, err
		}
		res.Deletes += n
		res.Failed = append(res.Failed, failed...)
	}
	// 前面没写进去的行再试：删掉旧行以后可能就能写了，被引用的行这批后面才写进来的也能写了。
	for len(retry) > 0 {
		var still []pendingRow
		for _, p := range retry {
			msg, err := a.upsertOne(ctx, tx, p)
			if err != nil {
				return nil, err
			}
			if msg != "" {
				p.err = msg
				still = append(still, p)
				continue
			}
			res.Upserts++
		}
		if len(still) == len(retry) {
			break
		}
		retry = still
	}
	for _, p := range retry {
		res.Failed = append(res.Failed, RowError{Table: p.table.Name, ID: p.id, Err: p.err})
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return res, nil
}

func (a *Applier) batchSize(t *schema.Table) int {
	return min(batchRows, max(1, batchParams/len(a.cols[t.Name])))
}

// decode 把一行 JSON 换成本地数据库的值，列必须和本地完全一致。
func (a *Applier) decode(t *schema.Table, raw json.RawMessage) (pendingRow, error) {
	var rec map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rec); err != nil {
		return pendingRow{}, say.Errorf("表 %s 的一行格式不对：%w", t.Name, err)
	}
	cols := a.cols[t.Name]
	if len(rec) != len(cols) {
		return pendingRow{}, say.Errorf("表 %s 的列和本地不一致：两边的版本要一样", t.Name)
	}
	p := pendingRow{table: t, vals: make([]any, len(cols))}
	for i, c := range cols {
		v, ok := rec[c]
		if !ok {
			return pendingRow{}, say.Errorf("表 %s 的一行缺少列 %s", t.Name, c)
		}
		val, err := decodeValue(a.types[t.Name][i].Type, v)
		if err != nil {
			return pendingRow{}, say.Errorf("表 %s 列 %s：%w", t.Name, c, err)
		}
		p.vals[i] = val
	}
	id, err := toInt(p.vals[0])
	if err != nil {
		return pendingRow{}, say.Errorf("表 %s 的 id：%w", t.Name, err)
	}
	p.id = id
	return p, nil
}

// upsertSQL 是写入 n 行、ID 已经有就整行覆盖的语句。PostgreSQL 和 SQLite 都支持 ON CONFLICT … DO UPDATE。
func (a *Applier) upsertSQL(t *schema.Table, n int) string {
	cols := a.cols[t.Name]
	var b strings.Builder
	b.WriteString("INSERT INTO " + quote(t.Name) + " (")
	for i, c := range cols {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(quote(c))
	}
	b.WriteString(") VALUES ")
	for r := range n {
		if r > 0 {
			b.WriteString(", ")
		}
		b.WriteString("(" + placeholders(a.Dialect, r*len(cols)+1, len(cols)) + ")")
	}
	if len(cols) == 1 {
		b.WriteString(` ON CONFLICT ("id") DO NOTHING`)
		return b.String()
	}
	b.WriteString(` ON CONFLICT ("id") DO UPDATE SET `)
	for i, c := range cols[1:] {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(quote(c) + " = excluded." + quote(c))
	}
	return b.String()
}

// upsert 一条语句写一批；失败时退回到一行一行写，返回写不进去的行。
func (a *Applier) upsert(ctx context.Context, tx *sql.Tx, rows []pendingRow) ([]pendingRow, error) {
	if _, err := tx.ExecContext(ctx, "SAVEPOINT sync_batch"); err != nil {
		return nil, err
	}
	args := make([]any, 0, len(rows)*len(rows[0].vals))
	for _, p := range rows {
		args = append(args, p.vals...)
	}
	_, err := tx.ExecContext(ctx, a.upsertSQL(rows[0].table, len(rows)), args...)
	if err == nil {
		_, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT sync_batch")
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT sync_batch"); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT sync_batch"); err != nil {
		return nil, err
	}
	var failed []pendingRow
	for _, p := range rows {
		msg, err := a.upsertOne(ctx, tx, p)
		if err != nil {
			return nil, err
		}
		if msg != "" {
			p.err = msg
			failed = append(failed, p)
		}
	}
	return failed, nil
}

// upsertOne 在一个保存点里写一行。这一行写不进去时返回原因（不是错误）；保存点本身出错才返回错误。
func (a *Applier) upsertOne(ctx context.Context, tx *sql.Tx, p pendingRow) (string, error) {
	return a.savepoint(ctx, tx, func() error {
		_, err := tx.ExecContext(ctx, a.upsertSQL(p.table, 1), p.vals...)
		return err
	})
}

func (a *Applier) savepoint(ctx context.Context, tx *sql.Tx, fn func() error) (string, error) {
	if _, err := tx.ExecContext(ctx, "SAVEPOINT sync_row"); err != nil {
		return "", err
	}
	if ferr := fn(); ferr != nil {
		if _, err := tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT sync_row"); err != nil {
			return "", err
		}
		if _, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT sync_row"); err != nil {
			return "", err
		}
		return ferr.Error(), nil
	}
	_, err := tx.ExecContext(ctx, "RELEASE SAVEPOINT sync_row")
	return "", err
}

// delete 删掉这些行，返回删掉的行数和删不掉的行。
func (a *Applier) delete(ctx context.Context, tx *sql.Tx, t *schema.Table, ids []int64) (int, []RowError, error) {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	n := 0
	var failed []RowError
	for chunk := range slices.Chunk(ids, 500) {
		var affected int64
		msg, err := a.savepoint(ctx, tx, func() error {
			r, err := tx.ExecContext(ctx, "DELETE FROM "+quote(t.Name)+` WHERE "id" IN (`+placeholders(a.Dialect, 1, len(chunk))+")", int64Args(chunk)...)
			if err == nil {
				affected, _ = r.RowsAffected()
			}
			return err
		})
		if err != nil {
			return 0, nil, err
		}
		if msg == "" {
			n += int(affected)
			continue
		}
		for _, id := range chunk {
			msg, err := a.savepoint(ctx, tx, func() error {
				r, err := tx.ExecContext(ctx, "DELETE FROM "+quote(t.Name)+` WHERE "id" = `+placeholders(a.Dialect, 1, 1), id)
				if err == nil {
					affected, _ = r.RowsAffected()
				}
				return err
			})
			if err != nil {
				return 0, nil, err
			}
			if msg != "" {
				failed = append(failed, RowError{Table: t.Name, ID: id, Err: msg})
				continue
			}
			n += int(affected)
		}
	}
	return n, failed, nil
}

func (a *Applier) localIDs(ctx context.Context, tx *sql.Tx, t *schema.Table, rg idRange) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT "id" FROM `+quote(t.Name)+` WHERE "id" >= `+placeholders(a.Dialect, 1, 1)+
		` AND "id" < `+placeholders(a.Dialect, 2, 1), rg.Lo, rg.Hi)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ResetSequences 让 PostgreSQL 的自增 ID 从现有最大值之后接着发（按原 ID 写入不会推动序列）。SQLite 不用。
func (a *Applier) ResetSequences(ctx context.Context) error {
	if a.Dialect != "postgres" {
		return nil
	}
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // 提交以后再回滚没有影响
	if err := resetSequences(ctx, tx, migrate.Tables); err != nil {
		return err
	}
	return tx.Commit()
}

// SyncCursor 记着新站追到了旧站的哪一条变更日志。
//
// 变更日志的 ID 是写入时分配、提交时才看得见的：PostgreSQL 上并发的事务可能先提交大的 ID，
// 小的还在路上。所以除了"追到了哪"，还要记着中间缺的 ID，下次一起要；等了 staleGap 还没出现的，
// 是回滚掉了，不再等。
type SyncCursor struct {
	After int64               `json:"after"`
	Gaps  map[int64]time.Time `json:"gaps,omitempty"`
	Retry map[string][]int64  `json:"retry,omitempty"` // 上次没写进去的行，下次点名再要
}

// InitCursor 从刚恢复好的数据库里的变更日志定下起点：最大的 ID，加上它前面一段里缺的 ID
// （导出快照时还没提交的事务）。
func InitCursor(ctx context.Context, sdb *sql.DB, dialect string, now time.Time) (*SyncCursor, error) {
	c := &SyncCursor{Gaps: map[int64]time.Time{}}
	var maxID sql.NullInt64
	if err := sdb.QueryRowContext(ctx, `SELECT MAX("id") FROM `+quote(changelog.Table)).Scan(&maxID); err != nil {
		return nil, err
	}
	c.After = maxID.Int64
	lo := max(0, c.After-MaxGaps)
	rows, err := sdb.QueryContext(ctx, `SELECT "id" FROM `+quote(changelog.Table)+` WHERE "id" > `+placeholders(dialect, 1, 1), lo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	have := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		have[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for id := lo + 1; id <= c.After; id++ {
		if !have[id] {
			c.Gaps[id] = now
		}
	}
	return c, nil
}

// Request 是下一次要变更的请求。
func (c *SyncCursor) Request(limit int) ChangesRequest {
	req := ChangesRequest{After: c.After, Limit: limit, Rows: c.Retry}
	for id := range c.Gaps {
		req.Gaps = append(req.Gaps, id)
	}
	slices.Sort(req.Gaps)
	return req
}

// Advance 记下这次拿到的变更：拿到的不再缺；新的最大 ID 之前没拿到的记成缺的；等太久的不等了。
// failed 是这次没写进去的行，下次点名再要。
func (c *SyncCursor) Advance(h *ChangesHeader, failed []RowError, now time.Time) {
	if c.Gaps == nil {
		c.Gaps = map[int64]time.Time{}
	}
	seen := make(map[int64]bool, len(h.Logs))
	top := c.After
	for _, id := range h.Logs {
		seen[id] = true
		delete(c.Gaps, id)
		top = max(top, id)
	}
	if top > c.After {
		lo := max(c.After+1, top-4*MaxGaps)
		for id := lo; id <= top; id++ {
			if !seen[id] {
				c.Gaps[id] = now
			}
		}
		c.After = top
	}
	for id, t := range c.Gaps {
		if now.Sub(t) > staleGap {
			delete(c.Gaps, id)
		}
	}
	if len(c.Gaps) > MaxGaps {
		ids := make([]int64, 0, len(c.Gaps))
		for id := range c.Gaps {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids[:len(ids)-MaxGaps] {
			delete(c.Gaps, id)
		}
	}
	c.Retry = nil
	for _, f := range failed {
		if c.Retry == nil {
			c.Retry = map[string][]int64{}
		}
		c.Retry[f.Table] = append(c.Retry[f.Table], f.ID)
	}
}

// Settle 在旧站冻结、拉完最后一次以后调用：那时所有事务都结束了，还缺的就是回滚掉的。
func (c *SyncCursor) Settle() { c.Gaps = nil }
