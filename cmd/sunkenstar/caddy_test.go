package main

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

// TestCaddyBlock：安装时写进去的几行和 deploy/Caddyfile.example 里的一样。
func TestCaddyBlock(t *testing.T) {
	b, err := os.ReadFile("../../deploy/Caddyfile.example")
	if err != nil {
		t.Fatal(err)
	}
	var root, sub strings.Builder // 装在域名根上的，和注释里装在子路径下的
	for line := range strings.Lines(string(b)) {
		c := strings.TrimPrefix(strings.TrimPrefix(line, "# "), "#")
		switch {
		case strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(c), "#"):
		case line[0] != '#':
			if !strings.HasPrefix(strings.TrimSpace(line), "#") {
				root.WriteString(line)
			}
		case sub.Len() > 0 && strings.TrimSpace(c) != "" || strings.HasPrefix(c, "example.com {"):
			sub.WriteString(c)
		}
	}
	if got := caddyBlock("https://forum.example.com", "127.0.0.1:8080"); got != root.String() {
		t.Errorf("根上的不一样：\n%s\n示例：\n%s", got, root.String())
	}
	if got := caddyBlock("https://example.com/forum", "127.0.0.1:8080"); got != sub.String() {
		t.Errorf("子路径的不一样：\n%s\n示例：\n%s", got, sub.String())
	}
	if got := caddyBlock("http://a.example.com", "x"); !strings.HasPrefix(got, "http://a.example.com {") {
		t.Errorf("%s", got)
	}
}

func TestCaddyHost(t *testing.T) {
	for in, want := range map[string]string{
		"https://a.example.com": "a.example.com", "https://example.com/forum": "example.com",
		"http://a.example.com": "", "https://a.example.com:8443": "", "https://1.2.3.4": "", "https://[::1]": "", "https://nas": "", "": "",
	} {
		if got := caddyHost(in); got != want {
			t.Errorf("%q → %q，应该是 %q", in, got, want)
		}
	}
}

func TestAddSite(t *testing.T) {
	const base, target = "https://bbs.example.com", "127.0.0.1:8080"
	block := caddyTitle + caddyBlock(base, target)
	for _, c := range []struct{ name, text, old, want string }{
		{"空的", "", "", block},
		{"系统自带的", ":80 {\n\tfile_server\n}\n# bbs.example.com\n\n\n", "", ":80 {\n\tfile_server\n}\n# bbs.example.com\n\n" + block},
		{"名字像的", "a-bbs.example.com, bbs.example.com.cn {\n}\n", "", "a-bbs.example.com, bbs.example.com.cn {\n}\n\n" + block},
		{"已经加过", "x.example.com {\n}\n\n" + block, base, "x.example.com {\n}\n\n" + block},
		{"上次填错了", "x.example.com {\n}\n\n" + caddyTitle + caddyBlock("https://bbs.exmaple.com", target), "https://bbs.exmaple.com", "x.example.com {\n}\n\n" + block},
	} {
		got, err := addSite(c.text, c.old, base, target)
		if err != nil || got != c.want {
			t.Errorf("%s：%v\n%s\n应该是\n%s", c.name, err, got, c.want)
		}
	}
	for _, text := range []string{"BBS.example.com {\n\treverse_proxy 127.0.0.1:3000\n}\n", "https://bbs.example.com:443 {\n}\n", "a.example.com,bbs.example.com{\n}\n"} {
		if got, err := addSite(text, "", base, target); err == nil {
			t.Errorf("域名给了别的网站，应该报错：%s", got)
		}
	}
}

func TestAsk(t *testing.T) {
	for _, c := range []struct{ in, cur, want string }{
		{"bbs.example.com\n", "", "https://bbs.example.com"},
		{"bad domain\nbbs.example.com\n", "", "https://bbs.example.com"},
		{" http://bbs.example.com/ \n", "", "https://bbs.example.com"},
		{"http://192.168.1.10:8080\n", "", "http://192.168.1.10:8080"},
		{"y\nhttp://nas\n", "", "http://nas"},
		{"\n", "", ""},
		{"\n", "https://a.example.com", "https://a.example.com"},
		{"", "", ""},
		{"bbs.example.com", "", "https://bbs.example.com"},
	} {
		var out strings.Builder
		got, err := askDomain(bufio.NewReader(strings.NewReader(c.in)), &out, c.cur)
		if err != nil || got != c.want {
			t.Errorf("%q → %q %v，应该是 %q", c.in, got, err, c.want)
		}
	}
	if _, err := askDomain(bufio.NewReader(strings.NewReader("bad domain")), &strings.Builder{}, ""); err == nil {
		t.Error("填错了又没有下一行，应该报错")
	}
	for in, want := range map[string]bool{"\n": true, "Y\n": true, "n\n": false, "不要\n": false, "啥\ny\n": true, "": false} {
		if got := askYes(bufio.NewReader(strings.NewReader(in)), &strings.Builder{}, "要吗"); got != want {
			t.Errorf("%q → %v", in, got)
		}
	}
}

func TestSetEnv(t *testing.T) {
	for in, want := range map[string]string{"A=1\nB=2\n": "A=$1\nB=2\n", "#A=1\nB=2": "#A=1\nB=2\nA=$1\n", "": "A=$1\n"} {
		if got := setEnv(in, "A", "$1"); got != want {
			t.Errorf("%q → %q，应该是 %q", in, got, want)
		}
	}
}
