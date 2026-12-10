// notices 生成 THIRD_PARTY_NOTICES.txt：编进程序的第三方组件，和它们的许可证原文。
//
//	go run ./tools/notices        写到仓库根目录（make notices）
//
// MIT、BSD、Apache、MPL、OFL 这些许可证都要求把版权说明跟着程序一起给出去。清单跟着安装包、镜像走，
// 也编在程序里（sunkenstar licenses），因为在线升级只换程序文件。
//
// 只收真的编进程序的：照 go list -deps 列出来的包找模块，只在测试、生成代码时用的不算。升级依赖以后要重新生成，
// 忘了的话 TestUpToDate 会提醒。
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// File 是生成的文件，在仓库根目录。
const File = "THIRD_PARTY_NOTICES.txt"

// arches 是发布的几种架构（见 .goreleaser.yaml），各自编进去的包可能不一样，合在一起列。
var arches = []string{"amd64", "arm64"}

func main() {
	out, err := build(".")
	if err == nil {
		err = os.WriteFile(File, out, 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

// component 是一个第三方组件。
type component struct {
	name, version, url string
	note               string // 我们改过什么
	texts              []text
}

// text 是它带着的一份许可证或者声明。
type text struct {
	file string // 在组件里的路径
	body string
}

// licenses 是许可证的名字，照原文认出来的；一个组件可能有好几种（各管一部分文件）。
func (c component) licenses() ([]string, error) {
	var out []string
	for _, t := range c.texts {
		if extra(t.file) {
			continue
		}
		ids := identify(t.body)
		if len(ids) == 0 {
			return nil, fmt.Errorf("%s 的 %s 认不出是什么许可证：先看看能不能和 AGPL-3.0 一起用，再加到 identify 里", c.name, t.file)
		}
		for _, id := range ids {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s 没有许可证文件", c.name)
	}
	slices.Sort(out)
	return out, nil
}

// known 是认得出的许可证，都能和 AGPL-3.0 的程序编在一起。每种挑一句别的许可证里没有的话来认。
var known = []struct{ id, has string }{
	{"Apache-2.0", "Apache License Version 2.0"},
	{"Apache-2.0", "Licensed under the Apache License, Version 2.0"},
	{"MPL-2.0", "Mozilla Public License Version 2.0"},
	{"MPL-2.0", "Mozilla Public License, version 2.0"},
	{"MIT", "Permission is hereby granted, free of charge, to any person obtaining a copy of this software"},
	{"BSD-3-Clause", "may be used to endorse or promote products derived from"},
	{"ISC", "for any purpose with or without fee is hereby granted, provided that the above copyright notice"},
	{"0BSD", "for any purpose with or without fee is hereby granted. THE SOFTWARE IS PROVIDED"},
	{"OFL-1.1", "SIL OPEN FONT LICENSE Version 1.1"},
	{"Unicode-3.0", "UNICODE LICENSE V3"},
	{"Public Domain", "has been dedicated to the public domain"},
}

func identify(body string) []string {
	flat := strings.Join(strings.Fields(body), " ")
	var ids []string
	for _, k := range known {
		if strings.Contains(flat, k.has) && !slices.Contains(ids, k.id) {
			ids = append(ids, k.id)
		}
	}
	if strings.Contains(flat, "Redistribution and use in source and binary forms") && !slices.Contains(ids, "BSD-3-Clause") {
		ids = append(ids, "BSD-2-Clause")
	}
	// GPL、LGPL、AGPL 的原文都从这一行开始。MPL 只是提到它们，不算。
	if regexp.MustCompile(`GNU (LESSER |AFFERO )?GENERAL PUBLIC LICENSE Version`).MatchString(flat) {
		return nil
	}
	return ids
}

// extra 表示不是组件自己的许可证，只是跟着的声明：照样要带上，但是不用来认许可证。
func extra(file string) bool {
	up := strings.ToUpper(filepath.Base(file))
	return strings.HasPrefix(up, "NOTICE") || strings.HasPrefix(up, "PATENTS") || strings.Contains(up, "3RD-PARTY")
}

var licenseFile = regexp.MustCompile(`(?i)^(un)?(licen[cs]e|copying|notice|patents)([._-].*)?$`)

// isLicense 表示 name 是许可证或者声明。LICENSE-LOGO 说的是仓库里的一张图，没有编进程序。
func isLicense(name string) bool {
	return licenseFile.MatchString(name) && filepath.Ext(name) != ".go" && name != "LICENSE-LOGO"
}

// build 拼出整个文件。root 是仓库根目录。
func build(root string) ([]byte, error) {
	cs, err := goComponents(root)
	if err != nil {
		return nil, err
	}
	web, err := webComponents(root)
	if err != nil {
		return nil, err
	}
	return render(append(web, cs...))
}

// module 是 go list 给的一个模块。
type module struct {
	Path, Version, Dir string
	Main               bool
	Replace            *module
}

// goComponents 是编进程序的 Go 模块，最前面是 Go 自己（标准库和运行时也编在程序里）。
func goComponents(root string) ([]component, error) {
	goroot, err := run(root, nil, "go", "env", "GOROOT")
	if err != nil {
		return nil, err
	}
	std := component{name: "Go", url: "https://go.dev"}
	if std.texts, err = textsIn(strings.TrimSpace(string(goroot)), []string{"."}); err != nil {
		return nil, err
	}
	mods, dirs := map[string]module{}, map[string][]string{} // 模块，和用到了它里面的哪些目录
	for _, arch := range arches {
		out, err := run(root, []string{"CGO_ENABLED=0", "GOOS=linux", "GOARCH=" + arch}, "go", "list", "-deps", "-json=Dir,Module", "./cmd/sunkenstar")
		if err != nil {
			return nil, err
		}
		for dec := json.NewDecoder(bytes.NewReader(out)); ; {
			var p struct {
				Dir    string
				Module *module
			}
			if err := dec.Decode(&p); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return nil, err
			}
			if p.Module == nil || p.Module.Main { // 标准库、沉星自己
				continue
			}
			m := *p.Module
			if m.Replace != nil {
				m = *m.Replace
			}
			rel, err := filepath.Rel(m.Dir, p.Dir)
			if err != nil {
				return nil, err
			}
			mods[m.Path] = m
			for { // 从包的目录往上，一直到模块的根目录
				if !slices.Contains(dirs[m.Path], rel) {
					dirs[m.Path] = append(dirs[m.Path], rel)
				}
				if rel == "." {
					break
				}
				rel = filepath.Dir(rel)
			}
		}
	}
	cs := []component{std}
	for path, m := range mods {
		c := component{name: path, version: m.Version, url: "https://pkg.go.dev/" + path + "@" + m.Version}
		if c.texts, err = textsIn(m.Dir, dirs[path]); err != nil {
			return nil, err
		}
		cs = append(cs, c)
	}
	slices.SortFunc(cs[1:], func(a, b component) int { return strings.Compare(a.name, b.name) })
	return cs, nil
}

// textsIn 是 dir 下面这几个目录里的许可证和声明。
func textsIn(dir string, subs []string) ([]text, error) {
	slices.Sort(subs)
	var out []text
	for _, sub := range subs {
		es, err := os.ReadDir(filepath.Join(dir, sub))
		if err != nil {
			return nil, err
		}
		for _, e := range es {
			if e.IsDir() || !isLicense(e.Name()) {
				continue
			}
			t, err := readText(dir, filepath.Join(sub, e.Name()))
			if err != nil {
				return nil, err
			}
			out = append(out, t)
		}
	}
	return out, nil
}

func readText(dir, file string) (text, error) {
	b, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return text{}, err
	}
	return text{file: filepath.ToSlash(file), body: strings.Trim(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")}, nil
}

// webComponents 是页面上用的：发给浏览器的 htmx 和字体。
func webComponents(root string) ([]component, error) {
	const static = "internal/web/static"
	js, err := os.ReadFile(filepath.Join(root, static, "htmx.min.js"))
	if err != nil {
		return nil, err
	}
	v := regexp.MustCompile(`version:"([0-9][^"]*)"`).FindSubmatch(js)
	if v == nil {
		return nil, errors.New("htmx.min.js 里找不到版本号")
	}
	cs := []component{
		{name: "htmx", version: string(v[1]), url: "https://htmx.org"},
		{
			name: "Orbitron", version: "2.001", url: "https://github.com/theleagueof/orbitron",
			note: "只留了英文字母、数字和几个符号，改名叫 Sunken Signal / subset, renamed to Sunken Signal",
		},
	}
	for i, file := range []string{"htmx.LICENSE.txt", "fonts/Orbitron-LICENSE.txt"} {
		t, err := readText(filepath.Join(root, static), file)
		if err != nil {
			return nil, err
		}
		cs[i].texts = []text{t}
	}
	return cs, nil
}

const intro = `沉星（SunkenStar）用到的第三方组件
Third-party components in SunkenStar

沉星自己用 AGPL-3.0-only 发布，见 LICENSE。程序里还有下面这些组件，它们各用各的许可证，原文在后面。
SunkenStar itself is released under AGPL-3.0-only (see LICENSE). It includes the
components below, each under its own license. The full texts follow the list.

Go 组件的源码可以用 go mod download 组件@版本 下载，或者直接打开
https://proxy.golang.org/组件/@v/版本.zip。没有特别写明的都没有改过。
Source code of the Go components: run "go mod download component@version", or open
https://proxy.golang.org/component/@v/version.zip. Unless noted, they are unmodified.

`

var (
	line  = strings.Repeat("=", 78) + "\n"
	line2 = strings.Repeat("-", 78) + "\n"
)

// render 先列清单，再放原文。一模一样的原文只放一份，写明哪些组件在用。
func render(cs []component) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(intro)
	type shared struct {
		body  string
		users []string
	}
	var all []*shared
	for _, c := range cs {
		ids, err := c.licenses()
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "* %s\n  %s\n  %s\n", strings.TrimSpace(c.name+" "+c.version), strings.Join(ids, ", "), c.url)
		if c.note != "" {
			fmt.Fprintf(&b, "  %s\n", c.note)
		}
		for _, t := range c.texts {
			i := slices.IndexFunc(all, func(s *shared) bool { return s.body == t.body })
			if i < 0 {
				i = len(all)
				all = append(all, &shared{body: t.body})
			}
			all[i].users = append(all[i].users, c.name+" ("+t.file+")")
		}
	}
	for _, s := range all {
		b.WriteString("\n" + line)
		for _, u := range s.users {
			b.WriteString(u + "\n")
		}
		b.WriteString(line2 + "\n" + s.body + "\n")
	}
	return b.Bytes(), nil
}

func run(dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s：%w\n%s", name, strings.Join(args, " "), err, stderr.String())
	}
	return out, nil
}
