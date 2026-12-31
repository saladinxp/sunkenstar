// Package backup 导出和导入和数据库无关的备份包。
//
// 备份包是一个 tar.zst：
//
//	manifest.json          最先写：程序版本、来源数据库、每张表有哪些列
//	data/users.0001.jsonl  每张表按 8 MB 左右切成几段，一行一条记录
//	data/threads.0001.jsonl
//	...
//	uploads/2026/12/<哈希>.jpg  本地存的图片（可选；文件名里就是内容的哈希）
//	...
//	checksums.json         最后写：每张表的行数和 SHA-256，图片的数量和总大小
//
// 图片是后来加的：更早的版本读到 uploads/ 会跳过，所以格式版本还是 1。
// 从 PostgreSQL 导出的包可以导入 SQLite，反过来也行；ID 原样保留，帖子链接不变。
// 表和列直接取自 Ent 生成的表结构，以后加表加列不用改这里。
package backup

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"time"

	"entgo.io/ent/dialect/sql/schema"
	"github.com/klauspost/compress/zstd"

	"sunkenstar/internal/say"
	"sunkenstar/internal/upload"
)

const (
	Product = "sunkenstar"
	Format  = 1 // 备份包格式的版本，改了写法才加
	Ext     = ".tar.zst"

	manifestName  = "manifest.json"
	checksumsName = "checksums.json"
	batchParams   = 16000 // 一条 INSERT 最多带多少个参数（SQLite 上限 32766，PostgreSQL 65535）
	batchRows     = 500
	maxUpload     = 128 << 20 // 一张图片最大多大（上传上限是 100 MB）
	uploadsPrefix = "uploads/"
)

// chunkSize 是每段数据文件大约多大（测试里改小）。
var chunkSize = 8 << 20

// maxLine 是一行（一条记录）最多多大，防止坏文件把内存吃光。写的时候也看：超过的恢复不了，不能装作备份好了（测试里改小）。
var maxLine = 64 << 20

// ErrNotEmpty 表示要恢复到的数据库里已经有用户了。
var ErrNotEmpty = say.New("目标数据库里已经有用户和帖子了")

// Manifest 描述一个备份包。
type Manifest struct {
	Product string    `json:"product"`
	Format  int       `json:"format"`
	Version string    `json:"version"` // 导出它的程序版本
	Driver  string    `json:"driver"`  // 来源数据库：sqlite 或 postgres
	Created time.Time `json:"created"`
	Tables  []Table   `json:"tables"`
	How     string    `json:"how,omitempty"`    // 谁做的：auto 每天自动，manual 后台点的；别的没有，以前的包也没有
	Images  bool      `json:"images,omitempty"` // 带着图片和附件

	// 备份里图片的数量和总大小。manifest.json 最先写，那时还不知道，所以不写进去：
	// 导出、恢复完才有值（来自 checksums.json）。
	Uploads     int64 `json:"-"`
	UploadBytes int64 `json:"-"`
}

// Table 是一张表。manifest.json 里只有 Name 和 Columns，checksums.json 里只有 Name、Rows 和 SHA256。
type Table struct {
	Name    string   `json:"name"`
	Columns []string `json:"columns,omitempty"`
	Rows    int64    `json:"rows,omitempty"`
	SHA256  string   `json:"sha256,omitempty"`
}

// TotalRows 是所有表的行数之和。
func (m *Manifest) TotalRows() int64 {
	var n int64
	for _, t := range m.Tables {
		n += t.Rows
	}
	return n
}

func (m *Manifest) table(name string) *Table {
	for i := range m.Tables {
		if m.Tables[i].Name == name {
			return &m.Tables[i]
		}
	}
	return nil
}

type checksums struct {
	Tables  []Table    `json:"tables"`
	Uploads *uploadSum `json:"uploads,omitempty"` // 没带图片的备份没有这一项
}

type uploadSum struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

// queryer 是 *sql.DB 或 *sql.Tx。
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// ordered 把表排成"被引用的在前"，按这个顺序导入不会违反外键。
func ordered(tables []*schema.Table) []*schema.Table {
	var out []*schema.Table
	seen := map[string]int{} // 1 正在访问，2 已完成
	var visit func(t *schema.Table)
	visit = func(t *schema.Table) {
		if seen[t.Name] != 0 {
			return
		}
		seen[t.Name] = 1
		for _, fk := range t.ForeignKeys {
			if fk.RefTable != nil && fk.RefTable.Name != t.Name {
				visit(fk.RefTable)
			}
		}
		seen[t.Name] = 2
		out = append(out, t)
	}
	for _, t := range tables {
		visit(t)
	}
	return out
}

func findTable(tables []*schema.Table, name string) *schema.Table {
	for _, t := range tables {
		if t.Name == name {
			return t
		}
	}
	return nil
}

func findColumn(t *schema.Table, name string) *schema.Column {
	for _, c := range t.Columns {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func quote(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

// existingColumns 返回数据库里这张表实际有的列；表不存在时返回空。
func existingColumns(ctx context.Context, q queryer, dialect, table string) (map[string]bool, error) {
	query := `SELECT name FROM pragma_table_info(?)`
	if dialect == "postgres" {
		query = `SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1`
	}
	rows, err := q.QueryContext(ctx, query, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
}

// scanTable 按主键顺序读出一张表，把每一行按固定写法编码后交给 fn（fn 可以为 nil），
// 返回行数和所有行（每行末尾加换行）的 SHA-256。导出和导入后的核对都用它，写法保证一致。
func scanTable(ctx context.Context, q queryer, t *schema.Table, cols []string, fn func(line []byte) error) (int64, string, error) {
	h := sha256.New()
	n, err := scanRows(ctx, q, t, cols, "", nil, func(_ int64, line []byte) error {
		h.Write(line)
		if fn != nil {
			return fn(line)
		}
		return nil
	})
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// scanRows 按主键顺序读出一张表里符合 where 的行（where 为空时是整张表），每一行按固定写法编码
// （末尾带换行）后连同 id 列的值交给 fn。cols 里没有 id 列时 fn 拿到的 id 是 0。返回行数。
func scanRows(ctx context.Context, q queryer, t *schema.Table, cols []string, where string, args []any, fn func(id int64, line []byte) error) (int64, error) {
	types := make([]*schema.Column, len(cols))
	names := make([]string, len(cols))
	keys := make([][]byte, len(cols))
	idCol := -1
	for i, c := range cols {
		col := findColumn(t, c)
		if col == nil {
			return 0, say.Errorf("表 %s 没有列 %s", t.Name, c)
		}
		types[i] = col
		names[i] = quote(c)
		keys[i] = appendString(nil, c)
		if c == "id" {
			idCol = i
		}
	}
	order := "1"
	if len(t.PrimaryKey) > 0 {
		var pk []string
		for _, c := range t.PrimaryKey {
			pk = append(pk, quote(c.Name))
		}
		order = strings.Join(pk, ", ")
	}
	query := "SELECT " + strings.Join(names, ", ") + " FROM " + quote(t.Name)
	if where != "" {
		query += " WHERE " + where
	}
	rows, err := q.QueryContext(ctx, query+" ORDER BY "+order, args...)
	if err != nil {
		return 0, say.Errorf("读取表 %s：%w", t.Name, err)
	}
	defer rows.Close()

	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	var n int64
	var line []byte
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return 0, say.Errorf("读取表 %s：%w", t.Name, err)
		}
		line = append(line[:0], '{')
		for i := range cols {
			if i > 0 {
				line = append(line, ',')
			}
			line = append(line, keys[i]...)
			line = append(line, ':')
			if line, err = encodeValue(line, types[i].Type, vals[i]); err != nil {
				return 0, say.Errorf("表 %s 列 %s：%w", t.Name, cols[i], err)
			}
		}
		line = append(line, '}', '\n')
		var id int64
		if idCol >= 0 {
			if id, err = toInt(vals[idCol]); err != nil {
				return 0, say.Errorf("表 %s 的 id：%w", t.Name, err)
			}
		}
		if len(line) > maxLine {
			return 0, say.Errorf("表 %s 里 ID 是 %d 的那一行有 %d MB，超过了 %d MB，存进备份也恢复不出来；是帖子的话，把那一层楼改短再备份", t.Name, id, len(line)>>20, maxLine>>20)
		}
		n++
		if err := fn(id, line); err != nil {
			return 0, err
		}
	}
	if err := rows.Err(); err != nil {
		return 0, say.Errorf("读取表 %s：%w", t.Name, err)
	}
	return n, nil
}

// export 把 q 看到的数据写成备份包。q 应该是同一时刻的快照
// （PostgreSQL 的可重复读事务，或者 SQLite 的 VACUUM INTO 副本），各表之间才对得上。
// uploads 不为空时把这个目录里的图片也写进去。
func export(ctx context.Context, q queryer, dialect string, tables []*schema.Table, m Manifest, uploads string, w io.Writer) (*Manifest, error) {
	m.Product, m.Format, m.Driver, m.Images = Product, Format, dialect, uploads != ""
	if m.Created.IsZero() {
		m.Created = time.Now()
	}
	m.Created = m.Created.UTC().Truncate(time.Second)
	m.Tables = nil

	// 只导出程序认识、数据库里也有的列。数据库里多出来的列是以前的版本留下、现在不用了的（迁移只加不删）。
	var src []*schema.Table
	for _, t := range ordered(tables) {
		have, err := existingColumns(ctx, q, dialect, t.Name)
		if err != nil {
			return nil, err
		}
		if len(have) == 0 {
			continue
		}
		var cols []string
		for _, c := range t.Columns {
			if have[c.Name] {
				cols = append(cols, c.Name)
			}
		}
		src = append(src, t)
		m.Tables = append(m.Tables, Table{Name: t.Name, Columns: cols})
	}

	zw, err := zstd.NewWriter(w, zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(zw)
	if err := writeJSON(tw, manifestName, m, m.Created); err != nil {
		return nil, err
	}
	sums := checksums{Tables: make([]Table, len(m.Tables))}
	for i, t := range src {
		c := &chunker{tw: tw, table: t.Name, mod: m.Created}
		rows, sum, err := scanTable(ctx, q, t, m.Tables[i].Columns, c.add)
		if err != nil {
			return nil, err
		}
		if err := c.flush(); err != nil {
			return nil, err
		}
		m.Tables[i].Rows, m.Tables[i].SHA256 = rows, sum
		sums.Tables[i] = Table{Name: t.Name, Rows: rows, SHA256: sum}
	}
	if uploads != "" {
		us := &uploadSum{}
		err := upload.Walk(uploads, func(key string, _ int64) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			n, err := writeUpload(tw, uploads, key, m.Created)
			if errors.Is(err, fs.ErrNotExist) {
				return nil // 导出途中被删掉了
			}
			if err != nil {
				return say.Errorf("备份图片 %s：%w", key, err)
			}
			us.Files++
			us.Bytes += n
			return nil
		})
		if err != nil {
			return nil, err
		}
		sums.Uploads = us
		m.Uploads, m.UploadBytes = us.Files, us.Bytes
	}
	if err := writeJSON(tw, checksumsName, sums, m.Created); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return &m, nil
}

func writeJSON(tw *tar.Writer, name string, v any, mod time.Time) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeEntry(tw, name, append(b, '\n'), mod)
}

func writeEntry(tw *tar.Writer, name string, data []byte, mod time.Time) error {
	if err := tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg, Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: mod, Format: tar.FormatPAX,
	}); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// writeUpload 把一张图片写进备份包，返回字节数。
func writeUpload(tw *tar.Writer, dir, key string, mod time.Time) (int64, error) {
	f, err := upload.Open(dir, key)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if st.Size() > maxUpload {
		return 0, say.Errorf("文件太大（%s）", Size(st.Size()))
	}
	if err := tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg, Name: uploadsPrefix + key, Mode: 0o644, Size: st.Size(), ModTime: mod, Format: tar.FormatPAX,
	}); err != nil {
		return 0, err
	}
	return io.CopyN(tw, f, st.Size())
}

// readUpload 读出备份包里的一张图片，核对内容和文件名里的哈希，写进 dir。
// dir 为空表示不恢复图片，只数一数。
func readUpload(r io.Reader, hdr *tar.Header, dir string, got *uploadSum) error {
	key := strings.TrimPrefix(hdr.Name, uploadsPrefix)
	if !upload.KeyRe.MatchString(key) {
		return say.Errorf("备份包里的图片文件名不对：%s", hdr.Name)
	}
	if hdr.Size < 0 || hdr.Size > maxUpload {
		return say.Errorf("备份包里的图片 %s 太大了", key)
	}
	got.Files++
	got.Bytes += hdr.Size
	if dir == "" {
		return nil // 读下一个文件时 tar 会跳过它的内容
	}
	n, err := upload.Receive(dir, key, r, hdr.Size, false)
	var re *upload.ReadError
	switch {
	case errors.As(err, &re):
		return say.Errorf("读备份包里的图片 %s 出错（文件不完整？）：%v", key, re.Err)
	case errors.Is(err, upload.ErrMismatch) || err == nil && n != hdr.Size:
		return say.Errorf("图片 %s 的内容和文件名里的校验值对不上：备份包可能损坏了", key)
	case err != nil:
		return say.Errorf("写入图片 %s：%w", key, err)
	}
	return nil
}

// chunker 把一张表的数据攒到 8 MB 左右写成一段。tar 要求先知道文件大小，分段以后不用临时文件。
type chunker struct {
	tw    *tar.Writer
	table string
	mod   time.Time
	n     int
	buf   bytes.Buffer
}

func (c *chunker) add(line []byte) error {
	c.buf.Write(line)
	if c.buf.Len() >= chunkSize {
		return c.flush()
	}
	return nil
}

func (c *chunker) flush() error {
	if c.buf.Len() == 0 {
		return nil
	}
	c.n++
	err := writeEntry(c.tw, fmt.Sprintf("data/%s.%04d.jsonl", c.table, c.n), c.buf.Bytes(), c.mod)
	c.buf.Reset()
	return err
}

// Reader 读一个备份包。NewReader 先读出 manifest.json，导入前就能检查版本和表结构。
type Reader struct {
	Manifest *Manifest
	zr       *zstd.Decoder
	tr       *tar.Reader
	step     func(table string, rows int64) // 见 RestoreOptions.Step
}

// NewReader 打开备份包并读出 manifest.json。用完要 Close。
func NewReader(r io.Reader) (*Reader, error) {
	zr, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(1<<30))
	if err != nil {
		return nil, err
	}
	br := &Reader{zr: zr, tr: tar.NewReader(zr)}
	hdr, err := br.tr.Next()
	if err != nil {
		zr.Close()
		return nil, say.Errorf("读不出备份包（文件不完整，或者不是沉星的备份包）：%w", err)
	}
	if hdr.Name != manifestName {
		zr.Close()
		return nil, say.Errorf("不是沉星的备份包：第一个文件是 %s", hdr.Name)
	}
	var m Manifest
	if err := json.NewDecoder(io.LimitReader(br.tr, 1<<20)).Decode(&m); err != nil {
		zr.Close()
		return nil, say.Errorf("manifest.json 读不出来（文件不完整或者损坏了）：%w", err)
	}
	if m.Product != Product {
		zr.Close()
		return nil, say.Errorf("不是沉星的备份包（product=%q）", m.Product)
	}
	if m.Format > Format {
		zr.Close()
		return nil, say.Errorf("备份包来自更新的版本 %s（格式 %d），请先升级程序", m.Version, m.Format)
	}
	br.Manifest = &m
	return br, nil
}

// Close 释放解压器。
func (br *Reader) Close() { br.zr.Close() }

// check 确认备份里的每张表、每一列当前程序都认识。不认识说明备份来自更新的版本。
func (br *Reader) check(tables []*schema.Table) error {
	seen := map[string]bool{}
	for _, t := range br.Manifest.Tables {
		if seen[t.Name] {
			return say.Errorf("manifest.json 里表 %s 出现了两次", t.Name)
		}
		seen[t.Name] = true
		st := findTable(tables, t.Name)
		if st == nil {
			return say.Errorf("备份里有表 %s，当前程序不认识：备份来自更新的版本 %s，请先升级程序", t.Name, br.Manifest.Version)
		}
		cols := map[string]bool{}
		for _, c := range t.Columns {
			if cols[c] {
				return say.Errorf("manifest.json 里表 %s 的列 %s 出现了两次", t.Name, c)
			}
			cols[c] = true
			if findColumn(st, c) == nil {
				return say.Errorf("备份里表 %s 有列 %s，当前程序不认识：备份来自更新的版本 %s，请先升级程序", t.Name, c, br.Manifest.Version)
			}
		}
	}
	return nil
}

var dataName = regexp.MustCompile(`^data/([a-z0-9_]+)\.[0-9]+\.jsonl$`)

// load 把数据写进 tx，最后读 checksums.json 核对每张表的行数和校验值（核对的是备份包本身有没有损坏）。
// 包里的图片写进 uploads 目录（为空时不恢复图片），返回的 got 是读到的图片数量和总大小。
// 图片不在事务里：恢复失败时已经写出去的图片会留下，文件名就是内容的哈希，留着也不碍事。
func (br *Reader) load(ctx context.Context, tx *sql.Tx, dialect string, tables []*schema.Table, progress func(string, int64), uploads string) (*checksums, *uploadSum, error) {
	var cur *loader
	done := map[string]*loader{}
	finish := func() error {
		if cur == nil {
			return nil
		}
		if err := cur.flush(ctx); err != nil {
			return err
		}
		done[cur.table.Name] = cur
		if progress != nil {
			progress(cur.table.Name, cur.rows)
		}
		cur = nil
		return nil
	}

	var sums *checksums
	got := &uploadSum{}
	for {
		hdr, err := br.tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, say.Errorf("备份包读到一半出错（文件不完整？）：%w", err)
		}
		if sums != nil {
			return nil, nil, say.Errorf("checksums.json 后面还有文件 %s", hdr.Name)
		}
		if hdr.Name == checksumsName {
			if err := finish(); err != nil {
				return nil, nil, err
			}
			sums = &checksums{}
			if err := json.NewDecoder(io.LimitReader(br.tr, 1<<20)).Decode(sums); err != nil {
				return nil, nil, say.Errorf("checksums.json 格式不对：%w", err)
			}
			continue
		}
		if strings.HasPrefix(hdr.Name, uploadsPrefix) {
			if err := finish(); err != nil {
				return nil, nil, err
			}
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			if err := readUpload(br.tr, hdr, uploads, got); err != nil {
				return nil, nil, err
			}
			continue
		}
		mm := dataName.FindStringSubmatch(hdr.Name)
		if mm == nil {
			continue // 以后的版本可能加别的文件，这一版跳过
		}
		name := mm[1]
		if cur == nil || cur.table.Name != name {
			if err := finish(); err != nil {
				return nil, nil, err
			}
			if done[name] != nil {
				return nil, nil, say.Errorf("表 %s 的数据不连续", name)
			}
			mt := br.Manifest.table(name)
			if mt == nil {
				return nil, nil, say.Errorf("manifest.json 里没有表 %s", name)
			}
			if cur, err = newLoader(tx, dialect, findTable(tables, name), mt.Columns); err != nil {
				return nil, nil, err
			}
		}
		if err := cur.read(ctx, br.tr); err != nil {
			return nil, nil, err
		}
		if br.step != nil {
			br.step(name, cur.rows)
		}
	}
	if err := finish(); err != nil {
		return nil, nil, err
	}
	if sums == nil {
		return nil, nil, say.New("备份包不完整：缺少最后的 checksums.json")
	}

	empty := hex.EncodeToString(sha256.New().Sum(nil))
	for _, mt := range br.Manifest.Tables {
		var want *Table
		for i := range sums.Tables {
			if sums.Tables[i].Name == mt.Name {
				want = &sums.Tables[i]
			}
		}
		if want == nil {
			return nil, nil, say.Errorf("checksums.json 里没有表 %s", mt.Name)
		}
		rows, sum := int64(0), empty
		if l := done[mt.Name]; l != nil {
			rows, sum = l.rows, hex.EncodeToString(l.hash.Sum(nil))
		} else if progress != nil {
			progress(mt.Name, 0)
		}
		if rows != want.Rows || sum != want.SHA256 {
			return nil, nil, say.Errorf("表 %s 的数据和校验值对不上（%d 行，想要 %d 行）：备份包可能损坏了", mt.Name, rows, want.Rows)
		}
		if l := done[mt.Name]; l != nil && l.fixed != nil {
			want.SHA256 = hex.EncodeToString(l.fixed.Sum(nil)) // 写进数据库的是收拾过的，读回来核对时跟它比
		}
	}
	if sums.Uploads != nil && *sums.Uploads != *got {
		return nil, nil, say.Errorf("备份包里的图片对不上（%d 张 %d 字节，应该是 %d 张 %d 字节）：备份包可能损坏了",
			got.Files, got.Bytes, sums.Uploads.Files, sums.Uploads.Bytes)
	}
	return sums, got, nil
}

// loader 把一张表的数据攒成批量 INSERT 写进去。
type loader struct {
	tx      *sql.Tx
	dialect string
	table   *schema.Table
	cols    []string
	types   []*schema.Column
	fill    []any // 备份里没有、又不能为空的列要填的值，接在 cols 后面
	all     []string
	batch   int
	pending []any
	n       int // pending 里有几行
	rows    int64
	hash    hashWriter
	fixed   hashWriter // 有哪一行收拾过（见 cleanLine）时，收拾以后的样子的校验值；没有是 nil
}

type hashWriter interface {
	io.Writer
	Sum([]byte) []byte
}

func newLoader(tx *sql.Tx, dialect string, t *schema.Table, cols []string) (*loader, error) {
	l := &loader{tx: tx, dialect: dialect, table: t, cols: cols, hash: sha256.New()}
	for _, c := range cols {
		l.types = append(l.types, findColumn(t, c))
	}
	l.all = slices.Clone(cols)
	for _, c := range t.Columns {
		if slices.Contains(cols, c.Name) || c.Nullable || c.Increment {
			continue
		}
		l.all = append(l.all, c.Name)
		l.fill = append(l.fill, zeroValue(c.Type, c.Enums, c.Default))
	}
	l.batch = min(batchRows, max(1, batchParams/len(l.all)))
	return l, nil
}

func (l *loader) read(ctx context.Context, r io.Reader) error {
	br := bufio.NewReaderSize(r, 1<<16)
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		line = append(line, chunk...)
		if err == bufio.ErrBufferFull {
			if len(line) > maxLine {
				return say.Errorf("表 %s 有一行超过 %d MB", l.table.Name, maxLine>>20)
			}
			continue
		}
		if err == io.EOF {
			if len(line) > 0 {
				return say.Errorf("表 %s 的数据文件没有以换行结尾", l.table.Name)
			}
			return nil
		}
		if err != nil {
			return err
		}
		if err := l.add(ctx, line); err != nil {
			return err
		}
		line = line[:0]
	}
}

func (l *loader) add(ctx context.Context, line []byte) error {
	if c := cleanLine(line); l.fixed != nil || len(c) != len(line) {
		if l.fixed == nil { // 前面的行都一样，从那里接着算
			h, err := l.hash.(hash.Cloner).Clone()
			if err != nil {
				return err
			}
			l.fixed = h
		}
		l.fixed.Write(c)
		l.hash.Write(line)
		line = c
	} else {
		l.hash.Write(line)
	}
	l.rows++
	var rec map[string]json.RawMessage
	if err := json.Unmarshal(line, &rec); err != nil {
		return say.Errorf("表 %s 第 %d 行格式不对：%w", l.table.Name, l.rows, err)
	}
	if len(rec) != len(l.cols) {
		return say.Errorf("表 %s 第 %d 行的列和 manifest.json 不一致", l.table.Name, l.rows)
	}
	for i, c := range l.cols {
		v, err := decodeValue(l.types[i].Type, rec[c])
		if err != nil {
			return say.Errorf("表 %s 第 %d 行列 %s：%w", l.table.Name, l.rows, c, err)
		}
		l.pending = append(l.pending, v)
	}
	l.pending = append(l.pending, l.fill...)
	l.n++
	if l.n >= l.batch {
		return l.flush(ctx)
	}
	return nil
}

func (l *loader) flush(ctx context.Context) error {
	if l.n == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("INSERT INTO ")
	b.WriteString(quote(l.table.Name))
	b.WriteString(" (")
	for i, c := range l.all {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(quote(c))
	}
	b.WriteString(") VALUES ")
	p := 0
	for r := range l.n {
		if r > 0 {
			b.WriteString(", ")
		}
		b.WriteByte('(')
		for i := range l.all {
			if i > 0 {
				b.WriteString(", ")
			}
			p++
			if l.dialect == "postgres" {
				fmt.Fprintf(&b, "$%d", p)
			} else {
				b.WriteByte('?')
			}
		}
		b.WriteByte(')')
	}
	if _, err := l.tx.ExecContext(ctx, b.String(), l.pending...); err != nil {
		return say.Errorf("写入表 %s：%w", l.table.Name, err)
	}
	l.pending = l.pending[:0]
	l.n = 0
	return nil
}
