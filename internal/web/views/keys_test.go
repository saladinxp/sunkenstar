package views

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"sunkenstar/internal/i18n"
)

// 页面上写死的文案键都要有文案，漏了的话访客看到的是键本身。中英文的键一不一样由 i18n 包自己的测试管。
func TestTextKeysExist(t *testing.T) {
	re := regexp.MustCompile(`i18n\.T\([^"\n]*?, "([a-z0-9_.]+)"[,)]`)
	found := 0
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_templ.go") ||
			!strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, ".templ") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range re.FindAllSubmatch(src, -1) {
			found++
			if key := string(m[1]); i18n.T(context.Background(), key) == key {
				t.Errorf("%s 用了 %q，没有这条文案", path, key)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found < 1000 {
		t.Fatalf("只找到 %d 处，多半是找的办法不对了", found)
	}
}
