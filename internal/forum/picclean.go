package forum

import (
	"context"
	stdsql "database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"entgo.io/ent/dialect/sql/schema"
	entfield "entgo.io/ent/schema/field"

	"sunkenstar/internal/db"
	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/changelog"
	"sunkenstar/internal/ent/draft"
	"sunkenstar/internal/ent/migrate"
	"sunkenstar/internal/ent/modlog"
	"sunkenstar/internal/ent/piccheck"
	"sunkenstar/internal/ent/postrevision"
	"sunkenstar/internal/ent/purgedfile"
	"sunkenstar/internal/ent/upload"
	"sunkenstar/internal/ent/user"
)

// 没用上的图自动清：传上来又没发出去的、改帖时换下来的，一直占着硬盘。默认关，站长在后台打开。
//
// 每天夜里把整个数据库里写着的图片地址找一遍：哪张图的哈希在哪都找不到，就是没用上。新传的先等 PicFresh（也许还要发），
// 然后放一边（uploads.aside_at），图还在原来的地方、照样打得开；再过 PicAside 还是没人用才真的删。中间又用上了就放回去。
//
// 找的时候不看是哪张表、哪一列：凡是放得下一个图片地址的文字列都看，以后加了新的地方不用改这里，宁可多留，不能误删。
// 只有几张表不算：帖子的旧版本（改掉的图就是为了清）、管理日志（记着换下来的首页大图）、上传记录自己、
// 彻底删除时要删的那些（见 purgefiles.go）、图片审查的记录（见 picreview.go）。
// 删掉的帖子还能恢复，那一行还在，里面的图就都算用着。

const (
	picCleanKey      = "pic_clean"
	picCleanStateKey = "pic_clean_state"

	// PicFresh 是新传的图等多久：在这以内没用上的不动。
	PicFresh = 7 * 24 * time.Hour
	// PicAside 是放一边以后再等多久才删。和 PicFresh 加起来超过一个月：图片的路径里有月份，
	// 到该删的时候，同一张图再传一次用的已经是另一个路径，不会删掉刚传的。
	PicAside = 30 * 24 * time.Hour

	picCleanHour = 4 // 夜里几点开始（站点时区）
)

// PicClean 是自动清图的设置。
type PicClean struct {
	On bool `json:"on,omitempty"`
	// Since 是什么时候打开的。这以前放一边的重新算 30 天：关着的那些日子没有人数过。
	Since time.Time `json:"since,omitzero"`
}

// PicSum 是几张图、一共多大。
type PicSum struct {
	N     int   `json:"n"`
	Bytes int64 `json:"b"`
}

func (p *PicSum) add(size int) { p.N++; p.Bytes += int64(size) }

// PicTally 是上次数出来的。外部图床上的不算，那里的清不了。
type PicTally struct {
	At    time.Time `json:"at,omitzero"`
	Used  PicSum    `json:"used"`
	Fresh PicSum    `json:"fresh"` // 还没用上，没满 PicFresh
	Aside PicSum    `json:"aside"` // 放一边等着删的
	Gone  PicSum    `json:"gone"`  // 从打开起一共删掉了多少
	Stuck bool      `json:"stuck,omitempty"`
}

// PicCleanSettings 读自动清图的设置。
func (s *Service) PicCleanSettings(ctx context.Context) (p PicClean, err error) {
	err = s.loadJSON(ctx, picCleanKey, &p)
	return p, err
}

// PicTally 读上次数出来的，还没数过时 At 是零值。
func (s *Service) PicTally(ctx context.Context) (c PicTally, err error) {
	err = s.loadJSON(ctx, picCleanStateKey, &c)
	return c, err
}

// SetPicClean 打开或者关掉自动清图，只有管理员能改。
func (s *Service) SetPicClean(ctx context.Context, actor *ent.User, on bool) error {
	if actor == nil || actor.Role != user.RoleAdmin {
		return ErrForbidden
	}
	old, err := s.PicCleanSettings(ctx)
	if err != nil || old.On == on {
		return err
	}
	p := PicClean{On: on}
	if on {
		p.Since = s.Now()
	}
	return s.saveJSON(ctx, actor, "storage", []SetChange{OnOff("picclean.on", old.On, on)}, picCleanKey, p, !on)
}

// PicCleanDue 表示该数一遍了：打开以后还没数过，或者过了今天夜里的点。停机错过了的，开机以后补上。
func (s *Service) PicCleanDue(ctx context.Context) (bool, error) {
	p, err := s.PicCleanSettings(ctx)
	if err != nil || !p.On {
		return false, err
	}
	c, err := s.PicTally(ctx)
	if err != nil {
		return false, err
	}
	now := s.Now().In(s.loc())
	y, m, d := now.Date()
	at := time.Date(y, m, d, picCleanHour, 0, 0, 0, now.Location())
	if now.Before(at) {
		at = time.Date(y, m, d-1, picCleanHour, 0, 0, 0, now.Location())
	}
	return c.At.Before(at) || c.At.Before(p.Since), nil
}

// picSet 是一堆图片的哈希。同一张图换个月份再传是另一个文件，哈希一样，有一处用着就都留着。
type picSet map[[16]byte]struct{}

// picFileRe 找图片的文件名，前面是论坛的地址还是对象存储的公开地址都行。
var picFileRe = regexp.MustCompile(`([0-9a-f]{32})\.(?:jpg|png|gif|webp)`)

// picURLLen 是最短的图片地址有多长（2026/12/哈希.jpg），放不下它的列不用看。
const picURLLen = 8 + 32 + 4

func (p picSet) scan(text []byte) {
	for _, m := range picFileRe.FindAllSubmatch(text, -1) {
		var h [16]byte
		if _, err := hex.Decode(h[:], m[1]); err == nil {
			p[h] = struct{}{}
		}
	}
}

func (p picSet) add(hash string) {
	var h [16]byte
	if n, err := hex.Decode(h[:], []byte(hash)); err == nil && n == len(h) {
		p[h] = struct{}{}
	}
}

func (p picSet) has(hash string) bool {
	var h [16]byte
	if len(hash) != 32 {
		return true // 看不懂的当作用着
	}
	if _, err := hex.Decode(h[:], []byte(hash)); err != nil {
		return true
	}
	_, ok := p[h]
	return ok
}

// picText 是一张表里可能写着图片地址的列。
type picText struct {
	table string
	cols  []string
}

// picTexts 列出所有要看的表。
var picTexts = sync.OnceValue(func() (out []picText) {
	skip := []string{upload.Table, postrevision.Table, modlog.Table, changelog.Table, purgedfile.Table, piccheck.Table}
	for _, t := range migrate.Tables {
		if slices.Contains(skip, t.Name) || len(t.PrimaryKey) != 1 || t.PrimaryKey[0].Name != "id" {
			continue
		}
		if cols := picCols(t); len(cols) > 0 {
			out = append(out, picText{t.Name, cols})
		}
	}
	return out
})

func picCols(t *schema.Table) (cols []string) {
	for _, c := range t.Columns {
		switch c.Type {
		case entfield.TypeString:
			if c.Size == 0 || c.Size >= picURLLen {
				cols = append(cols, `"`+c.Name+`"`)
			}
		case entfield.TypeJSON:
			cols = append(cols, `CAST("`+c.Name+`" AS TEXT)`)
		}
	}
	return cols
}

// query 是查这张表里写着图片的那几行，where 是要看哪些行。第一列是编号。
func (t picText) query(where string) string {
	var has []string
	for _, c := range t.cols {
		for _, ext := range []string{"jpg", "png", "gif", "webp"} {
			has = append(has, c+" LIKE '%."+ext+"%'")
		}
	}
	return fmt.Sprintf(`SELECT id, %s FROM "%s" WHERE %s AND (%s)`, strings.Join(t.cols, ", "), t.table, where, strings.Join(has, " OR "))
}

func (s *Service) scanPicText(ctx context.Context, used picSet, t picText, where string) error {
	return walkText(ctx, s.db, t.query(where), len(t.cols), func(_ int, _ int, v []byte) { used.scan(v) })
}

// rawQuerier 是能直接写 SQL 的：数据库，或者一个事务。
type rawQuerier interface {
	QueryContext(ctx context.Context, q string, args ...any) (*stdsql.Rows, error)
}

// walkText 一格一格地看 q 查出来的文字。q 的第一列是编号，后面有 n 列文字；fn 拿到的 v 用完就没了。
func walkText(ctx context.Context, db rawQuerier, q string, n int, fn func(id, col int, v []byte)) error {
	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return err
	}
	defer rows.Close()
	var id int
	vals := make([]stdsql.RawBytes, n)
	ptrs := []any{&id}
	for i := range vals {
		ptrs = append(ptrs, &vals[i])
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		for i, v := range vals {
			fn(id, i, v)
		}
	}
	return rows.Err()
}

const (
	picScanStep  = 2000 // 一次看多少个编号
	picCleanStep = 500  // 一次改多少张
	picDropStep  = 50   // 一次删多少张
	picBack      = 1000 // 变更日志往前多看几条：编号先拿到、后提交的
)

// usedPics 把整个数据库里写着的图片都找出来。一小段一小段地看，中间歇一下，不挡着别人。
func (s *Service) usedPics(ctx context.Context) (picSet, error) {
	used := picSet{}
	return used, s.eachPicText(ctx, func(t picText, where string) error { return s.scanPicText(ctx, used, t, where) })
}

// eachPicText 把每张表一段一段地交给 fn，where 是这一段。
func (s *Service) eachPicText(ctx context.Context, fn func(t picText, where string) error) error {
	for _, t := range picTexts() {
		var lo, hi stdsql.NullInt64
		if err := s.scanRow(ctx, fmt.Sprintf(`SELECT MIN(id), MAX(id) FROM "%s"`, t.table), &lo, &hi); err != nil {
			return err
		}
		if !hi.Valid {
			continue
		}
		for from := lo.Int64 - 1; from < hi.Int64; from += picScanStep {
			if err := fn(t, fmt.Sprintf("id > %d AND id <= %d", from, from+picScanStep)); err != nil {
				return err
			}
			if err := breathe(ctx, 5*time.Millisecond); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) scanRow(ctx context.Context, q string, dest ...any) error {
	rows, err := s.db.QueryContext(ctx, q)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
	}
	return rows.Err()
}

// breathe 歇一下，让别的写入插得进来。
func breathe(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// lastChange 是变更日志现在到哪了，往前退 picBack 条。
func (s *Service) lastChange(ctx context.Context) (int, error) {
	var n stdsql.NullInt64
	err := s.scanRow(ctx, "SELECT MAX(id) FROM "+changelog.Table, &n)
	return max(0, int(n.Int64)-picBack), err
}

// recentPics 把 mark 以后改过的行再看一遍：数的这一会儿也许正好有人把图用上了。返回下次从哪看起。
// 草稿不进变更日志，按时间看。
func (s *Service) recentPics(ctx context.Context, used picSet, mark int, since time.Time) (int, error) {
	texts := map[string]picText{}
	for _, t := range picTexts() {
		texts[t.table] = t
	}
	next, err := s.lastChange(ctx)
	if err != nil {
		return mark, err
	}
	for after := mark; ; {
		logs, err := s.db.ChangeLog.Query().Where(changelog.IDGT(after)).Order(changelog.ByID()).Limit(1000).All(ctx)
		if err != nil {
			return mark, err
		}
		ids := map[string][]string{}
		for _, l := range logs {
			after = l.ID
			if table := db.EntityTables[l.Entity]; l.Op != changelog.OpDelete && texts[table].table != "" {
				ids[table] = append(ids[table], strconv.Itoa(l.RowID))
			}
		}
		for table, in := range ids {
			if err := s.scanPicText(ctx, used, texts[table], "id IN ("+strings.Join(in, ", ")+")"); err != nil {
				return mark, err
			}
		}
		if len(logs) < 1000 {
			break
		}
	}
	for after := 0; ; {
		ds, err := s.db.Draft.Query().Where(draft.UpdatedAtGTE(since.Add(-time.Minute)), draft.IDGT(after)).
			Order(draft.ByID()).Limit(200).IDs(ctx)
		if err != nil || len(ds) == 0 {
			return max(mark, next), err
		}
		in := make([]string, len(ds))
		for i, id := range ds {
			after, in[i] = id, strconv.Itoa(id)
		}
		if err := s.scanPicText(ctx, used, texts[draft.Table], "id IN ("+strings.Join(in, ", ")+")"); err != nil {
			return mark, err
		}
	}
}

// storedPic 是存着的一张图：同一个月里几个人传了一样的，是几条记录、一个文件。
type storedPic struct {
	key, hash string
	size      int
	newest    time.Time // 最后一次传是什么时候
	aside     time.Time // 最晚的那条是什么时候放一边的
	bare      bool      // 有没放一边的记录
}

func (p *storedPic) add(u *ent.Upload) {
	p.size = max(p.size, u.Size)
	if u.CreatedAt.After(p.newest) {
		p.newest = u.CreatedAt
	}
	switch {
	case u.AsideAt == nil:
		p.bare = true
	case u.AsideAt.After(p.aside):
		p.aside = *u.AsideAt
	}
}

// eachPic 一张一张地看存着的图，外部图床上的不看。
func (s *Service) eachPic(ctx context.Context, fn func(p storedPic)) error {
	var p storedPic
	last := 0
	for {
		q := s.db.Upload.Query().Where(upload.URLHasPrefix("/uploads/"))
		if p.key != "" {
			q.Where(upload.Or(upload.KeyGT(p.key), upload.And(upload.Key(p.key), upload.IDGT(last))))
		}
		us, err := q.Order(upload.ByKey(), upload.ByID()).Limit(1000).All(ctx)
		if err != nil {
			return err
		}
		for _, u := range us {
			if u.Key != p.key {
				if p.key != "" {
					fn(p)
				}
				p = storedPic{key: u.Key, hash: u.Hash}
			}
			p.add(u)
			last = u.ID
		}
		if len(us) < 1000 {
			if p.key != "" {
				fn(p)
			}
			return nil
		}
		if err := breathe(ctx, 5*time.Millisecond); err != nil {
			return err
		}
	}
}

// CleanPics 数一遍，该放一边的放一边，该放回去的放回去，该删的删。没打开时什么也不做。
// remove 删掉存着的那个文件（本来就没有也算删了）；返回错误时这一张和后面的留着，明天再试。
func (s *Service) CleanPics(ctx context.Context, remove func(ctx context.Context, key string) error) (c PicTally, err error) {
	set, err := s.PicCleanSettings(ctx)
	if err != nil || !set.On {
		return c, err
	}
	old, err := s.PicTally(ctx)
	if err != nil {
		return c, err
	}
	now := s.Now()
	mark, err := s.lastChange(ctx)
	if err != nil {
		return c, err
	}
	used, err := s.usedPics(ctx)
	if err != nil {
		return c, err
	}
	c = PicTally{At: now, Gone: old.Gone}
	var back, aside []string
	var drop []storedPic
	err = s.eachPic(ctx, func(p storedPic) {
		marked := !p.aside.IsZero()
		switch {
		case used.has(p.hash):
			c.Used.add(p.size)
			if marked {
				back = append(back, p.key)
			}
		case p.newest.After(now.Add(-PicFresh)):
			c.Fresh.add(p.size)
			if marked { // 放一边以后又传了一次，还是没用上：重新等
				back = append(back, p.key)
			}
		case !marked || p.bare || p.aside.Before(set.Since):
			c.Aside.add(p.size)
			aside = append(aside, p.key)
		case p.aside.After(now.Add(-PicAside)):
			c.Aside.add(p.size)
		default:
			c.Aside.add(p.size)
			drop = append(drop, p)
		}
	})
	if err != nil {
		return c, err
	}
	if err := s.setAside(ctx, back, nil); err != nil {
		return c, err
	}
	if err := s.setAside(ctx, aside, &now); err != nil {
		return c, err
	}
	err = s.dropPics(ctx, &c, used, drop, mark, now, remove)
	if err != nil {
		c.At = old.At // 没做完，不算数过；删掉了多少还是要记下
	}
	if e := s.savePicTally(context.WithoutCancel(ctx), c); err == nil {
		err = e
	}
	return c, err
}

// setAside 把这些图放一边（at 是时间）或者放回去（at 是 nil）。
func (s *Service) setAside(ctx context.Context, keys []string, at *time.Time) error {
	for part := range slices.Chunk(keys, picCleanStep) {
		if err := s.tx(ctx, func(tx *ent.Tx) error {
			q := tx.Upload.Update().Where(upload.KeyIn(part...))
			if at == nil {
				return q.Where(upload.AsideAtNotNil()).ClearAsideAt().Exec(ctx)
			}
			return q.SetAsideAt(*at).Exec(ctx)
		}); err != nil {
			return err
		}
		if err := breathe(ctx, 20*time.Millisecond); err != nil {
			return err
		}
	}
	return nil
}

// dropPics 把这些图删掉：先删文件，再删记录，中间断了明天还会再来。每删一批之前再看一遍刚改过的地方。
func (s *Service) dropPics(ctx context.Context, c *PicTally, used picSet, drop []storedPic, mark int, since time.Time, remove func(context.Context, string) error) (err error) {
	for part := range slices.Chunk(drop, picDropStep) {
		if s.Gate().Frozen() {
			return db.ErrFrozen
		}
		if mark, err = s.recentPics(ctx, used, mark, since); err != nil {
			return err
		}
		var gone, back []string
		var sum PicSum
		for _, p := range part {
			if used.has(p.hash) {
				back = append(back, p.key)
				c.Aside.N--
				c.Aside.Bytes -= int64(p.size)
				c.Used.add(p.size)
				continue
			}
			if err := remove(ctx, p.key); err != nil {
				if ctx.Err() == nil {
					c.Stuck = true
				}
				break
			}
			gone = append(gone, p.key)
			sum.add(p.size)
		}
		if err := s.setAside(ctx, back, nil); err != nil {
			return err
		}
		if len(gone) > 0 {
			if err := s.tx(ctx, func(tx *ent.Tx) error {
				_, err := tx.Upload.Delete().Where(upload.KeyIn(gone...)).Exec(ctx)
				return err
			}); err != nil {
				return err
			}
			c.Aside.N -= sum.N
			c.Aside.Bytes -= sum.Bytes
			c.Gone.N += sum.N
			c.Gone.Bytes += sum.Bytes
		}
		if err := ctx.Err(); err != nil || c.Stuck {
			return err
		}
		if err := breathe(ctx, 20*time.Millisecond); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) savePicTally(ctx context.Context, c PicTally) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err := s.tx(ctx, func(tx *ent.Tx) error { return s.putSetting(ctx, tx, picCleanStateKey, string(b)) }); err != nil {
		return err
	}
	s.forgetSetting(picCleanStateKey)
	return nil
}
