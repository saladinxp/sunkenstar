package backup

// 同步转移（不停机换服务器）：新站先拉一份完整的快照，然后一直追旧站的变更日志；
// 切换时旧站冻结写入，新站拉完最后的变化，再把每张表按 ID 分段算校验值、两边对一遍，对不上的段整段重拉。
// 变更日志只是让平时追得快；最后那一遍逐段核对才是保证，哪怕有写入没记日志（原始 SQL、批量写入的边角情况），
// 切换以后两边也是一样的。
//
// 这个文件是数据部分，两边共用：
//
//	旧站 SyncSource：按变更日志读出改过的行（Changes）、按段算校验值（Sums）、按段读出整段的行（Rows）
//	新站 Applier：把读到的行写进本地数据库，算本地的校验值
//
// 旧站返回的都是一行一个 JSON：
//
//	{"h":{"latest":1300,"logs":[1201,1202],"more":false}}  只有 Changes 有，最先发
//	{"t":"posts","r":{"id":5,…}}                           一行数据，写法和备份包一样
//	{"t":"posts","d":[6,7]}                                这些行在旧站已经没有了
//	{"t":"posts","b":[{"i":0,"n":1000,"h":"…"}]}           只有 Sums 有：每段的行数和校验值
//	{"end":true}                                           最后一行，没有它说明传到一半断了
//	{"err":"…"}                                            旧站中途出错

import (
	"bufio"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"entgo.io/ent/dialect/sql/schema"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/aicheck"
	"sunkenstar/internal/ent/anonalias"
	"sunkenstar/internal/ent/apitoken"
	"sunkenstar/internal/ent/app"
	"sunkenstar/internal/ent/appcoin"
	"sunkenstar/internal/ent/appgrant"
	"sunkenstar/internal/ent/appnote"
	"sunkenstar/internal/ent/appvip"
	"sunkenstar/internal/ent/attachment"
	"sunkenstar/internal/ent/block"
	"sunkenstar/internal/ent/board"
	"sunkenstar/internal/ent/bookmark"
	"sunkenstar/internal/ent/changelog"
	"sunkenstar/internal/ent/checkin"
	"sunkenstar/internal/ent/coinlog"
	"sunkenstar/internal/ent/comment"
	"sunkenstar/internal/ent/conversation"
	"sunkenstar/internal/ent/daystat"
	"sunkenstar/internal/ent/diceroll"
	"sunkenstar/internal/ent/digest"
	"sunkenstar/internal/ent/draft"
	"sunkenstar/internal/ent/draw"
	"sunkenstar/internal/ent/drawwinner"
	"sunkenstar/internal/ent/emoji"
	"sunkenstar/internal/ent/emojipack"
	"sunkenstar/internal/ent/explog"
	"sunkenstar/internal/ent/follow"
	"sunkenstar/internal/ent/heldpost"
	"sunkenstar/internal/ent/identity"
	"sunkenstar/internal/ent/invite"
	"sunkenstar/internal/ent/linkcard"
	"sunkenstar/internal/ent/mailnote"
	"sunkenstar/internal/ent/message"
	"sunkenstar/internal/ent/migrate"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/notification"
	"sunkenstar/internal/ent/oldname"
	"sunkenstar/internal/ent/passkey"
	"sunkenstar/internal/ent/pic"
	"sunkenstar/internal/ent/poll"
	"sunkenstar/internal/ent/polloption"
	"sunkenstar/internal/ent/pollvote"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/ent/postrevision"
	"sunkenstar/internal/ent/pushsub"
	"sunkenstar/internal/ent/reaction"
	"sunkenstar/internal/ent/report"
	"sunkenstar/internal/ent/salvage"
	"sunkenstar/internal/ent/section"
	"sunkenstar/internal/ent/session"
	"sunkenstar/internal/ent/setting"
	"sunkenstar/internal/ent/shopcode"
	"sunkenstar/internal/ent/shopitem"
	"sunkenstar/internal/ent/shoporder"
	"sunkenstar/internal/ent/sitebadge"
	"sunkenstar/internal/ent/sitenote"
	"sunkenstar/internal/ent/sitenoteto"
	"sunkenstar/internal/ent/thread"
	"sunkenstar/internal/ent/threadread"
	"sunkenstar/internal/ent/threadview"
	"sunkenstar/internal/ent/threadwatch"
	"sunkenstar/internal/ent/tip"
	"sunkenstar/internal/ent/topupbatch"
	"sunkenstar/internal/ent/topupcode"
	"sunkenstar/internal/ent/twofactor"
	"sunkenstar/internal/ent/upload"
	"sunkenstar/internal/ent/user"
	"sunkenstar/internal/ent/userbadge"
	"sunkenstar/internal/ent/userframe"
	"sunkenstar/internal/ent/usertoken"
	"sunkenstar/internal/ent/wager"
	"sunkenstar/internal/ent/wagerbet"
	"sunkenstar/internal/ent/wageroption"
	"sunkenstar/internal/say"
)

const (
	// DefaultBucket 是核对时每段多少个 ID。一段对不上就整段重拉，太大重拉得多，太小校验值列表太长。
	DefaultBucket = 1000
	maxBucket     = 1 << 20

	defaultChangeLimit = 2000
	maxChangeLimit     = 10000
	// MaxGaps 是请求里最多带多少个"中间缺的变更日志 ID"。
	MaxGaps = 5000
)

// entityTables 是 Ent 类型名到表名（变更日志里记的是类型名）。
var entityTables = map[string]string{
	ent.TypeAICheck:      aicheck.Table,
	ent.TypeAPIToken:     apitoken.Table,
	ent.TypeAnonAlias:    anonalias.Table,
	ent.TypeApp:          app.Table,
	ent.TypeAppCoin:      appcoin.Table,
	ent.TypeAppGrant:     appgrant.Table,
	ent.TypeAppNote:      appnote.Table,
	ent.TypeAppVIP:       appvip.Table,
	ent.TypeAttachment:   attachment.Table,
	ent.TypeBoard:        board.Table,
	ent.TypeBookmark:     bookmark.Table,
	ent.TypeChangeLog:    changelog.Table,
	ent.TypeCheckin:      checkin.Table,
	ent.TypeCoinLog:      coinlog.Table,
	ent.TypeComment:      comment.Table,
	ent.TypeConversation: conversation.Table,
	ent.TypeThreadWatch:  threadwatch.Table,
	ent.TypeFollow:       follow.Table,
	ent.TypeHeldPost:     heldpost.Table,
	ent.TypeBlock:        block.Table,
	ent.TypeDayStat:      daystat.Table,
	ent.TypeDiceRoll:     diceroll.Table,
	ent.TypeDigest:       digest.Table,
	ent.TypeDraft:        draft.Table,
	ent.TypeDraw:         draw.Table,
	ent.TypeDrawWinner:   drawwinner.Table,
	ent.TypeEmoji:        emoji.Table,
	ent.TypeEmojiPack:    emojipack.Table,
	ent.TypeExpLog:       explog.Table,
	ent.TypeIdentity:     identity.Table,
	ent.TypeInvite:       invite.Table,
	ent.TypeLinkCard:     linkcard.Table,
	ent.TypeMailNote:     mailnote.Table,
	ent.TypeMessage:      message.Table,
	ent.TypeModLog:       modlog.Table,
	ent.TypeNotification: notification.Table,
	ent.TypeOldName:      oldname.Table,
	ent.TypePasskey:      passkey.Table,
	ent.TypePic:          pic.Table,
	ent.TypePoll:         poll.Table,
	ent.TypePollOption:   polloption.Table,
	ent.TypePollVote:     pollvote.Table,
	ent.TypePost:         post.Table,
	ent.TypePostRevision: postrevision.Table,
	ent.TypePushSub:      pushsub.Table,
	ent.TypeReaction:     reaction.Table,
	ent.TypeReport:       report.Table,
	ent.TypeSalvage:      salvage.Table,
	ent.TypeSection:      section.Table,
	ent.TypeSession:      session.Table,
	ent.TypeSetting:      setting.Table,
	ent.TypeShopCode:     shopcode.Table,
	ent.TypeShopItem:     shopitem.Table,
	ent.TypeShopOrder:    shoporder.Table,
	ent.TypeSiteBadge:    sitebadge.Table,
	ent.TypeSiteNote:     sitenote.Table,
	ent.TypeSiteNoteTo:   sitenoteto.Table,
	ent.TypeThread:       thread.Table,
	ent.TypeThreadRead:   threadread.Table,
	ent.TypeThreadView:   threadview.Table,
	ent.TypeTip:          tip.Table,
	ent.TypeTopupBatch:   topupbatch.Table,
	ent.TypeTopupCode:    topupcode.Table,
	ent.TypeTwoFactor:    twofactor.Table,
	ent.TypeUpload:       upload.Table,
	ent.TypeUser:         user.Table,
	ent.TypeUserBadge:    userbadge.Table,
	ent.TypeUserFrame:    userframe.Table,
	ent.TypeUserToken:    usertoken.Table,
	ent.TypeWager:        wager.Table,
	ent.TypeWagerBet:     wagerbet.Table,
	ent.TypeWagerOption:  wageroption.Table,
}

// syncTables 是要同步的表，被引用的在前。变更日志本身不同步：新站自己从头记。
func syncTables(tables []*schema.Table) []*schema.Table {
	var out []*schema.Table
	for _, t := range ordered(tables) {
		if t.Name != changelog.Table {
			out = append(out, t)
		}
	}
	return out
}

// syncColumns 是每张表程序认识、数据库里也有的列（和导出时一样）。
func syncColumns(ctx context.Context, q queryer, dialect string, tables []*schema.Table) (map[string][]string, error) {
	out := make(map[string][]string, len(tables))
	for _, t := range tables {
		have, err := existingColumns(ctx, q, dialect, t.Name)
		if err != nil {
			return nil, err
		}
		var cols []string
		for _, c := range t.Columns {
			if have[c.Name] {
				cols = append(cols, c.Name)
			}
		}
		if len(cols) == 0 || cols[0] != "id" {
			return nil, say.Errorf("数据库里的表 %s 和程序对不上（没有这张表，或者第一列不是 id）", t.Name)
		}
		out[t.Name] = cols
	}
	return out, nil
}

func schemaOf(tables []*schema.Table, cols map[string][]string) []Table {
	out := make([]Table, 0, len(tables))
	for _, t := range tables {
		out = append(out, Table{Name: t.Name, Columns: cols[t.Name]})
	}
	return out
}

// SameSchema 比较两边的表和列，返回第一处不一样的地方；一样时返回空字符串。
func SameSchema(a, b []Table) string {
	idx := map[string][]string{}
	for _, t := range b {
		idx[t.Name] = t.Columns
	}
	for _, t := range a {
		cols, ok := idx[t.Name]
		if !ok {
			return say.F("表 %s 只有一边有", t.Name)
		}
		if !slices.Equal(t.Columns, cols) {
			return say.F("表 %s 的列不一样", t.Name)
		}
		delete(idx, t.Name)
	}
	for name := range idx {
		return say.F("表 %s 只有一边有", name)
	}
	return ""
}

// SyncInfo 是旧站在开始同步时告诉新站的：同步密钥、版本、数据库和每张表的列。
type SyncInfo struct {
	Key     string  `json:"key"`
	Version string  `json:"version"`
	Driver  string  `json:"driver"`
	Tables  []Table `json:"tables"`
}

// ChangesRequest 要旧站 After 之后的变更，外加 Gaps 里这些中间缺的变更日志
// （拉的时候还没提交的事务），和 Rows 里点名要的行（上次没写进去、要再拉一次的）。
type ChangesRequest struct {
	After int64              `json:"after"`
	Gaps  []int64            `json:"gaps,omitempty"`
	Rows  map[string][]int64 `json:"rows,omitempty"`
	Limit int                `json:"limit,omitempty"`
}

// ChangesHeader 是 Changes 返回的第一行。
type ChangesHeader struct {
	Latest int64   `json:"latest"` // 旧站最新一条变更日志的 ID
	Logs   []int64 `json:"logs"`   // 这次返回的变更日志
	More   bool    `json:"more"`   // 一次没拿完，接着拉
}

// SumsRequest 要这些表（为空时是所有表）每段的校验值。
type SumsRequest struct {
	Tables []string `json:"tables,omitempty"`
	Bucket int64    `json:"bucket"`
}

// Bucket 是一段：ID 在 [I×每段大小, (I+1)×每段大小) 里的行。
type Bucket struct {
	I int64  `json:"i"`
	N int64  `json:"n"` // 行数
	H string `json:"h"` // 这些行（按 ID 排好、每行末尾加换行）的 SHA-256 前 16 字节
}

// TableSums 是一张表每段的校验值，没有行的段不列出来。
type TableSums struct {
	Table   string   `json:"t"`
	Buckets []Bucket `json:"b"`
}

// Diff 比较两边一张表的校验值，返回对不上的段号（只有一边有的也算）。
func (a TableSums) Diff(b TableSums) []int64 {
	m := make(map[int64]Bucket, len(b.Buckets))
	for _, x := range b.Buckets {
		m[x.I] = x
	}
	var out []int64
	for _, x := range a.Buckets {
		if y, ok := m[x.I]; !ok || y != x {
			out = append(out, x.I)
		}
		delete(m, x.I)
	}
	for i := range m {
		out = append(out, i)
	}
	slices.Sort(out)
	return out
}

// RowsRequest 要这些表里这些段的全部行。
type RowsRequest struct {
	Tables map[string][]int64 `json:"tables"`
	Bucket int64              `json:"bucket"`
}

// syncLine 是返回流里的一行。
type syncLine struct {
	H   *ChangesHeader  `json:"h,omitempty"`
	T   string          `json:"t,omitempty"`
	R   json.RawMessage `json:"r,omitempty"`
	D   []int64         `json:"d,omitempty"`
	B   []Bucket        `json:"b,omitempty"`
	End bool            `json:"end,omitempty"`
	Err string          `json:"err,omitempty"`
}

// SyncSource 是旧站读数据给新站同步用的。DB 最好用 db.OpenReader 打开：读的时候不挡论坛写入。
type SyncSource struct {
	DB      *sql.DB
	Dialect string
	tables  []*schema.Table
}

// NewSyncSource 用程序的表结构创建 SyncSource。
func NewSyncSource(sdb *sql.DB, dialect string) *SyncSource {
	return &SyncSource{DB: sdb, Dialect: dialect, tables: syncTables(migrate.Tables)}
}

// read 开一个只读事务：里面几次查询看到的是同一时刻的数据。
// PostgreSQL 用可重复读；SQLite 的只读事务是普通的 BEGIN，WAL 模式下第一次读时定下快照。
func readTx(ctx context.Context, sdb *sql.DB, dialect string) (*sql.Tx, error) {
	opt := &sql.TxOptions{ReadOnly: true}
	if dialect == "postgres" {
		opt.Isolation = sql.LevelRepeatableRead
	}
	return sdb.BeginTx(ctx, opt)
}

// Schema 返回旧站每张表的列。
func (s *SyncSource) Schema(ctx context.Context) ([]Table, error) {
	cols, err := syncColumns(ctx, s.DB, s.Dialect, s.tables)
	if err != nil {
		return nil, err
	}
	return schemaOf(s.tables, cols), nil
}

// Latest 返回最新一条变更日志的 ID（后台显示新站落后多少条用）。
func (s *SyncSource) Latest(ctx context.Context) (int64, error) {
	var n sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `SELECT MAX("id") FROM `+quote(changelog.Table)).Scan(&n)
	return n.Int64, err
}

func (s *SyncSource) table(name string) *schema.Table { return findTable(s.tables, name) }

// placeholders 返回从第 from 个开始的 n 个参数占位符，逗号隔开。
func placeholders(dialect string, from, n int) string {
	var b strings.Builder
	for i := range n {
		if i > 0 {
			b.WriteString(", ")
		}
		if dialect == "postgres" {
			b.WriteString("$" + strconv.Itoa(from+i))
		} else {
			b.WriteByte('?')
		}
	}
	return b.String()
}

func int64Args(ids []int64) []any {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args
}

// lineWriter 写返回流。
type lineWriter struct{ bw *bufio.Writer }

func newLineWriter(w io.Writer) *lineWriter { return &lineWriter{bw: bufio.NewWriterSize(w, 64<<10)} }

func (lw *lineWriter) json(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	lw.bw.Write(b)
	return lw.bw.WriteByte('\n')
}

// row 写一行数据：line 是 scanRows 编码好的一行（末尾带换行）。
func (lw *lineWriter) row(table string, line []byte) error {
	lw.bw.WriteString(`{"t":`)
	lw.bw.Write(appendString(nil, table))
	lw.bw.WriteString(`,"r":`)
	lw.bw.Write(line[:len(line)-1])
	_, err := lw.bw.WriteString("}\n")
	return err
}

func (lw *lineWriter) end() error {
	lw.bw.WriteString(`{"end":true}` + "\n")
	return lw.bw.Flush()
}

// Changes 把 req 要的变更写到 w：在同一个只读事务里先读变更日志，再读这些行现在的样子
// （行还在就发整行，已经没了就发删除）。日志和数据来自同一时刻，读到了日志就一定读到了它改的数据。
// 返回写出去的第一行（这次给了哪些变更日志），出错时可能是 nil。
func (s *SyncSource) Changes(ctx context.Context, req ChangesRequest, w io.Writer) (*ChangesHeader, error) {
	var head *ChangesHeader
	err := s.changes(ctx, req, w, &head)
	return head, err
}

func (s *SyncSource) changes(ctx context.Context, req ChangesRequest, w io.Writer, head **ChangesHeader) error {
	limit := req.Limit
	if limit <= 0 {
		limit = defaultChangeLimit
	}
	limit = min(limit, maxChangeLimit)
	if len(req.Gaps) > MaxGaps {
		return say.Errorf("一次最多补 %d 条中间缺的变更", MaxGaps)
	}
	tx, err := readTx(ctx, s.DB, s.Dialect)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // 只读事务

	cols, err := syncColumns(ctx, tx, s.Dialect, s.tables)
	if err != nil {
		return err
	}
	var latest sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT MAX("id") FROM `+quote(changelog.Table)).Scan(&latest); err != nil {
		return err
	}
	where := `"id" > ` + placeholders(s.Dialect, 1, 1)
	args := []any{req.After}
	if len(req.Gaps) > 0 {
		where += ` OR "id" IN (` + placeholders(s.Dialect, 2, len(req.Gaps)) + `)`
		args = append(args, int64Args(req.Gaps)...)
	}
	rows, err := tx.QueryContext(ctx, `SELECT "id", "entity", "row_id" FROM `+quote(changelog.Table)+
		` WHERE `+where+` ORDER BY "id" LIMIT `+strconv.Itoa(limit), args...)
	if err != nil {
		return say.Errorf("读变更日志：%w", err)
	}
	want := map[string]map[int64]bool{}
	add := func(table string, id int64) {
		if want[table] == nil {
			want[table] = map[int64]bool{}
		}
		want[table][id] = true
	}
	h := ChangesHeader{Latest: latest.Int64, Logs: []int64{}}
	for rows.Next() {
		var id, rowID int64
		var entity string
		if err := rows.Scan(&id, &entity, &rowID); err != nil {
			rows.Close()
			return err
		}
		h.Logs = append(h.Logs, id)
		table, ok := entityTables[entity]
		if !ok {
			rows.Close()
			return say.Errorf("变更日志 %d 里的类型 %q 不认识", id, entity)
		}
		if s.table(table) != nil {
			add(table, rowID)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	h.More = len(h.Logs) == limit
	for table, ids := range req.Rows {
		if s.table(table) == nil {
			return say.Errorf("没有表 %q", table)
		}
		for _, id := range ids {
			add(table, id)
		}
	}

	lw := newLineWriter(w)
	*head = &h
	if err := lw.json(syncLine{H: &h}); err != nil {
		return err
	}
	for _, t := range s.tables {
		set := want[t.Name]
		if len(set) == 0 {
			continue
		}
		ids := make([]int64, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		var gone []int64
		for chunk := range slices.Chunk(ids, 500) {
			found := map[int64]bool{}
			_, err := scanRows(ctx, tx, t, cols[t.Name], `"id" IN (`+placeholders(s.Dialect, 1, len(chunk))+`)`, int64Args(chunk),
				func(id int64, line []byte) error {
					found[id] = true
					return lw.row(t.Name, line)
				})
			if err != nil {
				return err
			}
			for _, id := range chunk {
				if !found[id] {
					gone = append(gone, id)
				}
			}
		}
		if len(gone) > 0 {
			if err := lw.json(syncLine{T: t.Name, D: gone}); err != nil {
				return err
			}
		}
	}
	return lw.end()
}

// tableSums 按 ID 分段算一张表的校验值。
func tableSums(ctx context.Context, q queryer, t *schema.Table, cols []string, size int64) ([]Bucket, error) {
	out := []Bucket{}
	var cur *Bucket
	h := sha256.New()
	finish := func() {
		if cur != nil {
			cur.H = hex.EncodeToString(h.Sum(nil)[:16])
			out = append(out, *cur)
		}
	}
	_, err := scanRows(ctx, q, t, cols, "", nil, func(id int64, line []byte) error {
		if b := id / size; cur == nil || cur.I != b {
			finish()
			cur = &Bucket{I: b}
			h.Reset()
		}
		h.Write(line)
		cur.N++
		return nil
	})
	if err != nil {
		return nil, err
	}
	finish()
	return out, nil
}

func checkBucket(size int64) error {
	if size <= 0 || size > maxBucket {
		return say.Errorf("每段大小 %d 不对", size)
	}
	return nil
}

// pick 按同步顺序挑出 names 里的表，names 为空时是所有表。
func pick(tables []*schema.Table, names []string) ([]*schema.Table, error) {
	if len(names) == 0 {
		return tables, nil
	}
	for _, n := range names {
		if findTable(tables, n) == nil {
			return nil, say.Errorf("没有表 %q", n)
		}
	}
	var out []*schema.Table
	for _, t := range tables {
		if slices.Contains(names, t.Name) {
			out = append(out, t)
		}
	}
	return out, nil
}

// Sums 在同一个只读事务里算 req 要的表每段的校验值，写到 w。
func (s *SyncSource) Sums(ctx context.Context, req SumsRequest, w io.Writer) error {
	if err := checkBucket(req.Bucket); err != nil {
		return err
	}
	tables, err := pick(s.tables, req.Tables)
	if err != nil {
		return err
	}
	tx, err := readTx(ctx, s.DB, s.Dialect)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // 只读事务
	cols, err := syncColumns(ctx, tx, s.Dialect, tables)
	if err != nil {
		return err
	}
	lw := newLineWriter(w)
	for _, t := range tables {
		b, err := tableSums(ctx, tx, t, cols[t.Name], req.Bucket)
		if err != nil {
			return err
		}
		if err := lw.json(syncLine{T: t.Name, B: b}); err != nil {
			return err
		}
	}
	return lw.end()
}

// idRange 是 [Lo, Hi)。
type idRange struct{ Lo, Hi int64 }

// bucketRanges 把段号换成 ID 范围，相邻的段并成一个。
func bucketRanges(buckets []int64, size int64) []idRange {
	bs := slices.Clone(buckets)
	slices.Sort(bs)
	bs = slices.Compact(bs)
	var out []idRange
	for _, b := range bs {
		lo := b * size
		if n := len(out); n > 0 && out[n-1].Hi == lo {
			out[n-1].Hi = lo + size
			continue
		}
		out = append(out, idRange{lo, lo + size})
	}
	return out
}

func checkRows(tables []*schema.Table, req RowsRequest) error {
	if err := checkBucket(req.Bucket); err != nil {
		return err
	}
	for name, buckets := range req.Tables {
		if findTable(tables, name) == nil {
			return say.Errorf("没有表 %q", name)
		}
		for _, b := range buckets {
			if b < 0 || b > math.MaxInt64/req.Bucket-1 { // 算 ID 范围时会溢出
				return say.Errorf("段号 %d 不对", b)
			}
		}
	}
	return nil
}

// Rows 在同一个只读事务里读出 req 要的段里的全部行，写到 w。
func (s *SyncSource) Rows(ctx context.Context, req RowsRequest, w io.Writer) error {
	if err := checkRows(s.tables, req); err != nil {
		return err
	}
	tx, err := readTx(ctx, s.DB, s.Dialect)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // 只读事务
	lw := newLineWriter(w)
	for _, t := range s.tables {
		buckets := req.Tables[t.Name]
		if len(buckets) == 0 {
			continue
		}
		cols, err := syncColumns(ctx, tx, s.Dialect, []*schema.Table{t})
		if err != nil {
			return err
		}
		for _, r := range bucketRanges(buckets, req.Bucket) {
			_, err := scanRows(ctx, tx, t, cols[t.Name], `"id" >= `+placeholders(s.Dialect, 1, 1)+` AND "id" < `+placeholders(s.Dialect, 2, 1),
				[]any{r.Lo, r.Hi}, func(_ int64, line []byte) error { return lw.row(t.Name, line) })
			if err != nil {
				return err
			}
		}
	}
	return lw.end()
}

// WriteError 在返回流里写一行错误（响应头已经发出去以后出错时用）。
func WriteError(w io.Writer, err error) {
	b, _ := json.Marshal(syncLine{Err: err.Error()})
	_, _ = w.Write(append([]byte("\n"), append(b, '\n')...))
}

var errTruncated = say.New("旧站返回的数据不完整（传到一半断了）")

// readLines 一行行读返回流，交给 fn；读到 end 返回 nil，没读到 end 就结束返回 errTruncated。
func readLines(r io.Reader, fn func(l *syncLine) error) error {
	br := bufio.NewReaderSize(r, 1<<16)
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		buf = append(buf, chunk...)
		if err == bufio.ErrBufferFull {
			if len(buf) > maxLine {
				return say.Errorf("旧站返回的一行超过 %d MB", maxLine>>20)
			}
			continue
		}
		if err == io.EOF {
			return errTruncated
		}
		if err != nil {
			return err
		}
		line := buf
		buf = buf[:0]
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var l syncLine
		if err := json.Unmarshal(line, &l); err != nil {
			return say.Errorf("旧站返回的数据格式不对：%w", err)
		}
		if l.Err != "" {
			return say.Errorf("旧站出错：%s", l.Err)
		}
		if l.End {
			return nil
		}
		if err := fn(&l); err != nil {
			return err
		}
	}
}

// ReadSums 读 Sums 的返回流。
func ReadSums(r io.Reader) ([]TableSums, error) {
	var out []TableSums
	err := readLines(r, func(l *syncLine) error {
		if l.T == "" {
			return say.New("旧站返回的校验值格式不对")
		}
		out = append(out, TableSums{Table: l.T, Buckets: l.B})
		return nil
	})
	return out, err
}

// staleGap 是一个中间缺的变更日志等多久还没出现就不等了：事务不会开这么久，那是回滚了。
const staleGap = 2 * time.Minute
