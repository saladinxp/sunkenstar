package db

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	atlas "ariga.io/atlas/sql/migrate"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql/schema"

	"sunkenstar/internal/ent/migrate"
)

// 上亿层楼的站升级时，论坛要等迁移跑完才打开。有的改动在大表上要把整张表读一遍、写一遍，表越大等得越久。
// 这里记着现在的表是什么样（testdata/shape.json），改了表结构就拿新的来比：不能在大表上做的，测试不让过。

var (
	updateShape = flag.Bool("update-shape", false, "表结构改好了，更新 testdata/shape.json；有不能在大表上做的改动时不更新")
	unreleased  = flag.String("unreleased", "", "这几张表还没发过版（用逗号隔开），怎么改都行")
)

const shapeFile = "testdata/shape.json"

// 这些表永远大不了（版块、设置、站长在后台加的东西），怎么改都行。拿不准的不要写进来。
var smallTables = []string{
	"boards", "sections", "settings", "emojis", "emoji_packs", "site_badges", "site_notes", "shop_items", "apps", "api_tokens", "invites",
}

type tableShape struct {
	Columns map[string]string // 名字 → 类型，可空的写着 null，有默认值的写着 default
	Unique  map[string]string // 唯一索引：名字 → 哪几列
	Indexes map[string]string // 普通的索引
	Foreign map[string]string // 外键：哪几列 → 指向哪
}

func shapeOf(tables []*schema.Table) map[string]tableShape {
	out := map[string]tableShape{}
	for _, t := range tables {
		s := tableShape{Columns: map[string]string{}, Unique: map[string]string{}, Indexes: map[string]string{}, Foreign: map[string]string{}}
		for _, c := range t.Columns {
			v := c.Type.String() // 文字能写多长不用记：PostgreSQL 里不限长度，改了不动表
			if st := c.SchemaType[dialect.Postgres]; st != "" {
				v = st
			}
			if c.Nullable {
				v += " null"
			}
			if c.Default != nil {
				v += " default"
			}
			s.Columns[c.Name] = v
			if c.Unique {
				s.Unique[c.Name] = c.Name
			}
		}
		for _, ix := range t.Indexes {
			var cols []string
			for _, c := range ix.Columns {
				cols = append(cols, c.Name)
			}
			v := strings.Join(cols, ", ")
			if w := whereOf(ix); w != "" {
				v += " where " + w
			}
			if ix.Unique {
				s.Unique[ix.Name] = v
			} else {
				s.Indexes[ix.Name] = v
			}
		}
		for _, fk := range t.ForeignKeys {
			var cols []string
			for _, c := range fk.Columns {
				cols = append(cols, c.Name)
			}
			s.Foreign[strings.Join(cols, ", ")] = fk.RefTable.Name
		}
		out[t.Name] = s
	}
	return out
}

// kind 是列的类型，去掉后面的 null、default。
func kind(col string) string {
	return strings.TrimSuffix(strings.TrimSuffix(col, " default"), " null")
}

func whereOf(ix *schema.Index) string {
	if ix.Annotation == nil {
		return ""
	}
	return ix.Annotation.Where
}

// heavy 是从 old 改到 now，哪些改动会让大站升级时长时间打不开，每条说清楚该怎么办。
func heavy(old, now map[string]tableShape, skip []string) []string {
	var bad []string
	for name, a := range old {
		b, ok := now[name]
		if !ok || slices.Contains(skip, name) {
			continue
		}
		say := func(f string, args ...any) { bad = append(bad, name+"："+fmt.Sprintf(f, args...)) }
		for c, was := range a.Columns {
			is, ok := b.Columns[c]
			if !ok {
				continue // 迁移只加不删，列还在
			}
			if kind(was) != kind(is) {
				say("列 %s 从 %s 改成 %s，要把整张表重写一遍。加一个新的列，在后台一批一批地抄过去", c, was, is)
			} else if strings.Contains(was, " null") && !strings.Contains(is, " null") {
				say("列 %s 原来可以是空的，改成不能空，要把整张表看一遍。留着可空，在程序里处理", c)
			}
		}
		for c, is := range b.Columns {
			if _, ok := a.Columns[c]; !ok && !strings.Contains(is, " null") && !strings.Contains(is, " default") {
				say("新的列 %s 不能空又没有默认值，表里有数据时加不上", c)
			}
		}
		for n, cols := range b.Unique {
			if a.Unique[n] != cols {
				say("新的唯一索引 %s（%s）只能当场建，不能留到后台。要防重复就另开一张表，把唯一的键放在那边", n, cols)
			}
		}
		for n, cols := range b.Indexes {
			if was, ok := a.Indexes[n]; ok && was != cols {
				say("索引 %s 从（%s）改成（%s），会先删掉再建。另起一个名字，老的留着", n, was, cols)
			}
		}
		for c, to := range b.Foreign {
			if a.Foreign[c] != to {
				say("新的外键 %s → %s 要把整张表核对一遍。只存编号，不加外键（像 posts.moved_to）", c, to)
			}
		}
	}
	slices.Sort(bad)
	return bad
}

func TestShape(t *testing.T) {
	now := shapeOf(migrate.Tables)
	for _, s := range smallTables {
		if _, ok := now[s]; !ok {
			t.Errorf("smallTables 里的 %s 不是一张表", s)
		}
	}
	data, err := json.MarshalIndent(now, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	saved, err := os.ReadFile(shapeFile)
	if err != nil && !*updateShape {
		t.Fatal(err)
	}
	old := map[string]tableShape{}
	if len(saved) > 0 {
		if err := json.Unmarshal(saved, &old); err != nil {
			t.Fatal(err)
		}
	}
	if bad := heavy(old, now, append(strings.Split(*unreleased, ","), smallTables...)); len(bad) > 0 {
		t.Fatalf("这些改动会让很大的论坛升级时长时间打不开（见 docs/design.md 的“数据库”一节）：\n- %s\n表还没发过版的话，加 -unreleased=表名", strings.Join(bad, "\n- "))
	}
	if bytes.Equal(saved, data) {
		return
	}
	if !*updateShape {
		t.Fatal("表结构变了，改动都能做。更新记录：go test ./internal/db -run TestShape -update-shape")
	}
	if err := os.WriteFile(shapeFile, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// 该拦的拦，不该拦的不拦。
func TestHeavy(t *testing.T) {
	base := func() map[string]tableShape {
		return map[string]tableShape{"posts": {
			Columns: map[string]string{"id": "int", "body": "string", "edited_at": "time.Time null", "floor": "int"},
			Unique:  map[string]string{"post_floor": "thread_id, floor"}, Indexes: map[string]string{"post_author": "author_id"},
			Foreign: map[string]string{"thread_id": "threads"},
		}}
	}
	for name, c := range map[string]struct {
		edit func(tableShape)
		want string
	}{
		"没变":       {func(tableShape) {}, ""},
		"加可空的列":    {func(p tableShape) { p.Columns["x"] = "int null" }, ""},
		"加有默认值的列":  {func(p tableShape) { p.Columns["x"] = "int default" }, ""},
		"加普通索引":    {func(p tableShape) { p.Indexes["post_x"] = "x" }, ""},
		"改成可空":     {func(p tableShape) { p.Columns["floor"] = "int null" }, ""},
		"删索引":      {func(p tableShape) { delete(p.Indexes, "post_author") }, ""},
		"改类型":      {func(p tableShape) { p.Columns["floor"] = "int64" }, "重写一遍"},
		"改成带小数的":   {func(p tableShape) { p.Columns["floor"] = "numeric(10, 2) default" }, "重写一遍"},
		"改成不能空":    {func(p tableShape) { p.Columns["edited_at"] = "time.Time" }, "不能空"},
		"加不能空的列":   {func(p tableShape) { p.Columns["x"] = "int" }, "没有默认值"},
		"加唯一索引":    {func(p tableShape) { p.Unique["post_x"] = "x" }, "唯一索引"},
		"改唯一索引的列":  {func(p tableShape) { p.Unique["post_floor"] = "thread_id" }, "唯一索引"},
		"改索引的列":    {func(p tableShape) { p.Indexes["post_author"] = "author_id, id" }, "另起一个名字"},
		"改索引的条件":   {func(p tableShape) { p.Indexes["post_author"] = "author_id where x" }, "另起一个名字"},
		"加外键":      {func(p tableShape) { p.Foreign["x"] = "users" }, "外键"},
		"普通的改成唯一的": {func(p tableShape) { delete(p.Indexes, "post_author"); p.Unique["post_author"] = "author_id" }, "唯一索引"},
	} {
		now := base()
		c.edit(now["posts"])
		got := strings.Join(heavy(base(), now, nil), "\n")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s：%q，应该有 %q", name, got, c.want)
		}
		if got := heavy(base(), now, []string{"posts"}); got != nil {
			t.Errorf("%s：小表不用管：%v", name, got)
		}
	}
	now := base()
	now["new"] = tableShape{Unique: map[string]string{"a": "b"}}
	if got := heavy(base(), now, nil); got != nil {
		t.Errorf("新的表里没有数据：%v", got)
	}
}

// 迁移计划里哪些留到后台。写法是 Ent 给的，升级 Ent 以后变了的话这里和 forum.TestLateIndexes 会发现。
func TestSplitLate(t *testing.T) {
	big := map[string]bool{"posts": true, "threads": true}
	cmds := []string{
		`ALTER TABLE "posts" ADD COLUMN "x" bigint NULL`,
		`CREATE INDEX "post_x" ON "posts" ("x")`,
		`CREATE INDEX "post_y" ON "posts" ("y") WHERE (y IS NOT NULL)`,
		`CREATE UNIQUE INDEX "post_z" ON "posts" ("z")`,
		`CREATE INDEX "board_x" ON "boards" ("x")`,
		`DROP INDEX "thread_a"`,
		`CREATE INDEX "thread_a" ON "threads" ("a", "b")`,
		`CREATE TABLE "posts_new" ("id" bigint)`,
	}
	var plan []*atlas.Change
	for _, c := range cmds {
		plan = append(plan, &atlas.Change{Cmd: c})
	}
	now, late := splitLate(plan, big)
	var got []string
	for _, ix := range late {
		got = append(got, ix.Table+": "+ix.Create)
	}
	want := []string{
		`posts: CREATE INDEX CONCURRENTLY post_x ON "posts" ("x")`,
		`posts: CREATE INDEX CONCURRENTLY post_y ON "posts" ("y") WHERE (y IS NOT NULL)`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("留到后台的：\n%s", strings.Join(got, "\n"))
	}
	if len(now) != len(cmds)-2 {
		t.Errorf("当场做的有 %d 条", len(now))
	}
	if now, late := splitLate(plan, nil); len(now) != len(cmds) || late != nil {
		t.Errorf("没有大表就都当场做：%d %v", len(now), late)
	}
	for _, q := range exprIndexes {
		if ix, ok := plainIndex(q); !ok || ix.Table != "threads" || !strings.HasPrefix(ix.Create, "CREATE INDEX CONCURRENTLY "+ix.Name+" ON threads (") {
			t.Errorf("认不出 %s：%+v", q, ix)
		}
	}
}
