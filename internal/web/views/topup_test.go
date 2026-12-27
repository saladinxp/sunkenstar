package views

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 后台页头下面的每个数字左边都有小图标，也没有多出来没人用的。
func TestNumIcons(t *testing.T) {
	var files []string
	for _, p := range []string{"*.go", "*.templ"} {
		fs, err := filepath.Glob(p)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, fs...)
	}
	used := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || strings.HasSuffix(f, "_templ.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if !strings.Contains(line, "bigNum{") {
				continue
			}
			for _, m := range numKey.FindAllStringSubmatch(line, -1) {
				used[m[1]] = true
				if numIcons[m[1]] == "" {
					t.Errorf("%s 里的 %s 没有图标", f, m[1])
				}
			}
		}
	}
	if len(used) < 10 {
		t.Fatalf("只找到 %d 个数字，写法是不是变了", len(used))
	}
	for k := range numIcons {
		if !used[k] {
			t.Errorf("%s 配了图标，没有地方用", k)
		}
	}
}

var numKey = regexp.MustCompile(`Key: "([^"]+)"`)
