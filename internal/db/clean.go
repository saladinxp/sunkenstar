package db

import (
	"context"
	"database/sql"
	"strings"
	"unicode/utf8"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
)

// PostgreSQL 的文字里不能有空字符（\x00），也只收合法的 UTF-8，带着这些的语句整条报错，页面就是 500。
// SQLite 什么都收，存进去以后换到 PostgreSQL 时才过不去。网址、表单、接口、别处抓来的标题里都可能带着，
// 一处处收拾总有漏的，所以在进数据库的地方统一换成"�"（U+FFFD），两种数据库存的、查的都一样。
// 换掉而不是去掉：去掉的话，在词中间夹一个就能躲过敏感词，存进去又是那个词。

// CleanText 把 s 里的空字符和坏掉的 UTF-8 换成"�"。
func CleanText(s string) string {
	const bad = string(utf8.RuneError)
	if strings.IndexByte(s, 0) >= 0 {
		s = strings.ReplaceAll(s, "\x00", bad)
	}
	return strings.ToValidUTF8(s, bad) // 本来就好好的不会另外抄一份
}

// cleanArgs 收拾一条语句的参数。要改时另抄一份，不动调用的地方的那一份。
func cleanArgs(args []any) []any {
	out := args
	set := func(i int, v any) {
		if &out[0] == &args[0] {
			out = append([]any(nil), args...)
		}
		out[i] = v
	}
	for i, a := range args {
		switch v := a.(type) {
		case string:
			if c := CleanText(v); c != v {
				set(i, c)
			}
		case *string:
			if v != nil {
				if c := CleanText(*v); c != *v {
					set(i, &c)
				}
			}
		case sql.NullString:
			if c := CleanText(v.String); c != v.String {
				set(i, sql.NullString{String: c, Valid: v.Valid})
			}
		}
	}
	return out
}

func cleanAny(args any) any {
	if v, ok := args.([]any); ok {
		return cleanArgs(v)
	}
	return args
}

func (d *clientDriver) Exec(ctx context.Context, query string, args, v any) error {
	return d.Driver.Exec(ctx, query, cleanAny(args), v)
}

func (d *clientDriver) Query(ctx context.Context, query string, args, v any) error {
	return d.Driver.Query(ctx, query, cleanAny(args), v)
}

func (d *clientDriver) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.Driver.ExecContext(ctx, query, cleanArgs(args)...)
}

func (d *clientDriver) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return d.Driver.QueryContext(ctx, query, cleanArgs(args)...)
}

func (d *clientDriver) Tx(ctx context.Context) (dialect.Tx, error) { return d.BeginTx(ctx, nil) }

func (d *clientDriver) BeginTx(ctx context.Context, opts *entsql.TxOptions) (dialect.Tx, error) {
	tx, err := d.Driver.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	if t, ok := tx.(*entsql.Tx); ok {
		return &clientTx{t}, nil
	}
	return tx, nil
}

// clientTx 是 clientDriver 开的事务，参数也一样收拾。
type clientTx struct{ *entsql.Tx }

func (t *clientTx) Exec(ctx context.Context, query string, args, v any) error {
	return t.Tx.Exec(ctx, query, cleanAny(args), v)
}

func (t *clientTx) Query(ctx context.Context, query string, args, v any) error {
	return t.Tx.Query(ctx, query, cleanAny(args), v)
}

func (t *clientTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.Tx.ExecContext(ctx, query, cleanArgs(args)...)
}

func (t *clientTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return t.Tx.QueryContext(ctx, query, cleanArgs(args)...)
}
