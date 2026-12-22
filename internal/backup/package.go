package backup

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
	"slices"
	"time"

	"entgo.io/ent/dialect/sql/schema"
	"github.com/klauspost/compress/zstd"

	"sunkenstar/internal/ent/migrate"
	"sunkenstar/internal/say"
)

// PackageWriter 用别处来的数据（比如其他论坛的数据库）生成一个备份包，再交给 Restore 写进数据库：
// 这样导入和恢复用的是同一条路，一个事务、保留 ID、逐表核对、重置序列都不用再写一遍。
//
// 先在 NewPackageWriter 里声明要写的表和列（只写自己有的列，其他列恢复时用默认值），
// 然后一张表一张表地 Begin、Row，最后 Close。表会按外键排好顺序，Begin 也要按这个顺序（见 Tables）。
// 同一张表里的行按 id 从小到大写。
type PackageWriter struct {
	zw    *zstd.Encoder
	tw    *tar.Writer
	m     Manifest
	sums  checksums
	cur   int // 正在写的表在 m.Tables 里的下标，-1 是还没开始
	types []*schema.Column
	keys  [][]byte
	chunk *chunker
	h     hash.Hash
	rows  int64
	line  []byte
}

// NewPackageWriter 开始往 w 里写备份包。driver 写进 manifest 说明数据从哪来（比如 discuz），version 是程序版本。
func NewPackageWriter(w io.Writer, driver, version string, tables []Table) (*PackageWriter, error) {
	return newPackageWriter(w, driver, version, migrate.Tables, tables)
}

func newPackageWriter(w io.Writer, driver, version string, schemaTables []*schema.Table, tables []Table) (*PackageWriter, error) {
	var list []Table
	for _, st := range ordered(schemaTables) {
		i := slices.IndexFunc(tables, func(t Table) bool { return t.Name == st.Name })
		if i < 0 {
			continue
		}
		for _, c := range tables[i].Columns {
			if findColumn(st, c) == nil {
				return nil, say.Errorf("表 %s 没有列 %s", st.Name, c)
			}
		}
		list = append(list, Table{Name: st.Name, Columns: slices.Clone(tables[i].Columns)})
	}
	if len(list) != len(tables) {
		for _, t := range tables {
			if findTable(schemaTables, t.Name) == nil {
				return nil, say.Errorf("没有表 %s", t.Name)
			}
		}
		return nil, say.Errorf("有表重复了")
	}
	m := Manifest{Product: Product, Format: Format, Version: version, Driver: driver, Created: time.Now().UTC().Truncate(time.Second), Tables: list}
	zw, err := zstd.NewWriter(w, zstd.WithEncoderConcurrency(1))
	if err != nil {
		return nil, err
	}
	p := &PackageWriter{zw: zw, tw: tar.NewWriter(zw), m: m, cur: -1}
	p.sums.Tables = make([]Table, len(list))
	if err := writeJSON(p.tw, manifestName, m, m.Created); err != nil {
		return nil, err
	}
	return p, nil
}

// Tables 是要写的表，按外键排好的顺序（Begin 要按这个顺序来）。
func (p *PackageWriter) Tables() []string {
	names := make([]string, len(p.m.Tables))
	for i, t := range p.m.Tables {
		names[i] = t.Name
	}
	return names
}

// Begin 开始写表 name：之前那张表就写完了。
func (p *PackageWriter) Begin(name string) error {
	i := slices.IndexFunc(p.m.Tables, func(t Table) bool { return t.Name == name })
	if i < 0 {
		return say.Errorf("开头没有声明表 %s", name)
	}
	if i <= p.cur {
		return say.Errorf("表 %s 要在 %s 之前写", name, p.m.Tables[p.cur].Name)
	}
	if err := p.finish(); err != nil {
		return err
	}
	st := findTable(migrate.Tables, name)
	p.cur = i
	p.types, p.keys = nil, nil
	for _, c := range p.m.Tables[i].Columns {
		p.types = append(p.types, findColumn(st, c))
		p.keys = append(p.keys, appendString(nil, c))
	}
	p.chunk = &chunker{tw: p.tw, table: name, mod: p.m.Created}
	p.h = sha256.New()
	p.rows = 0
	return nil
}

// Row 写一行，值的顺序和声明的列一样。整数用 int 或 int64，时间用 time.Time，可以为空的列用 nil。
func (p *PackageWriter) Row(vals ...any) error {
	if p.cur < 0 {
		return say.Errorf("还没有 Begin")
	}
	t := p.m.Tables[p.cur]
	if len(vals) != len(t.Columns) {
		return say.Errorf("表 %s 一行要 %d 个值，给了 %d 个", t.Name, len(t.Columns), len(vals))
	}
	line := append(p.line[:0], '{')
	var err error
	for i, v := range vals {
		if i > 0 {
			line = append(line, ',')
		}
		line = append(line, p.keys[i]...)
		line = append(line, ':')
		if line, err = encodeValue(line, p.types[i].Type, v); err != nil {
			return say.Errorf("表 %s 列 %s：%w", t.Name, t.Columns[i], err)
		}
	}
	line = append(line, '}', '\n')
	p.line = line
	if len(line) > maxLine {
		return say.Errorf("表 %s 的第 %d 行有 %d MB，超过了 %d MB，存进去也恢复不出来", t.Name, p.rows+1, len(line)>>20, maxLine>>20)
	}
	p.h.Write(line)
	p.rows++
	return p.chunk.add(line)
}

func (p *PackageWriter) finish() error {
	if p.cur < 0 || p.chunk == nil {
		return nil
	}
	if err := p.chunk.flush(); err != nil {
		return err
	}
	sum := hex.EncodeToString(p.h.Sum(nil))
	p.m.Tables[p.cur].Rows, p.m.Tables[p.cur].SHA256 = p.rows, sum
	p.sums.Tables[p.cur] = Table{Name: p.m.Tables[p.cur].Name, Rows: p.rows, SHA256: sum}
	p.chunk = nil
	return nil
}

// Close 写完最后一张表和校验值。声明了却没写的表算作空表。
func (p *PackageWriter) Close() (*Manifest, error) {
	if err := p.finish(); err != nil {
		return nil, err
	}
	for i := range p.sums.Tables {
		if p.sums.Tables[i].Name == "" {
			p.sums.Tables[i] = Table{Name: p.m.Tables[i].Name, SHA256: hex.EncodeToString(sha256.New().Sum(nil))}
			p.m.Tables[i].SHA256 = p.sums.Tables[i].SHA256
		}
	}
	if err := writeJSON(p.tw, checksumsName, p.sums, p.m.Created); err != nil {
		return nil, err
	}
	if err := p.tw.Close(); err != nil {
		return nil, err
	}
	if err := p.zw.Close(); err != nil {
		return nil, err
	}
	m := p.m
	return &m, nil
}
