package forum

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/say"
)

// 搜索用的索引（只有 PostgreSQL 有）。
//
// 楼层内容、主题标题和用户名按"相邻两个字"拆开，建成 GIN 索引："快递站"拆成"快递""递站"，搜"快递"时直接翻到有它的
// 楼层，不用从头扫。不用 pg_trgm：它按三个字拆，中文最常搜的两个字的词用不上，还得装扩展。
//
// 两个字拼成一个整数存（每个字的 Unicode 编号占 21 位），比存文字小，建得也快。
//
// 索引由论坛在后台建（CREATE INDEX CONCURRENTLY），不挡发帖，站长什么都不用做。新装的站马上就好；
// 从老版本升级、已经有很多帖子的站，每一百万楼要一两分钟，建好以前搜索照旧从头扫。
// 函数和索引不在 Ent 的表结构里：迁移只加不删，不会动它们；备份里也没有，恢复以后下次启动再建。

const (
	gramsFunc  = "sunkenstar_grams"
	bodyGrams  = "post_body_grams"
	titleGrams = "thread_title_grams"
	nameGrams  = "user_name_grams"
)

// 拆字的规则变了要换个函数名、索引名：已经建好的索引是按老规则拆的。
const createGrams = `CREATE FUNCTION ` + gramsFunc + `(t text) RETURNS bigint[]
LANGUAGE plpgsql IMMUTABLE STRICT PARALLEL SAFE AS $$
DECLARE
  g bigint[];
  prev bigint;
  c text;
  i int := 0;
BEGIN
  t := lower(t);
  IF length(t) < 2 THEN
    RETURN '{}';
  END IF;
  g := array_fill(0::bigint, ARRAY[length(t) - 1]);
  FOREACH c IN ARRAY string_to_array(t, NULL) LOOP
    IF i > 0 THEN
      g[i] := prev << 21 | ascii(c);
    END IF;
    prev := ascii(c);
    i := i + 1;
  END LOOP;
  RETURN g;
END $$`

// 新写的先攒在一边，攒够了再一起整理进索引，这样发帖不用等。攒多少由 gin_pending_list_limit 定（KB）：
// 默认 4 MB，攒满的那一刻发帖的人要等大半秒；改成 256 KB，整理得勤一些，每次快得多，总的工夫一样。
const gramsWith = ` WITH (gin_pending_list_limit = 256)`

var searchIndexes = []struct{ name, create string }{
	{titleGrams, `CREATE INDEX CONCURRENTLY ` + titleGrams + ` ON threads USING gin (` + gramsFunc + `(title))` + gramsWith},
	{bodyGrams, `CREATE INDEX CONCURRENTLY ` + bodyGrams + ` ON posts USING gin (` + gramsFunc + `(body))` + gramsWith},
	{nameGrams, `CREATE INDEX CONCURRENTLY ` + nameGrams + ` ON users USING gin (` + gramsFunc + `(username_key))` + gramsWith},
}

// searchLock 是建索引（不管是不是搜索用的）时占的数据库锁的编号，随便取的，和别的程序不重就行。
const searchLock = 0x53756e6b656e // "Sunken"

// SearchIndexed 表示搜索能用上索引了。
func (s *Service) SearchIndexed() bool { return s.searchIndexed.Load() }

// EnsureSearchIndex 建好搜索用的索引，已经有了就直接用。会一直等到建完，要放在后台跑；ctx 取消时停下，
// 建了一半的下次启动重来。building 在真的要开始建时调用一次（写日志用）。
// SQLite、字符编码不是 UTF-8 的 PostgreSQL 不建，搜索照旧从头扫，返回 false。
func (s *Service) EnsureSearchIndex(ctx context.Context, building func()) (bool, error) {
	pool := db.Pool(s.db)
	if s.dialect != "postgres" || pool == nil {
		return false, nil
	}
	ok := false
	err := indexing(ctx, pool, func(conn *sql.Conn) (err error) {
		ok, err = s.buildSearchIndex(ctx, conn, building)
		return err
	})
	return ok, err
}

// indexing 占一条连接，抢到建索引的锁，再去做 do。
func indexing(ctx context.Context, pool *sql.DB, do func(*sql.Conn) error) error {
	// CREATE INDEX CONCURRENTLY 不能放进事务，会话设置又只对一条连接有效，所以要占着一条连接。
	conn, err := pool.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// 数据库可能给每条语句设了时限，建大索引会超过它。
	if _, err := conn.ExecContext(ctx, "SET statement_timeout = 0"); err != nil {
		return err
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), "RESET statement_timeout") //nolint:errcheck // 连接要是断了，池子会换一条
	// 同时只让一个进程建：两个一起建同一张表的索引，数据库会当成死锁，掐掉一个。
	// 抢不到就过一会儿再抢，不能挂在数据库里等：建索引的要等所有正在执行的语句结束，会互相等。
	for {
		var got bool
		if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", int64(searchLock)).Scan(&got); err != nil {
			return err
		}
		if got {
			break
		}
		if err := sleep(ctx, 2*time.Second); err != nil {
			return err
		}
	}
	defer conn.ExecContext(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", int64(searchLock)) //nolint:errcheck // 连接断了锁自己会放
	return do(conn)
}

// EnsureIndexes 建好迁移时因为表太大留下的索引（db.MissingIndexes），要放在后台跑；ctx 取消时停下，下次启动接着建。
// 每开始建一个调用一次 building。返回建了几个。
func (s *Service) EnsureIndexes(ctx context.Context, building func(db.Index)) (int, error) {
	pool := db.Pool(s.db)
	if s.dialect != "postgres" || pool == nil {
		return 0, nil
	}
	n := 0
	err := indexing(ctx, pool, func(conn *sql.Conn) error {
		list, err := db.MissingIndexes(ctx, s.db)
		if err != nil {
			return err
		}
		for _, ix := range list {
			start := func() { building(ix) }
			if err := ensureIndex(ctx, conn, ix.Name, ix.Create, &start); err != nil {
				return say.Errorf("建索引 %s：%w", ix.Name, err)
			}
			n++
		}
		return nil
	})
	return n, err
}

func (s *Service) buildSearchIndex(ctx context.Context, conn *sql.Conn, building func()) (bool, error) {
	var enc string
	if err := conn.QueryRowContext(ctx, "SHOW server_encoding").Scan(&enc); err != nil {
		return false, err
	}
	if enc != "UTF8" {
		return false, nil
	}
	var has bool
	if err := conn.QueryRowContext(ctx, "SELECT to_regproc($1) IS NOT NULL", gramsFunc).Scan(&has); err != nil {
		return false, err
	}
	if !has {
		if _, err := conn.ExecContext(ctx, createGrams); err != nil {
			return false, say.Errorf("建搜索用的函数：%w", err)
		}
	}
	for _, ix := range searchIndexes {
		if err := ensureIndex(ctx, conn, ix.name, ix.create, &building); err != nil {
			return false, say.Errorf("建搜索索引 %s：%w", ix.name, err)
		}
		if ix.name == bodyGrams {
			s.searchIndexed.Store(true) // 标题和内容都好了，不用等用户名的
		}
	}
	s.namesIndexed.Store(true)
	return true, nil
}

// sleep 等一会儿，ctx 取消时马上返回。
func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// ensureIndex 等到索引 name 建好能用。数据库里正在建的（上一个进程断开了，数据库还没停下）就等它；
// 建到一半断掉的留着一个不能用的，删掉重来。
func ensureIndex(ctx context.Context, conn *sql.Conn, name, create string, building *func()) error {
	for tries := 0; ; {
		var valid, busy bool
		err := conn.QueryRowContext(ctx, `SELECT i.indisvalid, EXISTS (SELECT 1 FROM pg_stat_progress_create_index p WHERE p.index_relid = i.indexrelid)
			FROM pg_index i WHERE i.indexrelid = to_regclass($1)`, name).Scan(&valid, &busy)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if tries++; tries > 3 {
				return say.New("建了几次都没建成")
			}
			if *building != nil {
				(*building)()
				*building = nil
			}
			if _, err := conn.ExecContext(ctx, create); err != nil {
				return err
			}
		case err != nil:
			return err
		case valid:
			return nil
		case busy:
			if err := sleep(ctx, 5*time.Second); err != nil {
				return err
			}
		default:
			if _, err := conn.ExecContext(ctx, "DROP INDEX IF EXISTS "+name); err != nil {
				return err
			}
		}
	}
}

// recentPosts 是搜索时先看的最近多少层楼（只搜标题时是多少个主题）。常见的词在这里面就够一页了，不用把几十万个命中都找出来再排序。
var recentPosts = 10000 // 测试里会改小

// 搜几个词时，标题里有其中一个的主题估计多过 manyTitles 个，就只看最近 recentTitles 个主题（见 searchIDs）。
var manyTitles = 5000 // 测试里会改小

const recentTitles = 100000

// searchIDs 用索引找匹配的楼层：最新的在前，最多 n 个 ID。
// 用不上索引时 indexed 是 false，由调用的人从头扫：没建好索引，或者关键词都只有一个字、最近的楼层里又不够。
func (s *Service) searchIDs(ctx context.Context, terms []string, o SearchOptions, hidden []int, n int) (ids []int, indexed bool, err error) {
	// 只要一个人发的：先按作者找出他的再看内容，用不着拆字的索引，一个人发得再多也不过几万条。
	if !s.SearchIndexed() || o.Author > 0 {
		return nil, false, nil
	}
	q := searchSQL{o: o, hidden: hidden, terms: terms}
	if ids, err = s.queryIDs(ctx, q.recent(recentPosts, n)); err != nil || len(ids) == n {
		return ids, true, err
	}
	// 最近一万楼里有一些、但是不够：按这个密度估一下，再往前多看一些能够的话，比把所有命中都找出来快。
	// 往前看多少楼就读多少楼；走索引要把全站的命中都读一遍，而且是跳着读，一条算四条的工夫。
	looked := 0.0
	if k := len(ids); k > 0 {
		var total float64
		if total, err = s.rowCount(ctx, q.table()); err != nil {
			return nil, true, err
		}
		look := 2 * float64(n) * float64(recentPosts) / float64(k)
		if look < 4*total*float64(k)/float64(recentPosts) {
			looked = look
			if ids, err = s.queryIDs(ctx, q.recent(int(look), n)); err != nil || len(ids) == n {
				return ids, true, err
			}
		}
	}
	all, ok := q.indexed(n, 0)
	if !ok {
		return nil, false, nil
	}
	// 全站有很多、最近却没人提的词（去年的世界杯）：要是命中的多到都读一遍比往前看十倍还费事，就先往前看十倍。
	if wide := 10 * recentPosts; looked < float64(wide) {
		hits, err := s.guessHits(ctx, q, " AND ")
		if err != nil {
			return nil, true, err
		}
		if 4*hits > float64(wide) {
			if ids, err = s.queryIDs(ctx, q.recent(wide, n)); err != nil || len(ids) == n {
				return ids, true, err
			}
		}
	}
	// 几个词都很常见时，光是标题里有其中一个的主题就有几十万，个个都要去看一楼里有没有另外几个：
	// 一亿条帖子的站上要五六秒，刚重启时超时。这时一个在标题、一个在一楼的只看最近的主题；都在标题里、都在内容里的照样找全。
	if !o.TitleOnly && q.long() > 1 {
		t := q
		t.o.TitleOnly = true
		hits, err := s.guessHits(ctx, t, " OR ")
		if err != nil {
			return nil, true, err
		}
		if hits > float64(manyTitles) {
			all, _ = q.indexed(n, recentTitles)
		}
	}
	ids, err = s.queryRoomy(ctx, all)
	return ids, true, err
}

// guessHits 是数据库估计用索引会找出多少个，不用真的找。sep 是几个关键词都要有（AND）还是有一个就行（OR）。
func (s *Service) guessHits(ctx context.Context, sq searchSQL, sep string) (float64, error) {
	var q sqlArgs
	col := "body"
	if sq.o.TitleOnly {
		col = "title"
	}
	q.text.WriteString("EXPLAIN (FORMAT JSON) SELECT 1 FROM " + sq.table() + " WHERE " + sq.hasGrams(&q)(col, sep))
	var out []struct {
		Plan struct {
			Rows float64 `json:"Plan Rows"`
		}
	}
	rows, err := s.db.QueryContext(ctx, q.text.String(), append([]any{pgx.QueryExecModeExec}, q.args...)...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var plan []byte
		if err := rows.Scan(&plan); err != nil {
			return 0, err
		}
		if err := json.Unmarshal(plan, &out); err != nil {
			return 0, err
		}
	}
	if err := rows.Err(); err != nil || len(out) == 0 {
		return 0, err
	}
	return out[0].Plan.Rows, nil
}

// queryRoomy 和 queryIDs 一样，只是让数据库多用一点内存。命中有几十万个时，默认的 4 MB 记不下是哪几行，只记得在哪几页，
// 要把那些页上的楼层一个个重新拆字核对：三千万层楼的站上，全站有三十万处的词要 27 秒，放宽以后 2 秒。
// 用多少拿多少，小站和少见的词不会多占。
func (s *Service) queryRoomy(ctx context.Context, q sqlArgs) ([]int, error) {
	tx, err := db.Pool(s.db).BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck // 只读的，没有要提交的
	if _, err := tx.ExecContext(ctx, "SET LOCAL work_mem = '32MB'"); err != nil {
		return nil, err
	}
	return scanIDs(tx.QueryContext(ctx, q.text.String(), append([]any{pgx.QueryExecModeExec}, q.args...)...))
}

// rowCount 是数据库估计的 table 有多少行（上次自动整理时的数，不用真的数一遍）。
func (s *Service) rowCount(ctx context.Context, table string) (float64, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT greatest(reltuples, 0)::float8 FROM pg_class WHERE oid = to_regclass($1)", table)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var n float64
	for rows.Next() {
		if err := rows.Scan(&n); err != nil {
			return 0, err
		}
	}
	return n, rows.Err()
}

func (s *Service) queryIDs(ctx context.Context, q sqlArgs) ([]int, error) {
	// 每次都按这次的关键词重新选执行计划：常见词和少见的词差很多，记住一个通用的计划会选错；
	// 语句的样子也跟着关键词个数变，不值得都记下来。
	return scanIDs(s.db.QueryContext(ctx, q.text.String(), append([]any{pgx.QueryExecModeExec}, q.args...)...))
}

func scanIDs(rows *sql.Rows, err error) ([]int, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// sqlArgs 边拼 SQL 边记参数。
type sqlArgs struct {
	text strings.Builder
	args []any
}

func (q *sqlArgs) arg(v any) string {
	if s, ok := v.(string); ok {
		v = db.CleanText(s) // queryRoomy 直接用连接池，不经过 db 包里收拾参数的那一层
	}
	q.args = append(q.args, v)
	return "$" + strconv.Itoa(len(q.args))
}

func (q *sqlArgs) ids(v []int) string {
	out := make([]string, len(v))
	for i, id := range v {
		out[i] = strconv.Itoa(id)
	}
	return strings.Join(out, ", ")
}

// searchSQL 拼搜索的 SQL，规则和 searchWhere 一样。p 是楼层，t 是它所在的主题。
type searchSQL struct {
	o      SearchOptions
	hidden []int
	terms  []string
}

// likes 把关键词变成 ILIKE 的参数，% 和 _ 不当通配符。
func (s searchSQL) likes(q *sqlArgs) []string {
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	out := make([]string, len(s.terms))
	for i, t := range s.terms {
		out[i] = q.arg("%" + esc.Replace(t) + "%")
	}
	return out
}

// table 是从哪张表找起：只搜标题时看主题就行，不用翻楼层。
func (s searchSQL) table() string {
	if s.o.TitleOnly {
		return "threads"
	}
	return "posts"
}

// during 是时间范围的条件，col 是发帖时间那一列，每一条前面都有 sep（后面几条用 AND 接）。不限时间时是空的。
func (s searchSQL) during(q *sqlArgs, sep, col string) string {
	out := ""
	if !s.o.After.IsZero() {
		out, sep = sep+col+" >= "+q.arg(s.o.After), " AND "
	}
	if !s.o.Before.IsZero() {
		out += sep + col + " < " + q.arg(s.o.Before)
	}
	return out
}

// inThread 是对主题的条件；只搜标题时，关键词和时间也在里面。
func (s searchSQL) inThread(q *sqlArgs, likes []string) {
	q.text.WriteString("t.deleted_at IS NULL")
	if s.o.BoardID > 0 {
		q.text.WriteString(" AND t.board_id = " + strconv.Itoa(s.o.BoardID))
	}
	if s.o.Tag > 0 {
		q.text.WriteString(" AND t.tag = " + strconv.Itoa(s.o.Tag))
	}
	if len(s.hidden) > 0 {
		q.text.WriteString(" AND t.board_id NOT IN (" + q.ids(s.hidden) + ")")
	}
	if s.o.TitleOnly {
		for _, l := range likes {
			q.text.WriteString(" AND t.title ILIKE " + l)
		}
		q.text.WriteString(s.during(q, " AND ", "t.created_at"))
	}
}

// match 是标题和内容都搜时的完整条件。
func (s searchSQL) match(q *sqlArgs, likes []string) {
	s.inThread(q, likes)
	q.text.WriteString(" AND p.deleted_at IS NULL" + s.during(q, " AND ", "p.created_at"))
	for _, l := range likes {
		// 前一半多余，但是只看楼层自己，数据库可以先用它挡掉大部分，不用都去找主题。
		q.text.WriteString(" AND (p.floor = 1 OR p.body ILIKE " + l + ") AND (p.body ILIKE " + l + " OR p.floor = 1 AND t.title ILIKE " + l + ")")
	}
}

// 只搜标题时，从找到的主题 t 换成它的 1 楼，新的主题在前。
const (
	firstFloor   = " JOIN posts p ON p.thread_id = t.id AND p.floor = 1 AND p.deleted_at IS NULL"
	newestThread = " ORDER BY t.created_at DESC, t.id DESC LIMIT "
)

// recent 只在最近的 look 层楼（只搜标题时是 look 个主题）里找。限了时间时，从那段时间的末尾往前数。
func (s searchSQL) recent(look, n int) sqlArgs {
	var q sqlArgs
	likes := s.likes(&q)
	if s.o.TitleOnly {
		q.text.WriteString("SELECT p.id FROM (SELECT id, created_at, title, board_id, tag, deleted_at FROM threads" + s.during(&q, " WHERE ", "created_at") + " ORDER BY created_at DESC, id DESC LIMIT " +
			strconv.Itoa(look) + ") t" + firstFloor + " WHERE ")
		s.inThread(&q, likes)
		q.text.WriteString(newestThread + strconv.Itoa(n))
		return q
	}
	q.text.WriteString("SELECT p.id FROM (SELECT id, created_at, thread_id, floor, body, deleted_at FROM posts" + s.during(&q, " WHERE ", "created_at") + " ORDER BY created_at DESC, id DESC LIMIT " +
		strconv.Itoa(look) + ") p JOIN threads t ON t.id = p.thread_id WHERE ")
	s.match(&q, likes)
	q.text.WriteString(" ORDER BY p.created_at DESC, p.id DESC LIMIT " + strconv.Itoa(n))
	return q
}

// long 是几个关键词用得上索引。
func (s searchSQL) long() (n int) {
	for _, t := range s.terms {
		if utf8.RuneCountInString(t) >= 2 {
			n++
		}
	}
	return n
}

// hasGrams 返回拼"这一列里有这些关键词"的函数，用得上索引的那种写法；几个关键词之间用 sep 接。
// 只看两个字以上的，一个都没有时返回 nil。
func (s searchSQL) hasGrams(q *sqlArgs) func(col, sep string) string {
	var long []string
	for _, t := range s.terms {
		if utf8.RuneCountInString(t) >= 2 {
			long = append(long, gramsFunc+"("+q.arg(t)+")")
		}
	}
	if len(long) == 0 {
		return nil
	}
	return func(col, sep string) string {
		out := make([]string, len(long))
		for i, g := range long {
			out[i] = gramsFunc + "(" + col + ") @> " + g
		}
		return "(" + strings.Join(out, sep) + ")"
	}
}

// indexed 先用索引找出可能的楼层，再用完整的条件核对。关键词都只有一个字、拆不出两字组时用不上索引，返回 false。
//
// 符合条件的楼层只有两种：两个字以上的关键词都在内容里，或者至少有一个在标题里（那它就是 1 楼）。
// 两种分开找，各用各的索引；合在一起写成"内容里有或者标题里有"，数据库就用不上索引了。
// look 大于 0 时，只有一部分关键词在标题里的只在最近 look 个主题里找。
func (s searchSQL) indexed(n, look int) (sqlArgs, bool) {
	var q sqlArgs
	has := s.hasGrams(&q)
	if has == nil {
		return q, false
	}
	likes := s.likes(&q)
	if s.o.TitleOnly {
		// MATERIALIZED：先找齐再排。不写的话，数据库可能按时间一个个主题倒着试，词很少见时要试遍全站。
		q.text.WriteString("WITH t AS MATERIALIZED (SELECT t.id, t.created_at FROM threads t WHERE " + has("t.title", " AND ") + " AND ")
		s.inThread(&q, likes)
		q.text.WriteString(") SELECT p.id FROM t" + firstFloor + newestThread + strconv.Itoa(n))
		return q, true
	}
	q.text.WriteString("SELECT id FROM (SELECT p.id, p.created_at FROM posts p JOIN threads t ON t.id = p.thread_id WHERE " + has("p.body", " AND ") + " AND ")
	s.match(&q, likes)
	const first = " UNION SELECT p.id, p.created_at FROM "
	sep := " OR "
	if look > 0 {
		sep = " AND "
	}
	q.text.WriteString(first + "threads t JOIN posts p ON p.thread_id = t.id AND p.floor = 1 WHERE " + has("t.title", sep) + " AND ")
	s.match(&q, likes)
	if look > 0 {
		q.text.WriteString(first + "(SELECT id, title, board_id, tag, deleted_at FROM threads" + s.during(&q, " WHERE ", "created_at") + " ORDER BY created_at DESC, id DESC LIMIT " +
			strconv.Itoa(look) + ") t JOIN posts p ON p.thread_id = t.id AND p.floor = 1 WHERE (t.title ILIKE " + strings.Join(likes, " OR t.title ILIKE ") + ") AND ")
		s.match(&q, likes)
	}
	q.text.WriteString(") hit ORDER BY created_at DESC, id DESC LIMIT " + strconv.Itoa(n))
	return q, true
}

// usersByIndex 和 SearchUsers 一样按用户名找人，用索引找：每次搜索都会顺便找人，从头扫的话三百万个用户要大半秒。key 至少两个字。
func (s *Service) usersByIndex(ctx context.Context, key string, page, limit int) ([]*ent.User, bool, error) {
	var q sqlArgs
	k := q.arg(key)
	q.text.WriteString("SELECT id FROM users WHERE " + gramsFunc + "(username_key) @> " + gramsFunc + "(" + k + ") AND strpos(username_key, " + k + ") > 0 AND deleted_at IS NULL" +
		" ORDER BY CASE WHEN username_key = " + k + " THEN 0 WHEN starts_with(username_key, " + k + ") THEN 1 ELSE 2 END, exp DESC, id" +
		" LIMIT " + strconv.Itoa(limit+1) + " OFFSET " + strconv.Itoa((page-1)*limit))
	ids, err := s.queryIDs(ctx, q)
	if err != nil || len(ids) == 0 {
		return nil, false, err
	}
	more := len(ids) > limit
	ids = ids[:min(len(ids), limit)]
	us, err := s.db.User.Query().Where(user.IDIn(ids...)).All(ctx)
	if err != nil {
		return nil, false, err
	}
	slices.SortFunc(us, func(a, b *ent.User) int { return slices.Index(ids, a.ID) - slices.Index(ids, b.ID) })
	return us, more && page < SearchPages, nil
}
