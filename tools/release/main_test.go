package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sunkenstar/internal/update"
)

// pkg 是一个安装包，里面的程序文件内容是“程序 <name>”。
func pkg(t *testing.T, name string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, f := range [][2]string{{"README.md", "说明"}, {"sunkenstar", "程序 " + name}} {
		if err := tw.WriteHeader(&tar.Header{Name: f[0], Mode: 0o755, Size: int64(len(f[1])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write([]byte(f[1]))
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestManifest(t *testing.T) {
	pub, priv, err := update.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SUNKENSTAR_SIGNING_KEY", priv)
	t.Setenv("SUNKENSTAR_UPDATE_PUBKEY", pub)
	dist := t.TempDir()
	for _, n := range []string{"sunkenstar_0.2.0_linux_amd64.tar.gz", "sunkenstar_0.2.0_linux_arm64.tar.gz", "sunkenstar_0.1.0_linux_amd64.tar.gz", "checksums.txt"} {
		if err := os.WriteFile(filepath.Join(dist, n), pkg(t, n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	notes := filepath.Join(dist, "notes.md")
	_ = os.WriteFile(notes, []byte("\n- 新功能\n"), 0o644)

	err = run([]string{"manifest", "--dist", dist, "--version", "v0.2.0", "--notes", notes, "--base-url", "https://example.com/pkg/v0.2.0/"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dist, "latest.json"))
	sig, _ := os.ReadFile(filepath.Join(dist, "latest.json.sig"))
	if err := update.Verify(pub, data, string(sig)); err != nil {
		t.Fatal(err)
	}
	m, err := update.ParseManifest(data)
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "v0.2.0" || m.Notes != "- 新功能" || len(m.Assets) != 2 {
		t.Fatalf("清单不对：%+v", m)
	}
	if a := m.Assets["linux_arm64"]; a.URL != "https://example.com/pkg/v0.2.0/sunkenstar_0.2.0_linux_arm64.tar.gz" || a.Size != int64(len(pkg(t, "sunkenstar_0.2.0_linux_arm64.tar.gz"))) {
		t.Fatalf("安装包信息不对：%+v", a)
	}
	// 程序文件自己的校验值：容器里每次启动都拿它来验。
	if want := sha256.Sum256([]byte("程序 sunkenstar_0.2.0_linux_arm64.tar.gz")); m.Assets["linux_arm64"].BinSHA256 != hex.EncodeToString(want[:]) {
		t.Fatalf("程序文件的校验值不对：%+v", m.Assets["linux_arm64"])
	}

	// 放在 GitHub 的 Release 上时：清单的地址是 releases/latest/download/latest.json，安装包在这个版本自己的目录里。
	if err := run([]string{"manifest", "--dist", dist, "--version", "v0.2.0", "--base-url", "../../download/v0.2.0"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(filepath.Join(dist, "latest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if m, err = update.ParseManifest(data); err != nil {
		t.Fatal(err)
	}
	feed, _ := url.Parse("https://github.com/o/r/releases/latest/download/latest.json")
	if u, err := feed.Parse(m.Assets["linux_amd64"].URL); err != nil || u.String() != "https://github.com/o/r/releases/download/v0.2.0/sunkenstar_0.2.0_linux_amd64.tar.gz" {
		t.Fatalf("安装包的地址：%v %v", u, err)
	}
	// 流水线从私钥算公钥。
	var out strings.Builder
	if err := run([]string{"pubkey"}, &out); err != nil || strings.TrimSpace(out.String()) != pub {
		t.Fatalf("算出的公钥是 %q：%v", out.String(), err)
	}

	// 公钥和私钥不是一对时拒绝。
	other, _, _ := update.GenerateKey()
	t.Setenv("SUNKENSTAR_UPDATE_PUBKEY", other)
	err = run([]string{"manifest", "--dist", dist, "--version", "v0.2.0"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "不是一对") {
		t.Fatalf("应该发现钥匙不配对，得到 %v", err)
	}

	// 没有这个版本的安装包时报错。
	t.Setenv("SUNKENSTAR_UPDATE_PUBKEY", "")
	if err := run([]string{"manifest", "--dist", dist, "--version", "v0.3.0"}, io.Discard); err == nil {
		t.Fatal("没有安装包时应该报错")
	}
}

// TestChangelog：版本号和说明从更新日志里取，写错了要停下来，不能发一个没有说明的版本。
func TestChangelog(t *testing.T) {
	file := filepath.Join(t.TempDir(), "CHANGELOG.md")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	get := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := run(append(args, "--file", file), &out)
		return out.String(), err
	}
	write("# 更新日志\n\n开头的话。\n\n## v0.9.1\r\n\n- 修了一个\n\n### 小标题\n\n- 又一个\n\n## v0.9.0\n\n第一版。\n")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"version"}, "v0.9.1\n"},
		{[]string{"notes"}, "- 修了一个\n\n### 小标题\n\n- 又一个\n"},
		{[]string{"notes", "--version", "v0.9.0"}, "第一版。\n"},
	} {
		if got, err := get(c.args...); err != nil || got != c.want {
			t.Errorf("%v：%q，%v；应该是 %q", c.args, got, err, c.want)
		}
	}
	for _, v := range []string{"v0.9.2", "0.9.0", "v0.9", "随便"} {
		if got, err := get("notes", "--version", v); err == nil {
			t.Errorf("版本 %q 应该报错，得到 %q", v, got)
		}
	}
	for _, s := range []string{"", "# 更新日志\n", "## v0.9.0\n\n## v0.8.0\n\n有字\n", "## 还没定\n\n有字\n"} {
		write(s)
		if got, err := get("notes"); err == nil {
			t.Errorf("更新日志 %q 应该报错，得到 %q", s, got)
		}
	}
}

// TestRepoChangelog：仓库里的更新日志随时能拿来发版。
func TestRepoChangelog(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"notes", "--file", "../../CHANGELOG.md"}, &out); err != nil {
		t.Fatal(err)
	}
}
