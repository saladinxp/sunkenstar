// Package db 负责打开数据库（PostgreSQL 或 SQLite）、执行迁移、注册全局钩子。
package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite" // 注册 "sqlite" 驱动（纯 Go，不需要 CGO）

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/migrate"
	"sunkenstar/internal/say"
)

// Open 打开数据库并返回 Ent 客户端。driver 是 "sqlite" 或 "postgres"。
func Open(driver, dsn string) (*ent.Client, error) {
	sdb, err := openSQL(driver, dsn, siteQuiet)
	if err != nil {
		return nil, err
	}
	d := dialect.SQLite
	if driver == "postgres" {
		d = dialect.Postgres
	}
	drv := &clientDriver{Driver: entsql.OpenDB(d, sdb)}
	client := ent.NewClient(ent.Driver(drv))
	drv.client = client
	// 闸门在外层：冻结时连变更日志都不用写。
	g := &Gate{}
	client.Use(g.hook(), changeLogHook())
	gates.Store(client, g)
	pools.Store(client, drv)
	return client, nil
}

// clientDriver 在关掉客户端时把它从 pools 和 gates 里去掉：安装向导每试一次就开一个，不去掉会一直留着。
type clientDriver struct {
	*entsql.Driver
	client *ent.Client
}

func (d *clientDriver) Close() error {
	pools.Delete(d.client)
	gates.Delete(d.client)
	return d.Driver.Close()
}

var pools sync.Map // *ent.Client → *clientDriver

func driverOf(c *ent.Client) *clientDriver {
	d, _ := pools.Load(c)
	drv, _ := d.(*clientDriver)
	return drv
}

// Pool 返回 Open 给这个客户端开的连接池；不是 Open 打开的客户端返回 nil。
// 要在同一条连接上执行几条语句（不能放进事务的那种，比如不挡写入地建索引）时用。
func Pool(c *ent.Client) *sql.DB {
	if d := driverOf(c); d != nil {
		return d.DB()
	}
	return nil
}

// PostgresConns 是 PostgreSQL 默认最多开几条连接。
const PostgresConns = 20

// SetMaxConns 改连接池最多开几条连接，留一半空闲着备用。只对 PostgreSQL 有意义：
// SQLite 同一时间只能有一个写入者，多开没有用。
func SetMaxConns(c *ent.Client, n int) {
	if d := Pool(c); d != nil && n > 0 {
		d.SetMaxOpenConns(n)
		d.SetMaxIdleConns(max(n/2, 1))
	}
}

// pgConnected 是每条 PostgreSQL 连接连上以后做的。
func pgConnected(ctx context.Context, c *pgx.Conn) error {
	// 取出来的时间不设就是服务器的时区，导出、接口、群通知里的时间就跟着服务器变（+08:00）。SQLite 是 UTC，这里也一样。
	c.TypeMap().RegisterType(&pgtype.Type{Name: "timestamptz", OID: pgtype.TimestamptzOID, Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC}})
	return jitOff(ctx, c)
}

// jitOff 关掉 PostgreSQL 的即时编译。它给跑几秒以上的统计用，每次要先编译一两百毫秒；
// 论坛的查询都很短，数据库估高了行数时白白慢一截。关不掉（老版本没有这一项）也没关系。
func jitOff(ctx context.Context, c *pgx.Conn) error {
	_, _ = c.PgConn().Exec(ctx, "SET jit = off").ReadAll()
	return nil
}

// OpenSQL 打开数据库连接池并确认能连上，连接参数和 Open 一样。备份和恢复直接用它读写各表。
func OpenSQL(driver, dsn string) (*sql.DB, error) { return openSQL(driver, dsn, bulkQuiet) }

// openSQL 的 quiet 是对面多久没动静就断开，见 dial.go。
func openSQL(driver, dsn string, quiet time.Duration) (*sql.DB, error) {
	var sdb *sql.DB
	switch driver {
	case "sqlite":
		path, err := sqliteDSN(dsn)
		if err != nil {
			return nil, err
		}
		if sdb, err = sql.Open("sqlite", path); err != nil {
			return nil, err
		}
		// SQLite 同一时间只能有一个写入者。WAL 模式下读不阻塞写；
		// _txlock=immediate 让事务一开始就拿写锁，避免"读了一半再升级成写"导致的 SQLITE_BUSY。
		sdb.SetMaxOpenConns(4)
		sdb.SetMaxIdleConns(4)
		sdb.SetConnMaxIdleTime(5 * time.Minute)
	case "postgres":
		var err error
		cfg, err := pgx.ParseConfig(dsn)
		if err != nil {
			return nil, err
		}
		cfg.DialFunc = dialPostgres(cfg.ConnectTimeout, quiet)
		sdb = stdlib.OpenDB(*cfg, stdlib.OptionAfterConnect(pgConnected))
		sdb.SetMaxOpenConns(PostgresConns)
		sdb.SetMaxIdleConns(PostgresConns / 2)
		sdb.SetConnMaxIdleTime(5 * time.Minute)
	default:
		return nil, fmt.Errorf("db: unsupported driver %q", driver)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sdb.PingContext(ctx); err != nil {
		_ = sdb.Close()
		return nil, say.Errorf("db: 连接失败：%w", err)
	}
	return sdb, nil
}

// OpenReader 打开一个只用来读的连接池，给同步转移时旧站读数据用。
// PostgreSQL 和 OpenSQL 一样；SQLite 不用 _txlock=immediate（那样读事务也要拿写锁，会挡住论坛写入），
// 在 WAL 模式下，一个读事务里看到的是开始那一刻的数据，不挡写入。
func OpenReader(driver, dsn string) (*sql.DB, error) {
	if driver != "sqlite" || strings.HasPrefix(dsn, "file:") && strings.Contains(dsn, "_txlock=deferred") {
		return OpenSQL(driver, dsn)
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "query_only(1)")
	q.Set("_txlock", "deferred")
	sdb, err := sql.Open("sqlite", sqliteURI(SQLitePath(dsn), q))
	if err != nil {
		return nil, err
	}
	sdb.SetMaxOpenConns(2)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sdb.PingContext(ctx); err != nil {
		_ = sdb.Close()
		return nil, say.Errorf("db: 连接失败：%w", err)
	}
	return sdb, nil
}

// OpenSQLiteReadOnly 只读打开一个 SQLite 文件（比如 VACUUM INTO 得到的快照）。
func OpenSQLiteReadOnly(path string) (*sql.DB, error) {
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "query_only(1)")
	sdb, err := sql.Open("sqlite", sqliteURI(path, q))
	if err != nil {
		return nil, err
	}
	sdb.SetMaxOpenConns(1)
	if err := sdb.Ping(); err != nil {
		sdb.Close()
		return nil, err
	}
	return sdb, nil
}

// SQLitePath 从连接串里取出数据库文件的路径；file: 形式的连接串去掉前缀和参数，转义过的字符还原。
func SQLitePath(dsn string) string {
	p, ok := strings.CutPrefix(dsn, "file:")
	if !ok {
		return dsn
	}
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	if raw, err := url.PathUnescape(p); err == nil {
		return raw
	}
	return p
}

// 这几个字符在 file: 地址里有别的意思，路径里有的话要转义。
var sqliteEscape = strings.NewReplacer("%", "%25", "?", "%3F", "#", "%23")

// sqliteURI 把文件路径和参数拼成 file: 开头的连接串。path 照原样写，不用先转义：
// 直接拼的话，路径里有 # 时后面的都会丢掉，数据库就建到别的地方去了。
func sqliteURI(path string, q url.Values) string {
	return "file:" + sqliteEscape.Replace(path) + "?" + q.Encode()
}

// Migrate 自动迁移数据结构。Ent 默认只加不删（不删列、不删索引），符合"迁移只加不删"的约定。
// PostgreSQL 和 SQLite 的表结构变更都在事务里执行，失败会整体回滚。
// 跑完论坛才打开，所以 PostgreSQL 上大表的索引不在这里建，留到后台（late.go）。
func Migrate(ctx context.Context, client *ent.Client) error {
	big, err := bigTables(ctx, client)
	if err != nil {
		return err
	}
	if err := client.Schema.Create(ctx, migrate.WithForeignKeys(true), withLate(big)); err != nil {
		return err
	}
	for _, q := range exprIndexes {
		if ix, _ := plainIndex(q); big[ix.Table] {
			continue // 已经有了的话不用建，没有就留到后台
		}
		if _, err := client.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// exprIndexes 是按算出来的值建的索引，Ent 的表结构里写不了，在这里补上，SQLite 和 PostgreSQL 都是这么写。
// 求助列表按真正最后一次有人发言的时间排（forum 里的 byLastReply），没有它，没解决的求助多了每次都要全看一遍。
var exprIndexes = []string{
	`CREATE INDEX IF NOT EXISTS thread_help_reply ON threads (COALESCE(replied_at, last_post_at), id) WHERE help = 1`,
	`CREATE INDEX IF NOT EXISTS thread_help_reply_board ON threads (board_id, deleted_at, COALESCE(replied_at, last_post_at), id) WHERE help = 1`,
}

// BackupSQLite 用 VACUUM INTO 把 SQLite 数据库复制到 dest。
// 得到的是某一时刻的完整快照，论坛不用停；dest 已存在时会报错，不会覆盖。
func BackupSQLite(ctx context.Context, dsn, dest string) error {
	path, err := sqliteDSN(dsn)
	if err != nil {
		return err
	}
	sdb, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer sdb.Close()
	_, err = sdb.ExecContext(ctx, "VACUUM INTO ?", dest)
	return err
}

// EmptyWAL 把 SQLite 的 WAL（最近的改动先写在这个文件里）并进数据库文件，再清空：改之前的字也在里面，
// 平常要等它写满一轮才会被盖掉。有人正在读，一秒内等不到的返回 false，过一会儿再来。别的数据库什么都不做。
func EmptyWAL(ctx context.Context, c *ent.Client) (bool, error) {
	d := driverOf(c)
	if d == nil || d.Dialect() != dialect.SQLite {
		return true, nil
	}
	conn, err := d.DB().Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	// 等的时候谁都写不了，所以比平常的 5 秒短
	var wait int
	if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&wait); err != nil {
		return false, err
	}
	if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout = 1000"); err != nil {
		return false, err
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), fmt.Sprintf("PRAGMA busy_timeout = %d", wait))
	}()
	var busy, pages, moved int
	err = conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &pages, &moved)
	return err == nil && busy == 0, err
}

// sqliteDSN 把文件路径转换成带推荐参数的 modernc 连接串。
// 已经是 file: 开头的连接串原样使用，方便高级用户自己调参数。
func sqliteDSN(dsn string) (string, error) {
	if strings.HasPrefix(dsn, "file:") {
		return dsn, nil
	}
	if dir := filepath.Dir(dsn); dir != "" {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return "", say.Errorf("db: 无法创建数据目录 %s：%w", dir, err)
		}
	}
	q := url.Values{}
	for _, p := range []string{"foreign_keys(1)", "journal_mode(WAL)", "synchronous(NORMAL)", "busy_timeout(5000)",
		"secure_delete(1)"} { // 删掉、改掉的字当场涂掉。不开的话只是标成空的，帖子彻底删除了，从文件里还搜得到
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	// 默认会把 time.Time 按 String() 存成文本（带单调时钟读数），换成标准格式，按字符串排序也是对的。
	q.Set("_time_format", "sqlite")
	// SQLite 按文字比时间，时区不一样的写法会比错（"00:00+09:00" 排在 "15:30+00:00" 后面，其实是同一天的前半小时）。
	// 存的和查的都先换成 UTC，写代码时就不用一处一处记着换。
	q.Set("_timezone", "UTC")
	return sqliteURI(dsn, q), nil
}
