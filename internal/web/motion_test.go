package web_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestLoopsAreCheap：一直循环的动画只能动 transform 和 opacity。
// 动别的（阴影、描边的透明度、背景位置……）浏览器每一帧都要把那一块重画一遍，页面停着不动也一直占着处理器，集成显卡的电脑会卡。
func TestLoopsAreCheap(t *testing.T) {
	files, err := filepath.Glob("static/*.css")
	if err != nil || len(files) < 5 {
		t.Fatal(files, err)
	}
	comment := regexp.MustCompile(`(?s)/\*.*?\*/`)
	frames := regexp.MustCompile(`@keyframes\s+([\w-]+)\s*\{((?:[^{}]*\{[^{}]*\})*)\s*\}`)
	loop := regexp.MustCompile(`animation(?:-name)?:([^;{}]*\binfinite\b[^;{}]*)`)
	prop := regexp.MustCompile(`([\w-]+)\s*:`)
	body, used := map[string]string{}, map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		css := comment.ReplaceAllString(string(b), "")
		for _, m := range frames.FindAllStringSubmatch(css, -1) {
			body[m[1]] = m[2]
		}
		if n := strings.Count(css, "infinite"); n != len(loop.FindAllString(css, -1)) {
			t.Errorf("%s 里有 %d 处 infinite，只认出 %d 处", f, n, len(loop.FindAllString(css, -1)))
		}
		for _, m := range loop.FindAllStringSubmatch(css, -1) {
			for _, one := range strings.Split(m[1], ",") {
				name := strings.Fields(one)[0]
				used[name] = f
			}
		}
	}
	if len(used) < 8 {
		t.Fatal("循环的动画只找到", used)
	}
	for name, f := range used {
		if body[name] == "" {
			t.Errorf("%s 用的动画 %s 没找到", f, name)
		}
		for _, block := range regexp.MustCompile(`\{([^{}]*)\}`).FindAllStringSubmatch(body[name], -1) {
			for _, p := range prop.FindAllStringSubmatch(block[1], -1) {
				if p[1] != "transform" && p[1] != "opacity" {
					t.Errorf("%s 的动画 %s 一直循环，不能动 %s：每一帧都要重画", f, name, p[1])
				}
			}
		}
	}
}
