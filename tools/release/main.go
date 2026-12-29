// release 是发版用的小工具，不随论坛分发。
//
//	go run ./tools/release keygen
//
// 生成一对签名密钥。私钥放进 GitHub 仓库的 Secret（SUNKENSTAR_SIGNING_KEY），不要提交到仓库，也不要发给别人。
// 公钥不用另外设，流水线从私钥算出来，编译时写进程序。
//
//	go run ./tools/release pubkey
//
// 从环境变量 SUNKENSTAR_SIGNING_KEY 里的私钥算出公钥。
//
//	go run ./tools/release version
//	go run ./tools/release notes [--version v0.9.0]
//
// 从 CHANGELOG.md 里取最上面的版本号，或者一个版本的更新日志。
//
//	go run ./tools/release manifest --dist dist --version v0.9.1 [--base-url 地址] [--notes 文件] [--url 发版页面]
//
// 读取 dist/ 里 GoReleaser 打好的 sunkenstar_<版本>_<系统>_<架构>.tar.gz，生成更新清单，
// 用环境变量 SUNKENSTAR_SIGNING_KEY 里的私钥签名，写出 dist/latest.json 和 dist/latest.json.sig。
// 私钥只从环境变量读，不走命令行参数，免得留在命令历史和进程列表里。
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sunkenstar/internal/update"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法：release keygen | release pubkey | release version | release notes | release manifest --dist dist --version v0.9.0")
	}
	switch args[0] {
	case "keygen":
		pub, priv, err := update.GenerateKey()
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "公钥（可以公开，流水线会从私钥算出来，不用设）：\n%s\n\n", pub)
		fmt.Fprintf(out, "私钥（GitHub 仓库的 Secret SUNKENSTAR_SIGNING_KEY，不要提交、不要外传，另外存一份）：\n%s\n", priv)
		return nil
	case "pubkey":
		pub, err := update.PublicKeyOf(os.Getenv("SUNKENSTAR_SIGNING_KEY"))
		if err != nil {
			return err
		}
		fmt.Fprintln(out, pub)
		return nil
	case "manifest":
		return manifest(args[1:], out)
	case "version":
		v, _, err := changelog(args[1:])
		if err != nil {
			return err
		}
		fmt.Fprintln(out, v)
		return nil
	case "notes":
		_, notes, err := changelog(args[1:])
		if err != nil {
			return err
		}
		fmt.Fprintln(out, notes)
		return nil
	}
	return fmt.Errorf("未知命令 %q", args[0])
}

// changelog 从更新日志里取一个版本的说明。没写是哪个版本就取最上面的。
func changelog(args []string) (version, notes string, err error) {
	fs := flag.NewFlagSet("release notes", flag.ContinueOnError)
	file := fs.String("file", "CHANGELOG.md", "更新日志文件，每个版本一个“## v0.9.0”这样的标题")
	want := fs.String("version", "", "版本号，例如 v0.9.0；留空取最上面的")
	if err := fs.Parse(args); err != nil {
		return "", "", err
	}
	if *want != "" && update.Canon(*want) != *want {
		return "", "", fmt.Errorf("版本号 %q 不对，应该像 v0.9.0", *want)
	}
	b, err := os.ReadFile(*file)
	if err != nil {
		return "", "", err
	}
	var body []string
	for line := range strings.Lines(string(b)) {
		line = strings.TrimRight(line, "\r\n")
		if h, ok := strings.CutPrefix(line, "## "); ok {
			if version != "" {
				break
			}
			h = strings.TrimSpace(h)
			if update.Canon(h) != h {
				return "", "", fmt.Errorf("%s 里的标题 %q 不是版本号，应该像“## v0.9.0”", *file, h)
			}
			if *want == "" || h == *want {
				version = h
			}
			continue
		}
		if version != "" {
			body = append(body, line)
		}
	}
	if version == "" {
		if *want == "" {
			return "", "", fmt.Errorf("%s 里一个版本都没有", *file)
		}
		return "", "", fmt.Errorf("%s 里没有 %s，先把这一版的更新日志写上", *file, *want)
	}
	if notes = strings.TrimSpace(strings.Join(body, "\n")); notes == "" {
		return "", "", fmt.Errorf("%s 里 %s 下面是空的", *file, version)
	}
	return version, notes, nil
}

func manifest(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("release manifest", flag.ContinueOnError)
	dist := fs.String("dist", "dist", "GoReleaser 的输出目录")
	version := fs.String("version", "", "版本号，例如 v0.9.0")
	baseURL := fs.String("base-url", "", "安装包所在目录的地址；留空时清单里写相对地址（安装包和清单放在同一个目录）")
	notesFile := fs.String("notes", "", "更新日志文件（Markdown）")
	pageURL := fs.String("url", "", "发版说明页面的地址")
	minVersion := fs.String("min-version", "", "要求先升级到的版本（一般不用）")
	if err := fs.Parse(args); err != nil {
		return err
	}
	v := update.Canon(*version)
	if v == "" {
		return fmt.Errorf("版本号 %q 不对，应该像 v0.9.0", *version)
	}
	priv := os.Getenv("SUNKENSTAR_SIGNING_KEY")
	if priv == "" {
		return errors.New("没有设置环境变量 SUNKENSTAR_SIGNING_KEY")
	}
	pub, err := update.PublicKeyOf(priv)
	if err != nil {
		return err
	}
	// 发出去的程序里写的是 SUNKENSTAR_UPDATE_PUBKEY。两把钥匙不是一对的话，程序就验证不了这次的更新。
	if want := strings.TrimSpace(os.Getenv("SUNKENSTAR_UPDATE_PUBKEY")); want != "" && want != pub {
		return errors.New("SUNKENSTAR_SIGNING_KEY 和 SUNKENSTAR_UPDATE_PUBKEY 不是一对")
	}

	m := update.Manifest{
		Product:    update.Product,
		Version:    v,
		Date:       time.Now().UTC().Truncate(time.Second),
		URL:        *pageURL,
		MinVersion: *minVersion,
		Assets:     map[string]update.Asset{},
	}
	if *notesFile != "" {
		b, err := os.ReadFile(*notesFile)
		if err != nil {
			return err
		}
		m.Notes = strings.TrimSpace(string(b))
	}

	prefix := "sunkenstar_" + strings.TrimPrefix(v, "v") + "_"
	files, _ := filepath.Glob(filepath.Join(*dist, prefix+"*.tar.gz"))
	for _, f := range files {
		platform := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), prefix), ".tar.gz")
		if strings.Count(platform, "_") != 1 {
			continue
		}
		a, err := asset(f, *baseURL)
		if err != nil {
			return err
		}
		m.Assets[platform] = a
		fmt.Fprintf(out, "%s  %s  %d 字节\n", platform, filepath.Base(f), a.Size)
	}
	if len(m.Assets) == 0 {
		return fmt.Errorf("%s 里没有 %s*.tar.gz", *dist, prefix)
	}

	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if _, err := update.ParseManifest(data); err != nil {
		return err
	}
	sig, err := update.Sign(priv, data)
	if err != nil {
		return err
	}
	if err := update.Verify(pub, data, sig); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*dist, "latest.json"), data, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*dist, "latest.json.sig"), []byte(sig+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "已写出 %s 和 latest.json.sig（公钥 %s）\n", filepath.Join(*dist, "latest.json"), pub)
	return nil
}

func asset(path, baseURL string) (update.Asset, error) {
	f, err := os.Open(path)
	if err != nil {
		return update.Asset{}, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return update.Asset{}, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return update.Asset{}, err
	}
	bin, err := update.BinarySHA256(f)
	if err != nil {
		return update.Asset{}, fmt.Errorf("%s：%w", filepath.Base(path), err)
	}
	u := filepath.Base(path)
	if baseURL != "" {
		u = strings.TrimRight(baseURL, "/") + "/" + u
	}
	return update.Asset{URL: u, SHA256: hex.EncodeToString(h.Sum(nil)), Size: n, BinSHA256: bin}, nil
}
