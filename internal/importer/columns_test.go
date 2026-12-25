package importer

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// 测试用的表是自己写的，只留了导入会读的列。以前多写了一列官方没有的 dateline，测试全过，
// 真的 Discuz 站却一个都搬不了。所以拿官方安装出来的列对一遍：测试数据里有、官方没有的，就是写错了。
func TestFixtureColumns(t *testing.T) {
	raw, err := os.ReadFile("testdata/columns.txt")
	if err != nil {
		t.Fatal(err)
	}
	type key struct{ source, table string }
	official := map[key]map[string][]string{} // → 版本 → 列
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || f[0] == "#" {
			continue
		}
		source, version, _ := strings.Cut(f[0], "-")
		k := key{source, f[1]}
		if official[k] == nil {
			official[k] = map[string][]string{}
		}
		official[k][version] = f[2:]
	}
	part := regexp.MustCompile(`_(archive|\d+)$`)
	for source, prefix := range map[string]string{"discuz": "pre_", "phpbb": "phpbb_", "flarum": ""} {
		db := loadFixture(t, source)
		all, err := tables(context.Background(), db)
		if err != nil {
			t.Fatal(err)
		}
		for table := range all {
			name := strings.TrimPrefix(table, prefix)
			versions := official[key{source, name}]
			if versions == nil { // 分表和存档表跟主表一样
				versions = official[key{source, part.ReplaceAllString(name, "")}]
			}
			if versions == nil {
				t.Errorf("%s：官方没有 %s 这张表", source, table)
				continue
			}
			cols, err := columns(context.Background(), db, table)
			if err != nil {
				t.Fatal(err)
			}
			for c := range cols {
				for v, has := range versions {
					if !slices.Contains(has, c) {
						t.Errorf("%s %s 的 %s 没有 %s 这一列", source, v, table, c)
					}
				}
			}
		}
	}
}
