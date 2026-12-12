package main

import (
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sunkenstar/internal/update"
)

func TestManifest(t *testing.T) {
	pub, priv, err := update.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SUNKENSTAR_SIGNING_KEY", priv)
	t.Setenv("SUNKENSTAR_UPDATE_PUBKEY", pub)
	dist := t.TempDir()
	for _, n := range []string{"sunkenstar_0.2.0_linux_amd64.tar.gz", "sunkenstar_0.2.0_linux_arm64.tar.gz", "sunkenstar_0.1.0_linux_amd64.tar.gz", "checksums.txt"} {
		if err := os.WriteFile(filepath.Join(dist, n), []byte(n), 0o644); err != nil {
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
	if a := m.Assets["linux_arm64"]; a.URL != "https://example.com/pkg/v0.2.0/sunkenstar_0.2.0_linux_arm64.tar.gz" || a.Size != int64(len("sunkenstar_0.2.0_linux_arm64.tar.gz")) {
		t.Fatalf("安装包信息不对：%+v", a)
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
