package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestUpToDate：升级、增减依赖以后要重新生成清单。
func TestUpToDate(t *testing.T) {
	if goroot, err := run(".", nil, "go", "env", "GOROOT"); err != nil {
		t.Fatal(err)
	} else if _, err := os.Stat(filepath.Join(strings.TrimSpace(string(goroot)), "LICENSE")); err != nil {
		t.Skip("这份 Go 没带许可证原文（有些系统自带的 Go 是这样），没法核对")
	}
	root := filepath.Join("..", "..")
	want, err := build(root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, File))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s 过时了，运行 make notices 重新生成", File)
	}
}

func TestIdentify(t *testing.T) {
	const bsd = "Redistribution and use in source and binary forms, with or without\nmodification, are permitted"
	for _, c := range []struct {
		body string
		want []string
	}{
		{"Permission is hereby granted, free of charge, to any person obtaining a copy\nof this software and associated", []string{"MIT"}},
		{bsd, []string{"BSD-2-Clause"}},
		{bsd + " … may be used to endorse or promote\n   products derived from this software", []string{"BSD-3-Clause"}},
		// 不认识的、GPL 的都要停下来让人看，不能悄悄放过。
		{"All rights reserved.", nil},
		{"GNU GENERAL PUBLIC LICENSE\n   Version 2, June 1991", nil},
		{"GNU LESSER GENERAL PUBLIC LICENSE\n   Version 3\n" + bsd, nil},
	} {
		if got := identify(c.body); !slices.Equal(got, c.want) {
			t.Errorf("%q：%v，应该是 %v", c.body, got, c.want)
		}
	}
	if _, err := (component{name: "x", texts: []text{{file: "NOTICE", body: "x"}}}).licenses(); err == nil {
		t.Error("只有声明、没有许可证的不能放过")
	}
	for name, want := range map[string]bool{
		"LICENSE": true, "LICENCE": true, "LICENSE.md": true, "LICENSE-GO": true, "COPYING": true, "NOTICE": true, "PATENTS": true,
		"license.go": false, "LICENSE-LOGO": false, "licenses": false, "README.md": false,
	} {
		if isLicense(name) != want {
			t.Errorf("isLicense(%q) 应该是 %v", name, want)
		}
	}
}
